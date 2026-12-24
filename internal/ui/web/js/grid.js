// Where the cards lie: pure arithmetic, no DOM. The desk is cut into columns of one width and rows of one height, and a card
// has one of four sizes, a fixed number of cells each. There is no size in between.
//
//   S 1 x 1    M 1 x 2    L 2 x 3    X 3 x 4 (3 x 5 with the row of apps)        columns x rows
//
//  - A column is about 285 wide (250 to 320, the user's choice), so the width of the window says how many there are.
//  - A row is half of an M card, so whatever is mixed lines up on all four sides.
//  - The pictures of M and L are whole 16:9 ones and the rest of the height is the bar below. An X card of four rows is a
//    little short of that: its picture is shown whole, with a strip of ground on both sides.
//  - When the cards are a little higher than the window the rows give way until they fit. More than that scrolls: nothing is
//    made smaller and nothing is hidden.
//  - autoLayout picks the sizes itself, so that everything is on one page: the same columns, with a first part that may be
//    larger (a row of large ones, or one large card with a stack beside it).

export const GAP = 14;
export const BAR = 58; // the bar of a wide card: the name and the buttons in one row
export const FOOT = 98; // below the picture of a narrow one: the name, the settings and a row of buttons
const BAR_MIN = 50; // the least they need
const FOOT_MIN = 94;
export const WIDE = 400; // from here on a card is a wide one
export const SIZES = ['S', 'M', 'L', 'X'];
const PIC = 9 / 16;
const COLS = { S: 1, M: 1, L: 2, X: 3 };
const ROWS = { S: 1, M: 2, L: 3, X: 4 };
const DECK = 112; // the row of apps at its highest and at its lowest
const DECK0 = 44;
const COLUMN_MAX = 336; // wider, and an L card has no room for its bar

const foot = (w) => (w >= WIDE ? BAR : FOOT);
const footMin = (w) => (w >= WIDE ? BAR_MIN : FOOT_MIN);
const colWidth = (W, C) => (W - (C - 1) * GAP) / C;
const rowUnit = (w) => (w * PIC + foot(w) - GAP) / 2;

// how many columns the desk has at the width W
export function colsFor(W, base = 285) {
  let C = Math.max(1, Math.round((W + GAP) / (base + GAP)));
  while (colWidth(W, C) > COLUMN_MAX) C++;
  return C;
}

// how many cells a card takes when there are C columns
export function span(size, C, deck = false) {
  const cols = Math.min(COLS[size], C);
  if (size === 'S') return { cols, rows: 1 };
  return { cols, rows: cols < COLS[size] ? cols + 1 : ROWS[size] + (size === 'X' && deck ? 1 : 0) };
}

// From top to bottom and from left to right, each card in the first place with room for it: a small one that comes later
// fills a gap an earlier one left.
function pack(ids, sizes, C, deck) {
  const taken = [];
  const out = [];
  const free = (r, c, s) => {
    for (let y = r; y < r + s.rows; y++) for (let x = c; x < c + s.cols; x++) if (taken[y]?.[x]) return false;
    return true;
  };
  let R = 0;
  for (const id of ids) {
    const size = sizes[id] || 'M';
    const s = span(size, C, deck);
    let r = 0;
    let c = 0;
    for (;; r++) {
      for (c = 0; c + s.cols <= C; c++) if (free(r, c, s)) break;
      if (c + s.cols <= C) break;
    }
    for (let y = r; y < r + s.rows; y++) {
      taken[y] ||= [];
      for (let x = c; x < c + s.cols; x++) taken[y][x] = true;
    }
    R = Math.max(R, r + s.rows);
    out.push({ id, size, r, c, ...s });
  }
  return { out, R };
}

