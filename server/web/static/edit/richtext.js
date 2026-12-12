// The text editor of a text block: the HTML in a text field, buttons that put tags around the selection,
// and a preview that follows every change.

import { h, toast, askText } from './ui.js';
import { save, track } from './draft.js';

// Keep in step with allowedTags in sanitize.go: the server decides what is stored, this decides what the preview shows.
const ALLOWED = new Set(['p', 'br', 'h2', 'h3', 'h4', 'strong', 'em', 'u', 'ul', 'ol', 'li', 'a']);
const DROP_CONTENT = new Set(['script', 'style', 'iframe', 'noscript', 'object', 'embed', 'template', 'textarea']);

// previewNodes turns the typed HTML into nodes that are safe to show: unknown tags go, their text stays.
function previewNodes(markup) {
  const doc = new DOMParser().parseFromString(`<body>${markup}`, 'text/html'); // inert: nothing runs
  const clean = (node) => {
    const out = [];
    for (const child of node.childNodes) {
      if (child.nodeType === 3) { out.push(document.createTextNode(child.textContent)); continue; }
      if (child.nodeType !== 1) continue;
      const tag = child.tagName.toLowerCase();
      if (DROP_CONTENT.has(tag)) continue;
      if (!ALLOWED.has(tag)) { out.push(...clean(child)); continue; }
      const el = document.createElement(tag);
      if (tag === 'a') {
        const href = child.getAttribute('href') || '';
        if (/^(https?:\/\/|mailto:)/i.test(href)) el.setAttribute('href', href);
      }
      el.append(...clean(child));
      out.push(el);
    }
    return out;
  };
  return clean(doc.body);
}

// formatSource puts block tags on their own line, so a long text stays readable in the field.
const formatSource = (html) => html.replace(/(<\/(?:p|h2|h3|h4|li|ul|ol)>|<br>|<ul>|<ol>)(?!\n)/g, '$1\n').replace(/\n+$/, '');

// elements lists the tag pairs of the source with the position of their opening and closing tag.
function elements(src) {
  const out = [];
  const stack = [];
  for (const m of src.matchAll(/<(\/?)([a-z][a-z0-9]*)\b[^>]*>/gi)) {
    const tag = m[2].toLowerCase();
    if (tag === 'br') continue;
    if (!m[1]) { stack.push({ tag, open: [m.index, m.index + m[0].length] }); continue; }
    let i = stack.length - 1;
    while (i >= 0 && stack[i].tag !== tag) i--;
    if (i < 0) continue;
    const el = stack[i];
    stack.length = i;
    el.close = [m.index, m.index + m[0].length];
    el.outer = stack.length; // how many elements were still open around it
    out.push(el);
  }
  return out;
}

// innermost is the smallest tag pair of the given tags that holds the whole selection.
function innermost(src, start, end, tags) {
  let best = null;
  for (const el of elements(src)) {
    if (tags.includes(el.tag) && el.open[1] <= start && el.close[0] >= end && (!best || el.open[0] > best.open[0])) best = el;
  }
  return best;
}

// linkAddress completes what was typed to a full address, or returns null for another kind of address.
function linkAddress(input) {
  const v = input.replace(/\s/g, '');
  if (/^(https?:\/\/|mailto:)/i.test(v)) return v;
  if (/^[a-z][a-z0-9+.-]*:/i.test(v) || !v.includes('.')) return null;
  return v.includes('@') && !v.includes('/') ? `mailto:${v}` : `https://${v}`;
}

