// DOM helpers and the icons. Icons: 24px grid, the stroke set in CSS, round caps and joins, the shapes of the desktop page.

// h('div', {class, text, onclick, ...attrs}, ...children). Never sets style: the page runs under style-src 'self'.
export function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v == null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k === 'text') el.textContent = v;
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else el.setAttribute(k, v === true ? '' : v);
  }
  el.append(...kids.flat().filter((c) => c != null && c !== false && c !== ''));
  return el;
}

const dot = (x) => `<circle cx="${x}" cy="12" r="1.5" fill="currentColor" stroke="none"/>`;

const I = {
  power: '<path d="M12 3.75v7.5"/><path d="M7.1 6.6a7.25 7.25 0 1 0 9.8 0"/>',
  more: dot(5.5) + dot(12) + dot(18.5),
  back: '<path d="M16.75 5.5v13L6.25 12z"/>',
  home: '<circle cx="12" cy="12" r="6.25"/>',
  recents: '<rect x="6" y="6" width="12" height="12" rx="2"/>',
  alert: '<path d="M10.3 4.9a2 2 0 0 1 3.4 0l7 12.1a2 2 0 0 1-1.7 3H5a2 2 0 0 1-1.7-3z"/><path d="M12 9.75v4M12 16.75h.01"/>',
  layout: '<rect x="3.75" y="4.25" width="10" height="9.5" rx="2"/><rect x="16.25" y="4.25" width="4" height="9.5" rx="1.6"/><rect x="3.75" y="16.25" width="4" height="3.75" rx="1.4"/><rect x="10.25" y="16.25" width="10" height="3.75" rx="1.4"/>',
  keyboard: '<rect x="3" y="6.25" width="18" height="11.5" rx="2.25"/><path d="M6.6 9.75h.01M9.8 9.75h.01M13 9.75h.01M16.2 9.75h.01M6.6 12.5h.01M17.4 12.5h.01M9.25 14.75h5.5"/>',
  rotate: '<rect x="6" y="6.75" width="12" height="7.5" rx="1.8"/><path d="M4.75 16.5a8.6 8.6 0 0 0 13.6 2.1"/><path d="M18.9 15.1v3.7h-3.7"/>',
  camera: '<path d="M4 8.75A2.25 2.25 0 0 1 6.25 6.5h1.6l1.3-2h5.7l1.3 2h1.6A2.25 2.25 0 0 1 20 8.75v7.5a2.25 2.25 0 0 1-2.25 2.25H6.25A2.25 2.25 0 0 1 4 16.25z"/><circle cx="12" cy="12.4" r="3.2"/>',
  full: '<path d="M4.75 9V6.25a1.5 1.5 0 0 1 1.5-1.5H9M15 4.75h2.75a1.5 1.5 0 0 1 1.5 1.5V9M19.25 15v2.75a1.5 1.5 0 0 1-1.5 1.5H15M9 19.25H6.25a1.5 1.5 0 0 1-1.5-1.5V15"/>',
  shrink: '<path d="M19.25 10H14V4.75M4.75 14H10v5.25M14 10l5.5-5.5M10 14l-5.5 5.5"/>',
  x: '<path d="M7 7l10 10M17 7L7 17"/>',
  check: '<path d="M5.5 12.6l4.2 4.2 8.8-9.3"/>',
  down: '<path d="M6.5 9.75l5.5 5.5 5.5-5.5"/>',
  leave: '<path d="M10.5 4.75h6.25a2.5 2.5 0 0 1 2.5 2.5v9.5a2.5 2.5 0 0 1-2.5 2.5H10.5"/><path d="M14 12H4.5M8 8.5L4.5 12 8 15.5"/>',
  enter: '<path d="M19 5.75v5.5a2.5 2.5 0 0 1-2.5 2.5H5.5M9.75 9.25l-4.5 4.5 4.5 4.5"/>',
  share: '<path d="M8.25 9.5H7A2.25 2.25 0 0 0 4.75 11.75v6A2.25 2.25 0 0 0 7 20h10a2.25 2.25 0 0 0 2.25-2.25v-6A2.25 2.25 0 0 0 17 9.5h-1.25"/><path d="M12 14.25V3.5M8.5 6.75L12 3.25l3.5 3.5"/>',
  addbox: '<rect x="4.25" y="4.25" width="15.5" height="15.5" rx="4"/><path d="M12 8.25v7.5M8.25 12h7.5"/>',
};

export function icon(name) {
  const el = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  el.setAttribute('class', 'ic');
  el.setAttribute('viewBox', '0 0 24 24');
  el.setAttribute('aria-hidden', 'true');
  el.innerHTML = I[name];
  return el;
}

// button: what it does is named by data-a (app-wide, read by the listener of its page), so a button can be moved or drawn
// again without its handler. name: an icon; label: words on it; aria: words for a button that has none.
export const button = (cls, act, name, label, aria) =>
  h('button', { class: cls, type: 'button', 'data-a': act, 'aria-label': aria }, name && icon(name), label && h('span', { text: label }));

// fill(el, key, make): the children of el become make()'s, but only when key is another one than last time: a button that
// is swapped under a finger loses the tap.
const keys = new WeakMap();
export function fill(el, key, make) {
  if (keys.get(el) === key) return false;
  keys.set(el, key);
  el.replaceChildren(...[make()].flat().filter(Boolean));
  return true;
}

export function setText(el, text) {
  if (el.textContent !== text) el.textContent = text;
}
export function attr(el, k, v) {
  if (v == null || v === false) { if (el.hasAttribute(k)) el.removeAttribute(k); return; }
  v = String(v === true ? '' : v);
  if (el.getAttribute(k) !== v) el.setAttribute(k, v);
}
export const px = (v) => v.toFixed(1) + 'px';
