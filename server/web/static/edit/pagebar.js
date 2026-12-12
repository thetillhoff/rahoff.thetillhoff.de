// The bar at the top of the page in edit mode: title, visibility, move, delete and the links to the other tools.

import { h } from './ui.js';
import { save, hasUnsaved } from './draft.js';
import { moveDialog, deleteDialog } from './tree.js';

export function pageBar(ctx, page) {
  const isRoot = page.id === 1;
  const bar = h('div', { class: 'page-bar', role: 'region', 'aria-label': 'Seite bearbeiten' });

  if (!isRoot) {
    const title = h('input', { type: 'text', class: 'field page-title', value: page.title, 'aria-label': 'Titel der Seite', required: true });
    title.addEventListener('input', () => title.classList.toggle('unsaved', false));
    title.addEventListener('change', async () => {
      if (!title.value.trim()) { title.value = page.title; return; }
      const r = await save('title', 'PATCH', `/api/pages/${ctx.pageId}`, { title: title.value.trim() }, title);
      if (!r) { if (!hasUnsaved()) title.value = page.title; return; }
      // The address follows the title.
      history.replaceState(null, '', r.url);
      await ctx.refresh();
    });
    // The symbol shows before the name in the main menu only, so only a page in the main menu has the field.
    const symbol = page.parent_id === 1 ? h('label', { class: 'bar-field' }, 'Symbol im Menü ',
      h('input', { type: 'text', class: 'field page-symbol', value: page.icon || '', maxlength: 16, size: 4, list: 'symbol-ideas', 'aria-describedby': 'symbol-hint' }),
      h('datalist', { id: 'symbol-ideas' }, ['💎', '🎨', '🔨', '⚡', '✉'].map((e) => h('option', { value: e }))),
      h('span', { id: 'symbol-hint', class: 'hint' }, ' Ein Emoji, nur im Hauptmenü. Leer lassen für keins.')) : null;
    if (symbol) {
      const input = symbol.querySelector('input');
      input.addEventListener('change', async () => {
        const r = await save('icon', 'PATCH', `/api/pages/${ctx.pageId}`, { icon: input.value.trim() }, input);
        if (!r) { if (!hasUnsaved()) input.value = page.icon || ''; return; }
        await ctx.refresh();
      });
    }
    const visible = h('input', { type: 'checkbox', role: 'switch' });
    visible.checked = page.visible;
    visible.addEventListener('change', async () => {
      const r = await save('visible', 'PATCH', `/api/pages/${ctx.pageId}`, { visible: visible.checked }, visible.parentElement);
      if (r) await ctx.refresh();
    });
    bar.append(
      h('label', { class: 'bar-field' }, 'Titel ', title),
      ...(symbol ? [symbol] : []),
      h('label', { class: 'bar-switch' }, visible, ' Sichtbar'),
      h('button', { type: 'button', class: 'button button--plain', onclick: () => moveDialog(ctx) }, 'Verschieben nach …'),
      h('button', { type: 'button', class: 'button button--danger', onclick: () => deleteDialog(ctx) }, 'Löschen'));
  }
  bar.append(
    h('a', { class: 'button button--plain', href: '/edit/trash' }, 'Papierkorb'),
    h('a', { class: 'button button--plain', href: '/edit/visitors' }, 'Besucher'),
    h('a', { class: 'button button--plain', href: '/edit/users' }, 'Benutzer'),
    h('a', { class: 'button button--plain', href: '/edit/account' }, 'Mein Konto'),
    h('button', { type: 'button', class: 'button button--plain', onclick: ctx.logout }, 'Abmelden'),
    h('span', { id: 'edit-status', class: 'edit-status', role: 'status', 'aria-live': 'polite' }),
    h('button', { type: 'button', class: 'button button--danger', id: 'draft-discard', hidden: !hasUnsaved(), onclick: () => ctx.discardDraft() }, 'Ungespeichertes verwerfen'));
  return bar;
}