// layout: the cards at the sizes given (M when none is). The answer: {tiles: [{id, size, x, y, w, h, bar (a wide one), foot (how
// high what is below the picture is), deck (the row of apps, 0 without one)}], total (the height of all), scroll, C, R, w, u
// (the width of a column, the height of a row)}. deck: X cards have the row of apps.
export function layout(ids, sizes, W, H, base = 285, { deck = false } = {}) {
  const C = colsFor(W, base);
  const w = colWidth(W, C);
  const { out, R } = pack(ids, sizes, C, deck);
  const u0 = rowUnit(w);
  const width = (o) => o.cols * w + (o.cols - 1) * GAP;
  const height = (o, u) => o.rows * u + (o.rows - 1) * GAP;
  const wide = (o) => o.size !== 'S' && width(o) >= WIDE;
  // the rows may give way as long as the pictures stay whole and what is below them has room for the buttons
  const exact = (H - (R - 1) * GAP) / R;
  const whole = (o) => {
    if (o.size === 'S') return exact >= u0 * 0.95;
    const pic = width(o) * PIC;
    return height(o, exact) - pic >= footMin(width(o)) || (!deck && o.cols === 3 && height(o, exact) - BAR >= pic * 0.92);
  };
  const u = R && exact < u0 && out.every(whole) ? exact : u0;
  const tiles = out.map((o) => {
    const tw = width(o);
    const th = height(o, u);
    const rest = th - tw * PIC;
    const bar = wide(o);
    const apps = deck && bar && rest - BAR >= DECK0 ? rest - BAR : 0;
    return { id: o.id, size: o.size, x: o.c * (w + GAP), y: o.r * (u + GAP), w: tw, h: th, bar, deck: apps, foot: o.size === 'S' ? th : rest - apps };
  });
  // an X card of four rows: the bar keeps its height and the picture has what is left
  for (const t of tiles) if (t.foot < footMin(t.w)) t.foot = BAR;
  const total = R ? R * u + (R - 1) * GAP : 0;
  return { tiles, total, scroll: total > H + 1, C, R, w, u };
}

// ---- everything on one page

const picture = (t) => { const w = Math.min(t.w, (t.h - t.foot - t.deck) / PIC); return w * w * PIC; };
const area = (tiles) => tiles.reduce((sum, t) => sum + (t.size === 'S' ? 0 : picture(t)), 0);

// The answer is that of layout, with sizes and base: what the user has in hand when he starts to change it, as near to what
// is on the screen as the four sizes are.
export function autoLayout(ids, W, H, { deck = false } = {}) {
  const n = ids.length;
  let best = null;
  if (n === 1) { // one alone: as large as it goes, in the middle
    const h = Math.min(H, W * PIC + BAR);
    const w = Math.max(Math.min(420, W), Math.min(W, (h - BAR) / PIC));
    best = { tiles: [{ id: ids[0], size: 'M', x: (W - w) / 2, y: 0, w, h: Math.max(h, 190), bar: w >= WIDE, deck: 0, foot: foot(w) }], total: Math.max(h, 190), C: 1, R: 1, w, u: rowUnit(w) };
    best.scroll = best.total > H + 1;
  } else {
    for (let C = 1; C <= 7; C++) {
      if (C > 1 && colWidth(W, C) < 190) break;
      const heads = [{ k: 'none' }];
      for (const m of [1, 2]) if (m < C && m <= n) heads.push({ k: 'row', m });
      for (let s = 2; s < C; s++) for (let r = 1; r <= 3; r++) if (1 + (C - s) * r <= n) heads.push({ k: 'hero', s, r });
      for (const head of heads) {
        const g = build(ids, head, C, W, H, deck);
        if (g && (!best || g.score > best.score)) best = g;
      }
    }
    // one page is worth smaller cards, up to a point: past it they keep the usual width and the desk scrolls
    const usual = layout(ids, {}, W, H, 285, { deck });
    if (!best || area(best.tiles) <= area(usual.tiles) * Math.min(1, H / usual.total) * 0.6) best = usual;
  }
  const base = Math.round(Math.max(250, Math.min(320, best.w)));
  const column = colWidth(W, colsFor(W, base)) + GAP;
  const sizes = {};
  for (const t of best.tiles) {
    const cols = (t.w + GAP) / column;
    t.size = sizes[t.id] = cols > 2.5 ? 'X' : cols > 1.5 ? 'L' : 'M';
  }
  return { ...best, sizes, base };
}

