// The page tree: side panel with drag order, and the dialogs to create, move and delete pages.

import { $, $$, h, toast, dialog, askText } from './ui.js';
import { api } from './api.js';

export async function loadTree() {
  return (await api('GET', '/api/tree')).tree;
}

// flatTree lists every page with its path, for selects and the move dialog.
export async function flatTree() {
  const out = [];
  const walk = (n, names, depth) => {
    const path = [...names, ...(n.id === 1 ? [] : [n.title])];
    out.push({ id: n.id, title: n.title, path: n.id === 1 ? 'Startseite' : path.join(' › '), depth, url: n.url, layout: n.layout, parent_id: n.parent_id });
    n.children.forEach((c) => walk(c, path, depth + 1));
  };
  walk(await loadTree(), [], 0);
  return out;
}

function descendants(flat, id) {
  const ids = new Set([id]);
  let grew = true;
  while (grew) {
    grew = false;
    for (const p of flat) if (p.parent_id && ids.has(p.parent_id) && !ids.has(p.id)) { ids.add(p.id); grew = true; }
  }
  return ids;
}

// ---- side panel

// LAYOUT_NAMES names the fixed layouts. A free page has no label.
export const LAYOUT_NAMES = { werk: 'Werk', category: 'Kategorie' };

const TREE_WIDTH = { min: 240, max: 640, default: 352 };

// treeWidth keeps the width of the panel in the variable that the style sheet reads.
function setTreeWidth(px, save = true) {
  const limit = Math.min(TREE_WIDTH.max, Math.round(window.innerWidth * 0.6));
  const w = Math.max(TREE_WIDTH.min, Math.min(limit, Math.round(px)));
  document.documentElement.style.setProperty('--tree-width', `${w}px`);
  if (save) localStorage.setItem('rahoff:treewidth', String(w));
  return w;
}

// treeResizer is the edge of the panel that can be dragged, or moved with the arrow keys.
function treeResizer() {
  const stored = Number(localStorage.getItem('rahoff:treewidth'));
  let width = setTreeWidth(stored || TREE_WIDTH.default, false);
  const bar = h('div', { class: 'tree-resize', role: 'separator', 'aria-orientation': 'vertical', tabindex: '0', 'aria-label': 'Breite der Seitenliste', title: 'Ziehen, um die Breite zu ändern. Doppelklick: Standardbreite.' });
  const show = () => bar.setAttribute('aria-valuenow', String(width));
  show();
  const apply = (px, save) => { width = setTreeWidth(px, save); show(); };
  bar.addEventListener('pointerdown', (e) => {
    bar.setPointerCapture(e.pointerId);
    e.preventDefault();
  });
  bar.addEventListener('pointermove', (e) => { if (bar.hasPointerCapture(e.pointerId)) apply(e.clientX, false); });
  bar.addEventListener('pointerup', (e) => { bar.releasePointerCapture(e.pointerId); apply(width, true); });
  bar.addEventListener('dblclick', () => apply(TREE_WIDTH.default, true));
  bar.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowLeft') apply(width - 16, true);
    else if (e.key === 'ArrowRight') apply(width + 16, true);
    else return;
    e.preventDefault();
  });
  window.addEventListener('resize', () => apply(width, false));
  return bar;
}

// treeTab is the arrow at the screen edge that opens and closes the panel. It is always in view.
export function treeTab(ctx) {
  return h('button', { type: 'button', class: 'tree-tab', id: 'tree-toggle', 'aria-controls': 'tree-panel', onclick: () => ctx.setTree() });
}

