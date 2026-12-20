// Edit controls for the blocks of a page: grid, card, banner and the shared block bar.

import { $, $$, h, toast, dialog } from './ui.js';
import { api, upload } from './api.js';
import { save } from './draft.js';
import { enhanceText } from './richtext.js';
import { enhancePhotosBlock, chooseFiles, uploadPhotos } from './photos.js';
import { acquire } from './lock.js';
import { newPageDialog } from './tree.js';

const LABELS = { banner: 'Banner', text: 'Text', photos: 'Fotos', grid: 'Raster', card: 'Karte' };
const ADDABLE = [['text', 'Text'], ['banner', 'Banner'], ['photos', 'Fotos'], ['grid', 'Raster'], ['card', 'Karte']];

// The blocks of a fixed layout have a name and no controls to add, move or remove them.
const FIXED_LABELS = {
  werk: ['Fotos', 'Abgebildete Ausführung', 'Beschreibung'],
  category: ['Einleitung', 'Seiten darunter'],
};

export function enhanceBlocks(main, ctx) {
  const fixed = FIXED_LABELS[main.dataset.layout];
  if (fixed) {
    $$('section.block', main).forEach((section, i) => enhanceBlock(section, ctx, fixed[i]));
    return;
  }
  const anchor = $('.inquiry', main);
  const container = h('div', { class: 'blocks' });
  anchor.before(container);
  for (const section of $$('section.block', main)) container.append(section);
  for (const section of $$('section.block', container)) enhanceBlock(section, ctx);

  window.Sortable.create(container, {
    handle: '.block-handle', animation: 150, ghostClass: 'drag-ghost',
    onEnd: () => saveOrder(container, ctx),
  });
  container.after(addBlockControl(ctx));
}

function blockIDs(container) {
  return $$('section.block', container).map((s) => Number(s.dataset.blockId));
}

async function saveOrder(container, ctx) {
  await save('order:blocks', 'POST', `/api/pages/${ctx.pageId}/blocks/order`, { ids: blockIDs(container) }, container);
}

// The icon is decoration: the text beside it names the button.
const icon = (char) => h('span', { class: 'icon', 'aria-hidden': 'true' }, char);

function addBlockControl(ctx) {
  const select = h('select', { 'aria-label': 'Blocktyp', class: 'field' }, ADDABLE.map(([v, l]) => h('option', { value: v }, l)));
  const button = h('button', { type: 'button', class: 'button button--add' }, icon('+'), 'Hinzufügen');
  button.addEventListener('click', async () => {
    try {
      const data = select.value === 'card' ? { page_id: ctx.pageId } : {};
      await api('POST', `/api/pages/${ctx.pageId}/blocks`, { type: select.value, data });
      await ctx.refresh();
    } catch (err) {
      ctx.fail(err);
    }
  });
  return h('div', { class: 'add-block', role: 'group', 'aria-label': 'Block hinzufügen' }, select, button);
}

function enhanceBlock(section, ctx, fixedLabel) {
  const type = section.dataset.blockType;
  const bar = h('div', { class: 'block-bar' },
    ...(fixedLabel ? [] : [
      h('button', { type: 'button', class: 'block-handle', 'aria-label': `${LABELS[type]}-Block verschieben (ziehen)`, title: 'Zum Verschieben ziehen' }, '⠿'),
      h('button', { type: 'button', class: 'tool', 'data-act': 'up' }, icon('↑'), 'Nach oben'),
      h('button', { type: 'button', class: 'tool', 'data-act': 'down' }, icon('↓'), 'Nach unten')]),
    h('span', { class: 'block-label' }, fixedLabel || LABELS[type]),
    h('span', { class: 'block-extra' }),
    ...(fixedLabel ? [] : [h('button', { type: 'button', class: 'button button--danger', 'data-act': 'remove' }, icon('−'), 'Entfernen')]));
  section.prepend(bar);
  const extras = $('.block-extra', bar);

  bar.addEventListener('click', async (e) => {
    const act = e.target.closest('[data-act]')?.dataset.act;
    if (act === 'up' || act === 'down') {
      const sib = act === 'up' ? section.previousElementSibling : section.nextElementSibling;
      if (!sib) return;
      act === 'up' ? sib.before(section) : sib.after(section);
      section.querySelector(`[data-act="${act}"]`)?.focus();
      saveOrder(section.parentElement, ctx);
    } else if (act === 'remove') {
      await removeBlock(section, ctx);
    }
  });

  if (type === 'text') enhanceText(section, ctx);
  else if (type === 'grid') enhanceGrid(section, ctx, extras, Boolean(fixedLabel));
  else if (type === 'card') enhanceCard(section, ctx);
  else if (type === 'banner') enhanceBanner(section, ctx);
  else if (type === 'photos') enhancePhotosBlock(section, ctx, extras);
  if (type === 'grid' || type === 'card') enhanceCovers(section, ctx);
}