// Each edit takes the text and the selection and returns the new text and selection.
const edits = {
  wrap(src, s, e, open, close, tag) {
    const around = tag && innermost(src, s, e, [tag]);
    if (around) { // the selection is inside this tag already: take the tag away
      const text = src.slice(0, around.open[0]) + src.slice(around.open[1], around.close[0]) + src.slice(around.close[1]);
      const shift = around.open[1] - around.open[0];
      return { text, s: s - shift, e: e - shift };
    }
    return { text: src.slice(0, s) + open + src.slice(s, e) + close + src.slice(e), s: s + open.length, e: e + open.length };
  },
  block(src, s, e, tag) {
    const el = innermost(src, s, e, ['p', 'h2', 'h3', 'h4']);
    if (!el) {
      if (tag === 'p' && innermost(src, s, e, ['li'])) return { text: src, s, e };
      return edits.wrap(src, s, e, `<${tag}>`, `</${tag}>`, null);
    }
    if (el.tag === tag) return { text: src, s, e };
    // A heading inside another element (a list item) goes back to plain text without a paragraph around it.
    if (tag === 'p' && el.outer > 0) {
      const text = src.slice(0, el.open[0]) + src.slice(el.open[1], el.close[0]) + src.slice(el.close[1]);
      const shift = el.open[1] - el.open[0];
      return { text, s: s - shift, e: e - shift };
    }
    const open = `<${tag}>`;
    const close = `</${tag}>`;
    const text = src.slice(0, el.open[0]) + open + src.slice(el.open[1], el.close[0]) + close + src.slice(el.close[1]);
    const shift = open.length - (el.open[1] - el.open[0]);
    return { text, s: s + shift, e: e + shift };
  },
  list(src, s, e, tag) {
    const other = tag === 'ul' ? 'ol' : 'ul';
    const list = innermost(src, s, e, ['ul', 'ol']);
    if (list && list.tag === other) {
      const inner = src.slice(list.open[1], list.close[0]);
      return { text: `${src.slice(0, list.open[0])}<${tag}>${inner}</${tag}>${src.slice(list.close[1])}`, s, e };
    }
    if (list) { // the same list again: the items become paragraphs
      const inner = src.slice(list.open[1], list.close[0]).replace(/<li>/g, '<p>').replace(/<\/li>/g, '</p>');
      return { text: src.slice(0, list.open[0]) + inner.trim() + src.slice(list.close[1]), s: list.open[0], e: list.open[0] };
    }
    const from = src.lastIndexOf('\n', s - 1) + 1;
    let to = src.indexOf('\n', e);
    if (to < 0) to = src.length;
    const lines = src.slice(from, to).split('\n').map((l) => l.trim()).filter(Boolean)
      .map((l) => `<li>${l.replace(/^<p>(.*)<\/p>$/, '$1')}</li>`);
    if (!lines.length) lines.push('<li></li>');
    const text = `${src.slice(0, from)}<${tag}>\n${lines.join('\n')}\n</${tag}>${src.slice(to)}`;
    const caret = from + `<${tag}>\n<li>`.length;
    return { text, s: caret, e: caret };
  },
  insert(src, s, e, markup) {
    return { text: src.slice(0, s) + markup + src.slice(e), s: s + markup.length, e: s + markup.length };
  },
};