export function treePanel(ctx) {
  const panel = h('aside', { id: 'tree-panel', class: 'tree-panel', 'aria-label': 'Seiten' });
  const list = h('div', { class: 'tree-body' });
  panel.append(h('h2', {}, 'Seiten'), list, treeResizer());

  async function render() {
    let tree;
    try { tree = await loadTree(); } catch (err) { ctx.fail(err); return; }
    const build = (n) => {
      const li = h('li', { 'data-id': n.id });
      const row = h('div', { class: 'tree-row' });
      if (n.id !== 1) row.append(h('button', { type: 'button', class: 'tool tree-handle', 'aria-label': `${n.title} verschieben (ziehen)`, title: 'Zum Verschieben ziehen' }, '⠿'));
      if (LAYOUT_NAMES[n.layout] && n.id !== 1) row.append(h('span', { class: 'badge badge--layout' }, LAYOUT_NAMES[n.layout]));
      const link = h('a', { href: n.url, class: n.visible ? '' : 'is-hidden', title: n.id === 1 ? 'Startseite' : n.title }, n.id === 1 ? 'Startseite' : n.title);
      if (n.id === ctx.pageId) link.setAttribute('aria-current', 'page');
      row.append(link);
      if (!n.visible && n.id !== 1) row.append(h('span', { class: 'badge' }, 'unsichtbar'));
      if (n.locked_by && !n.locked_by_me) row.append(h('span', { class: 'badge badge--lock' }, `${n.locked_by} bearbeitet`));
      li.append(row);
      if (n.layout === 'category' || n.id === 1) { // only these take subpages, also by drag
        const ul = h('ul', { 'data-parent-id': n.id });
        n.children.forEach((c) => ul.append(build(c)));
        // The end of every list that takes subpages: a new page is one click away, also in an empty category.
        ul.append(h('li', { class: 'tree-new' }, h('button', { type: 'button', class: 'button button--plain', onclick: () => newPageDialog(ctx, n.id) }, '＋ Neue Seite')));
        li.append(ul);
      }
      return li;
    };
    const root = h('ul', { class: 'tree-root', 'data-parent-id': '' }, build(tree));
    list.replaceChildren(root);
    for (const ul of $$('ul', list)) {
      if (ul === root) continue;
      window.Sortable.create(ul, {
        group: 'pages', handle: '.tree-handle', draggable: 'li[data-id]', animation: 120, fallbackOnBody: true, swapThreshold: 0.65,
        onEnd: async (evt) => {
          const id = Number(evt.item.dataset.id);
          const parent = Number(evt.to.dataset.parentId);
          if (evt.to === evt.from && evt.oldIndex === evt.newIndex) return;
          try {
            await api('POST', `/api/pages/${id}/move`, { parent_id: parent, position: evt.newIndex });
            toast('Seite verschoben.');
          } catch (err) { ctx.fail(err); }
          render();
          // A move changes the address of the open page when it is the moved page or lies below it.
          try {
            const here = await api('GET', `/api/pages/${ctx.pageId}`);
            if (here.url !== location.pathname) { history.replaceState(null, '', here.url); ctx.refresh(); }
          } catch (err) { ctx.fail(err); }
        },
      });
    }
  }
  render();
  panel.rerender = render;
  return panel;
}

// ---- dialogs

export async function newPageDialog(ctx, parentId) {
  const flat = await flatTree();
  const here = flat.find((p) => p.id === ctx.pageId);
  const takes = (p) => p.layout === 'category' || p.id === 1;
  const defaultParent = parentId ?? (here && takes(here) ? here.id : here?.parent_id || 1);
  const title = h('input', { type: 'text', class: 'field', required: true, 'aria-label': 'Titel' });
  const layout = (value, label, checked) => {
    const i = h('input', { type: 'radio', name: 'layout', value });
    i.checked = checked;
    return h('label', { class: 'choice-item' }, i, ' ', label);
  };
  const parent = h('select', { class: 'field', 'aria-label': 'Übergeordnete Seite' },
    flat.filter(takes).map((p) => h('option', { value: p.id, selected: p.id === defaultParent }, p.path)));
  const body = h('div', {},
    h('fieldset', { class: 'choice' }, h('legend', {}, 'Art der Seite'),
      layout('werk', 'Werk (feste Anordnung: Fotos, Ausführung, Beschreibung)', true),
      layout('category', 'Kategorie (feste Anordnung: Text und die Seiten darunter)', false),
      layout('free', 'Freies Layout (Text, Fotos und mehr in beliebiger Reihenfolge)', false)),
    h('label', {}, 'Titel', title),
    h('label', {}, 'Unter', parent));
  const v = await dialog({
    title: 'Neue Seite', body,
    buttons: [{ label: 'Abbrechen', value: 'cancel', noValidate: true }, { label: 'Anlegen', value: 'ok', primary: true }],
  });
  if (v !== 'ok') return;
  try {
    const created = await api('POST', '/api/pages', {
      parent_id: Number(parent.value), layout: $('input[name=layout]:checked', body).value, title: title.value.trim(),
    });
    sessionStorage.setItem('rahoff:flash', JSON.stringify({ text: 'Neue Seite angelegt. Sie ist noch unsichtbar.' }));
    location.href = created.url;
  } catch (err) { ctx.fail(err); }
}

