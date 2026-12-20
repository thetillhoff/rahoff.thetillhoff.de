// The trash page: list of deleted pages, blocks and photos with a restore button.

import { $, h, toast, formatTime } from './ui.js';
import { api, ApiError } from './api.js';

const KINDS = { page: 'Seite', block: 'Block', photo: 'Foto' };
const BLOCKS = { banner: 'Banner', text: 'Text', photos: 'Fotos', grid: 'Raster', card: 'Karte' };
const HEADS = ['Art', 'Titel', 'Auf Seite', 'Gelöscht am', 'Endgültig entfernt am'];
const list = $('#trash-list');

async function restore(item, button) {
  button.disabled = true;
  try {
    if (item.kind === 'page') {
      await api('POST', `/api/trash/page/${item.id}/restore`);
    } else {
      // A block or photo comes back to its page, which needs the lock of that page for a moment.
      await api('POST', `/api/pages/${item.page_id}/lock`);
      try {
        await api('POST', `/api/trash/${item.kind}/${item.id}/restore`);
      } finally {
        await api('POST', `/api/pages/${item.page_id}/lock/release`);
      }
    }
    toast('Wiederhergestellt.');
    await render();
  } catch (err) {
    button.disabled = false;
    toast(err instanceof ApiError && err.status === 423 ? `${err.body.holder} bearbeitet diese Seite. Bitte später erneut versuchen.` : err.message, { error: true });
  }
}

async function render() {
  const { items } = await api('GET', '/api/trash');
  if (!items.length) {
    list.replaceChildren(h('p', {}, 'Der Papierkorb ist leer.'));
    return;
  }
  const rows = items.map((it) => {
    const title = it.kind === 'block' ? BLOCKS[it.title] || it.title : it.kind === 'photo' ? 'Foto' : it.title;
    const button = h('button', { type: 'button', class: 'button button--plain' }, 'Wiederherstellen');
    button.addEventListener('click', () => restore(it, button));
    return h('tr', {},
      h('td', { 'data-label': HEADS[0] }, KINDS[it.kind]),
      h('td', { 'data-label': HEADS[1] }, title),
      h('td', { 'data-label': HEADS[2] }, it.kind === 'page' ? '' : it.page_title),
      h('td', { 'data-label': HEADS[3] }, formatTime(it.deleted_at)),
      h('td', { 'data-label': HEADS[4] }, formatTime(it.purge_at)),
      h('td', {}, button));
  });
  list.replaceChildren(h('table', { class: 'trash-table' },
    h('thead', {}, h('tr', {}, [...HEADS, ''].map((t) => h('th', { scope: 'col' }, t)))),
    h('tbody', {}, rows)));
}

render().catch((err) => list.replaceChildren(h('p', { role: 'alert' }, err.message)));