export function enhanceText(section, ctx) {
  const preview = section.querySelector('.prose');
  const id = Number(section.dataset.blockId);
  const key = `text:${id}`;
  const path = `/api/blocks/${id}`;

  const field = h('textarea', { class: 'source-edit', spellcheck: 'true', rows: 4, 'aria-label': 'HTML des Textes', placeholder: 'Text eingeben …', disabled: true });
  preview.setAttribute('aria-label', 'Vorschau des Textes');
  preview.classList.add('preview');
  const heading = h('p', { class: 'hint' }, 'Vorschau');

  const grow = () => {
    field.style.height = 'auto'; // set through the style object: the content security policy allows it
    field.style.height = `${field.scrollHeight + 2}px`;
  };
  const render = () => {
    preview.replaceChildren(...previewNodes(field.value));
    grow();
  };

  let timer;
  const body = () => ({ data: { html: field.value } });
  const flush = async () => {
    clearTimeout(timer);
    timer = undefined;
    if (await save(key, 'PATCH', path, body(), section)) ctx.touched();
  };
  const changed = () => {
    render();
    track(key, 'PATCH', path, body(), section); // into localStorage at once: survives a crash
    clearTimeout(timer);
    timer = setTimeout(flush, 800);
  };
  field.addEventListener('input', changed);
  field.addEventListener('blur', () => { if (timer) flush(); });

  // apply runs an edit on the selection of the field and keeps the selection afterwards.
  const apply = (fn) => {
    const { selectionStart: s, selectionEnd: e, value } = field;
    const r = fn(value, s, e);
    field.value = r.text;
    field.focus();
    field.setSelectionRange(r.s, r.e);
    changed();
    updateLinkTool();
  };
  const inline = (tag) => () => apply((v, s, e) => edits.wrap(v, s, e, `<${tag}>`, `</${tag}>`, tag));
  const style = (tag) => () => apply((v, s, e) => edits.block(v, s, e, tag));
  const list = (tag) => () => apply((v, s, e) => edits.list(v, s, e, tag));

  const link = async () => {
    const typed = await askText('Link einfügen', 'Adresse (z. B. www.beispiel.de oder name@beispiel.de)', '', 'Einfügen');
    if (!typed) return;
    const url = linkAddress(typed);
    if (!url) { toast('Das ist keine Web- oder E-Mail-Adresse.', { error: true }); return; }
    // Without a selection the address itself becomes the link text.
    apply((v, s, e) => (s === e
      ? edits.insert(v, s, e, `<a href="${url}">${typed}</a>`)
      : edits.wrap(v, s, e, `<a href="${url}">`, '</a>', null)));
  };
  const unlink = () => apply((v, s, e) => {
    const a = innermost(v, s, e, ['a']);
    return a ? edits.wrap(v, s, e, '', '', 'a') : { text: v, s, e };
  });

  const tool = (label, title, fn) => {
    const b = h('button', { type: 'button', class: 'tool', title }, label);
    b.addEventListener('mousedown', (e) => e.preventDefault()); // keep the selection in the field
    b.addEventListener('click', fn);
    return b;
  };
  const unlinkTool = tool('Link entfernen', 'Link entfernen, der Text bleibt', unlink);
  unlinkTool.hidden = true;
  const updateLinkTool = () => { unlinkTool.hidden = !innermost(field.value, field.selectionStart, field.selectionEnd, ['a']); };
  for (const ev of ['keyup', 'click', 'select']) field.addEventListener(ev, updateLinkTool);

  field.addEventListener('keydown', (e) => {
    if (!(e.ctrlKey || e.metaKey) || e.altKey) return;
    const map = { b: 'strong', i: 'em', u: 'u' };
    if (map[e.key.toLowerCase()]) { e.preventDefault(); inline(map[e.key.toLowerCase()])(); }
  });

  const bar = h('div', { class: 'text-tools', role: 'toolbar', 'aria-label': 'Textformat' },
    tool(h('strong', {}, 'Fett'), 'Fett (Strg+B)', inline('strong')),
    tool(h('em', {}, 'Kursiv'), 'Kursiv (Strg+I)', inline('em')),
    tool(h('u', {}, 'Unterstrichen'), 'Unterstrichen (Strg+U)', inline('u')),
    tool('Überschrift groß', 'Große Überschrift', style('h2')),
    tool('Überschrift mittel', 'Mittlere Überschrift', style('h3')),
    tool('Überschrift klein', 'Kleine Überschrift', style('h4')),
    tool('Absatz', 'Normaler Text', style('p')),
    tool('• Aufzählung', 'Liste mit Punkten', list('ul')),
    tool('1. Nummerierung', 'Liste mit Nummern', list('ol')),
    tool('Zeilenumbruch', 'Neue Zeile im Absatz', () => apply((v, s, e) => edits.insert(v, s, e, '<br>\n'))),
    tool('Link', 'Link einfügen', link),
    unlinkTool);
  preview.before(bar, field, heading);

  // The stored text is the source: the page shows only its cleaned-up form.
  ctx.data().then((page) => {
    field.value = formatSource(page.blocks.find((b) => b.id === id)?.data.html || '');
    field.disabled = false;
    render();
  }).catch((err) => ctx.fail(err));
}
