// Edit mode: a logged-in user is always in it. The server renders the page, this code adds the controls.

import { $, h, toast, dialog, confirmDialog } from './ui.js';
import { api, ApiError, NetworkError } from './api.js';
import * as draft from './draft.js';
import { acquire, tryAcquire, takeOver, release } from './lock.js';
import { enhanceBlocks } from './blocks.js';
import { pageBar } from './pagebar.js';
import { treePanel, treeTab, flatTree } from './tree.js';

const main = $('#main');
const pageId = Number(main.dataset.pageId);
let editing = false;
let panel = null;
let pageData = null;

const loadScript = (src) => new Promise((resolve, reject) => {
  const s = h('script', { src });
  s.onload = resolve;
  s.onerror = () => reject(new Error(`${src} konnte nicht geladen werden`));
  document.head.append(s);
});

const ctx = {
  pageId,
  keepOpen: null,
  data() { return (pageData ??= api('GET', `/api/pages/${pageId}`)); },
  flatTree,
  touched() { pageData = null; },
  reportUpload(res) {
    const n = res.photos.length;
    if (n) toast(n === 1 ? '1 Foto hochgeladen.' : `${n} Fotos hochgeladen.`);
    for (const e of res.errors) toast(`${e.name}: ${e.message}`, { error: true });
  },
  async fail(err) {
    if (err instanceof NetworkError) { toast('Keine Verbindung zum Server. Die Änderung bleibt im Browser erhalten.', { error: true }); return; }
    if (err instanceof ApiError && err.status === 423) {
      await dialog({
        title: 'Die Sperre dieser Seite wurde aufgehoben.',
        text: 'Änderungen können nicht mehr gespeichert werden. Eine Kopie der offenen Änderungen bleibt im Browser erhalten.',
        buttons: [{ label: 'Seite neu laden', value: 'reload', primary: true }], dismissible: false,
      });
      location.reload();
      return;
    }
    if (err instanceof ApiError && err.status === 409 && err.code === 'no_lock') {
      toast((await acquire(pageId)) ? 'Die Sperre wurde erneuert. Bitte die Änderung wiederholen.' : 'Die Seite ist nicht zum Bearbeiten geöffnet.', { error: true });
      return;
    }
    toast(err.message || 'Es ist ein Fehler aufgetreten.', { error: true });
  },
  async refresh(opts = {}) {
    let res;
    try { res = await fetch(location.href, { credentials: 'same-origin' }); } catch (err) { this.fail(new NetworkError()); return; }
    if (res.status === 404) { location.href = '/'; return; }
    if (res.status === 401 || !res.ok) { toast('Die Seite konnte nicht neu geladen werden.', { error: true }); return; }
    history.replaceState(null, '', res.url);
    const doc = new DOMParser().parseFromString(await res.text(), 'text/html');
    document.title = doc.title;
    $('.menu').replaceWith($('.menu', doc));
    // The nodes come from our own server and were parsed inert; moving them avoids innerHTML.
    main.replaceChildren(...document.importNode($('#main', doc), true).childNodes);
    main.dataset.updated = $('#main', doc).dataset.updated;
    pageData = null;
    this.keepOpen = opts.keepOpen ?? null;
    enhance();
  },
  setTree(open) {
    const on = open ?? !document.body.classList.contains('tree-open');
    document.body.classList.toggle('tree-open', on);
    localStorage.setItem('rahoff:tree', on ? '1' : '0');
    markTree(on);
    if (on && panel) panel.rerender();
  },
  async discardDraft() {
    if (!(await confirmDialog('Ungespeicherte Änderungen verwerfen?', 'Die Seite zeigt danach wieder den gespeicherten Stand.', 'Verwerfen', true))) return;
    // Without the server the saved state cannot be shown, so the draft stays.
    try { await fetch(location.href, { method: 'HEAD', credentials: 'same-origin' }); } catch { this.fail(new NetworkError()); return; }
    draft.discardAll();
    await this.refresh();
    draft.setStatus('Verworfen');
  },
};

