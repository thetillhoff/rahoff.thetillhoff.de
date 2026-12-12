// Photo viewer: a thumbnail shows in the stage, the stage opens the large view.
// Without JavaScript the first photo shows and each thumbnail links to its large image.
(() => {
  const dialog = window.HTMLDialogElement ? makeDialog() : null;

  function makeDialog() {
    const d = document.createElement('dialog');
    d.className = 'lightbox';
    d.setAttribute('aria-label', 'Großansicht');
    d.innerHTML =
      '<div class="lightbox-stage"><img alt="">' +
      '<div class="lightbox-bar">' +
      '<button type="button" data-act="prev" aria-label="Voriges Foto">←</button>' +
      '<button type="button" data-act="close">Schließen</button>' +
      '<button type="button" data-act="next" aria-label="Nächstes Foto">→</button>' +
      '</div></div>';
    document.body.appendChild(d);
    return d;
  }

  // Opens the large view over a list of links, starting at one.
  function openLarge(links, start, opener) {
    if (!dialog) return;
    const img = dialog.querySelector('img');
    let index = start;
    const show = (i) => {
      index = (i + links.length) % links.length;
      img.src = links[index].dataset.large;
      img.alt = links[index].dataset.alt || '';
    };
    const onClick = (e) => {
      const act = e.target.dataset && e.target.dataset.act;
      if (act === 'prev') show(index - 1);
      else if (act === 'next') show(index + 1);
      else if (act === 'close' || e.target === dialog) dialog.close();
    };
    const onKey = (e) => {
      if (e.key === 'ArrowLeft') show(index - 1);
      else if (e.key === 'ArrowRight') show(index + 1);
    };
    const onClose = () => {
      dialog.removeEventListener('click', onClick);
      dialog.removeEventListener('keydown', onKey);
      dialog.removeEventListener('close', onClose);
      if (opener) opener.focus();
    };
    dialog.addEventListener('click', onClick);
    dialog.addEventListener('keydown', onKey);
    dialog.addEventListener('close', onClose);
    show(start);
    dialog.showModal();
  }

  const editing = () => document.body.classList.contains('editing');

  for (const viewer of document.querySelectorAll('.viewer')) {
    const stage = viewer.querySelector('.viewer-stage');
    const stageImg = stage.querySelector('img');
    const thumbs = Array.from(viewer.querySelectorAll('a.photo'));
    let current = 0;

    const select = async (i) => {
      const t = thumbs[i];
      // Decode first, so the stage never shows a half-loaded photo.
      const next = new Image();
      next.sizes = stageImg.sizes;
      next.srcset = t.dataset.srcset;
      next.src = t.dataset.src;
      try { await next.decode(); } catch { /* shown anyway */ }
      current = i;
      stageImg.srcset = t.dataset.srcset;
      stageImg.src = t.dataset.src;
      stageImg.width = Number(t.dataset.w);
      stageImg.height = Number(t.dataset.h);
      stageImg.alt = t.dataset.alt || '';
      stage.href = t.dataset.large;
      thumbs.forEach((x, n) => (n === i ? x.setAttribute('aria-current', 'true') : x.removeAttribute('aria-current')));
    };

    thumbs.forEach((a, i) => a.addEventListener('click', (e) => {
      e.preventDefault();
      if (!editing()) select(i);
    }));
    stage.addEventListener('click', (e) => {
      e.preventDefault();
      if (!editing()) openLarge(thumbs, current, stage);
    });
    thumbs[0].setAttribute('aria-current', 'true');
  }

  // Grids of photos without a stage open the large view directly.
  const loose = Array.from(document.querySelectorAll('.gallery:not(.thumbs) a.photo[data-large]'));
  loose.forEach((a, i) => a.addEventListener('click', (e) => {
    e.preventDefault();
    if (!editing()) openLarge(loose, i, a);
  }));
})();
