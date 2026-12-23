// What the user does to the arrangement: the 布局 menu, dragging the corner of a card to another size, dragging its name to
// another place, + and - on the keyboard. The state is in desk.js, the cards themselves in cards.js.

import { T } from './copy.js';
import { h } from './dom.js';
import { S, update } from './store.js';
import { label } from './format.js';
import { GAP, SIZES } from './grid.js';
import { desk, commonSize, goFree, keep, moveTo, placeOf, setAll, setMode, setSize, placesFor, sizeOf, snapshot } from './desk.js';
import { hold, layoutNow, renderGrid, reveal } from './cards.js';
import { zoomOut } from './zoom.js';
import * as ui from './ui.js';

const START = 5; // px before a press becomes a drag
const NEARER = 12; // px another place has to be nearer to the pointer: nothing flips on the line between two
const EDGE = 48; // this near to the upper or lower edge the desk scrolls
const SCROLL = 0.85; // px in a millisecond, at the edge itself

let grid;
let box; // what scrolls
let cells;
let off = () => false; // 多选 is on, or one is watched large
let drag = null;

const nameOf = (i) => label(S.list?.instances.find((x) => x.index === i) || { index: i });

export function initArrange(el, isOff) {
  grid = el;
  box = el.parentElement;
  off = isOff;
  grid.classList.add('can-arrange');
  grid.before(cells = h('div', { class: 'cells', 'aria-hidden': 'true' }));
  grid.addEventListener('pointerdown', press);
  grid.addEventListener('keydown', (e) => {
    const step = { '+': 1, '=': 1, '-': -1 }[e.key];
    const card = e.target.closest?.('.card')?.card;
    if (!step || !card || off() || drag || e.ctrlKey || e.metaKey || e.altKey || e.target.matches('input, textarea, select')) return;
    const size = SIZES[SIZES.indexOf(sizeOf(card.i)) + step];
    if (desk.mode === 'list' || !size) return;
    e.preventDefault();
    const at = document.activeElement;
    resizeCard(card.i, size);
    // the picture is not there at every size: what had the focus may be gone
    if (!at.getClientRects().length || at.tabIndex < 0) card.power.focus({ preventScroll: true });
  });
}

export function resizeCard(i, size) {
  zoomOut({ focus: false, scroll: false }); // from the panel, while one is watched large
  const back = snapshot();
  setSize(i, size);
  done(T.layout.sized(nameOf(i), T.size[size]), back);
  reveal(i);
}

// the same for several; all: there are no others
export function resizeCards(list, size, all) {
  zoomOut({ focus: false, scroll: false });
  const back = snapshot();
  for (const i of list) setSize(i, size);
  done(list.length === 1 ? T.layout.sized(nameOf(list[0]), T.size[size]) : all ? T.layout.allSized(T.size[size]) : T.batch.sized(list.length, T.size[size]), back);
}

// a change is made: show it, keep it, say it. back takes it back
function done(title, back) {
  show();
  ui.toast({ tone: 'ok', icon: 'layout', slot: 'layout', title, acts: [{ text: T.act.undo, run: () => { back(); show(); } }] });
}

// the cards at once, and then what else says how they are arranged (the panel of an instance)
function show() {
  renderGrid();
  keep();
  update();
}

// ---- 布局
export function openLayout(button) {
  // what is chosen here is about all of them: the one that is watched large goes back among them
  const back = () => zoomOut({ focus: false, scroll: false });
  const pick = (mode) => () => { setMode(mode); if (back()) keep(); else show(); };
  const mode = (id, icon, text, hint) => ({ label: text, icon, hint, checked: desk.mode === id, run: pick(id) });
  const common = commonSize();
  ui.openMenu(button, [
    mode('auto', 'layout', T.layout.auto, T.layout.autoNote),
    mode('free', 'expand', T.layout.free, T.layout.freeNote),
    mode('list', 'rows', T.layout.list, T.layout.listNote),
    { sep: true },
    { label: T.layout.all, choices: SIZES.map((size) => ({ label: T.size[size], checked: common === size,
      run: () => { const undo = snapshot(); setAll(size); back(); done(T.layout.allSized(T.size[size]), undo); } })) },
  ]);
}

