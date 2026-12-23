// node --test scripts/test_grid.mjs: where the cards lie (js/grid.js) and how the user has them (js/desk.js), numbers only.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import { BAR, GAP, SIZES, autoLayout, colsFor, focusLayout, layout, listLayout, span } from '../internal/ui/web/js/grid.js';
import { adopt, arrange, commonSize, desk, goFree, moveTo, placeOf, setAll, setMode, setSize, sizeOf, snapshot } from '../internal/ui/web/js/desk.js';

// the room the cards have in a window: 36 less in width, and the two rows on top and the padding less in height
const WINDOWS = [[900, 560], [1180, 760], [1440, 900], [1920, 1080]].map(([w, h]) => [w - 36, h - 114]);
const ids = (n) => Array.from({ length: n }, (_, i) => i);
const near = (a, b, by = 0.01) => Math.abs(a - b) <= by;
const ratio = (t) => t.w / (t.h - t.foot - t.deck);

function sound({ tiles, total }, W, what) {
  for (const [k, a] of tiles.entries()) {
    assert.ok(a.x >= -0.01 && a.y >= -0.01 && a.x + a.w <= W + 0.01 && a.y + a.h <= total + 0.01, `${what}: ${a.id} is inside`);
    for (const b of tiles.slice(k + 1)) assert.ok(a.x + a.w <= b.x + 0.01 || b.x + b.w <= a.x + 0.01 || a.y + a.h <= b.y + 0.01 || b.y + b.h <= a.y + 0.01, `${what}: ${a.id} and ${b.id} apart`);
  }
}

test('a size takes a fixed number of cells; with fewer columns the large ones come down to what fits', () => {
  assert.deepEqual(SIZES.map((s) => span(s, 5)), [{ cols: 1, rows: 1 }, { cols: 1, rows: 2 }, { cols: 2, rows: 3 }, { cols: 3, rows: 4 }]);
  assert.deepEqual(span('X', 5, true), { cols: 3, rows: 5 }, 'with the row of apps');
  assert.deepEqual(SIZES.map((s) => span(s, 2)), [{ cols: 1, rows: 1 }, { cols: 1, rows: 2 }, { cols: 2, rows: 3 }, { cols: 2, rows: 3 }]);
  assert.deepEqual(SIZES.map((s) => span(s, 1)), [{ cols: 1, rows: 1 }, { cols: 1, rows: 2 }, { cols: 1, rows: 2 }, { cols: 1, rows: 2 }]);
  for (const [W, C] of [[250, 1], [560, 2], [864, 3], [1144, 4], [1404, 5], [1884, 6]]) assert.equal(colsFor(W), C, String(W));
  for (let W = 240; W < 2600; W += 7) for (const base of [250, 285, 320]) assert.ok((W + GAP) / colsFor(W, base) - GAP <= 336.01, `${W}, ${base}: no column wider than an L card has a bar for`);
});

test('any mixture: nothing overlaps or leaves the desk, and what comes later fills the gaps', () => {
  let seed = 7;
  const random = () => { seed = (seed * 16807) % 2147483647; return seed / 2147483647; };
  for (const [W, H] of [...WINDOWS, [250, 600], [400, 400], [700, 500]]) {
    for (let k = 0; k < 60; k++) {
      const all = ids(1 + Math.floor(random() * 9));
      const sizes = Object.fromEntries(all.map((i) => [i, SIZES[Math.floor(random() * 4)]]));
      const g = layout(all, sizes, W, H, 250 + Math.floor(random() * 71));
      assert.deepEqual(g.tiles.map((t) => t.id), all);
      assert.equal(g.scroll, g.total > H + 1);
      sound(g, W, `${W} ${JSON.stringify(sizes)}`);
      for (const t of g.tiles) {
        if (t.size === 'S') continue;
        // the pictures of M and L are whole ones; X is shown whole with a strip at its sides, and not a wide one
        const r = ratio(t);
        if (t.size === 'X' && t.w > 2.5 * g.w) assert.ok(r >= 16 / 9 - 0.01 && r < 16 / 9 / 0.91 && t.foot >= 50, `X ${r}`);
        else assert.ok(near(r, 16 / 9), `${t.size} ${W}: ${r}`);
        assert.ok(t.foot >= (t.bar ? 50 : 94), `room for the buttons: ${t.foot}`);
      }
    }
  }
  const g = layout([0, 1, 2], { 0: 'L', 1: 'X', 2: 'S' }, 1144, 646);
  assert.deepEqual(g.tiles.map((t) => [Math.round(t.x / (g.w + GAP)), Math.round(t.y / (g.u + GAP))]), [[0, 0], [0, 3], [2, 0]]);
});