export async function moveDialog(ctx) {
  const flat = await flatTree();
  const blocked = descendants(flat, ctx.pageId);
  const body = h('fieldset', { class: 'choice move-list' }, h('legend', {}, 'Neue übergeordnete Seite'));
  for (const p of flat.filter((x) => x.layout === 'category' || x.id === 1)) {
    const input = h('input', { type: 'radio', name: 'target', value: String(p.id) });
    if (blocked.has(p.id)) input.disabled = true;
    if (p.id === flat.find((x) => x.id === ctx.pageId)?.parent_id) input.checked = true;
    body.append(h('label', { class: 'choice-item', style: null }, h('span', { class: 'indent', 'data-depth': String(p.depth) }), input, ' ', p.id === 1 ? 'Startseite' : p.title));
  }
  const v = await dialog({
    title: 'Verschieben nach …', text: 'Die Seite wird mit allen Unterseiten und Fotos verschoben.', body, wide: true,
    buttons: [{ label: 'Abbrechen', value: 'cancel' }, { label: 'Verschieben', value: 'ok', primary: true }],
  });
  const target = $('input[name=target]:checked', body);
  if (v !== 'ok' || !target) return;
  try {
    const moved = await api('POST', `/api/pages/${ctx.pageId}/move`, { parent_id: Number(target.value), position: 100000 });
    sessionStorage.setItem('rahoff:flash', JSON.stringify({ text: 'Seite verschoben.' }));
    location.href = moved.url;
  } catch (err) { ctx.fail(err); }
}

export async function deleteDialog(ctx) {
  let pages;
  try { pages = (await api('GET', `/api/pages/${ctx.pageId}/subtree`)).pages; } catch (err) { ctx.fail(err); return; }
  const n = pages.length;
  const list = h('ul', { class: 'delete-list' }, pages.map((p) =>
    h('li', {}, h('a', { href: p.url, target: '_blank', rel: 'noopener' }, p.path),
      ` (${p.photos} ${p.photos === 1 ? 'Foto' : 'Fotos'}${p.visible ? '' : ', unsichtbar'})`)));
  const first = pages[0];
  const v = await dialog({
    title: n === 1 ? `„${first.title}“ löschen?` : `„${first.title}“ und ${n - 1} ${n === 2 ? 'Unterseite' : 'Unterseiten'} löschen?`,
    text: 'Diese Seiten werden mit allen Fotos in den Papierkorb verschoben. Nach 30 Tagen werden sie endgültig gelöscht.',
    body: list, wide: true,
    buttons: [
      { label: 'Abbrechen', value: 'cancel' },
      { label: 'Verschieben statt löschen', value: 'move' },
      { label: n === 1 ? '1 Seite löschen' : `${n} Seiten löschen`, value: 'delete', danger: true },
    ],
  });
  if (v === 'move') { await moveDialog(ctx); return; }
  if (v !== 'delete') return;
  try {
    const flat = await flatTree();
    const parent = flat.find((p) => p.id === flat.find((x) => x.id === ctx.pageId)?.parent_id);
    await api('DELETE', `/api/pages/${ctx.pageId}`);
    sessionStorage.setItem('rahoff:flash', JSON.stringify({
      text: n === 1 ? 'Seite in den Papierkorb verschoben.' : `${n} Seiten in den Papierkorb verschoben.`,
      restore: { kind: 'page', id: ctx.pageId },
    }));
    location.href = parent ? parent.url : '/';
  } catch (err) { ctx.fail(err); }
}