// ---- dragging
function press(e) {
  if (e.button || !e.isPrimary || drag || off() || ui.closedMenu(e) || document.querySelector('dialog[open]')) return;
  const c = e.target.closest('.card')?.card;
  if (!c) return;
  const corner = !!e.target.closest('.card-grip');
  // a finger on the name scrolls the desk: it can only take the corner
  if (corner ? desk.mode === 'list' : e.pointerType !== 'mouse' || !e.target.closest('.card-meta') || e.target.closest('button')) return;
  drag = { c, i: c.i, corner, pointer: e.pointerId, x0: e.clientX, y0: e.clientY, x: e.clientX, y: e.clientY, spare: beside(e), on: false, ac: new AbortController() };
  const { signal } = drag.ac;
  addEventListener('pointermove', move, { signal });
  addEventListener('pointerup', (ev) => { if (ev.pointerId === drag?.pointer) end(true); }, { signal });
  addEventListener('pointercancel', (ev) => { if (ev.pointerId === drag?.pointer) end(false); }, { signal });
  addEventListener('blur', () => end(false), { signal });
  addEventListener('keydown', (ev) => {
    if (ev.key !== 'Escape' || !drag.on) return;
    ev.preventDefault();
    ev.stopPropagation();
    noClick();
    end(false);
  }, { capture: true, signal });
  // the card is gone. (The corner loses a finger to its card as well: that is where it goes in begin.)
  c.el.addEventListener('lostpointercapture', (ev) => { if (ev.target === c.el) end(false); }, { signal });
  box.addEventListener('scroll', () => {
    if (!drag.on) return;
    if (!drag.corner && box.scrollTop > lowest()) box.scrollTop = lowest();
    follow();
  }, { signal });
}

// how far the pointer can go to the right: at the edge of the screen it stops
const beside = (e) => (globalThis.screen && e.screenX != null ? Math.max(1, (screen.availLeft || 0) + screen.availWidth - 1 - e.screenX) : Infinity);

function move(e) {
  if (e.pointerId !== drag.pointer) return;
  Object.assign(drag, { x: e.clientX, y: e.clientY });
  if (!drag.on) {
    if (Math.hypot(drag.x - drag.x0, drag.y - drag.y0) < START) return;
    begin();
  }
  follow();
}

function begin() {
  const { c, corner } = drag;
  drag.on = true;
  drag.back = snapshot();
  drag.was = corner ? sizeOf(c.i) : placeOf(c.i);
  drag.from = c.tile;
  hold(true);
  try { c.el.setPointerCapture(drag.pointer); } catch { /* it has just been let go */ }
  grid.classList.add(corner ? 'is-sizing' : 'is-moving');
  if (corner) {
    goFree();
    c.el.classList.add('is-sized');
    drag.tag = h('span', { class: 'sizes', 'aria-hidden': 'true' }, SIZES.map((size) => h('b', { text: T.size[size] })));
    c.el.append(drag.tag);
    renderGrid();
    showCells();
    return;
  }
  const at = grid.getBoundingClientRect();
  // where it was taken: from its left side, and from its lower one, because the name is there at every size
  drag.left = drag.x0 - at.left - drag.from.x;
  drag.below = drag.from.y + drag.from.h - (drag.y0 - at.top);
  drag.top = box.scrollTop;
  c.floating = true;
  c.el.classList.add('is-dragged');
  // By the clock, not by the frame: screens differ. A name that is taken near an edge does not scroll before the pointer goes
  // nearer to it, or has been away from it.
  const taken = nearEdge(drag.y0);
  const mine = drag;
  let last = 0;
  let part = 0;
  const scroll = (now) => {
    if (drag !== mine) return;
    const near = nearEdge(drag.y);
    if (!near) drag.free = true;
    const ms = last ? Math.min(50, now - last) : 0;
    last = now;
    if (near && (drag.free || near * taken <= 0 || Math.abs(near) > Math.abs(taken) + START)) {
      part += (Math.max(-EDGE, Math.min(EDGE, near)) / EDGE) * SCROLL * ms;
      const px = Math.trunc(part);
      part -= px;
      if (px) box.scrollTop = Math.min(lowest(), box.scrollTop + px);
    }
    requestAnimationFrame(scroll);
  };
  requestAnimationFrame(scroll);
}

// how far y is inside the strip along the upper (negative) or the lower edge of the desk; 0 between them
function nearEdge(y) {
  const { top, bottom } = box.getBoundingClientRect();
  return y < top + EDGE ? y - top - EDGE : y > bottom - EDGE ? y - bottom + EDGE : 0;
}

// how far down the desk goes. What it can scroll says more: the card that is dragged makes it higher wherever it is
function lowest() {
  const { paddingTop, paddingBottom } = getComputedStyle(box);
  return Math.max(0, parseFloat(paddingTop) + layoutNow().total + parseFloat(paddingBottom) - box.clientHeight);
}

