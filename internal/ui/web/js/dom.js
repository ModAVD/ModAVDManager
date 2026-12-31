// DOM helpers and the icon set. Icons: 24px grid, the stroke set in CSS, round caps and joins.

const SVGNS = 'http://www.w3.org/2000/svg';

// h('div', {class, text, onclick, ...attrs}, ...children). Never sets style: the page runs under style-src 'self'.
export function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  if (props) {
    for (const k in props) {
      const v = props[k];
      if (v == null || v === false) continue;
      if (k === 'class') el.className = v;
      else if (k === 'text') el.textContent = v;
      else if (k === 'value') el.value = v;
      else if (k === 'checked') el.checked = !!v;
      else if (k[0] === 'o' && k[1] === 'n' && typeof v === 'function') el.addEventListener(k.slice(2), v);
      else el.setAttribute(k, v === true ? '' : v);
    }
  }
  return add(el, kids);
}

export function add(el, kids) {
  for (const c of kids) {
    if (c == null || c === false || c === '' || c === 0) continue;
    if (Array.isArray(c)) add(el, c);
    else el.append(c);
  }
  return el;
}

export const btn = (cls, kids, onclick, more) => h('button', { class: cls, type: 'button', onclick, ...more }, kids);
export const ibtn = (name, lbl, onclick, cls = 'icon-btn sm') =>
  h('button', { class: cls, type: 'button', title: lbl, 'aria-label': lbl, onclick }, icon(name));

// Keyed list: rows is Map(key -> {el}); make(item) builds a row once, upd(row, item) patches it every time.
export function keyed(parent, rows, items, key, make, upd) {
  const seen = new Set();
  let prev = null;
  for (const it of items) {
    const k = key(it);
    let r = rows.get(k);
    if (!r) rows.set(k, (r = make(it)));
    const want = prev ? prev.el.nextSibling : parent.firstChild;
    // a row that only changes its place keeps its focus and its running transitions where the browser can (moveBefore)
    if (want !== r.el) parent[parent.moveBefore && r.el.parentNode === parent ? 'moveBefore' : 'insertBefore'](r.el, want);
    upd(r, it);
    seen.add(k);
    prev = r;
  }
  for (const [k, r] of rows) {
    if (seen.has(k)) continue;
    if (r.gone) r.gone();
    r.el.remove();
    rows.delete(k);
  }
}

// The error block of a dialog: message, then the advice.
export function showError(box, e) {
  box.replaceChildren(icon('bad'), h('div', null, h('strong', { text: e.message }), e.advice && h('div', { class: 'fe-advice', text: e.advice })));
  box.hidden = false;
}

export function setText(el, t) {
  t = t == null ? '' : String(t);
  if (el.textContent !== t) el.textContent = t;
}

// A write of the value it has already still counts as a change for the browser: what is updated all the time asks first.
export function hide(el, off) {
  off = !!off;
  if (el.hidden !== off) el.hidden = off;
}

export function attr(el, k, v) {
  if (v == null || v === false) { if (el.hasAttribute(k)) el.removeAttribute(k); return; }
  v = String(v); // true -> "true" (aria-* attributes want the word)
  if (el.getAttribute(k) !== v) el.setAttribute(k, v);
}

// morph(el, nodes): the children of el become the given ones, changing only what differs. A button is not swapped under the
// pointer; hover, focus and running animations go on. A node with a data-key is that thing: it is not made into another one,
// and it stays the element it is when something comes or goes before it. Handlers do not come along: what is morphed is
// handled by one listener on its parent.
export function morph(el, nodes) {
  const want = nodes.flat().filter((n) => n != null && n !== false && n !== '');
  const keys = new Set(want.map((n) => n.dataset?.key).filter(Boolean)); // still to be placed
  for (const old of [...el.childNodes]) if (old.dataset?.key && !keys.has(old.dataset.key)) old.remove();
  want.forEach((next, i) => {
    if (typeof next === 'string') next = document.createTextNode(next);
    const old = el.childNodes[i];
    const key = next.dataset?.key;
    if (!old) el.append(next);
    else if (old.nodeType !== next.nodeType || old.nodeName !== next.nodeName || old.dataset?.key !== key) {
      if (old.dataset?.key && old.dataset.key !== key && keys.has(old.dataset.key)) el.insertBefore(next, old); // its place is further on
      else old.replaceWith(next);
    } else if (next.nodeType === 3) {
      if (old.data !== next.data) old.data = next.data;
    } else {
      for (const { name } of [...old.attributes]) if (name !== 'style' && !next.hasAttribute(name)) old.removeAttribute(name);
      for (const { name, value } of next.attributes) if (name !== 'style' && old.getAttribute(name) !== value) old.setAttribute(name, value);
      if (old.style.cssText !== next.style.cssText) old.style.cssText = next.style.cssText; // the attribute itself is blocked by the CSP
      morph(old, [...next.childNodes]);
    }
    keys.delete(key);
  });
  for (const old of [...el.childNodes].slice(want.length)) old.remove();
}