// The picture of a card belongs to the page behind it, so that page is locked for the change.
// The lock ends with all others when the editor leaves this page.
function enhanceCovers(section, ctx) {
  for (const card of $$('a.card', section)) {
    const pageId = Number(card.dataset.cardPage);
    const title = $('.card-title', card).textContent;
    const files = chooseFiles(false, async (picked) => {
      const res = await uploadPhotos(ctx, picked, 'custom', pageId, card);
      if (!res?.photos.length) return;
      await setCover(ctx, pageId, res.photos[0].id);
    });
    const button = h('button', { type: 'button', class: 'button button--plain card-cover', 'aria-label': `Titelbild von ${title} ändern`,
      onclick: () => chooseCover(ctx, pageId, title, files) }, 'Titelbild ändern');
    card.parentElement.classList.add('has-cover-tool');
    card.after(button, files);
  }
}

async function setCover(ctx, pageId, photoId) {
  try {
    await api('PATCH', `/api/pages/${pageId}`, { cover_photo_id: photoId });
    toast('Titelbild gesetzt.');
    await ctx.refresh();
  } catch (err) { ctx.fail(err); }
}

// chooseCover offers the photos that the page already has, and a new upload.
async function chooseCover(ctx, pageId, title, files) {
  if (!(await acquire(pageId))) return;
  let data;
  try { data = await api('GET', `/api/pages/${pageId}`); } catch (err) { ctx.fail(err); return; }
  const own = data.photos.filter((p) => p.role === 'gallery');
  const choices = own.map((p, i) => {
    const input = h('input', { type: 'radio', name: 'cover', value: String(p.id) });
    input.checked = p.id === data.page.cover_photo_id;
    return h('label', { class: 'cover-choice' }, input, h('img', { src: p.thumb, alt: `Foto ${i + 1}`, loading: 'lazy' }));
  });
  const body = own.length
    ? h('fieldset', { class: 'cover-choices' }, h('legend', {}, 'Ein vorhandenes Foto'), ...choices)
    : h('p', { class: 'hint' }, 'Diese Seite hat noch keine eigenen Fotos.');
  const v = await dialog({
    title: `Titelbild von ${title}`, body, wide: true,
    buttons: [
      { label: 'Abbrechen', value: 'cancel', noValidate: true },
      { label: 'Neues Foto hochladen …', value: 'upload', noValidate: true },
      ...(own.length ? [{ label: 'Dieses Foto nehmen', value: 'pick', primary: true }] : []),
    ],
  });
  if (v === 'upload') { files.click(); return; }
  const picked = v === 'pick' && $('input[name=cover]:checked', body);
  if (picked) await setCover(ctx, pageId, Number(picked.value));
}

async function removeBlock(section, ctx) {
  const id = Number(section.dataset.blockId);
  try {
    await api('DELETE', `/api/blocks/${id}`);
    toast('Block in den Papierkorb verschoben.', {
      action: 'Rückgängig',
      onAction: async () => {
        try {
          await api('POST', `/api/trash/block/${id}/restore`);
          await ctx.refresh();
        } catch (err) { ctx.fail(err); }
      },
    });
    await ctx.refresh();
  } catch (err) {
    ctx.fail(err);
  }
}

