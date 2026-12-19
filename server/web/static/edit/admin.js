// The Admin menu in the top bar: opens and closes, and signs out.

import { $ } from './ui.js';
import { api } from './api.js';
import * as draft from './draft.js';

const menu = $('.admin-menu');
const close = () => { menu.open = false; };

document.addEventListener('click', (e) => { if (menu.open && !menu.contains(e.target)) close(); });
menu.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') { close(); $('summary', menu).focus(); }
});
// Touch browsers (Safari) do not focus a tapped link: relatedTarget is null then, and closing would swallow the tap.
menu.addEventListener('focusout', (e) => { if (menu.open && e.relatedTarget && !menu.contains(e.relatedTarget)) close(); });

$('#logout').addEventListener('click', async () => {
  try { await api('POST', '/api/logout'); } catch { /* the cookie is gone either way */ }
  draft.discardAll();
  draft.dropDrafts();
  location.href = '/';
});
