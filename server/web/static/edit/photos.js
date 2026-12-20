// Photo controls: upload with progress, drag order, rotate, crop, cover and remove.

import { $, $$, h, toast } from './ui.js';
import { api, upload } from './api.js';
import { save, markCard } from './draft.js';

let uploads = 0;
window.addEventListener('beforeunload', (e) => {
  if (uploads > 0) {
    e.preventDefault();
    e.returnValue = '';
  }
});

export function chooseFiles(multiple, onPick) {
  const input = h('input', { type: 'file', accept: 'image/jpeg,image/png,image/webp', multiple: multiple ? true : null, hidden: true });
  input.addEventListener('change', () => {
    if (input.files.length) onPick(Array.from(input.files));
    input.value = '';
  });
  return input;
}

// uploadPhotos sends files with a progress status and returns the response, or null when it failed.
export async function uploadPhotos(ctx, files, role, pageId, el) {
  uploads++;
  const progress = (f) => markCard(el, 'unsaved', `Lädt hoch … ${Math.round(f * 100)} %`, 'info');
  progress(0);
  try {
    const res = await upload(`/api/pages/${pageId}/photos?role=${role}`, files, progress);
    markCard(el, 'saved');
    ctx.reportUpload(res);
    return res;
  } catch (err) {
    markCard(el, 'unsaved', err.message || 'Das Hochladen ist fehlgeschlagen.');
    ctx.fail(err);
    return null;
  } finally {
    uploads--;
  }
}

export function enhancePhotosBlock(section, ctx, extras) {
  const input = chooseFiles(true, async (files) => {
    if (await uploadPhotos(ctx, files, 'gallery', ctx.pageId, section)) await ctx.refresh();
  });
  extras.append(h('button', { type: 'button', class: 'link-button', onclick: () => input.click() }, 'Fotos hochladen'), input);

  section.addEventListener('dragover', (e) => { if (e.dataTransfer?.types.includes('Files')) e.preventDefault(); });
  section.addEventListener('drop', async (e) => {
    if (!e.dataTransfer?.files.length) return;
    e.preventDefault();
    const files = Array.from(e.dataTransfer.files).filter((f) => f.type.startsWith('image/'));
    if (files.length && (await uploadPhotos(ctx, files, 'gallery', ctx.pageId, section))) await ctx.refresh();
  });

  const list = $('ul.gallery', section);
  if (!list) {
    section.append(h('p', { class: 'hint' }, 'Noch keine Fotos. Fotos hierher ziehen oder oben hochladen.'));
    return;
  }
  list.classList.add('editing-gallery');
  for (const li of $$('li', list)) {
    const link = $('a.photo', li);
    const id = Number(link.dataset.photoId);
    const btn = (label, text, fn, cls = 'tool') => h('button', { type: 'button', class: cls, 'aria-label': label, title: label, onclick: fn }, text);
    li.append(h('div', { class: 'photo-tools' },
      h('button', { type: 'button', class: 'tool photo-handle', 'aria-label': 'Foto verschieben (ziehen)', title: 'Zum Verschieben ziehen' }, '⠿'),
      btn('Foto drehen', '↻', () => rotate(id, ctx)),
      btn('Foto zuschneiden', '✂', () => cropDialog(id, ctx)),
      btn('Als Titelbild', '★', () => setCover(id, ctx)),
      btn('Foto entfernen', '✕', () => remove(id, ctx))));
    link.addEventListener('click', (e) => e.preventDefault());
  }
  window.Sortable.create(list, {
    handle: '.photo-handle', animation: 150, ghostClass: 'drag-ghost',
    onEnd: () => {
      const ids = $$('a.photo', list).map((a) => Number(a.dataset.photoId));
      save('order:photos', 'POST', `/api/pages/${ctx.pageId}/photos/order`, { ids }, section);
    },
  });
}

async function photoData(ctx, id) {
  const page = await ctx.data();
  return page.photos.find((p) => p.id === id);
}

async function rotate(id, ctx) {
  try {
    const p = await photoData(ctx, id);
    await api('PATCH', `/api/photos/${id}`, { rotation: ((p?.rotation || 0) + 90) % 360, crop: null });
    await ctx.refresh();
  } catch (err) { ctx.fail(err); }
}