test('the rows give way when only a little is missing; more than that scrolls and nothing gets smaller', () => {
  const [W, H] = WINDOWS[1];
  const free = layout(ids(8), {}, W, 2000);
  const tight = layout(ids(8), {}, W, free.total - 6);
  assert.equal(tight.scroll, false);
  assert.ok(near(tight.total, free.total - 6));
  assert.ok(tight.tiles.every((t) => near(ratio(t), 16 / 9)));
  const far = layout(ids(8), {}, W, free.total - 60);
  assert.equal(far.scroll, true);
  assert.equal(far.total, free.total);
  assert.ok(H < 2000);
});

test('with the row of apps (step 7) an X card is a row higher and its picture is whole', () => {
  const g = layout([0], { 0: 'X' }, 1144, 2000, 285, { deck: true });
  const [t] = g.tiles;
  assert.ok(near(t.h, 5 * g.u + 4 * GAP) && t.deck > 40 && near(ratio(t), 16 / 9) && t.foot === BAR);
  assert.equal(layout([0], { 0: 'X' }, 1144, 2000).tiles[0].deck, 0);
  for (const [W, H] of WINDOWS) for (let n = 1; n < 10; n++) {
    const a = autoLayout(ids(n), W, H, { deck: true });
    sound(a, W, `apps ${W} ${n}`);
    assert.ok(a.tiles.every((x) => near(ratio(x), 16 / 9)));
    assert.ok(autoLayout(ids(n), W, H).tiles.every((x) => !x.deck));
  }
});

test('any mixture with the row of apps: nothing overlaps, and the row is there with room or not at all', () => {
  let seed = 11;
  const random = () => { seed = (seed * 16807) % 2147483647; return seed / 2147483647; };
  for (const [W, H] of [...WINDOWS, [2524, 1286], [400, 400]]) {
    for (let k = 0; k < 60; k++) {
      const all = ids(1 + Math.floor(random() * 9));
      const sizes = Object.fromEntries(all.map((i) => [i, SIZES[Math.floor(random() * 4)]]));
      const g = layout(all, sizes, W, H, 250 + Math.floor(random() * 71), { deck: true });
      sound(g, W, `apps ${W} ${JSON.stringify(sizes)}`);
      for (const t of g.tiles) {
        if (t.size === 'S') { assert.equal(t.deck, 0); continue; }
        assert.ok(near(ratio(t), 16 / 9), `${t.size} ${W}: ${ratio(t)}`);
        assert.ok(t.deck === 0 || t.deck >= 43.99, `the row ${t.deck}`);
        assert.ok(t.foot >= (t.bar ? 50 : 94) - 0.01, `room for the buttons: ${t.foot}`);
        if (t.w > 2.5 * g.w) assert.ok(t.deck > 0, 'an X card has it');
      }
    }
  }
});

test('automatic: in a low window the row of apps gives way before the pictures do', () => {
  const W = 1144;
  const row = [560, 480, 460, 440, 400].map((H) => {
    const g = autoLayout(ids(2), W, H, { deck: true });
    assert.ok(g.total <= H + 1 && g.tiles.every((t) => near(t.w, (W - GAP) / 2) && near(ratio(t), 16 / 9)), String(H));
    return Math.round(g.tiles[0].deck);
  });
  assert.deepEqual(row, [112, 104, 84, 64, 0]);
});

