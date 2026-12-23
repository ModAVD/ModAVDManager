// The panel on the right: what is set and done for an instance, and for the manager itself, opens here, beside the cards,
// never over them: the desk gets narrower and the cards move together. Dialogs still open on top of it.
//
//   openPane({kind, id, page, field}, byKey)   show a page; at the same place it stays as it is
//   togglePane(where, byKey)                   the same, but closes the panel when it already shows this
//   closePane(), paneAt()                      what is shown: {kind, id, page} or null
//
// ---- Adding a page
// A page is one file. It exports an object and gets one line in pages.js, under its place: the kind, and behind a dot the
// name of the page: 'inst' is the first page of an instance, 'inst.boss' the one behind 老板键, 'inst.keymap.macro' one
// deeper. The arrow back goes one step up. To lead there, give the entry in inst-rows.js  page: 'boss'  instead of run.
//
// The pages of the manager itself have no id, and a kind each: the entry of the top bar they are behind (app.js CHIPS): 'phone',
// 'comp', 'feed', 'set'; 'comp.lic' is one deeper. What opens one is in panels.js. For them inst() is null and update gets null, also
// while the list of the instances cannot be read (S.list is null then).
//
//   export const boss = {
//     title: T.page.boss,                      or (inst) => text; the name of the instance is written behind it
//     there: () => …,                          optional: false when there is nothing (any more) to show it for: the panel closes
//     has: (inst) => true or false,            optional: false where the instance has no such page: it does not open
//     open(ctx) { … return { body, foot, head, update, show, escape, close }; },
//   };
//
//   open     builds the page once. ctx: id, the number of the instance; inst(), the instance as it is now; signal, aborted when
//            the page goes: give it to addEventListener and api.get; go(page, field), back(), close(); field, what it was
//            opened for (show gets it too, after the first update)
//   body     its elements (pane-parts.js has the parts: section, line, toggle, radios, choice, entries, question, tip)
//   foot     optional, stays at the lower end: saveBar(ctx.id) where settings are changed (edits.js keeps what is not saved)
//   head     optional, in the place of the title
//   update   (inst) => …, at every change of anything, also right after open. Write what is different into the elements, never
//            build them anew: the focus, what is typed, an open list and the scroll position have to stay
//   show     optional, (field) => …: go to one thing on the page (openPane's field; a name, or an object that says more)
//   escape   optional, () => true when it closed something of the page's own; else Escape goes back or closes the panel
//   close    optional: what else has to be put away. The page is gone when another one or another instance is shown
//
// The pages of an instance are only there while it has settings (cardlook.js hasSettings); when it is deleted the panel closes.

import * as i18n from './i18n.js';
import { T } from './copy.js';
import { h, ibtn, attr, setText } from './dom.js';
import { S, instance, update } from './store.js';
import { label } from './format.js';
import { hasSettings } from './cardlook.js';
import { keepOnly } from './edits.js';

let el;
let pages = {};
let opener = () => null; // where the focus goes when the panel closes
const part = {};
let at = null;
let view = null; // what open() of the page on show has answered
let ac = null;
const tops = new Map(); // how far the pages above this one were scrolled

export const paneAt = () => at;

const keyOf = ({ kind, page }) => (page ? `${kind}.${page}` : kind);
const allowed = ({ kind, id, page }) => pages[keyOf({ kind, page })].there?.() !== false && (kind !== 'inst' || (!!instance(id) && hasSettings(instance(id))));

// initPane(host, pages, opener): opener(where) is the element that opened it
export function initPane(host, table, from) {
  el = host;
  pages = table;
  opener = from;
  part.back = ibtn('left', T.act.back, back, 'icon-btn pane-back');
  part.name = h('small');
  part.title = h('span');
  part.head = h('h2', null, part.title, part.name);
  part.slot = h('div', { class: 'pane-title' }, part.head);
  part.body = h('div', { class: 'pane-body', tabindex: '-1' });
  part.foot = h('div', { class: 'pane-end' });
  el.append(h('header', { class: 'pane-head' }, part.back, part.slot, ibtn('x', T.act.fold, closePane, 'icon-btn pane-x')), part.body, part.foot);
  part.body.addEventListener('scroll', fade, { passive: true });
  if (typeof ResizeObserver !== 'undefined') new ResizeObserver(fade).observe(part.body);
  // wherever the focus is: opened by the pointer the panel has none
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape' || !at || e.defaultPrevented || document.querySelector('dialog[open]')) return;
    let own = e.isComposing; // the browser's own: nothing else closes with it either
    try { own ||= !!el.querySelector('select:open'); } catch { /* no list that takes styles: the browser closes its own */ }
    if (own) return void e.stopImmediatePropagation();
    e.preventDefault();
    if (view.escape?.()) return;
    if (at.page) back();
    else closePane();
  });
}

