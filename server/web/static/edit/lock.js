// Page lock: take it when edit mode starts, and ask before an unlock by force.

import { h, toast, dialog, formatTime } from './ui.js';
import { api, ApiError } from './api.js';

function details(info) {
  const ends = info.holder_active ? formatTime(info.session_ends) : `${formatTime(info.session_ends)} (bereits abgelaufen)`;
  return h('dl', { class: 'lock-details' },
    h('dt', {}, 'Bearbeiter'), h('dd', {}, info.holder),
    h('dt', {}, 'Anmeldung seit'), h('dd', {}, formatTime(info.session_started)),
    h('dt', {}, 'Anmeldung bis'), h('dd', {}, ends),
    h('dt', {}, 'Sperre seit'), h('dd', {}, formatTime(info.lock_created)));
}

async function lockedBy(pageId, info) {
  const first = await dialog({
    title: `${info.holder} bearbeitet diese Seite.`,
    text: 'Die Seite kann nur von einer Person gleichzeitig bearbeitet werden.',
    buttons: [{ label: 'Abbrechen', value: 'cancel', primary: true }, { label: 'Sperre aufheben …', value: 'force' }],
  });
  if (first !== 'force') return false;
  return takeOver(pageId, info);
}

// takeOver asks for a second time, names the risk, and then takes the lock by force.
export async function takeOver(pageId, info) {
  const second = await dialog({
    title: 'Sperre wirklich aufheben?',
    body: h('div', {}, details(info),
      h('p', { class: 'risk' }, `Risiko: ${info.holder} kann offene Änderungen danach nicht mehr über den neuen Stand speichern. Die lokale Kopie von ${info.holder} bleibt im Browser erhalten. Änderungen, die nur dort stehen, können verloren gehen.`)),
    buttons: [{ label: 'Abbrechen', value: 'cancel' }, { label: 'Sperre aufheben', value: 'force', danger: true }],
    wide: true,
  });
  if (second !== 'force') return false;
  await api('POST', `/api/pages/${pageId}/lock/force`);
  return true;
}

// tryAcquire takes the lock without a dialog. It returns true, or the lock info of the holder.
export async function tryAcquire(pageId) {
  try {
    await api('POST', `/api/pages/${pageId}/lock`);
    return true;
  } catch (err) {
    if (err instanceof ApiError && err.status === 423) return err.body;
    toast(err.message, { error: true });
    return { holder: 'Jemand' };
  }
}

// acquire returns true when this session holds the lock of the page.
export async function acquire(pageId) {
  try {
    await api('POST', `/api/pages/${pageId}/lock`);
    return true;
  } catch (err) {
    if (err instanceof ApiError && err.status === 423) return lockedBy(pageId, err.body);
    toast(err.message, { error: true });
    return false;
  }
}

export function release() {
  navigator.sendBeacon('/api/locks/release');
}