async function setCover(id, ctx) {
  try {
    await api('PATCH', `/api/pages/${ctx.pageId}`, { cover_photo_id: id });
    toast('Titelbild gesetzt.');
  } catch (err) { ctx.fail(err); }
}

async function remove(id, ctx) {
  try {
    await api('DELETE', `/api/photos/${id}`);
    toast('Foto in den Papierkorb verschoben.', {
      action: 'Rückgängig',
      onAction: async () => {
        try {
          await api('POST', `/api/trash/photo/${id}/restore`);
          await ctx.refresh();
        } catch (err) { ctx.fail(err); }
      },
    });
    await ctx.refresh();
  } catch (err) { ctx.fail(err); }
}

// ---- crop

function loadImage(url) {
  return new Promise((resolve, reject) => {
    const img = new Image();
    img.onload = () => resolve(img);
    img.onerror = reject;
    img.src = url;
  });
}

// rotated returns a blob URL of the source image turned clockwise by `deg`: the crop applies to the rotated image.
async function rotated(img, deg) {
  const swap = deg === 90 || deg === 270;
  const canvas = document.createElement('canvas');
  canvas.width = swap ? img.naturalHeight : img.naturalWidth;
  canvas.height = swap ? img.naturalWidth : img.naturalHeight;
  const c = canvas.getContext('2d');
  c.translate(canvas.width / 2, canvas.height / 2);
  c.rotate((deg * Math.PI) / 180);
  c.drawImage(img, -img.naturalWidth / 2, -img.naturalHeight / 2);
  const blob = await new Promise((resolve) => canvas.toBlob(resolve, 'image/png'));
  return URL.createObjectURL(blob);
}

async function cropDialog(id, ctx) {
  const photo = await photoData(ctx, id);
  if (!photo) return;
  let deg = photo.rotation || 0;
  let source;
  try {
    source = await loadImage(`/media/${id}/src.webp?v=${photo.updated_at}`);
  } catch {
    toast('Das Foto konnte nicht geladen werden.', { error: true });
    return;
  }
  const img = h('img', { alt: 'Foto zum Zuschneiden' });
  const stage = h('div', { class: 'crop-stage' }, img);
  let cropper = null;
  let url = null;

  async function load(initialCrop) {
    cropper?.destroy();
    if (url) URL.revokeObjectURL(url);
    url = await rotated(source, deg);
    img.src = url;
    await new Promise((r) => (img.complete ? r() : img.addEventListener('load', r, { once: true })));
    cropper = new window.Cropper(img, {
      viewMode: 1, autoCropArea: 1, background: false, zoomable: false, movable: false, rotatable: false, scalable: false,
      ready() {
        if (initialCrop) {
          const { naturalWidth: w, naturalHeight: ht } = img;
          cropper.setData({ x: initialCrop.x * w, y: initialCrop.y * ht, width: initialCrop.w * w, height: initialCrop.h * ht });
        }
      },
    });
  }

  const dlg = h('dialog', { class: 'modal modal--wide', 'aria-labelledby': 'crop-title' },
    h('form', { method: 'dialog' },
      h('h2', { id: 'crop-title' }, 'Foto zuschneiden'),
      stage,
      h('div', { class: 'modal-buttons' },
        h('button', { type: 'button', class: 'button button--plain', id: 'crop-rotate' }, '↻ Drehen'),
        h('button', { type: 'submit', value: 'cancel', class: 'button button--plain' }, 'Abbrechen'),
        h('button', { type: 'submit', value: 'save', class: 'button' }, 'Speichern'))));
  document.body.append(dlg);
  dlg.showModal();
  await load(photo.crop);
  $('#crop-rotate', dlg).addEventListener('click', () => { deg = (deg + 90) % 360; load(null); });
  dlg.addEventListener('close', async () => {
    const save = dlg.returnValue === 'save';
    let crop = null;
    if (save && cropper) {
      const d = cropper.getData(true);
      const { naturalWidth: w, naturalHeight: ht } = img;
      crop = { x: d.x / w, y: d.y / ht, w: d.width / w, h: d.height / ht };
      if (crop.w > 0.99 && crop.h > 0.99) crop = null;
    }
    cropper?.destroy();
    if (url) URL.revokeObjectURL(url);
    dlg.remove();
    if (!save) return;
    try {
      await api('PATCH', `/api/photos/${id}`, { rotation: deg, crop });
      await ctx.refresh();
    } catch (err) { ctx.fail(err); }
  });
}