const dot = (x) => `<circle cx="${x}" cy="12" r="1.5" fill="currentColor" stroke="none"/>`;

const I = {
  power: '<path d="M12 3.75v7.5"/><path d="M7.1 6.6a7.25 7.25 0 1 0 9.8 0"/>',
  plus: '<path d="M12 5.5v13M5.5 12h13"/>',
  minus: '<path d="M5.5 12h13"/>',
  undo: '<path d="M8.5 5.5L4.75 9.25l3.75 3.75"/><path d="M4.75 9.25h9a5 5 0 0 1 0 10H9.5"/>',
  more: dot(5.5) + dot(12) + dot(18.5),
  copy: '<rect x="8.75" y="8.75" width="11" height="11" rx="2.5"/><path d="M15.25 8.75V7A2.25 2.25 0 0 0 13 4.75H7A2.25 2.25 0 0 0 4.75 7v6A2.25 2.25 0 0 0 7 15.25h1.75"/>',
  x: '<path d="M6.75 6.75l10.5 10.5M17.25 6.75L6.75 17.25"/>',
  folder: '<path d="M3.75 7.5A2.25 2.25 0 0 1 6 5.25h3.1c.6 0 1.17.27 1.55.73l1.1 1.27H18a2.25 2.25 0 0 1 2.25 2.25v7.25A2.25 2.25 0 0 1 18 19H6a2.25 2.25 0 0 1-2.25-2.25z"/>',
  screen: '<rect x="3.25" y="4.75" width="17.5" height="11.5" rx="2.25"/><path d="M9 19.5h6M12 16.25v3.25"/>',
  toDesktop: '<rect x="3.25" y="4.75" width="17.5" height="11.5" rx="2.25"/><path d="M9 19.5h6M12 16.25v3.25"/><path d="M9.25 13l5-5M9.75 8h4.5v4.5"/>',
  shield: '<path d="M12 3.5l6.75 2.6v5.15c0 4.2-2.8 7.55-6.75 9.25-3.95-1.7-6.75-5.05-6.75-9.25V6.1z"/><path d="M9.2 12.1l1.9 1.9 3.8-3.9"/>',
  // the puzzle piece of the Edge toolbar's Extensions button, for 组件 in the top bar: Fluent UI System Icons "Puzzle Piece 20 Regular" (MIT, Copyright (c) Microsoft Corporation; see NOTICE). Filled, 20x20 scaled to this 24x24 canvas.
  puzzle: '<path fill="currentColor" stroke="none" transform="scale(1.2)" d="M11 3C10.3096 3 9.75 3.55964 9.75 4.25V5H6.5C6.22386 5 6 5.22386 6 5.5V8.75H5.25C4.55964 8.75 4 9.30964 4 10C4 10.6904 4.55964 11.25 5.25 11.25H6V14.5C6 14.7761 6.22386 15 6.5 15H9.75V15.75C9.75 16.4404 10.3096 17 11 17C11.6904 17 12.25 16.4404 12.25 15.75V15H15.5C15.7761 15 16 14.7761 16 14.5V12.25H15.25C14.0074 12.25 13 11.2426 13 10C13 8.75736 14.0074 7.75 15.25 7.75H16V5.5C16 5.22386 15.7761 5 15.5 5H12.25V4.25C12.25 3.55964 11.6904 3 11 3ZM8.76373 4C8.88809 2.87501 9.84186 2 11 2C12.1581 2 13.1119 2.87501 13.2363 4H15.5C16.3284 4 17 4.67157 17 5.5V8.75H15.25C14.5596 8.75 14 9.30964 14 10C14 10.6904 14.5596 11.25 15.25 11.25H17V14.5C17 15.3284 16.3284 16 15.5 16H13.2363C13.1119 17.125 12.1581 18 11 18C9.84186 18 8.88809 17.125 8.76373 16H6.5C5.67157 16 5 15.3284 5 14.5V12.2363C3.87501 12.1119 3 11.1581 3 10C3 8.84186 3.87501 7.88809 5 7.76373V5.5C5 4.67157 5.67157 4 6.5 4H8.76373Z"/>',
  // a speech bubble with an exclamation mark: 问题反馈
  feedback: '<path d="M6 4.25h12a2.25 2.25 0 0 1 2.25 2.25v7.5A2.25 2.25 0 0 1 18 16.25h-6.5l-4 3.75v-3.75H6A2.25 2.25 0 0 1 3.75 14V6.5A2.25 2.25 0 0 1 6 4.25z"/><path d="M12 7.6v3.5M12 13.35h.01"/>',
  // a cat head, drawn here (not anyone's logo): the outline with its two ears, and two short strokes for the eyes (按应用走代理)
  cat: '<path d="M5.25 4.75l3.6 3.1c1.9-.55 4.4-.55 6.3 0l3.6-3.1v7.9c0 4.1-3 6.9-6.75 6.9s-6.75-2.8-6.75-6.9z"/><path d="M9.6 12.4v1.6"/><path d="M14.4 12.4v1.6"/>',
  pulse: '<path d="M3.5 12h3.6l2.4-5.5 5 11 2.4-5.5h3.6"/>',
  refresh: '<path d="M19.25 12a7.25 7.25 0 1 1-2.12-5.13"/><path d="M19.25 4.75v3.5h-3.5"/>',
  window: '<rect x="3.75" y="4.75" width="16.5" height="14.5" rx="2.25"/><path d="M3.75 9h16.5"/>',
  monitorOff: '<rect x="2.75" y="4.25" width="18.5" height="12" rx="2.25"/><path d="M12 16.25v3.25"/><path d="M8 19.75h8"/><path d="M3.5 3.5l17 17"/>',
  eye: '<path d="M2.75 12S6.15 5.75 12 5.75 21.25 12 21.25 12 17.85 18.25 12 18.25 2.75 12 2.75 12z"/><circle cx="12" cy="12" r="2.75"/>',
  eyeOff: '<path d="M9.9 6a9.6 9.6 0 0 1 2.1-.25c5.85 0 9.25 6.25 9.25 6.25a15.6 15.6 0 0 1-2.35 3.05M6.55 7.1C4.1 8.85 2.75 12 2.75 12S6.15 18.25 12 18.25a8.6 8.6 0 0 0 4.2-1.1"/><path d="M4.25 4.25l15.5 15.5"/><path d="M10.05 10.1a2.75 2.75 0 0 0 3.85 3.85"/>',
  download: '<path d="M12 4.25v10.5"/><path d="M7.75 10.75L12 15l4.25-4.25"/><path d="M5 19.25h14"/>',
  disk: '<ellipse cx="12" cy="6.75" rx="7" ry="2.75"/><path d="M5 6.75v10.5c0 1.52 3.13 2.75 7 2.75s7-1.23 7-2.75V6.75"/><path d="M5 12c0 1.52 3.13 2.75 7 2.75s7-1.23 7-2.75"/>',
  file: '<path d="M6.75 3.75h6.5l4 4v10.5a2 2 0 0 1-2 2h-8.5a2 2 0 0 1-2-2V5.75a2 2 0 0 1 2-2z"/><path d="M13 3.75V8h4.25M8.75 12.25h6.5M8.75 15.75h4.5"/>',
  gear: '<path d="m9.5 4 .6-2h3.8l.6 2 1.7 1 2-.5 1.9 3.2-1.4 1.6v2l1.4 1.6-1.9 3.2-2-.5-1.7 1-.6 2h-3.8l-.6-2-1.7-1-2 .5-1.9-3.2 1.4-1.6v-2L3.9 7.7l1.9-3.2 2 .5z" transform="translate(0 1.5)"/><circle cx="12" cy="12" r="3"/>',
  trash: '<path d="M4.75 7h14.5M10 11v5.5M14 11v5.5"/><path d="M6.5 7l.75 11a2 2 0 0 0 2 1.75h5.5a2 2 0 0 0 2-1.75l.75-11"/><path d="M9.25 7V5.75a1.5 1.5 0 0 1 1.5-1.5h2.5a1.5 1.5 0 0 1 1.5 1.5V7"/>',
  bolt: '<path d="M13.25 3.5L5.75 13.25h5.5l-.5 7.25 7.5-9.75h-5.5z"/>',
  back: '<path d="M16.75 5.5v13L6.25 12z"/>',
  home: '<circle cx="12" cy="12" r="6.25"/>',
  recents: '<rect x="6" y="6" width="12" height="12" rx="2"/>',
  alert: '<path d="M10.3 4.9a2 2 0 0 1 3.4 0l7 12.1a2 2 0 0 1-1.7 3H5a2 2 0 0 1-1.7-3z"/><path d="M12 9.75v4M12 16.75h.01"/>',
  info: '<circle cx="12" cy="12" r="8.25"/><path d="M12 11v5M12 7.9h.01"/>',
  ok: '<circle cx="12" cy="12" r="8.25"/><path d="M8.6 12.3l2.3 2.3 4.5-4.7"/>',
  bad: '<circle cx="12" cy="12" r="8.25"/><path d="M9.3 9.3l5.4 5.4M14.7 9.3l-5.4 5.4"/>',
  unknown: '<circle cx="12" cy="12" r="8.25"/><path d="M9.75 9.6a2.3 2.3 0 0 1 4.45.8c0 1.55-2.2 1.9-2.2 3.3M12 16.6h.01"/>',
  chevron: '<path d="M8.5 10l3.5 3.5 3.5-3.5"/>',
  sun: '<circle cx="12" cy="12" r="3.75"/><path d="M12 3v1.75M12 19.25V21M5.64 5.64l1.24 1.24M17.12 17.12l1.24 1.24M3 12h1.75M19.25 12H21M5.64 18.36l1.24-1.24M17.12 6.88l1.24-1.24"/>',
  moon: '<path d="M19.5 14.6A7.75 7.75 0 0 1 9.4 4.5a7.75 7.75 0 1 0 10.1 10.1z"/>',
  auto: '<circle cx="12" cy="12" r="8.25"/><path d="M12 3.75a8.25 8.25 0 0 1 0 16.5z" fill="currentColor" stroke="none"/>',
  bulb: '<path d="M9.5 17.5h5M10.25 20.25h3.5"/><path d="M12 3.75a5.75 5.75 0 0 0-3.4 10.4c.55.4.9 1.05.9 1.75v.1h5v-.1c0-.7.35-1.35.9-1.75A5.75 5.75 0 0 0 12 3.75z"/>',
  stop: '<rect x="6.5" y="6.5" width="11" height="11" rx="2.5"/>',
  expand: '<path d="M14 4.75h5.25V10M10 19.25H4.75V14M19.25 4.75l-6 6M4.75 19.25l6-6"/>',
  shrink: '<path d="M19.25 10H14V4.75M4.75 14H10v5.25M14 10l5.5-5.5M10 14l-5.5 5.5"/>',
  camera: '<path d="M4 8.75A2.25 2.25 0 0 1 6.25 6.5h1.6l1.3-2h5.7l1.3 2h1.6A2.25 2.25 0 0 1 20 8.75v7.5a2.25 2.25 0 0 1-2.25 2.25H6.25A2.25 2.25 0 0 1 4 16.25z"/><circle cx="12" cy="12.4" r="3.2"/>',
  right: '<path d="M9.75 6.5l5.5 5.5-5.5 5.5"/>',
  left: '<path d="M14.25 6.5L8.75 12l5.5 5.5"/>',
  apk: '<path d="M12 3.75l7.25 3.9v8.7L12 20.25l-7.25-3.9v-8.7z"/><path d="M4.9 7.75L12 11.6l7.1-3.85M12 11.6v8.4"/>',
  import: '<path d="M12 3.75v9.5M8.25 9.75L12 13.5l3.75-3.75"/><path d="M4.75 13.5v3.75A2.5 2.5 0 0 0 7.25 19.75h9.5a2.5 2.5 0 0 0 2.5-2.5V13.5"/>',
  keymap: '<rect x="3.75" y="8" width="7" height="7" rx="1.8"/><rect x="13.25" y="8" width="7" height="7" rx="1.8"/><path d="M7.25 10.25v2.5M6 11.5h2.5M16.75 10.4v2.2"/>',
  keyboard: '<rect x="3" y="6.25" width="18" height="11.5" rx="2.25"/><path d="M6.6 9.75h.01M9.8 9.75h.01M13 9.75h.01M16.2 9.75h.01M6.6 12.5h.01M17.4 12.5h.01M9.25 14.75h5.5"/>',
  phone: '<rect x="7" y="3.25" width="10" height="17.5" rx="2.5"/><path d="M10.75 17.75h2.5"/>',
  lock: '<rect x="5.25" y="10.5" width="13.5" height="9" rx="2.25"/><path d="M8.25 10.5V8a3.75 3.75 0 0 1 7.5 0v2.5"/>',
  swap: '<path d="M4.75 8.75h13M14.5 5.25l3.5 3.5-3.5 3.5M19.25 15.75h-13M9.5 12.25L6 15.75l3.5 3.5"/>',
  bag: '<path d="M6.25 8.75h11.5l.9 8.9a2 2 0 0 1-2 2.2H7.35a2 2 0 0 1-2-2.2z"/><path d="M9 8.5V7a3 3 0 0 1 6 0v1.5"/>',
  pin: '<path d="M9 4.75h6M10 4.75v5.1L7.25 13v1.5h9.5V13L14 9.85v-5.1M12 14.5v5"/>',
  pen: '<path d="M5 19l.9-3.9L15.8 5.2a1.6 1.6 0 0 1 2.3 0l.7.7a1.6 1.6 0 0 1 0 2.3L8.9 18.1z"/><path d="M14 7l3 3"/>',
  check: '<path d="M5.5 12.6l4.2 4.2 8.8-9.3"/>',
  drop: '<path d="M13.4 6.1l4.5 4.5M15.1 4.4a2.1 2.1 0 0 1 3 0l1.5 1.5a2.1 2.1 0 0 1 0 3L17 11.5 12.5 7zM13.8 8.3l-8 8V19h2.7l8-8"/>',
  windows: '<rect x="3.75" y="7.75" width="12.5" height="11" rx="2"/><path d="M8.25 7.75V6.5a1.75 1.75 0 0 1 1.75-1.75h8.5a1.75 1.75 0 0 1 1.75 1.75v7a1.75 1.75 0 0 1-1.75 1.75h-2.25"/><path d="M3.75 11h12.5"/>',
  layout: '<rect x="3.75" y="4.25" width="10" height="9.5" rx="2"/><rect x="16.25" y="4.25" width="4" height="9.5" rx="1.6"/><rect x="3.75" y="16.25" width="4" height="3.75" rx="1.4"/><rect x="10.25" y="16.25" width="10" height="3.75" rx="1.4"/>',
  select: '<path d="M4 8.25V6.5A2.5 2.5 0 0 1 6.5 4h1.75M15.75 4h1.75A2.5 2.5 0 0 1 20 6.5v1.75M20 15.75v1.75a2.5 2.5 0 0 1-2.5 2.5h-1.75M8.25 20H6.5A2.5 2.5 0 0 1 4 17.5v-1.75"/><path d="M8.6 12.2l2.4 2.4 4.5-4.8"/>',
  rows: '<path d="M9.75 6.75h9.5M9.75 12h9.5M9.75 17.25h9.5"/><circle cx="5.5" cy="6.75" r="1.25" fill="currentColor" stroke="none"/><circle cx="5.5" cy="12" r="1.25" fill="currentColor" stroke="none"/><circle cx="5.5" cy="17.25" r="1.25" fill="currentColor" stroke="none"/>',
};

export function icon(name, cls) {
  const s = document.createElementNS(SVGNS, 'svg');
  s.setAttribute('viewBox', '0 0 24 24');
  s.setAttribute('class', cls ? 'ic ' + cls : 'ic');
  s.setAttribute('aria-hidden', 'true');
  s.setAttribute('focusable', 'false');
  s.innerHTML = I[name] || '';
  return s;
}

// Put the words into index.html: data-copy names a text (section.key), data-copy-label a title and aria-label.
export function fillCopy(root, texts) {
  const at = (path) => path.split('.').reduce((o, key) => o[key], texts);
  for (const el of root.querySelectorAll('[data-copy]')) el.textContent = at(el.dataset.copy);
  for (const el of root.querySelectorAll('[data-copy-label]')) {
    el.title = at(el.dataset.copyLabel);
    el.setAttribute('aria-label', el.title);
  }
}

// Replace every <span data-icon="name"> in root with the icon.
export function hydrateIcons(root) {
  for (const el of root.querySelectorAll('[data-icon]')) el.replaceWith(icon(el.dataset.icon));
}
