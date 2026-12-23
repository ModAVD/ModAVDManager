// The parts the pages of the panel are made of. Each is built once and answers {el, set(…)}: set writes what is different and
// nothing else, so an update never takes away the focus, what is typed or an open list.

import { T } from './copy.js';
import { h, icon, btn, attr, setText, keyed } from './dom.js';
import { radioRow, openMenu, toast, toastError } from './ui.js';
import { instance } from './store.js';
import * as edits from './edits.js';

let seq = 0;
const newId = () => 'pp' + ++seq;

// a group of rows under a small title
export function section(title, ...rows) {
  const id = newId();
  return h('section', { class: 'sec', ...(title && { role: 'group', 'aria-labelledby': id }) }, title && h('h3', { id, text: title }), rows);
}

// line(name, control, {note, even}): a row, the name on the left and what changes it on the right. even: the controls of the
// group are all as wide. later(text): the mark behind the name, that the change is not there at once.
export function line(name, control, { note = '', even = false } = {}) {
  const mark = h('em', { class: 'line-later', id: newId(), hidden: true });
  const more = note && h('small', { id: newId(), text: note });
  const el = h('div', { class: 'line' + (even ? ' is-even' : '') }, h('span', { class: 'line-name' }, h('span', { text: name }), mark, more), control);
  const later = (text) => {
    setText(mark, text);
    mark.hidden = !text;
    attr(control, 'aria-describedby', [text && mark.id, more && more.id].filter(Boolean).join(' ') || null);
  };
  later('');
  return { el, later };
}

// a switch
export function toggle(name, flip) {
  const el = btn('switch', null, () => { if (el.getAttribute('aria-disabled') !== 'true') flip(el.getAttribute('aria-checked') !== 'true'); }, { role: 'switch', 'aria-label': name, 'aria-checked': 'false' });
  return { el, set(on, off = false) { attr(el, 'aria-checked', String(!!on)); attr(el, 'aria-disabled', off ? 'true' : null); } };
}

// one of a few, all of them in sight. options: [value, text]
export function radios(name, options, pick) {
  const el = h('div', { class: 'radios', role: 'radiogroup', 'aria-label': name },
    options.map(([value, text]) => { const b = h('button', { type: 'button', role: 'radio', text }); b.dataset.v = value; return b; }));
  let now;
  const show = radioRow(el, (value, byHand) => { if (byHand && value !== now) pick(value); now = value; return value; });
  return { el, set(value) {
    show(value, false);
    if (![...el.children].some((b) => b.dataset.v === value)) el.children[0].tabIndex = 0; // none of them: it can still be reached
  } };
}

// one of many, in a list that opens. groups: [{label, options: [[value, text, note]]}]
const isOpen = (el) => { try { return el.matches(':open'); } catch { return false; } }; // unknown to an older engine
export function choice(name, pick) {
  // the button is what a list that takes styles shows closed; an engine without them leaves it out
  const el = h('select', { class: 'choice', 'aria-label': name, onchange: () => pick(el.value) }, h('button', { type: 'button' }, h('selectedcontent')));
  let now = '';
  const option = ([value, text, note]) => h('option', { value: String(value) }, h('span', { text }), note && h('small', { text: note }));
  return { el, set(groups, value) {
    const sign = JSON.stringify(groups);
    if (sign !== now && !isOpen(el)) {
      now = sign;
      while (el.children.length > 1) el.lastElementChild.remove();
      el.append(h('option', { value: '', disabled: true, hidden: true }), // nothing chosen
        ...groups.flatMap((g) => (g.label ? h('optgroup', { label: g.label }, g.options.map(option)) : g.options.map(option))));
      el.value = '';
    }
    const want = value == null ? '' : String(value);
    if (el.value !== want) el.value = want;
  } };
}

// a sentence under a row, seen while there is something to say
export function tip(cls = '') {
  const el = h('p', { class: 'tip' + (cls && ' ' + cls), role: 'status', hidden: true });
  return { el, set(text) { setText(el, text); el.hidden = !text; } };
}

// Entries that lead somewhere (inst-rows.js): a list of rows, or of large buttons. go(page): to a page of the panel.
export function entries(cls, go) {
  const el = h('div', { class: cls });
  const rows = new Map();
  const make = () => {
    const r = { icon: h('span', { class: 'entry-ic' }), name: h('span', { text: '' }), note: h('small', { hidden: true }), value: h('span', { class: 'line-value' }) };
    r.el = btn(cls === 'quick' ? '' : 'line is-entry', cls === 'quick' ? [r.icon, r.name] : [r.icon, h('span', { class: 'line-name' }, r.name, r.note), r.value, icon('right')], () => {
      if (r.el.getAttribute('aria-disabled') === 'true') return;
      const { page, items, run } = r.x;
      if (page) go(page);
      else if (!items) run();
      else if (items.length > 1 || cls === 'quick') openMenu(r.el, items, { start: cls === 'quick' });
      else items[0].run();
    });
    return r;
  };
  const fill = (r, x) => {
    if (r.x?.icon !== x.icon) r.icon.replaceChildren(icon(x.icon));
    r.x = x;
    const only = x.items?.length === 1 && cls !== 'quick' ? x.items[0] : null; // it stands for the row
    const off = x.disabled || !!only?.disabled;
    setText(r.name, x.label);
    setText(r.note, x.note);
    r.note.hidden = !x.note;
    setText(r.value, x.value);
    attr(r.el, 'aria-disabled', off ? 'true' : null);
    attr(r.el, 'title', x.title || only?.title || (off && only?.hint) || null);
    attr(r.el, 'aria-haspopup', x.items && !only ? 'menu' : null);
    attr(r.el, 'data-page', x.page || null); // coming back from the page, the focus returns here
    attr(r.el, 'data-key', x.key);
  };
  return { el, set(list) { keyed(el, rows, list, (x) => x.key, make, fill); el.hidden = !list.length; } };
}

