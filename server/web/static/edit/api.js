// JSON client for the edit API. A login that ended is renewed on the same page, then the call repeats.

import { dialog, toast } from './ui.js';

export class NetworkError extends Error {}
export class LoginCancelled extends Error {}
export class ApiError extends Error {
  constructor(status, body) {
    super(body.message || 'Es ist ein Fehler aufgetreten.');
    this.status = status;
    this.body = body;
    this.code = body.error;
  }
}

let authLoaded;
function loadAuth() {
  if (window.rahoffLogin) return Promise.resolve();
  authLoaded ??= new Promise((resolve, reject) => {
    const s = document.createElement('script');
    s.src = new URL('../auth.js', import.meta.url).href;
    s.onload = resolve;
    s.onerror = reject;
    document.head.append(s);
  });
  return authLoaded;
}

let relogin = null;
function askLogin() {
  relogin ??= (async () => {
    await loadAuth();
    for (;;) {
      const choice = await dialog({
        title: 'Bitte erneut anmelden',
        text: 'Die Anmeldung ist abgelaufen. Alle Eingaben bleiben erhalten.',
        buttons: [{ label: 'Später', value: 'cancel' }, { label: 'Mit Passkey anmelden', value: 'login', primary: true }],
        dismissible: false,
      });
      if (choice !== 'login') throw new LoginCancelled();
      try {
        await window.rahoffLogin();
        return;
      } catch (err) {
        toast(err.message || 'Die Anmeldung ist fehlgeschlagen.', { error: true });
      }
    }
  })().finally(() => { relogin = null; });
  return relogin;
}

async function send(path, init) {
  let res;
  try {
    res = await fetch(path, { credentials: 'same-origin', ...init });
  } catch {
    throw new NetworkError('Keine Verbindung zum Server.');
  }
  const body = await res.json().catch(() => ({}));
  return { res, body };
}

export async function api(method, path, body) {
  let signedInAgain = false;
  for (;;) {
    const { res, body: json } = await send(path, {
      method,
      headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (res.status === 401) {
      await askLogin();
      signedInAgain = true;
      continue;
    }
    // The lock belonged to the old sign-in: take it again, once. A page that someone else holds stays refused.
    if (signedInAgain && json.error === 'no_lock') {
      signedInAgain = false;
      const page = document.getElementById('main').dataset.pageId;
      const lock = await send(`/api/pages/${page}/lock`, { method: 'POST' });
      if (lock.res.ok) continue;
    }
    if (!res.ok) throw new ApiError(res.status, json);
    return json;
  }
}

// upload sends files as multipart and reports progress as a fraction (0..1).
export function upload(path, files, onProgress = () => {}) {
  const once = () => new Promise((resolve, reject) => {
    const form = new FormData();
    for (const f of files) form.append('files', f, f.name);
    const xhr = new XMLHttpRequest();
    xhr.open('POST', path);
    xhr.responseType = 'json';
    xhr.upload.onprogress = (e) => e.lengthComputable && onProgress(e.loaded / e.total);
    xhr.onerror = () => reject(new NetworkError('Keine Verbindung zum Server.'));
    xhr.onload = () => resolve({ status: xhr.status, body: xhr.response || {} });
    xhr.send(form);
  });
  return (async () => {
    for (;;) {
      const { status, body } = await once();
      if (status === 401) {
        await askLogin();
        continue;
      }
      if (status < 200 || status >= 300) throw new ApiError(status, body);
      return body;
    }
  })();
}
