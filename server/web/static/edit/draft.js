// Every change is saved at once. Until the server confirms it, the change also lives in localStorage,
// so a crash, a lost connection or a login that ended does not lose it.

import { api, ApiError, NetworkError, LoginCancelled } from './api.js';

let pageId = 0;
let session = ''; // a draft belongs to one sign-in and ends with it
let base = 0; // updated_at of the page when the page state was last confirmed by the server
const pending = new Map(); // key -> { method, path, body, el }
const chains = new Map(); // key -> promise of the last save for that key
let onError = (err) => console.error(err);

export function init(sessionKey, id, updatedAt, errorHandler) {
  session = sessionKey;
  dropDrafts(`rahoff:draft:${session}:`);
  pageId = id;
  base = updatedAt;
  onError = errorHandler;
  window.addEventListener('online', retryPending);
  setInterval(retryPending, 20000);
  window.addEventListener('beforeunload', (e) => {
    if (pending.size) {
      e.preventDefault();
      e.returnValue = '';
    }
  });
}

export function setBase(updatedAt) { base = updatedAt; }
export const hasPending = () => pending.size > 0;

const storageKey = (id = pageId) => `rahoff:draft:${session}:${id}`;

// dropDrafts removes the stored drafts, except those that start with keep.
export function dropDrafts(keep) {
  for (const key of Object.keys(localStorage)) {
    if (key.startsWith('rahoff:draft:') && !(keep && key.startsWith(keep))) localStorage.removeItem(key);
  }
}

// hasUnsaved is true when a change did not reach the server.
export const hasUnsaved = () => [...pending.values()].some((v) => v.failed);

function showDiscard() {
  const el = document.getElementById('draft-discard');
  if (el) el.hidden = !hasUnsaved();
}

// discardAll drops every change that did not reach the server.
export function discardAll() {
  pending.clear();
  persist();
}

function persist() {
  showDiscard();
  if (!pending.size) {
    localStorage.removeItem(storageKey());
    return;
  }
  const items = [...pending].map(([key, v]) => ({ key, method: v.method, path: v.path, body: v.body }));
  localStorage.setItem(storageKey(), JSON.stringify({ base, saved: Date.now(), items }));
}

export function loadDraft(id) {
  try {
    const d = JSON.parse(localStorage.getItem(storageKey(id)));
    return d && d.items && d.items.length ? d : null;
  } catch {
    return null;
  }
}

export function discardDraft(id) {
  localStorage.removeItem(storageKey(id));
}

// The save state shows on the card that holds the field: data-save is "unsaved" or "saved", and a message sits at its top.
const SAVED_SHOWN_MS = 5000;
const clearTimers = new WeakMap();
// A change without a card (the order of the blocks) shows only the error toast.
const cardOf = (el) => el?.closest?.('.block, .page-bar');

export function markCard(el, state, message = '', kind = 'error') {
  const card = cardOf(el);
  if (!card || !card.isConnected) return;
  clearTimeout(clearTimers.get(card));
  if (state) card.dataset.save = state; else delete card.dataset.save;
  card.querySelector(':scope > .save-message')?.remove();
  if (message) {
    const p = document.createElement('p');
    p.className = `save-message save-message--${kind}`;
    p.setAttribute('role', kind === 'error' ? 'alert' : 'status');
    p.textContent = message;
    card.prepend(p);
  }
  if (state === 'saved') clearTimers.set(card, setTimeout(() => markCard(card, null), SAVED_SHOWN_MS));
}

// clearMarks removes every save state, for example after the editor discarded the changes.
export function clearMarks() {
  for (const card of document.querySelectorAll('[data-save]')) markCard(card, null);
}

const failureText = (err) => (err instanceof NetworkError ? 'Keine Verbindung zum Server. Die Änderung bleibt im Browser erhalten und wird erneut versucht.'
  : err instanceof LoginCancelled ? 'Nicht angemeldet. Die Änderung bleibt im Browser erhalten.'
  : err.message || 'Es ist ein Fehler aufgetreten.');

async function attempt(key) {
  const item = pending.get(key);
  if (!item) return null;
  try {
    const result = await api(item.method, item.path, item.body);
    if (pending.get(key) === item) pending.delete(key);
    persist();
    const card = cardOf(item.el);
    const waiting = [...pending.values()].some((v) => cardOf(v.el) === card);
    markCard(card, waiting ? 'unsaved' : 'saved');
    return result ?? {};
  } catch (err) {
    const keep = err instanceof NetworkError || err instanceof LoginCancelled || (err instanceof ApiError && err.status >= 500);
    if (keep) {
      item.failed = true;
      showDiscard();
      markCard(item.el, 'unsaved', failureText(err));
      return null;
    }
    if (pending.get(key) === item) pending.delete(key);
    persist();
    markCard(item.el, 'unsaved', failureText(err));
    onError(err);
    return null;
  }
}

// track writes a change to localStorage without sending it yet (for text that is still being typed).
export function track(key, method, path, body, el) {
  pending.set(key, { method, path, body, el });
  if (cardOf(el)?.dataset.save !== 'unsaved') markCard(el, 'unsaved');
  persist();
}

// save sends a change and keeps it in localStorage until the server confirms it.
// The result is null when the change is still pending or was refused.
export function save(key, method, path, body, el) {
  track(key, method, path, body, el);
  const run = (chains.get(key) || Promise.resolve()).then(() => attempt(key));
  chains.set(key, run);
  return run;
}

export async function retryPending() {
  for (const [key, it] of [...pending]) await save(key, it.method, it.path, it.body, it.el);
}

// replay sends the items of a draft that an earlier visit left behind.
export async function replay(draft) {
  for (const item of draft.items) await save(item.key, item.method, item.path, item.body);
}