// One way to do it: C columns, and a first part. none: all alike; row: m large ones side by side; hero: one large card over s
// columns, and beside it stacks of r. null when it does not fit.
function build(ids, head, C, W, H, deck) {
  const n = ids.length;
  const w = colWidth(W, C);
  const barM = w >= WIDE;
  const pic = w * PIC;
  const usual = pic + foot(w);
  const lowest = pic + footMin(w);
  const used = head.k === 'row' ? head.m : head.k === 'hero' ? 1 + (C - head.s) * head.r : 0;
  const left = n - used;
  const rows = Math.ceil(left / C);
  const gaps = Math.max(0, rows - 1) * GAP + (rows && used ? GAP : 0);
  const bw = head.k === 'row' ? colWidth(W, head.m) : head.k === 'hero' ? head.s * w + (head.s - 1) * GAP : 0;
  const bigPic = bw * PIC;
  const side = (h) => (h - (head.r - 1) * GAP) / head.r;
  let top = 0;
  let apps = 0;
  if (used) {
    top = bigPic + foot(bw);
    if (head.k === 'hero' && deck) {
      const spare = head.r * usual + (head.r - 1) * GAP - top;
      if (bw >= WIDE && spare >= 30) {
        apps = Math.min(DECK, Math.max(DECK0, spare));
        top += apps;
      }
    }
  }
  // Too high: first the plain cards give way, then the row of apps, last the bar of the large ones. The pictures never do.
  let m = rows ? Math.min(usual, Math.max(lowest, (H - top - gaps) / rows)) : 0;
  let over = top + gaps + rows * m - H;
  const give = (d) => { top -= d; over -= d; };
  if (over > 0 && apps) {
    const d = apps - over >= DECK0 ? over : apps;
    apps -= d;
    give(d);
  }
  if (over > 0 && used) give(Math.min(over, foot(bw) - footMin(bw)));
  if (over > 1) return null;
  if (head.k === 'hero') {
    // the stack beside the large card is as high as that one: what is below its pictures takes up a small difference
    const rest = side(top) - pic;
    if (rest < footMin(w) || rest > foot(w) + 20) return null;
  }
  const spare = H - top - gaps - rows * m;
  if (deck && spare >= DECK0 + 8 && ((head.k === 'none' && rows === 1 && barM) || (head.k === 'row' && bw >= WIDE))) {
    apps = Math.min(DECK, spare);
    if (head.k === 'none') m += apps; else top += apps;
  }
  const tiles = ids.map((id, i) => {
    const big = i < (head.k === 'row' ? head.m : head.k === 'hero' ? 1 : 0);
    const tile = (x, y, tw, th, d) => {
      const bar = tw >= WIDE;
      return { id, size: 'M', x, y, w: tw, h: th, bar, deck: d, foot: th - tw * PIC - d };
    };
    if (big) return tile(i * (bw + GAP), 0, bw, top, apps);
    if (i < used) {
      const j = i - 1;
      const across = C - head.s;
      return tile((head.s + (j % across)) * (w + GAP), Math.floor(j / across) * (side(top) + GAP), w, side(top), 0);
    }
    const j = i - used;
    return tile((j % C) * (w + GAP), (used ? top + GAP : 0) + Math.floor(j / C) * (m + GAP), w, m, head.k === 'none' ? apps : 0);
  });
  const total = top + gaps + rows * m;
  const hole = rows * C - left;
  const score = area(tiles) * (0.55 + 0.45 * Math.min(1, total / H)) * (apps ? 1.08 : 1) * (1 - (0.03 * hole) / C);
  return { tiles, total, scroll: false, C, w, u: (usual - GAP) / 2, score };
}

// the list: one row for each
export function listLayout(ids, W) {
  const h = 62;
  const gap = 8;
  return { tiles: ids.map((id, i) => ({ id, size: 'R', x: 0, y: i * (h + gap), w: W, h, bar: false, deck: 0, foot: h })), total: Math.max(0, ids.length * (h + gap) - gap) };
}