function follow() {
  if (!drag.c.el.isConnected || document.querySelector('dialog[open]')) return void end(false);
  if (drag.corner) size();
  else place();
}

// the corner: how many columns and rows the user wants, and the size that is next to it
function size() {
  const { i, from, x, x0, y, y0, tag, spare } = drag;
  const { w, u } = layoutNow();
  // the last columns have less room beside them than the way to the largest size: there it is a shorter one
  const need = 2.6 * (w + GAP) - GAP - from.w;
  const right = (x - x0) * (x > x0 && spare < need ? need / spare : 1);
  const cols = (from.w + right + GAP) / (w + GAP);
  const rows = (from.h + y - y0 + GAP) / (u + GAP);
  const next = cols > 2.5 ? 'X' : cols > 1.5 ? 'L' : rows < 1.5 ? 'S' : 'M';
  if (next !== sizeOf(i)) {
    desk.sizes[i] = next;
    renderGrid();
    showCells();
  }
  // at the corner, or where that is out of sight at the lower edge of the desk
  const { tile } = drag.c;
  tag.style.bottom = Math.max(24, tile.y + tile.h - box.scrollTop - box.clientHeight + 24).toFixed(0) + 'px';
  [...tag.children].forEach((b, k) => b.classList.toggle('is-on', SIZES[k] === next));
}

// The name: the card goes with the pointer, and its place is the one that lies nearest to it. Where it would lie at each place
// does not depend on where it is now, so the same spot always gives the same order, whatever the sizes are.
function place() {
  const { c, i, left, below, was } = drag;
  const at = grid.getBoundingClientRect();
  const x = drag.x - at.left;
  const y = drag.y - at.top;
  const far = (q) => Math.hypot(Math.max(q.x - x, 0, x - q.x - q.w), Math.max(q.y - y, 0, y - q.y - q.h));
  const to = placesFor(i).map(far);
  const now = placeOf(i) - 1;
  // over where it was taken from: back to that. Else where it is, while the pointer is there
  const next = to[was - 1] === 0 ? was - 1 : to[now] === 0 ? now : to.indexOf(Math.min(...to));
  if (next !== now && (next === was - 1 || to[next] < to[now] - NEARER)) {
    moveTo(i, next);
    renderGrid();
  }
  c.el.style.left = (x - Math.min(left, c.tile.w - 20)).toFixed(1) + 'px';
  c.el.style.top = (y - c.tile.h + below).toFixed(1) + 'px';
}

function end(keepIt) {
  const { c, i, corner, on, was, back, tag, top, ac } = drag;
  ac.abort();
  drag = null;
  if (!on) return;
  hold(false);
  grid.classList.remove('is-sizing', 'is-moving');
  cells.classList.remove('is-on');
  tag?.remove();
  c.el.classList.remove('is-sized', 'is-dragged');
  if (c.floating) {
    c.floating = false;
    c.el.at = ''; // it is not where its place is
  }
  const changed = (corner ? sizeOf(i) : placeOf(i)) !== was;
  if (keepIt) noClick(true);
  if (keepIt && changed && c.el.isConnected) {
    done(corner ? T.layout.sized(nameOf(i), T.size[sizeOf(i)]) : T.layout.moved(nameOf(i), placeOf(i)), back);
    if (corner) reveal(i);
    return;
  }
  back();
  renderGrid();
  if (!corner) box.scrollTop = top;
}

// The click that comes with letting go is not meant for what lies under the pointer. After Escape the button is still down:
// then it is the next one.
function noClick(up = false) {
  const ac = new AbortController();
  const over = () => setTimeout(() => ac.abort(), 0);
  addEventListener('click', (e) => { e.preventDefault(); e.stopPropagation(); }, { capture: true, signal: ac.signal });
  addEventListener('pointerdown', () => ac.abort(), { capture: true, signal: ac.signal });
  if (up) over();
  else addEventListener('pointerup', over, { capture: true, signal: ac.signal });
}

// the cells of the desk, while a corner is dragged
function showCells() {
  const { C, R, w, u } = layoutNow();
  const rows = Math.max(R, Math.floor((box.clientHeight + GAP) / (u + GAP)));
  cells.replaceChildren(...Array.from({ length: rows * C }, (_, k) => {
    const cell = h('i');
    Object.assign(cell.style, { left: (k % C) * (w + GAP) + 'px', top: Math.floor(k / C) * (u + GAP) + 'px', width: w + 'px', height: u + 'px' });
    return cell;
  }));
  cells.classList.add('is-on');
}
