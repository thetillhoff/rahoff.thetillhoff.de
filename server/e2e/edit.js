// Browser test of the edit mode. Not part of `go test`: it needs a running server and a fresh invite.
// Run: see the "Browser tests" section of AGENTS.md.
const { chromium } = require('playwright');

const BASE = process.env.BASE || 'http://localhost:8099';
const INVITE = process.env.INVITE_URL;
const PHOTOS = process.env.PHOTOS || '/photos/Trauer';

const errors = [];
const results = [];
function check(name, ok, detail = '') {
  results.push({ name, ok });
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${ok ? '' : ' - ' + detail}`);
}

async function diag(page) {
  return page.evaluate(() => JSON.stringify({
    status: document.getElementById('edit-status')?.textContent,
    dialogs: [...document.querySelectorAll('dialog[open]')].map((d) => d.innerText.slice(0, 120)),
    toasts: [...document.querySelectorAll('.toast')].map((x) => x.innerText),
  }));
}

(async () => {
  const browser = await chromium.launch();
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  let page = await context.newPage();
  page.on('pageerror', (e) => errors.push('pageerror: ' + e.message));
  page.on('console', (m) => { if (m.type() === 'error' && !/Failed to load resource/.test(m.text())) errors.push('console: ' + m.text()); });

  const cdp = await context.newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  const authOptions = { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true };
  const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', { options: authOptions });

  // 1. register through the invite link
  await page.goto(INVITE);
  await page.click('#go');
  await page.waitForURL(BASE + '/');
  check('register with a passkey and land on the start page', (await page.title()) === 'RaHoff');

  // 2. turn edit mode on
  await page.goto(BASE + '/schmuck/ringe/eichenstein');
  await page.click('#edit-toggle');
  await page.waitForSelector('body.editing');
  check('edit mode starts and the page bar shows', (await page.locator('.page-bar').count()) === 1);

  // 3. edit text and see it saved
  const prose = page.locator('textarea.source-edit').first();
  await prose.click();
  await page.keyboard.press('Control+End');
  await page.keyboard.type(' Zusatz-E2E');
  await page.waitForFunction(() => document.getElementById('edit-status').textContent === 'Gespeichert', null, { timeout: 5000 });
  await page.reload();
  await page.waitForSelector('body.editing');
  check('typed text survives a reload', (await page.locator('.prose').first().innerText()).includes('Zusatz-E2E'));

  // 4. move the text block above the photos
  const order = () => page.$$eval('section.block', (s) => s.map((x) => x.dataset.blockType));
  const before = await order();
  await page.locator('section.block').nth(1).locator('[data-act="up"]').click();
  await page.waitForFunction(() => document.getElementById('edit-status').textContent === 'Gespeichert');
  await page.reload();
  await page.waitForSelector('body.editing');
  const after = await order();
  check('block order change is saved', before.join() !== after.join() && after[0] === before[1], `${before} -> ${after}`);

  // 5. upload two photos
  const photosBlock = page.locator('section.block[data-block-type="photos"]');
  const countBefore = await page.locator('a.photo').count();
  await photosBlock.locator('input[type=file]').setInputFiles([`${PHOTOS}/Trauer_1.jpg`, `${PHOTOS}/Trauer_2.jpg`]);
  await page.waitForFunction((n) => document.querySelectorAll('a.photo').length === n + 2, countBefore, { timeout: 15000 });
  check('two photos are uploaded and shown', true);

  // 6. rotate the first photo
  const rotations = () => page.evaluate(async () => (await (await fetch('/api/pages/' + document.getElementById('main').dataset.pageId)).json()).photos.map((p) => p.rotation));
  const rotBefore = (await rotations())[0];
  await Promise.all([
    page.waitForResponse((r) => r.request().method() === 'PATCH' && /\/api\/photos\//.test(r.url())),
    photosBlock.locator('[aria-label="Foto drehen"]').first().click(),
  ]);
  await page.waitForTimeout(500);
  const rotAfter = (await rotations())[0];
  check('rotate saves the rotation', rotAfter === (rotBefore + 90) % 360, `${rotBefore} -> ${rotAfter}`);

  // 7. grid settings on the category page
  await page.goto(BASE + '/schmuck/ringe');
  await page.waitForSelector('body.editing');
  await page.locator('section.block[data-block-type="grid"] >> text=Einstellungen').click();
  await page.waitForSelector('.settings .previews');
  await page.locator('input[name^="d-"][value="2"]').check();
  await page.locator('input[name^="p-"][value="1"]').check();
  await page.waitForFunction(() => document.querySelector('ul.grid.grid--d2.grid--p1'), null, { timeout: 8000 });
  check('grid columns for computer and phone are saved and shown', true);
  check('both previews exist', (await page.locator('.preview-desktop').count()) === 1 && (await page.locator('.preview-phone').count()) === 1);

  // 8. the server refuses to answer, the browser closes: the change is still in localStorage and comes back
  await page.goto(BASE + '/schmuck/ringe/eichenstein');
  await page.waitForSelector('body.editing');
  await context.route('**/api/blocks/*', (route) => route.abort());
  const text = page.locator('textarea.source-edit').first();
  await text.click();
  await page.keyboard.press('Control+End');
  await page.keyboard.type(' OFFLINE-TEXT');
  await page.waitForFunction(() => document.getElementById('edit-status').textContent === 'noch nicht gespeichert', null, { timeout: 8000 });
  check('a failed save is marked as not saved yet', (await page.locator('.unsaved').count()) >= 1);
  // A closed tab takes its virtual authenticator along: carry the passkey over to the next tab.
  const { credentials } = await cdp.send('WebAuthn.getCredentials', { authenticatorId });
  await page.close({ runBeforeUnload: false });
  await context.unroute('**/api/blocks/*');
  const page2 = await context.newPage();
  const cdp2 = await context.newCDPSession(page2);
  await cdp2.send('WebAuthn.enable');
  const second = await cdp2.send('WebAuthn.addVirtualAuthenticator', { options: authOptions });
  for (const credential of credentials) await cdp2.send('WebAuthn.addCredential', { authenticatorId: second.authenticatorId, credential });
  page2.on('pageerror', (e) => errors.push('pageerror: ' + e.message));
  await page2.goto(BASE + '/schmuck/ringe/eichenstein');
  await page2.waitForSelector('dialog[open] >> text=Ungespeicherte Änderungen wiederherstellen?');
  check('the restore question appears', true);
  await page2.click('dialog[open] button:has-text("Wiederherstellen")');
  await page2.waitForFunction(() => document.querySelector('.prose')?.innerText.includes('OFFLINE-TEXT'), null, { timeout: 8000 });
  check('the restored text is saved', true);

  // 9. the login ends while editing: a passkey dialog, then the change saves
  page = page2;
  const t2 = page.locator('textarea.source-edit').first();
  await t2.click();
  await page.keyboard.press('Control+End');
  await page.evaluate(() => fetch('/api/logout', { method: 'POST' }));
  await page.keyboard.type(' NACH-LOGOUT');
  const net = [];
  page.on('response', (r) => { if (/\/api\//.test(r.url())) net.push(`${r.request().method()} ${r.status()} ${r.url().replace(BASE, '')}`); });
  await page.waitForSelector('dialog[open] >> text=Bitte erneut anmelden', { timeout: 8000 });
  await page.click('dialog[open] button:has-text("Mit Passkey anmelden")');
  await page.waitForFunction(() => document.getElementById('edit-status').textContent === 'Gespeichert', null, { timeout: 10000 })
    .catch(async (e) => { console.log('DIAG', await diag(page), errors.join(' | '), '\nNET', net.join('\n    ')); throw e; });
  await page.waitForTimeout(500);
  const saved = await page.evaluate(async () => (await (await fetch('/api/pages/' + document.getElementById('main').dataset.pageId)).json()).blocks.find((b) => b.type === 'text').data.html);
  check('after a new login the change is saved without a reload', saved.includes('NACH-LOGOUT'), saved);

  // 10. tree panel and delete dialog
  await page.waitForSelector('#tree-panel a');
  check('tree panel lists the pages', (await page.locator('#tree-panel a').count()) >= 5);
  await page.goto(BASE + '/schmuck/ringe');
  await page.waitForSelector('body.editing');
  await page.click('button:has-text("Löschen")');
  await page.waitForSelector('dialog[open] .delete-list li');
  const items = await page.locator('dialog[open] .delete-list li').count();
  const label = await page.locator('dialog[open] button.button--danger').innerText();
  check('delete dialog lists all subpages and states the number', items === 8 && /8 Seiten löschen/.test(label), `${items} ${label}`);
  await page.click('dialog[open] button:has-text("Abbrechen")');

  // 11. a list is a block of its own, not part of a paragraph
  const listText = page.locator('textarea.source-edit').first();
  await listText.click();
  await page.keyboard.type('Liste');
  await page.locator('.text-tools button:has-text("Aufzählung")').first().click();
  const listHTML = await listText.inputValue();
  check('a list is not nested in a paragraph', /<ul>/.test(listHTML) && !/<p>\s*<ul>/.test(listHTML), listHTML);
  check('the preview shows the list at once', (await page.locator('.prose.preview ul li').count()) >= 1);

  const real = errors.filter((e) => !/401|423/.test(e));
  check('no page errors', real.length === 0, real.join(' | '));
  await browser.close();
  process.exit(results.every((r) => r.ok) ? 0 : 1);
})().catch((e) => { console.error('CRASH', e); process.exit(2); });