function markTree(on) {
  const tab = $('#tree-toggle');
  if (!tab) return;
  tab.textContent = on ? '<' : '>';
  tab.setAttribute('aria-expanded', String(on));
  tab.setAttribute('aria-label', on ? 'Seiten ausblenden' : 'Seiten anzeigen');
  tab.title = tab.getAttribute('aria-label');
}

async function enhance() {
  const { page } = await ctx.data();
  main.prepend(pageBar(ctx, page));
  enhanceBlocks(main, ctx);
  draft.setBase(page.updated_at);
}

async function offerRestore() {
  const d = draft.loadDraft(pageId);
  if (!d) return;
  const changed = d.base !== Number(main.dataset.updated);
  const choice = await dialog({
    title: 'Ungespeicherte Änderungen wiederherstellen?',
    text: 'Von einem früheren Besuch sind Änderungen vorhanden, die nicht gespeichert wurden.'
      + (changed ? ' Die Seite wurde seitdem geändert. Beim Wiederherstellen werden neuere Stände überschrieben.' : ''),
    buttons: [{ label: 'Verwerfen', value: 'discard' }, { label: 'Wiederherstellen', value: 'restore', primary: true }],
    dismissible: false,
  });
  if (choice === 'restore') {
    await draft.replay(d);
    await ctx.refresh();
  } else {
    draft.discardDraft(pageId);
  }
}

// lockedNotice tells who holds the page. The page stays readable, and the editor can try again or take over.
function lockedNotice(info) {
  const notice = h('p', { class: 'notice lock-notice', role: 'status' },
    `${info.holder} bearbeitet diese Seite. Sie kann hier nur angesehen werden. `,
    h('button', { type: 'button', class: 'link-button', onclick: async () => { if (await tryAgain()) notice.remove(); } }, 'Erneut versuchen'),
    ' ',
    h('button', { type: 'button', class: 'link-button', onclick: async () => { if (await takeOver(pageId, info)) { notice.remove(); await start(); } } }, 'Sperre aufheben …'));
  main.prepend(notice);
}

async function tryAgain() {
  const got = await tryAcquire(pageId);
  if (got === true) { await start(); return true; }
  toast(`${got.holder} bearbeitet diese Seite noch.`, { error: true });
  return false;
}

async function start() {
  await Promise.all([loadScript(new URL('../vendor/sortable.min.js', import.meta.url).href), loadScript(new URL('../vendor/cropper.min.js', import.meta.url).href)]);
  document.execCommand('defaultParagraphSeparator', false, 'p');
  editing = true;
  document.body.classList.add('editing');
  $('#draft-discard').addEventListener('click', () => ctx.discardDraft());
  draft.init(main.dataset.session, pageId, Number(main.dataset.updated), (err) => ctx.fail(err));
  panel = treePanel(ctx);
  document.body.append(panel, treeTab(ctx));
  const open = localStorage.getItem('rahoff:tree');
  ctx.setTree(open === null ? window.matchMedia('(min-width: 70rem)').matches : open === '1');
  await enhance();
  await offerRestore();
}

async function enter() {
  const got = await tryAcquire(pageId);
  if (got === true) await start();
  else lockedNotice(got);
}

window.addEventListener('pagehide', () => { if (editing) release(); });
// A page that comes back from the back-forward cache has lost its lock: load it again.
window.addEventListener('pageshow', (e) => { if (e.persisted) location.reload(); });
if (main.dataset.pageId) enter();

const flash = sessionStorage.getItem('rahoff:flash');
if (flash) {
  sessionStorage.removeItem('rahoff:flash');
  const f = JSON.parse(flash);
  toast(f.text, f.restore ? {
    action: 'Rückgängig',
    onAction: async () => {
      try {
        await api('POST', `/api/trash/${f.restore.kind}/${f.restore.id}/restore`);
        toast('Wiederhergestellt.');
      } catch (err) { ctx.fail(err); }
    },
  } : {});
}