// A question in the place of what asked it: one sentence, 取消 and what is going to be done.
// set(null), or set({text, yes, bad, disabled}); onNo, onYes: the two answers
//
// A double click on what asked must not be the answer too: yes takes no click right after it has appeared or has become
// another word, and it does not lie where the button that asked was.
export const SETTLE_MS = 450; // a button that has turned into another one under the pointer: that click is not meant for it (cards.js)
export const ASK_MS = 700; // longer than a slow double click (500 by default)
export function question(onNo, onYes) {
  const id = newId();
  const text = h('p', { id });
  const no = btn('btn', T.act.cancel, onNo);
  const yes = btn('btn', '', () => { if (yes.getAttribute('aria-disabled') !== 'true' && performance.now() - since >= ASK_MS) onYes(); });
  const el = h('div', { class: 'ask', role: 'alertdialog', 'aria-labelledby': id, hidden: true }, text, h('div', null, no, yes));
  let since = 0;
  let asker = null; // what had the focus when the question came
  const over = (a, b) => a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom;
  return { el, set(q) {
    const opens = el.hidden && !!q;
    if (!q) {
      const had = !el.hidden && el.contains(document.activeElement);
      el.hidden = true;
      if (had) queueMicrotask(back);
      return;
    }
    let was = null; // where the button was that asked
    if (opens) {
      const from = document.activeElement;
      asker = from && !from.contains(el) ? from : null;
      was = asker?.getBoundingClientRect();
    }
    el.hidden = false;
    el.classList.toggle('is-bad', !!q.bad);
    setText(text, q.text);
    if (opens || yes.textContent !== q.yes) since = performance.now();
    setText(yes, q.yes);
    attr(yes, 'class', 'btn ' + (q.bad ? 'btn-danger' : 'btn-primary'));
    attr(yes, 'aria-disabled', q.disabled ? 'true' : null);
    if (!opens) return;
    el.classList.remove('is-left');
    no.focus({ preventScroll: true });
    el.scrollIntoView({ block: 'nearest' });
    // when the rest of the page is as it will be
    if (was) queueMicrotask(() => { if (over(yes.getBoundingClientRect(), was)) el.classList.add('is-left'); });
  } };
  // The question has gone by itself, with the focus in it: that goes back to what asked, or stays in the panel. Not when
  // the page has taken care of it.
  function back() {
    const at = document.activeElement;
    if (at && at !== document.body && !el.contains(at)) return;
    if (asker?.isConnected) asker.focus({ preventScroll: true });
    if (document.activeElement !== asker) el.closest('.pane')?.focus({ preventScroll: true });
  }
}

// The bar at the lower end while changes of the instance are not saved. A page that can change something has it as its foot.
export function saveBar(i) {
  const text = h('span', { role: 'status' });
  const wait = (b) => b.getAttribute('aria-disabled') === 'true';
  const discard = btn('btn btn-secondary', T.act.discard, () => { if (!wait(discard)) edits.discard(i); });
  const save = btn('btn btn-primary', T.act.save, async () => {
    if (wait(save)) return;
    try {
      const r = await edits.save(instance(i));
      if (r) toast({ title: r.applies_next_boot ? T.save.next : T.save.ok, text: (r.warnings || []).join('\n') });
    } catch (e) { toastError(e); }
  });
  const el = h('footer', { class: 'pane-foot', hidden: true }, text, discard, save);
  return { el, set(inst) {
    const n = edits.changed(inst).length;
    const opens = el.hidden && !!n;
    const had = !n && el.contains(document.activeElement);
    el.hidden = !n;
    if (n) setText(text, T.save.changed(n));
    for (const b of [discard, save]) attr(b, 'aria-disabled', edits.isSaving(i) ? 'true' : null);
    attr(save, 'aria-busy', edits.isSaving(i) ? 'true' : null);
    if (had) el.parentElement?.focus({ preventScroll: true }); // its buttons are gone: the focus stays in the panel
    // the page is shorter now: what was just changed is not left behind the bar
    if (opens) document.activeElement?.closest?.('.pane-body .line, .pane-body .sec')?.scrollIntoView({ block: 'nearest' });
  } };
}