// ---- one of them large: it has the main part of the desk, and the others are small pictures beside it, in one to three
// columns, or in rows below it where the desk is higher than it is wide.
const STRIP = 10; // between the small ones
const NAME = 26; // below their pictures
const STRIP_MIN = 96;
const STRIP_MAX = 260;
const SHARE = 0.24; // no more of the width than this, unless the large one cannot use it
const ROOM = 620; // the bar of the large one needs this much: a picture that is higher than wide has ground beside it

// focusLayout: the answer of layout, the large one first (size F), then the others (size T). ratio: the width of its picture
// to its height.
export function focusLayout(ids, id, W, H, ratio = 1 / PIC) {
  const rest = ids.filter((x) => x !== id);
  const n = rest.length;
  // the large one in a room of w x h: its picture is as large as it goes there
  const main = (w, h) => {
    const pic = Math.max(0, Math.min(h - BAR, w / ratio));
    return { w: Math.max(pic * ratio, Math.min(w, ROOM)), h: pic + BAR, area: pic * pic * ratio };
  };
  const answer = (m, x, y, sw, cols, left) => {
    const sh = sw * PIC + NAME;
    const tiles = [{ id, size: 'F', x: left, y: 0, w: m.w, h: m.h, bar: true, deck: 0, foot: BAR },
      ...rest.map((q, i) => ({ id: q, size: 'T', x: x + (i % cols) * (sw + STRIP), y: y + Math.floor(i / cols) * (sh + STRIP), w: sw, h: sh, bar: false, deck: 0, foot: NAME }))];
    const total = Math.max(H, ...tiles.map((t) => t.y + t.h));
    return { tiles, total, scroll: total > H + 1 };
  };
  if (!n) {
    const m = main(W, H);
    return answer(m, 0, 0, STRIP_MIN, 1, (W - m.w) / 2);
  }

  let best = null;
  for (let cols = 1; cols <= Math.min(3, n); cols++) {
    const rows = Math.ceil(n / cols);
    const gaps = (cols - 1) * STRIP + GAP;
    // the small ones are together no higher than the large one, which is the lower the wider they are: it settles
    const most = Math.min(200, (W * SHARE) / cols);
    let sw = most;
    let m;
    for (let k = 0; k < 24; k++) {
      m = main(W - cols * sw - gaps, H);
      sw = Math.max(STRIP_MIN, Math.min(most, ((m.h - (rows - 1) * STRIP) / rows - NAME) / PIC));
    }
    m = main(W - cols * sw - gaps, H);
    if (m.w <= 0 || rows * (sw * PIC + NAME) + (rows - 1) * STRIP > m.h + 0.5) continue;
    // where the height was the limit there is width left: the small ones take it
    sw = Math.max(sw, Math.min(STRIP_MAX, (W - m.w - gaps) / cols, ((m.h - (rows - 1) * STRIP) / rows - NAME) / PIC));
    const score = m.area + 0.25 * n * sw * sw * PIC;
    if (!best || score > best.score) best = { m, sw, cols, gaps, score };
  }

  let below = null;
  for (let rows = 1; rows <= n; rows++) {
    const cols = Math.ceil(n / rows);
    const sw = Math.min(172, (W - (cols - 1) * STRIP) / cols);
    if (sw < Math.min(STRIP_MIN, W)) continue;
    const high = rows * (sw * PIC + NAME) + (rows - 1) * STRIP;
    const m = main(W, H - high - GAP);
    if (!below || m.area > below.m.area) below = { m, sw, cols };
  }
  if (!best || below.m.area > best.m.area * 1.15) {
    let { m } = below;
    if (m.h < BAR + 120) m = main(W, Math.max(H, BAR + 120)); // there is no room for all of it: the desk scrolls
    return answer(m, (W - below.cols * below.sw - (below.cols - 1) * STRIP) / 2, m.h + GAP, below.sw, below.cols, (W - m.w) / 2);
  }
  const { m, sw, cols, gaps } = best;
  // a little that nobody needs is ground beside the picture, so that both edges stay in line; more than that is left free on
  // both sides
  const spare = Math.max(0, W - m.w - gaps - cols * sw);
  if (spare < m.w * 0.1) m.w += spare;
  const left = Math.max(0, W - m.w - gaps - cols * sw) / 2;
  return answer(m, left + m.w + GAP, 0, sw, cols, left);
}