// more of the page is below: it fades out at the lower edge
function fade() {
  const { scrollHeight, scrollTop, clientHeight } = part.body;
  part.body.classList.toggle('is-more', scrollHeight - scrollTop - clientHeight > 6);
}

export function openPane({ kind = 'inst', id = null, page = '', field = '' }, byKey = false) {
  const where = { kind, id, page };
  const to = pages[keyOf(where)];
  if (!to || !allowed(where) || (kind === 'inst' && to.has && !to.has(instance(id)))) return false;
  if (!at || at.kind !== kind || at.id !== id || at.page !== page) put(where, field);
  if (field) view.show?.(field);
  else if (byKey) el.focus({ preventScroll: true });
  return true;
}

export function togglePane(where, byKey = false) {
  if (at && at.kind === where.kind && at.id === where.id) closePane();
  else openPane(where, byKey);
}

function put(where, field) {
  const was = at;
  const had = el.contains(document.activeElement);
  const near = was && was.kind === where.kind && was.id === where.id; // a step between the pages of one thing
  const deeper = near && where.page.length > was.page.length;
  if (deeper) tops.set(was.page, part.body.scrollTop);
  else if (!near) tops.clear();
  leave();
  at = where;
  ac = new AbortController();
  const page = pages[keyOf(where)];
  view = page.open({ id: where.id, inst: () => instance(where.id), signal: ac.signal, field, back, close: closePane,
    go: (name, to) => openPane({ ...where, page: name, field: to }) });
  part.back.hidden = !where.page;
  part.slot.replaceChildren(view.head || part.head);
  part.body.replaceChildren(...[view.body].flat().filter(Boolean));
  part.foot.replaceChildren(...[view.foot].filter(Boolean));
  part.body.classList.remove('is-in', 'is-out');
  void part.body.offsetWidth; // the same movement may come again
  if (near) part.body.classList.add(deeper ? 'is-in' : 'is-out');
  el.hidden = false;
  refresh();
  part.body.scrollTop = (near && !deeper && tops.get(where.page)) || 0;
  fade();
  // the focus stays in the panel: on the arrow back, or on the entry that led to where we come from
  if (had) {
    const entry = near && !deeper && part.body.querySelector(`[data-page="${was.page}"]`);
    (deeper ? part.back : entry && !entry.closest('[hidden]') ? entry : el).focus({ preventScroll: true });
  }
  update();
}

function leave() {
  ac?.abort();
  try { view?.close?.(); } catch (e) { console.error(e); }
  view = null;
}

function back() {
  if (at?.page) openPane({ ...at, page: at.page.split('.').slice(0, -1).join('.') });
}

export function closePane() {
  if (!at) return;
  const had = el.contains(document.activeElement);
  const was = at;
  leave();
  at = null;
  tops.clear();
  el.hidden = true;
  part.body.replaceChildren();
  part.foot.replaceChildren();
  if (had) opener(was)?.focus({ preventScroll: true });
  update();
}

function refresh() {
  const inst = at.kind === 'inst' ? instance(at.id) : null;
  const { title } = pages[keyOf(at)];
  const text = typeof title === 'function' ? title(inst) : title;
  const name = inst ? label(inst) : '';
  setText(part.title, text);
  setText(part.name, name);
  part.name.hidden = !name;
  attr(el, 'aria-label', name ? i18n.quote(name) + i18n.comma() + text : text);
  view.update(inst);
}

// updatePane: after every change of the instances
export function updatePane() {
  if (S.list) keepOnly(S.list.instances.map((x) => x.index));
  if (!at || (at.kind === 'inst' && !S.list)) return;
  if (!allowed(at)) return void closePane();
  refresh();
  fade();
}