test('automatic: one page without a scroll bar for 1 to 9 instances, whole pictures, and cards one can still read', () => {
  for (const [W, H] of WINDOWS) {
    for (let n = 1; n <= 9; n++) {
      const g = autoLayout(ids(n), W, H);
      sound(g, W, `${W} ${n}`);
      assert.deepEqual(g.tiles.map((t) => t.id), ids(n));
      for (const t of g.tiles) {
        assert.ok(near(ratio(t), 16 / 9), `${W} ${n}: ${ratio(t)}`);
        assert.ok(t.w >= 200, `${W} ${n}: ${t.w}`);
      }
      // nine in the smallest window would be three rows: they keep their size, and the desk scrolls
      const page = !(W === WINDOWS[0][0] && n === 9);
      assert.equal(g.scroll, !page, `${W} ${n}`);
      if (page) assert.ok(g.total <= H + 1);
      assert.ok(g.base >= 250 && g.base <= 320 && Number.isInteger(g.base));
      assert.deepEqual(Object.keys(g.sizes).map(Number), ids(n));
      assert.ok(Object.values(g.sizes).every((s) => ['M', 'L', 'X'].includes(s)));
    }
  }
  const [one] = autoLayout([4], 1144, 646).tiles;
  assert.ok(near(one.x * 2 + one.w, 1144) && near(one.h, 646), 'alone: as large as it goes, in the middle');
  assert.deepEqual(autoLayout([], 1144, 646).tiles, []);
});

test('the list: a row for each', () => {
  const g = listLayout([3, 1], 864);
  assert.deepEqual(g.tiles.map((t) => [t.id, t.size, t.y, t.w, t.h]), [[3, 'R', 0, 864, 62], [1, 'R', 70, 864, 62]]);
  assert.equal(g.total, 132);
});

test('one large: whole and as large as it goes, the others beside it are 16:9; nothing overlaps or leaves the desk', () => {
  for (const [W, H] of WINDOWS) for (const shape of [16 / 9, 9 / 16]) for (let n = 1; n <= 9; n++) {
    const what = `${W} ${shape.toFixed(2)} ${n}`;
    const g = focusLayout(ids(n), n - 1, W, H, shape);
    sound(g, W, what);
    assert.deepEqual([g.total, g.scroll], [H, false], what);
    const [main, ...rest] = g.tiles;
    assert.deepEqual([main.id, main.size, main.foot, main.bar, rest.map((t) => t.id)], [n - 1, 'F', BAR, true, ids(n - 1)], what);
    assert.ok(rest.every((t) => t.size === 'T' && t.w >= 96 && near(ratio(t), 16 / 9)), what);
    // the whole picture is there, and its bar has room for what is in it; what is beside it is ground
    const pic = main.h - BAR;
    assert.ok(pic * shape <= main.w + 0.01 && main.w >= 620, `${what}: ${main.w} x ${pic}`);
    if (shape < 1) assert.ok(near(main.h, H), `${what}: as high as the desk`);
    else assert.ok(main.w <= pic * shape * 1.1 + 0.01 && pic * shape > W * 0.7, `${what}: ${pic * shape}`);
    if (n > 1) assert.ok(rest.every((t) => t.x >= main.x + main.w + GAP - 0.01), `${what}: beside it`);
    // the same room on both sides
    assert.ok(near(main.x, W - Math.max(...g.tiles.map((t) => t.x + t.w)), 0.1), what);
  }
});

test('one large on a narrow desk: the others below it, and when there is no room for all of it the desk scrolls', () => {
  const tall = focusLayout(ids(5), 0, 664, 886);
  sound(tall, 664, 'tall');
  assert.ok(near(tall.tiles[0].w, 664) && tall.tiles.slice(1).every((t) => t.y >= tall.tiles[0].h + GAP - 0.01));
  for (const [W, H] of [[464, 446], [300, 300], [464, 200], [90, 90]]) for (const shape of [16 / 9, 9 / 16]) for (let n = 1; n <= 9; n++) {
    const g = focusLayout(ids(n), 0, W, H, shape);
    sound(g, W, `${W} ${H} ${n}`);
    assert.ok(g.tiles.every((t) => t.w > 0 && t.h > 0) && g.scroll === g.total > H + 1);
  }
});