// ---- grid

const SOURCES = [['children', 'Alle Unterseiten (automatisch)'], ['picked', 'Seiten selbst auswählen'], ['photos', 'Fotos dieser Seite']];

function radioGroup(name, legend, options, current, onChange) {
  const set = h('fieldset', { class: 'choice' }, h('legend', {}, legend));
  for (const [value, label] of options) {
    const input = h('input', { type: 'radio', name, value: String(value) });
    if (String(value) === String(current)) input.checked = true;
    input.addEventListener('change', () => onChange(value));
    set.append(h('label', { class: 'choice-item' }, input, ' ', label));
  }
  return set;
}

function preview(kind, d) {
  const tiles = Array.from({ length: 6 }, (_, i) => h('div', { class: 'tile' }, String(i + 1)));
  const cls = kind === 'desktop' ? `grid preview preview-desktop grid--d${d.desktop} grid--${d.align}` : `grid preview preview-phone grid--p${d.phone} grid--${d.align}`;
  return h('div', { class: 'preview-box preview-box--' + kind }, h('p', { class: 'preview-label' }, kind === 'desktop' ? 'So sieht es am Computer aus' : 'So sieht es am Handy aus'),
    h('ul', { class: cls }, tiles.map((t) => h('li', {}, t))));
}

// In a fixed layout the grid has no settings, only the button for a new subpage.
function enhanceGrid(section, ctx, extras, fixed) {
  const id = Number(section.dataset.blockId);
  const toggle = h('button', { type: 'button', class: 'button button--plain', 'aria-expanded': 'false' }, icon('⚙\uFE0E'), 'Einstellungen');
  const panel = h('div', { class: 'settings', hidden: true });
  if (!fixed) extras.append(toggle);
  if (!fixed) section.append(panel);

  async function build() {
    const page = await ctx.data();
    const block = page.blocks.find((b) => b.id === id);
    const d = { desktop: 3, phone: 2, align: 'left', source: 'children', page_ids: [], ...block.data };
    d.page_ids ||= [];
    panel.replaceChildren();
    const previews = h('div', { class: 'previews' });
    const draw = () => previews.replaceChildren(preview('desktop', d), preview('phone', d));
    const change = (patch) => {
      Object.assign(d, patch);
      draw();
      save(`block:${id}`, 'PATCH', `/api/blocks/${id}`, { data: d }, section).then((r) => r && ctx.refresh({ keepOpen: id }));
    };
    panel.append(
      radioGroup(`d-${id}`, 'Nebeneinander am Computer', [[2, '2'], [3, '3'], [4, '4']], d.desktop, (v) => change({ desktop: Number(v) })),
      radioGroup(`p-${id}`, 'Nebeneinander am Handy', [[1, '1'], [2, '2']], d.phone, (v) => change({ phone: Number(v) })),
      radioGroup(`a-${id}`, 'Ausrichtung', [['left', 'links'], ['center', 'zentriert']], d.align, (v) => change({ align: v })),
      radioGroup(`s-${id}`, 'Inhalt', SOURCES, d.source, (v) => change({ source: v })),
      previews);
    draw();
    if (d.source === 'picked') {
      const list = h('fieldset', { class: 'choice picked' }, h('legend', {}, 'Seiten im Raster'));
      for (const p of await ctx.flatTree()) {
        const input = h('input', { type: 'checkbox', value: String(p.id) });
        input.checked = d.page_ids.includes(p.id);
        input.addEventListener('change', () => {
          const ids = new Set(d.page_ids);
          input.checked ? ids.add(p.id) : ids.delete(p.id);
          change({ page_ids: [...ids] });
        });
        list.append(h('label', { class: 'choice-item' }, input, ' ', p.path));
      }
      panel.append(list);
    }
  }

  const open = async (on) => {
    panel.hidden = !on;
    toggle.setAttribute('aria-expanded', String(on));
    if (on) await build();
  };
  toggle.addEventListener('click', () => open(panel.hidden));
  if (ctx.keepOpen === id && !fixed) open(true);
  (async () => {
    const page = await ctx.data();
    const d = { desktop: 3, phone: 2, align: 'left', source: 'children', ...page.blocks.find((b) => b.id === id)?.data };
    let list = $('ul.grid', section);
    if (d.source === 'children' && page.page.layout === 'category') {
      if (!list) {
        list = h('ul', { class: `grid grid--d${d.desktop} grid--p${d.phone} grid--${d.align}` });
        section.append(list);
      }
      list.append(h('li', {}, h('button', { type: 'button', class: 'new-card', onclick: () => newPageDialog(ctx) }, icon('+'), 'Neue Seite')));
    } else if (!list) {
      section.append(h('p', { class: 'hint' }, 'Noch keine Einträge im Raster.'));
    }
  })().catch((err) => ctx.fail(err));
}

