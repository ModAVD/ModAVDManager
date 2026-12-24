// How the user has the cards: the way they are arranged, their sizes and their order. No DOM; where that puts each card is
// grid.js.
//
//   auto  the sizes are found so that everything is on one page
//   free  the sizes are the user's. They are kept while another way is on and are there again when he comes back
//   list  a row for each; there is no size to choose

import { GAP, SIZES, autoLayout, layout, listLayout } from './grid.js';
import { forgetOthers, saveLayout } from './pagestate.js';

const BASE = 285;
export const DRAFT = 'draft'; // the card of an instance that is not made yet (draft.js): after the others, with no size of its own
export const desk = { mode: 'auto', base: BASE, sizes: {}, order: [] };

let ids = []; // the instances there are, in their order
let room = [1144, 646]; // the width and the height for them
let deck = false; // whether the cards can have the row of apps
let extra = []; // [DRAFT] while there is one
let auto = null; // what the automatic arrangement looks like now

// take the layout the back end has kept
export function adopt(saved) {
  desk.mode = ['free', 'list'].includes(saved.mode) ? saved.mode : 'auto';
  desk.base = saved.base >= 250 && saved.base <= 320 ? saved.base : BASE;
  desk.sizes = Object.fromEntries(Object.entries(saved.sizes || {}).filter(([, size]) => SIZES.includes(size)));
  desk.order = [...(saved.order || [])];
  ids = []; // it may be of instances that are gone by now
}

// arrange: the instances with these numbers on a desk of W x H: {tiles, total, …} of grid.js. One that has no place in the
// order comes after the others, by its number. One that is gone leaves nothing behind: a new one may get its number. The back
// end does the same when it deletes one, so nothing is saved here; and none at all is no reason either: a drive that is away for
// a moment looks like that. apps: large cards have the row of apps; draft: DRAFT is there too.
export function arrange(numbers, W, H, { apps = false, draft = false } = {}) {
  if (numbers.length && (!ids.length || ids.some((i) => !numbers.includes(i)))) {
    desk.sizes = Object.fromEntries(Object.entries(desk.sizes).filter(([i]) => numbers.includes(Number(i))));
    desk.order = desk.order.filter((i) => numbers.includes(i));
    forgetOthers(numbers);
  }
  ids = sorted(numbers);
  room = [W, H];
  deck = apps;
  extra = draft ? [DRAFT] : [];
  auto = null;
  if (draft && !ids.length) return alone();
  return desk.mode === 'auto' ? automatic() : lay(ids);
}

function lay(order) {
  const [W, H] = room;
  if (desk.mode === 'list') return below(listLayout(order, W), W);
  order = [...order, ...extra];
  return desk.mode === 'free' ? layout(order, desk.sizes, W, H, desk.base, { deck }) : autoLayout(order, W, H, { deck });
}

// The first instance of all is a card of the usual size in the middle. In the list a row is too low for the draft: it is a card
// below them.
const form = (x, y, w) => ({ id: DRAFT, size: 'M', x, y, w, h: 232, bar: false, deck: 0, foot: 98 });
function alone() {
  const [W, H] = room;
  const w = Math.min(W, 380);
  const tile = form((W - w) / 2, Math.max(0, (H - 232) * 0.42), w);
  const total = tile.y + tile.h;
  return { tiles: [tile], total, scroll: total > H + 1, C: 1, R: 1, w, u: tile.h };
}
function below(rows, W) {
  if (!extra.length) return rows;
  const tile = form(0, rows.total + GAP, Math.min(W, 380));
  return { ...rows, tiles: [...rows.tiles, tile], total: tile.y + tile.h };
}

// placesFor: where i would lie at each place among the others. Nothing is changed. It is asked at every move of the pointer,
// and the answer is the same until something else changes.
let asked = { key: '', places: [] };
export function placesFor(i) {
  const rest = ids.filter((x) => x !== i);
  const key = JSON.stringify([i, rest, room, desk.mode, desk.base, desk.sizes, deck, extra]);
  if (key !== asked.key) asked = { key, places: ids.map((_, k) => lay(rest.toSpliced(k, 0, i)).tiles.find((x) => x.id === i)) };
  return asked.places;
}

// forget an instance that has been deleted here: a new one may get its number
export function forget(i) {
  delete desk.sizes[i];
  desk.order = desk.order.filter((x) => x !== i);
  ids = ids.filter((x) => x !== i);
  forgetOthers(ids);
}

const automatic = () => (auto ||= autoLayout([...ids, ...extra], ...room, { deck }));

export function sorted(numbers) {
  const placed = desk.order.filter((i) => numbers.includes(i));
  return [...placed, ...numbers.filter((i) => !placed.includes(i)).sort((a, b) => a - b)];
}

// the size of a card now; '' in the list
export const sizeOf = (i) => (desk.mode === 'list' ? '' : (desk.mode === 'free' ? desk.sizes : automatic().sizes)[i] || 'M');
// the size all of them have, '' when they differ
export const commonSize = () => (desk.mode === 'free' && ids.length && ids.every((i) => sizeOf(i) === sizeOf(ids[0])) ? sizeOf(ids[0]) : '');
export const placeOf = (i) => ids.indexOf(i) + 1;

export const keep = () => saveLayout({ mode: desk.mode, base: desk.base, sizes: { ...desk.sizes }, order: [...desk.order] });

// from here on the sizes are the user's: from the automatic arrangement he goes on with what he sees
export function goFree() {
  if (desk.mode === 'auto') Object.assign(desk, { sizes: { ...automatic().sizes }, base: automatic().base });
  delete desk.sizes[DRAFT];
  desk.mode = 'free';
}

// the three entries of the menu: the sizes the user has made come back
export function setMode(mode) {
  if (mode === 'free' && !Object.keys(desk.sizes).length) {
    desk.mode = 'auto';
    goFree();
  } else desk.mode = mode;
}

export function setSize(i, size) {
  goFree();
  desk.sizes[i] = size;
}

export function setAll(size) {
  Object.assign(desk, { mode: 'free', base: BASE, sizes: Object.fromEntries(ids.map((i) => [i, size])) });
}

// i goes to the place at (0 is the first), and the others make room for it
export function moveTo(i, at) {
  desk.order = ids = ids.filter((x) => x !== i).toSpliced(at, 0, i);
}

// snapshot: a function that puts everything back as it is now. An instance made meanwhile stays, at the end.
export function snapshot() {
  const was = { mode: desk.mode, base: desk.base, sizes: { ...desk.sizes }, order: [...desk.order] };
  const shown = [...ids];
  return () => {
    const late = ids.some((i) => !shown.includes(i));
    Object.assign(desk, { ...was, sizes: { ...was.sizes }, order: late ? shown : [...was.order] });
  };
}