// ---- desk.js
beforeEach(() => adopt({}));
const order = (numbers) => arrange(numbers, 1144, 646).tiles.map((t) => t.id);

test('what was saved is taken over as far as it makes sense', () => {
  adopt({ mode: 'free', base: 300, sizes: { 0: 'L', 1: 'XXL' }, order: [2, 0, 1] });
  assert.deepEqual(desk, { mode: 'free', base: 300, sizes: { 0: 'L' }, order: [2, 0, 1] });
  adopt({ mode: 'grid', base: 9000 });
  assert.deepEqual(desk, { mode: 'auto', base: 285, sizes: {}, order: [] });
});

test('the order: one that has no place yet comes last, by its number; one that is gone leaves nothing behind', () => {
  assert.deepEqual(order([4, 0, 2]), [0, 2, 4]);
  adopt({ mode: 'free', order: [4, 7, 0], sizes: { 7: 'X', 4: 'S' } });
  assert.deepEqual(order([0, 1, 2, 4]), [4, 0, 1, 2]);
  assert.deepEqual([desk.order, desk.sizes], [[4, 0], { 4: 'S' }]);
  assert.deepEqual(order([0, 1, 2, 4, 7]), [4, 0, 1, 2, 7], 'a new one with the old number is a new one');
  assert.equal(sizeOf(7), 'M');
});

test('the sizes go on from what is seen, and are there again after another way of arranging them', () => {
  order(ids(5));
  const seen = ids(5).map(sizeOf);
  assert.deepEqual(seen, ['L', 'L', 'M', 'M', 'M']);
  setSize(2, 'S');
  assert.equal(desk.mode, 'free');
  assert.deepEqual(ids(5).map(sizeOf), ['L', 'L', 'S', 'M', 'M']);
  setMode('list');
  order(ids(5));
  assert.equal(sizeOf(2), '', 'the list has no sizes');
  setMode('auto');
  order(ids(5));
  assert.deepEqual(ids(5).map(sizeOf), seen);
  setMode('free');
  assert.deepEqual(ids(5).map(sizeOf), ['L', 'L', 'S', 'M', 'M']);
  // a corner dragged in the automatic arrangement starts from that one, not from the earlier sizes
  setMode('auto');
  order(ids(5));
  goFree();
  assert.deepEqual(ids(5).map(sizeOf), seen);
});

test('for the first time: from the list as well, and one alone counts as the large card it is', () => {
  setMode('list');
  order(ids(5));
  setMode('free');
  assert.deepEqual(ids(5).map(sizeOf), ['L', 'L', 'M', 'M', 'M']);
  adopt({});
  order([3]);
  assert.equal(sizeOf(3), 'X');
});

test('one size for all', () => {
  order(ids(3));
  assert.equal(commonSize(), '');
  setAll('S');
  assert.deepEqual([desk.mode, desk.base, commonSize()], ['free', 285, 'S']);
  desk.sizes[1] = 'M';
  assert.equal(commonSize(), '');
  setMode('auto');
  order(ids(8));
  assert.equal(commonSize(), '', 'all alike by itself is not the choice of the user');
});

test('a card takes the place of the one it is dragged to: before it on the way back, after it on the way on', () => {
  order(ids(5));
  moveTo(0, 2);
  assert.deepEqual([order(ids(5)), placeOf(0)], [[1, 2, 0, 3, 4], 3]);
  moveTo(4, 0);
  assert.deepEqual(order(ids(5)), [4, 1, 2, 0, 3]);
  assert.equal(desk.mode, 'auto', 'the order is that of every arrangement');
});

test('undo: the way of arranging, the sizes and the order; an instance made meanwhile stays, at the end', () => {
  order([0, 1, 4]);
  let back = snapshot();
  setSize(1, 'X');
  moveTo(4, 0);
  back();
  assert.deepEqual(desk, { mode: 'auto', base: 285, sizes: {}, order: [] });
  assert.deepEqual(order([0, 1, 4]), [0, 1, 4]);
  back = snapshot();
  moveTo(4, 0);
  order([0, 1, 2, 4]);
  back();
  assert.deepEqual(order([0, 1, 2, 4]), [0, 1, 4, 2]);
});