// ---- card

function enhanceCard(section, ctx) {
  const id = Number(section.dataset.blockId);
  const select = h('select', { class: 'field', 'aria-label': 'Seite für die Karte' });
  section.append(h('label', { class: 'inline-field' }, 'Seite: ', select));
  (async () => {
    const [page, pages] = await Promise.all([ctx.data(), ctx.flatTree()]);
    const current = page.blocks.find((b) => b.id === id)?.data.page_id;
    for (const p of pages) select.append(h('option', { value: p.id, selected: p.id === current }, p.path));
  })();
  select.addEventListener('change', () =>
    save(`block:${id}`, 'PATCH', `/api/blocks/${id}`, { data: { page_id: Number(select.value) } }, section).then((r) => r && ctx.refresh()));
}

// ---- banner

function enhanceBanner(section, ctx) {
  const id = Number(section.dataset.blockId);
  const fig = $('figure.banner', section);
  const controls = h('div', { class: 'banner-tools' });
  section.append(controls);
  (async () => {
    const page = await ctx.data();
    const block = page.blocks.find((b) => b.id === id);
    const data = { photo_id: 0, caption: '', ...block.data };
    const patch = async (p) => {
      Object.assign(data, p);
      const r = await save(`block:${id}`, 'PATCH', `/api/blocks/${id}`, { data }, section);
      if (r) await ctx.refresh();
    };

    const files = chooseFiles(false, async (picked) => {
      try {
        const res = await upload(`/api/pages/${ctx.pageId}/photos?role=custom`, picked);
        ctx.reportUpload(res);
        if (res.photos.length) await patch({ photo_id: res.photos[0].id });
      } catch (err) { ctx.fail(err); }
    });
    const gallery = page.photos.filter((p) => p.role === 'gallery');
    const select = h('select', { class: 'field', 'aria-label': 'Foto aus der Galerie wählen' },
      h('option', { value: '' }, 'Foto aus der Galerie …'),
      gallery.map((p, i) => h('option', { value: p.id }, `Foto ${i + 1}`)));
    select.addEventListener('change', () => select.value && patch({ photo_id: Number(select.value) }));
    const caption = h('input', { type: 'text', class: 'field', value: data.caption, 'aria-label': 'Bildunterschrift', placeholder: 'Bildunterschrift (optional)' });
    caption.addEventListener('change', () => patch({ caption: caption.value }));

    controls.append(
      h('button', { type: 'button', class: 'button button--plain', onclick: () => files.click() }, data.photo_id ? 'Anderes Foto hochladen' : 'Foto hochladen'),
      files, select, caption);
    if (!fig) controls.append(h('p', { class: 'hint' }, 'Noch kein Foto im Banner.'));
    else if (Number(fig.dataset.maxW) < 1600) {
      controls.append(h('p', { class: 'hint hint--warn' }, 'Das Foto ist für ein Banner zu klein (unter 1600 Pixel Breite). Bitte das Original hochladen.'));
    }
  })();
}
