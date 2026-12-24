// The cards of the first page: how large each one is, in which order, and where that puts them. Kept in this phone's
// browser only.

export const SIZES = ['S', 'M', 'L'];
const GAP = 12;

const BAR = 58; // the one row under a large picture
const STRIP = 45; // the two buttons of a smaller card
const META = 54; // its name and state

// place: list of {index}, sizes by index, W the width in px, lines(card, width) how many lines its name takes. A large card
// takes two columns; a medium one takes one; a small one has words only, and two of them are stacked beside a higher one.
// A later card that fits fills the room an earlier row leaves. The answer: {tiles: [{index, size, x, y, w, h}], total
// (the height), waste (px² that cards were stretched over)}.
export function place(list, sizes, W, lines = () => 1) {
  const columns = Math.max(2, Math.floor((W + GAP) / (180 + GAP)));
  const one = (W - (columns - 1) * GAP) / columns;
  const two = one * 2 + GAP;
  const sizeOf = (c) => sizes[c.index] || 'M';
  const own = (c, s) => (s === 'L' ? (two * 9) / 16 + BAR : s === 'M' ? (one * 9) / 16 + META + STRIP : 47 + 21 * lines(c, one - 42) + STRIP);
  const rest = [...list];
  const tiles = [];
  let y = 0;
  let used = 0;
  while (rest.length) {
    const row = [];
    let taken = 0;
    for (;;) {
      const last = row[row.length - 1];
      const stack = last?.size === 'S' && last.cards.length < 2 && row.some((slot) => slot.size !== 'S');
      const i = rest.findIndex((c) => (sizeOf(c) === 'S' && stack) || taken + (sizeOf(c) === 'L' ? 2 : 1) <= columns);
      if (i < 0) break;
      const [c] = rest.splice(i, 1);
      const size = sizeOf(c);
      if (size === 'S' && stack) { last.cards.push(c); continue; }
      row.push({ size, column: taken, cards: [c] });
      taken += size === 'L' ? 2 : 1;
    }
    const need = (slot) => slot.cards.reduce((sum, c) => sum + own(c, slot.size) + GAP, -GAP);
    const height = Math.max(...row.map(need));
    for (const slot of row) {
      const w = slot.size === 'L' ? two : one;
      const more = (height - need(slot)) / slot.cards.length;
      used += need(slot) * w;
      let top = y;
      for (const c of slot.cards) {
        const h = own(c, slot.size) + more;
        tiles.push({ index: c.index, size: slot.size, x: slot.column * (one + GAP), y: top, w, h });
        top += h + GAP;
      }
    }
    y += height + GAP;
  }
  const total = Math.max(0, y - GAP);
  return { tiles, total, waste: total * W - used };
}

// the states in which there is a picture, or was a moment ago
export const RUNNING = new Set(['on', 'grace', 'stop']);
const live = (c) => RUNNING.has(c.state);
const rising = (c) => c.state === 'boot' || c.state === 'create';

// orderOf: what runs first, then what is starting, then the rest, each as the computer lists them
export const orderOf = (list) => [...list].sort((a, b) => rank(a) - rank(b)).map((c) => c.index);
const rank = (c) => (live(c) ? 0 : rising(c) ? 1 : 2);

// autoSizes: running ones as wide as the page, the others in words; room (px), when given, is a height everything should
// fit into, and then the largest sizes that do are taken.
export function autoSizes(list, W, lines, room = 0) {
  const all = (f) => Object.fromEntries(list.map((c) => [c.index, f(c)]));
  const running = list.filter(live);
  let best = null;
  if (room) {
    for (const b of ['M', 'S']) {
      for (let n = running.length; n >= 0 && !best; n--) {
        const sizes = all((c) => (live(c) ? (running.indexOf(c) < n ? 'L' : 'M') : rising(c) ? b : 'S'));
        if (place(list, sizes, W, lines).total <= room) best = sizes;
      }
    }
    best ||= all(() => 'S');
  } else {
    let least = Infinity;
    ['M', 'L', 'S'].forEach((b, i) => { // the size of those starting: the one that leaves the fewest holes
      const sizes = all((c) => (live(c) ? 'L' : rising(c) ? b : 'S'));
      const waste = place(list, sizes, W, lines).waste + i * 3000;
      if (waste < least) { least = waste; best = sizes; }
    });
  }
  // a small card alone beside a high one would be stretched to its height: then it may as well show a picture
  for (const t of place(list, best, W, lines).tiles) if (t.size === 'S' && t.h > 150) best[t.index] = 'M';
  return best;
}

// ---- what the user chose: {mode, order, sizes}. auto: running ones large (the default); fit: all on one page;
// free: as placed by hand.

const KEY = 'modavd.phone.layout';
export const DEFAULT = { mode: 'auto', order: null, sizes: {} };

// readLayout never fails: a browser may refuse to store (private windows), and what is stored may be anything
export function readLayout(store) {
  let v;
  try { v = JSON.parse(store.getItem(KEY)); } catch { /* the default */ }
  if (!v || typeof v !== 'object') return { ...DEFAULT };
  const mode = ['auto', 'fit', 'free'].includes(v.mode) ? v.mode : 'auto';
  if (mode !== 'free') return { mode, order: null, sizes: {} };
  const order = Array.isArray(v.order) ? [...new Set(v.order.filter((i) => Number.isInteger(i) && i >= 0))] : [];
  const sizes = Object.fromEntries(Object.entries(v.sizes && typeof v.sizes === 'object' ? v.sizes : {}).filter(([i, s]) => /^\d+$/.test(i) && SIZES.includes(s)));
  return { mode, order, sizes };
}

export function writeLayout(store, { mode, order, sizes }) {
  try { store.setItem(KEY, JSON.stringify(mode === 'free' ? { mode, order, sizes } : { mode })); } catch { /* not kept */ }
}

// arranged: the instances in the user's order; one that is new since goes to the end, one that is gone is left out
export function arranged(list, order) {
  const at = new Map(order.map((index, i) => [index, i]));
  return [...list].sort((a, b) => (at.get(a.index) ?? 1e6) - (at.get(b.index) ?? 1e6));
}
