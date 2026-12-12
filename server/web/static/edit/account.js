// The account page: own passkeys and sign-ins. Adding and removing asks for the passkey first.

import { $, h, toast, confirmDialog, askText, formatTime, formatTimeUTC } from './ui.js';
import { api } from './api.js';
import { confirmPasskey, showError } from './passkey.js';

const keyList = $('#passkey-list');
const sessionList = $('#session-list');
const endOthers = $('#end-others');
let device = '';

const used = (item) => (item.last_used_at ? `zuletzt genutzt ${formatTime(item.last_used_at)}` : 'noch nicht genutzt');

const button = (label, name, onclick) => h('button', {
  type: 'button', class: 'button button--plain', 'aria-label': `${name}: ${label}`,
  onclick: () => onclick().catch(showError),
}, label);

async function rename(key) {
  const name = await askText('Passkey umbenennen', 'Name', key.name, 'Speichern');
  if (!name) return;
  await api('PATCH', `/api/account/passkeys/${key.id}`, { name });
  await render();
}

async function remove(key) {
  const here = key.current ? ' Das betrifft auch dieses Gerät.' : '';
  if (!(await confirmDialog(`${key.name} entfernen?`, `Mit diesem Passkey ist dann keine Anmeldung mehr möglich, und alle Anmeldungen damit enden.${here} Den Passkey bitte auch im Passwortmanager löschen.`, 'Entfernen', true))) return;
  const passkey = await confirmPasskey('passkey.remove', String(key.id));
  const { signed_out: signedOut } = await api('DELETE', `/api/account/passkeys/${key.id}`, { passkey });
  if (signedOut) {
    location.href = '/login';
    return;
  }
  toast('Entfernt.');
  await render();
}

async function end(path, target) {
  const passkey = await confirmPasskey('session.end', target);
  await api('DELETE', path, { passkey });
  toast('Abgemeldet.');
  await render();
}

async function add() {
  const name = await askText('Passkey hinzufügen', 'Name', device, 'Weiter');
  if (!name) return;
  const passkey = await confirmPasskey('passkey.add', '');
  const options = await api('POST', '/api/account/passkeys/begin', { passkey, name });
  let credential;
  try {
    credential = await navigator.credentials.create({ publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(options.publicKey) });
  } catch (err) {
    if (err.name === 'InvalidStateError') throw new Error('Auf diesem Gerät gibt es schon einen Passkey für dieses Konto.');
    throw err;
  }
  await api('POST', '/api/account/passkeys/finish', credential.toJSON());
  toast('Passkey hinzugefügt.');
  await render();
}

const row = (name, detail, ...actions) => h('li', {},
  h('span', { class: 'user-name' }, name), h('span', {}, detail), actions);

async function render() {
  const { passkeys, sessions, device: here } = await api('GET', '/api/account');
  device = here;
  keyList.replaceChildren(h('ul', { class: 'user-list', role: 'list' }, passkeys.map((k) => row(k.name, `erstellt ${formatTimeUTC(k.created_at)}, ${used(k)}`,
    button('Umbenennen', k.name, () => rename(k)),
    passkeys.length > 1 ? button('Entfernen', k.name, () => remove(k)) : null))));
  sessionList.replaceChildren(h('ul', { class: 'user-list', role: 'list' }, sessions.map((s) => row(s.label,
    `${s.current ? 'dieses Gerät, ' : ''}angemeldet ${formatTime(s.created_at)}, ${used(s)}`,
    s.current ? null : button('Abmelden', `${s.label}, angemeldet ${formatTime(s.created_at)}`, () => end(`/api/account/sessions/${s.id}`, String(s.id)))))));
  endOthers.hidden = sessions.length < 2;
}

$('#add-passkey').addEventListener('click', () => add().catch(showError));
endOthers.addEventListener('click', () => end('/api/account/sessions', 'others').catch(showError));

render().catch((err) => keyList.replaceChildren(h('p', { role: 'alert' }, err.message)));
