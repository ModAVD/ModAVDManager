// The parts only the pages of the key mapping have (pane-keymap*.js), made like those in pane-parts.js: {el, set(…)}, and set
// writes what is different and nothing else.

import { T } from './copy.js';
import { h, icon, btn, ibtn, attr, setText, keyed } from './dom.js';
import { landscape } from './land.js';
import { showIn } from './pane-parts.js';
import { toast, toastError } from './ui.js';
import { bindingPoints, keyLabel } from './keymap-bindings.js';
import { openFolder } from './actions.js';
import { byId } from './keymap.js';

const isOff = (el) => el.getAttribute('aria-disabled') === 'true';

// How it is now: a dot, a sentence and a line under it. set({tone: ok | warn | idle, title, text})
export function state() {
  const title = h('b');
  const text = h('span');
  const el = h('div', { class: 'km-state', role: 'status' }, h('i', { 'aria-hidden': 'true' }), h('div', null, title, text));
  return { el, set(x) {
    showIn(el, !!x);
    if (!x) return;
    attr(el, 'class', 'km-state is-' + x.tone);
    setText(title, x.title);
    setText(text, x.text);
    text.hidden = !x.text;
  } };
}

// One of a list, with its name, a line under it and a mark. set({name, note, on, off, why})
export function option(pick) {
  const name = h('span');
  const note = h('small');
  const el = btn('line km-pick', [h('span', { class: 'line-name' }, name, note), h('i', { class: 'km-mark' }, icon('check'))], () => { if (!isOff(el)) pick(); }, { role: 'radio', 'aria-checked': 'false' });
  return { el, set(x) {
    setText(name, x.name);
    setText(note, x.note);
    note.hidden = !x.note;
    attr(el, 'aria-checked', String(!!x.on));
    attr(el, 'aria-disabled', x.off ? 'true' : null);
    attr(el, 'title', x.why || null);
  } };
}

// The arrows go from one of a list to the next, Space and Enter choose it: a choice is saved at once. roam(list) after each
// change: the one that is chosen is the one the Tab key stops at.
export function roam(list) {
  const all = () => list.querySelectorAll('[role="radio"]');
  list.addEventListener('keydown', (e) => {
    const options = [...all()];
    const at = options.indexOf(document.activeElement);
    const to = at < 0 ? null : { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: options.length - 1 }[e.key];
    if (to == null) return;
    e.preventDefault();
    options[(to + options.length) % options.length].focus();
  });
  return () => {
    const options = [...all()];
    const stop = options.find((x) => x.getAttribute('aria-checked') === 'true') || options[0];
    for (const x of options) attr(x, 'tabindex', x === stop ? '0' : '-1');
  };
}

// Small buttons in a row. set([{key, text, run, off, why, bad}])
export function minis() {
  const el = h('div', { class: 'km-acts' });
  const rows = new Map();
  const make = () => { const r = {}; r.el = btn('btn btn-secondary btn-sm', '', () => { if (!isOff(r.el)) r.run(); }); return r; };
  return { el, set(list) {
    keyed(el, rows, list.filter(Boolean), (x) => x.key, make, (r, x) => {
      r.run = x.run;
      setText(r.el, x.text);
      r.el.classList.toggle('is-bad', !!x.bad);
      attr(r.el, 'aria-disabled', x.off ? 'true' : null);
      attr(r.el, 'title', (x.off && x.why) || null);
    });
  } };
}

// A row that opens what is under it. set({name, note, value}); open(yes)
export function fold(lead, ...inside) {
  const name = h('span');
  const note = h('small');
  const value = h('span', { class: 'line-value' });
  const box = h('div', { class: 'km-box', hidden: true }, inside);
  const head = btn('line is-entry km-fold', [lead && h('span', { class: 'entry-ic' }, icon(lead)), h('span', { class: 'line-name' }, name, note), value, icon('chevron')], () => open(box.hidden), { 'aria-expanded': 'false' });
  const open = (yes) => {
    if (yes === !box.hidden) return;
    showIn(box, yes);
    attr(head, 'aria-expanded', String(yes));
    if (yes) onOpen?.();
  };
  let onOpen = null;
  const el = h('div', { class: 'km-item' }, head, box);
  return { el, head, box, open, isOpen: () => !box.hidden, whenOpen(fn) { onOpen = fn; }, set(x) {
    setText(name, x.name);
    setText(note, x.note);
    note.hidden = !x.note;
    setText(value, x.value);
  } };
}

// The button behind a row that shows what else can be done with it.
export const moreButton = (toggle) => ibtn('more', T.act.more, toggle, 'icon-btn km-more');

// ---- where the keys of a scheme are on the screen
const at = ([x, y]) => ({ x, y });
function places(profile, macros) {
  const { width, height } = profile.viewport;
  return profile.bindings.flatMap(({ trigger, action }) => {
    if (trigger.type === 'directional' && action.center) { // its four keys, around the middle
      const [x, y] = action.center;
      const r = action.radius * Math.min(width, height);
      return [[trigger.up, 0, -1], [trigger.down, 0, 1], [trigger.left, -1, 0], [trigger.right, 1, 0]]
        .map(([code, dx, dy]) => ({ key: keyLabel({ code }), x: x + dx * r / width, y: y + dy * r / height }));
    }
    const [point] = bindingPoints(action, byId(macros, action.macroId));
    return point ? [{ key: keyLabel(trigger), ...at(point) }] : [];
  });
}

export function keyPicture(seed) {
  const keys = h('div');
  const el = h('div', { class: 'km-map', role: 'img', hidden: true }, landscape(seed).el, keys);
  let shown = '';
  return { el, set(profile, macros, on) {
    const list = profile ? places(profile, macros) : [];
    el.hidden = !list.length;
    if (!list.length) return;
    el.classList.toggle('is-off', !on);
    const { width, height } = profile.viewport;
    const sign = JSON.stringify([width, height, list]);
    if (sign === shown) return;
    shown = sign;
    attr(el, 'aria-label', T.keymap.mapOf(list.length));
    el.classList.toggle('is-tall', height > width);
    el.style.aspectRatio = width + ' / ' + height;
    keys.replaceChildren(...list.map((x) => {
      const k = h('kbd', { text: x.key });
      k.style.left = (x.x * 100).toFixed(2) + '%';
      k.style.top = (x.y * 100).toFixed(2) + '%';
      return k;
    }));
  } };
}

// ---- what was done, with the way back; and what did not work
export const toldFile = (name) => toast({ icon: 'file', title: T.keymap.exported(name), acts: [{ text: T.act.folder, run: () => openFolder('downloads') }] });
export function told(icon, title, undo = null, more = {}) {
  toast({ icon, title, ...more, acts: undo ? [{ text: T.act.undo, run: () => void attempt(undo) }] : [] });
}
export async function attempt(fn, wrong = toastError) {
  try { return await fn(); } catch (e) {
    if (e?.name !== 'AbortError') wrong(e);
    return null;
  }
}
// an undo that comes too late says that, not that it can be tried again
export const undoing = (fn) => async () => {
  try { await fn(); } catch (e) {
    if (e?.code !== 'moved') throw e;
    toast({ tone: 'warn', title: T.keymap.unmoved });
  }
};
