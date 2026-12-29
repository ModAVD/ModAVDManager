// node --test scripts/test_layout_ui.mjs: what the user does with the cards: the 布局 menu, dragging a corner and a name, + and -
// (arrange.js), 多选 (multi.js), and 查看画面, one card large and the others small beside it (zoom.js). The real modules, on as
// much of a page as they need.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { beforeEach, test } from 'node:test';

// ---- the page. The desk is 1180 x 668 and lies under the two rows on top (96 high); a pointer event goes to the element
// it is given, with the capture and the bubble phase.
class Target {
  constructor() { Object.defineProperty(this, 'handlers', { value: [], writable: true }); }
  // handlers are not enumerable for the same reason
  addEventListener(type, fn, options = {}) {
    if (options.signal?.aborted) return;
    const x = { type, fn, capture: options === true || !!options.capture };
    this.handlers.push(x);
    options.signal?.addEventListener('abort', () => { this.handlers = this.handlers.filter((q) => q !== x); });
  }
  removeEventListener(type, fn) { this.handlers = this.handlers.filter((q) => q.type !== type || q.fn !== fn); }
}
class Text { constructor(data) { this.data = data; } get textContent() { return this.data; } }
// The tree is out of node's sight: an assertion that fails writes out all it can reach, which is the whole page again and again
// until there is no memory left. id keeps two elements different all the same.
let made = 0;
class Element extends Target {
  #kids = [];
  #parent = null;
  #card;
  get childNodes() { return this.#kids; }
  set childNodes(l) { this.#kids = l; }
  get parentNode() { return this.#parent; }
  set parentNode(n) { this.#parent = n; }
  get card() { return this.#card; }
  set card(c) { this.#card = c; }
  constructor(tag) {
    super();
    Object.assign(this, { id: ++made, tagName: tag.toUpperCase(), attrs: new Map(), dataset: {}, hidden: false, inert: false, scrollTop: 0, moves: 0 });
    this.style = {};
    this.classList = {
      contains: (c) => this.className.split(' ').includes(c), add: (...l) => l.forEach((c) => this.classList.toggle(c, true)), remove: (...l) => l.forEach((c) => this.classList.toggle(c, false)),
      toggle: (c, on = !this.classList.contains(c)) => { const l = this.className.split(' ').filter((x) => x && x !== c); this.className = (on ? [...l, c] : l).join(' '); },
    };
  }
  get className() { return this.attrs.get('class') || ''; }
  set className(v) { this.attrs.set('class', v); }
  get title() { return this.attrs.get('title') || ''; }
  set title(v) { this.attrs.set('title', v); }
  get children() { return this.childNodes.filter((n) => n instanceof Element); }
  get firstChild() { return this.childNodes[0] || null; }
  get lastChild() { return this.childNodes.at(-1) || null; }
  get nextSibling() { const l = this.parentNode?.childNodes || []; return l[l.indexOf(this) + 1] || null; }
  get parentElement() { return this.parentNode; }
  get isConnected() { return document.body.contains(this); }
  get textContent() { return this.childNodes.map((n) => n.textContent).join(''); }
  set textContent(t) { this.childNodes = t === '' ? [] : [new Text(String(t))]; }
  get value() { return this.v ?? ''; }
  set value(v) { this.v = v; }
  get disabled() { return this.hasAttribute('disabled'); }
  set innerHTML(t) { for (const [, c] of t.matchAll(/class="(\w+)"/g)) { const x = new Element('g'); x.className = c; this.append(x); } }
  hasAttribute(k) { return this.attrs.has(k); }
  getAttribute(k) { return this.attrs.get(k) ?? null; }
  setAttribute(k, v) { this.attrs.set(k, String(v)); }
  removeAttribute(k) { this.attrs.delete(k); }
  insertBefore(n, ref) {
    if (n.contains?.(document.activeElement) && n.parentNode) document.activeElement = document.body; // an element that is moved loses the focus
    if (n.parentNode) n.moves++;
    n.remove?.();
    n.parentNode = this;
    this.childNodes.splice(ref ? this.childNodes.indexOf(ref) : this.childNodes.length, 0, n);
  }
  append(...l) { for (const n of l) this.insertBefore(typeof n === 'string' ? new Text(n) : n, null); }
  before(n) { this.parentNode.insertBefore(n, this); }
  replaceChildren(...l) { for (const n of [...this.childNodes]) n.remove ? n.remove() : 0; this.childNodes = []; this.append(...l); }
  remove() { const p = this.parentNode; if (p) p.childNodes.splice(p.childNodes.indexOf(this), 1); this.parentNode = null; }
  contains(n) { for (; n; n = n.parentNode) if (n === this) return true; return false; }
  matches(q) {
    return q.split(',').some((part) => {
      const [, tag, cls, attr] = /^\s*([a-z]*)((?:\.[\w-]+)*)(?:\[([\w-]+)\])?\s*$/.exec(part);
      return (!tag || this.tagName === tag.toUpperCase()) && cls.split('.').filter(Boolean).every((c) => this.classList.contains(c)) && (!attr || this.hasAttribute(attr));
    });
  }
  closest(q) { for (let n = this; n instanceof Element; n = n.parentNode) if (n.matches(q)) return n; return null; }
  querySelectorAll(q) { return this.children.flatMap((c) => [...(c.matches(q) ? [c] : []), ...c.querySelectorAll(q)]); }
  querySelector(q) { return this.querySelectorAll(q)[0] || null; }
  focus() { document.activeElement = this; }
  blur() { if (document.activeElement === this) document.activeElement = document.body; }
  setPointerCapture(id) { this.captured = id; }
  getClientRects() { return [1]; }
  getBoundingClientRect() {
    if (this === desk) return { left: 0, top: 92, right: 1180, bottom: 760 };
    if (this === grid) return { left: 18, top: 96 - desk.scrollTop, right: 1162 };
    return { left: 700, top: 50, right: 780, bottom: 82, width: 80, height: 32 };
  }
  get offsetWidth() { return this === desk ? 1180 - beside : 288; }
  get offsetHeight() { return 200; }
  getContext() { return { putImageData() {}, setTransform() {}, drawImage() {} }; }
  get clientHeight() { return this === desk ? 668 : 200; }
  scrollTo({ top }) { this.scrollTop = top; }
}
const win = new Target();
const doc = new Target();
const store = { sent: [], refuse: {} }; // what goes to the server
let beside = 0; // the room the panel takes
const sizers = [];
const resized = () => sizers.forEach((f) => f());
let timers = [];
let frames = [];
Object.assign(globalThis, {
  window: globalThis, innerWidth: 1180, innerHeight: 760, addEventListener: win.addEventListener.bind(win), matchMedia: () => ({ matches: false }), getComputedStyle: () => ({ paddingLeft: '18px', paddingRight: '18px', paddingTop: '4px', paddingBottom: '18px', marginBottom: '0px' }),
  requestAnimationFrame: (fn) => frames.push(fn), setInterval: () => 0, IntersectionObserver: class { observe() {} unobserve() {} },
  ResizeObserver: class { constructor(fn) { sizers.push(fn); } observe() {} },
  document: Object.assign(doc, { createElement: (t) => new Element(t), createElementNS: (_, t) => new Element(t), createTextNode: (t) => new Text(t), activeElement: null, visibilityState: 'hidden', hasFocus: () => true,
    getElementById: () => new Element('input'), querySelector: (q) => document.body.querySelector(q) }),
  fetch: async (path, init) => {
    const body = init.body ? JSON.parse(init.body) : undefined;
    if (init.method !== 'GET') store.sent.push([init.method, path, body]);
    const i = Number(/instances\/(\d+)/.exec(path)?.[1] ?? -1);
    if (path.includes('/screenshot?')) return store.shot(path);
    if (path.endsWith('/input') && store.input) return store.input(i, body);
    const bad = init.method === 'DELETE' && store.refuse[i];
    const answer = bad ? { error: { code: 'busy', message: bad } } : init.method === 'POST' ? { id: 'j' + store.sent.length, index: i, kind: path.split('/').at(-1), state: 'running', created_at: '2026-01-01T00:00:00Z', progress: body?.grace ? { step: 'grace' } : null } : {};
    return { ok: !bad, status: bad ? 409 : 200, headers: { get: () => 'application/json' }, json: async () => answer };
  },
});
// a button that has just become another one takes no click for a moment, and so do the cards that have just moved and a
// question that has just come up: later
// Time stands still but for that: how fast the computer is makes no difference
const began = Date.now();
let passed = 1000;
performance.now = () => passed;
Date.now = () => began + passed;
const later = () => { passed += 1000; };
globalThis.setTimeout = (fn, ms) => { const t = { fn, ms }; timers.push(t); return t; };
globalThis.clearTimeout = (t) => { timers = timers.filter((x) => x !== t); };
const pass = () => { const due = timers; timers = []; for (const t of due) if (!(t.ms > 1000)) t.fn(); };
// the answers of the server: they wait for nothing but each other
const settle = async () => { for (let k = 0; k < 10; k++) await new Promise((r) => { setImmediate(r); }); };
const app = document.body = new Element('body');
const desk = new Element('main');
const grid = new Element('div');
const layoutBtn = new Element('button');
const pickBtn = new Element('button');
const side = new Element('aside');
side.hidden = true;
app.append(layoutBtn, pickBtn, desk, side);
desk.append(grid);

function fire(target, type, more = {}) {
  const e = { type, target, button: 0, isPrimary: true, pointerId: 1, pointerType: 'mouse', defaultPrevented: false, stopped: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; }, stopImmediatePropagation() { this.stopped = this.halted = true; }, ...more };
  const path = [];
  for (let n = target; n && n !== win; n = n.parentNode) if (n !== doc) path.push(n);
  const up = [...path, ...(target === win ? [] : [doc]), win];
  const run = (n, capture) => { if (!capture) n['on' + type]?.(e); for (const x of n.handlers.filter((q) => q.type === type && q.capture === capture)) if (!e.halted) x.fn(e); };
  for (const n of [...up].reverse()) { if (e.stopped) return e; run(n, true); }
  for (const n of up) { if (e.stopped) return e; run(n, false); }
  return e;
}

const { S } = await import('../internal/ui/web/js/store.js');
const { initUI } = await import('../internal/ui/web/js/ui.js');
const { initGrid, renderGrid, allCards, layoutNow, moreOf } = await import('../internal/ui/web/js/cards.js');
const { adopt, desk: how } = await import('../internal/ui/web/js/desk.js');
const { loadPageState } = await import('../internal/ui/web/js/pagestate.js');
const { initArrange, openLayout } = await import('../internal/ui/web/js/arrange.js');
const { initPane, openPane, closePane, updatePane, paneAt } = await import('../internal/ui/web/js/pane.js');
const { initMulti, isPicking, updateMulti, stopPicking } = await import('../internal/ui/web/js/multi.js');
const { zoomIn, zoomOut, zoomed } = await import('../internal/ui/web/js/zoom.js');
const { collect, dropReceipt } = await import('../internal/ui/web/js/notices.js');
initUI();
initGrid(grid);
initArrange(grid, () => isPicking() || zoomed() != null); // as app.js does
initPane(side, { inst: { title: 'Settings', open: () => ({ body: [new Element('button')], update() {} }) } }, ({ id }) => moreOf(id)); // before 多选, as in app.js
initMulti(pickBtn, app, grid);
layoutBtn.addEventListener('click', () => openLayout(layoutBtn));
await loadPageState(() => {});

const inst = (index, more = {}) => ({ index, name: 'mas_' + index, title: '实例 ' + index, status: 'offline', running: false, initialized: true, busy: '', config: { cpu: 6, memory_mb: 6144, fps: 60 }, ...more });
const on = (index, more = {}) => inst(index, { status: 'online', running: true, window: true, ...more });
const show = (...instances) => { S.list = { root: 'X:\\ModAVD', instances }; renderGrid(); updateMulti(); };
const card = (i) => allCards().find((c) => c.i === i);
const order = () => grid.children.map((x) => x.card.i);
const sizes = () => Object.fromEntries(layoutNow().tiles.map((t) => [t.id, t.size]));
const name = (i) => card(i).title;
const corner = (i) => card(i).el.querySelector('.card-grip');
// the middle of a card on the screen
const spot = (i) => { const t = layoutNow().tiles.find((x) => x.id === i); return { clientX: 18 + t.x + t.w / 2, clientY: 96 - desk.scrollTop + t.y + t.h / 2 }; };
const by = ({ clientX, clientY }, x, y) => ({ clientX: clientX + x, clientY: clientY + y });
const receipt = () => collect({}).find((x) => x.key.startsWith('told'));
const graceOver = () => { const due = timers.filter((t) => t.ms === 3300); timers = timers.filter((t) => t.ms !== 3300); due.forEach((t) => t.fn()); };
// assert.equal would print the whole page
const focusOn = (el, why = '') => assert.ok(document.activeElement === el, `${why} the focus is on ${document.activeElement?.tagName}.${document.activeElement?.className}`);
const undo = () => { receipt().acts.find((a) => a.text === '撤销').run(); renderGrid(); };
const saved = async () => { store.sent.length = 0; pass(); await settle(); return store.sent.find(([m]) => m === 'PUT')?.[2].layout; };
const press = (el, at, more) => fire(el, 'pointerdown', { ...at, ...more });
const moveTo = (at, more) => fire(win, 'pointermove', { ...at, ...more });
let clock = 0;
const tick = (ms = 16) => { clock += ms; frames.splice(0).forEach((f) => f(clock)); };
const letGo = (at, el = grid) => { fire(win, 'pointerup', at); return fire(el, 'click', at); };

beforeEach(() => {
  closePane();
  stopPicking();
  zoomOut();
  later();
  document.visibilityState = 'hidden';
  for (let x; (x = receipt()); ) dropReceipt(Number(x.key.slice(4)));
  Object.assign(S, { jobs: new Map(), pending: {}, check: null, conn: 'open' }); // still connecting after 4 s is all there would be to say
  Object.assign(store, { sent: [], refuse: {}, input: null });
  timers = [];
  desk.scrollTop = 0;
  document.activeElement = app;
  adopt({});
  S.list = { instances: [] };
  renderGrid();
});

// ---- 布局

test('the menu: three ways to arrange, the one that is on is marked, and a size for all of them', async () => {
  show(...[0, 1, 2, 3, 4].map((i) => inst(i)));
  const open = () => { fire(layoutBtn, 'click'); return app.querySelector('.menu'); };
  const items = (menu) => menu.querySelectorAll('button');
  let menu = open();
  assert.deepEqual(items(menu).map((b) => b.textContent), ['自动排列自动调整卡片大小', '自定义排列拖动卡片调整位置和大小', '列表每行显示一台', '小', '中', '大', '特大']);
  assert.ok(menu.textContent.includes('统一卡片大小'));
  const marked = (m) => items(m).map((b) => b.getAttribute('aria-checked') === 'true');
  assert.deepEqual(marked(menu), [true, false, false, false, false, false, false]);
  assert.ok(items(menu).every((b) => b.getAttribute('role') === 'menuitemradio'));
  assert.deepEqual([layoutBtn.getAttribute('aria-expanded'), document.activeElement], ['true', items(menu)[0]], 'the focus is on the one that is on');

  // the keyboard: up and down through all of it, left and right in the row of sizes, Escape back to the button, Tab away
  const key = (k) => fire(document.activeElement, 'keydown', { key: k });
  key('ArrowUp');
  assert.equal(document.activeElement.textContent, '特大');
  key('ArrowLeft');
  assert.equal(document.activeElement.textContent, '大');
  key('ArrowDown'); key('ArrowDown');
  assert.equal(document.activeElement, items(menu)[0]);
  assert.equal(key('ArrowRight').defaultPrevented, false);
  key('Escape');
  assert.deepEqual([app.querySelector('.menu'), document.activeElement, layoutBtn.getAttribute('aria-expanded')], [null, layoutBtn, 'false']);
  open();
  key('Tab');
  assert.equal(app.querySelector('.menu'), null);

  fire(items(open())[2], 'click');
  assert.deepEqual([how.mode, grid.classList.contains('is-list'), sizes()[0]], ['list', true, 'R']);
  assert.equal(receipt(), undefined, 'one of the three needs no word');
  fire(items(open())[3], 'click');
  assert.deepEqual([how.mode, sizes()], ['free', { 0: 'S', 1: 'S', 2: 'S', 3: 'S', 4: 'S' }]);
  assert.equal(receipt().title, '所有卡片的大小已改为「小」');
  assert.deepEqual(await saved(), { mode: 'free', base: 285, sizes: { 0: 'S', 1: 'S', 2: 'S', 3: 'S', 4: 'S' }, order: [] });
  menu = open();
  assert.deepEqual(marked(menu), [false, true, false, true, false, false, false]);
  fire(layoutBtn, 'click');
  undo();
  assert.equal(how.mode, 'list');
});

test('a small card and a row say the state in words; the picture and its size are gone', () => {
  adopt({ mode: 'free', sizes: { 1: 'S', 2: 'S', 3: 'S' } });
  show(on(0), on(1), inst(2, { status: 'starting', boot_progress: 420 }), inst(3, { status: 'create_failed' }));
  assert.deepEqual([0, 1, 2, 3].map((i) => card(i).el.dataset.size), ['M', 'S', 'S', 'S']);
  assert.deepEqual([1, 2, 3].map((i) => card(i).word.textContent), ['运行中 · 6 核 6 GB', '正在开机 42% · 6 核 6 GB', '新建未完成 · 6 核 6 GB']);
  assert.equal(card(0).word.textContent, '运行中');
  assert.deepEqual([1, 2, 3].map((i) => card(i).el.classList.contains('is-busy')), [false, true, false], 'the bar');
  assert.equal(card(2).bar.el.children.length, 3);
  assert.deepEqual([0, 1, 3].map((i) => card(i).state.getAttribute('role')), [null, null, 'button'], 'a failure leads to its task');
  const t = layoutNow().tiles[1];
  assert.deepEqual([card(1).el.style.left, card(1).el.style.width, card(1).el.style.height], [t.x, t.w, t.h].map((n) => n.toFixed(1) + 'px'));
});

test('an instance that is reported again as it was: nothing of its card is hidden, shown or sized once more', () => {
  const report = () => [on(0, { adb_address: '127.0.0.1:16384' }), inst(1), inst(2, { status: 'starting', boot_progress: 420 })];
  show(...report());
  const writes = [];
  for (const { el } of allCards()) {
    for (const x of [el, ...el.querySelectorAll('span'), ...el.querySelectorAll('div'), ...el.querySelectorAll('em'), ...el.querySelectorAll('button')]) {
      let value = x.hidden;
      Object.defineProperty(x, 'hidden', { configurable: true, get: () => value, set(v) { writes.push(`${x.tagName}.${x.className}`); value = v; } });
    }
    el.dataset = new Proxy(el.dataset, { set(o, k, v) { writes.push('data-' + k); o[k] = v; return true; } });
  }
  show(...report());
  assert.deepEqual(writes, []);
  show(on(0), inst(1), inst(2, { status: 'starting', boot_progress: 420 }));
  assert.ok(writes.length > 0, 'what is another now is written');
});

test('the elements are in the order they are seen in: a small card in a gap comes before the large one below it', () => {
  adopt({ mode: 'free', sizes: { 0: 'L', 1: 'X', 2: 'S', 3: 'S' } });
  show(inst(0), inst(1), inst(2), inst(3));
  assert.deepEqual(order(), [0, 2, 3, 1]);
  assert.deepEqual(layoutNow().tiles.map((t) => t.id), [0, 1, 2, 3], 'their own order is another matter');
});

// ---- dragging the corner

test('a corner: the cells and the four sizes are shown, the automatic arrangement goes on as the user\'s own', async () => {
  show(...[0, 1, 2, 3, 4].map((i) => inst(i)));
  assert.deepEqual(sizes(), { 0: 'L', 1: 'L', 2: 'M', 3: 'M', 4: 'M' });
  const cells = desk.children[0];
  const at = spot(3);
  press(corner(3), at);
  moveTo(by(at, 3, 3));
  assert.deepEqual([how.mode, cells.classList.contains('is-on')], ['auto', false], 'not a drag yet');
  moveTo(by(at, 290, 100));
  fire(corner(3), 'lostpointercapture'); // a finger is the corner's until the card takes it
  assert.equal(how.mode, 'free');
  assert.deepEqual(sizes(), { 0: 'L', 1: 'L', 2: 'M', 3: 'L', 4: 'M' });
  assert.ok(cells.classList.contains('is-on') && cells.children.length >= 4 * 4);
  const tag = card(3).el.querySelector('.sizes');
  assert.deepEqual(tag.children.map((b) => [b.textContent, b.classList.contains('is-on')]), [['小', false], ['中', false], ['大', true], ['特大', false]]);
  moveTo(by(at, 600, 300));
  assert.equal(sizes()[3], 'X');
  moveTo(by(at, 0, -130));
  assert.equal(sizes()[3], 'S');
  assert.equal(store.sent.length, 0);
  const click = letGo(by(at, 0, -130), card(3).power);
  assert.ok(click.stopped, 'the click that comes with it does not reach the button under the pointer');
  assert.equal(S.pending[3], undefined);
  assert.equal(card(3).el.querySelector('.sizes'), null);
  assert.equal(cells.classList.contains('is-on'), false);
  assert.equal(receipt().title, '「实例 3」的卡片大小已改为「小」');
  assert.deepEqual((await saved()).sizes, { 0: 'L', 1: 'L', 2: 'M', 3: 'S', 4: 'M' });
  undo();
  assert.deepEqual([how.mode, sizes()], ['auto', { 0: 'L', 1: 'L', 2: 'M', 3: 'M', 4: 'M' }]);
  assert.equal((await saved()).mode, 'auto');
});

test('a corner in the list has nothing to change; back at the same size nothing has changed', async () => {
  show(inst(0), inst(1), inst(2), inst(3), inst(4));
  let at = spot(3);
  press(corner(3), at);
  moveTo(by(at, 290, 100));
  moveTo(by(at, 8, 8));
  letGo(at);
  assert.deepEqual([how.mode, receipt(), await saved()], ['auto', undefined, undefined]);
  adopt({ mode: 'list' });
  renderGrid();
  at = spot(3);
  press(corner(3), at);
  moveTo(by(at, 290, 100));
  letGo(at);
  assert.equal(how.mode, 'list');
});

// ---- dragging the name

test('a name: the card goes along and takes the place of the one it is over; its element is moved only when it is let go', async () => {
  show(...[0, 1, 2, 3, 4].map((i) => inst(i)));
  const from = spot(4);
  press(name(4), from);
  moveTo(by(from, 30, 0));
  const c = card(4);
  assert.ok(c.el.classList.contains('is-dragged'));
  assert.equal(c.el.captured, 1);
  const { x, y } = layoutNow().tiles[4];
  assert.deepEqual([c.el.style.left, c.el.style.top], [(x + 30).toFixed(1) + 'px', y.toFixed(1) + 'px']);
  c.power.focus();
  const moves = c.el.moves;
  const to = spot(1);
  moveTo(to);
  assert.deepEqual(layoutNow().tiles.map((t) => t.id), [0, 4, 1, 2, 3]);
  renderGrid(); // the instances are reported again meanwhile
  assert.deepEqual([order(), c.el.moves], [[0, 1, 2, 3, 4], moves]);
  moveTo(by(to, 5, 5));
  assert.deepEqual(layoutNow().tiles.map((t) => t.id), [0, 4, 1, 2, 3], 'at rest it does not go on');
  letGo(to);
  assert.deepEqual([order(), how.mode], [[0, 4, 1, 2, 3], 'auto'], 'the elements are in the order they are seen in');
  assert.equal(document.activeElement, c.power, 'the focus is where it was');
  const t = layoutNow().tiles[1];
  assert.deepEqual([c.el.style.left, c.el.style.top], [t.x.toFixed(1) + 'px', t.y.toFixed(1) + 'px']);
  assert.equal(receipt().title, '「实例 4」已移到第 2 位');
  assert.deepEqual(await saved(), { mode: 'auto', base: 285, sizes: {}, order: [0, 4, 1, 2, 3] });
  // one is made meanwhile: undo leaves it, at the end
  show(...[0, 1, 2, 3, 4, 6].map((i) => inst(i)));
  undo();
  assert.deepEqual(order(), [0, 1, 2, 3, 4, 6]);
});

test('Escape, a canceled pointer and a window that loses the focus take it back without a word', async () => {
  for (const [how1, end] of [['Escape', () => fire(app, 'keydown', { key: 'Escape' })], ['pointercancel', () => fire(win, 'pointercancel')], ['blur', () => fire(win, 'blur')]]) {
    show(...[0, 1, 2, 3, 4].map((i) => inst(i)));
    const from = spot(4);
    press(name(4), from);
    moveTo(spot(0));
    assert.deepEqual(layoutNow().tiles.map((t) => t.id), [4, 0, 1, 2, 3]);
    const e = end();
    if (how1 === 'Escape') {
      assert.ok(e.defaultPrevented && e.stopped, 'it closes nothing else');
      assert.ok(letGo(from, card(0).power).stopped, 'the button is still to be let go');
      pass();
    }
    assert.deepEqual([layoutNow().tiles.map((t) => t.id), order(), receipt(), how.order], [[0, 1, 2, 3, 4], [0, 1, 2, 3, 4], undefined, []], how1);
    assert.equal(card(4).el.classList.contains('is-dragged'), false);
    assert.equal(fire(card(0).power, 'click').stopped, false, 'the next click counts');
  }
  assert.equal(await saved(), undefined);
});

test('what does not start a drag: another button, a button on the card, a finger on the name, an open menu, 多选', () => {
  show(inst(0), inst(1), inst(2), inst(3), inst(4));
  const start = (el, more) => {
    const at = spot(4);
    press(el, at, more);
    moveTo(spot(0), more);
    const moving = grid.classList.contains('is-moving') || grid.classList.contains('is-sizing');
    letGo(at);
    renderGrid();
    return moving;
  };
  assert.equal(start(name(4), { button: 2 }), false);
  assert.equal(start(name(4), { isPrimary: false }), false);
  assert.equal(start(card(4).adbTag), false);
  assert.equal(start(card(4).power), false);
  assert.equal(start(card(4).screen), false);
  assert.equal(start(name(4), { pointerType: 'touch' }), false);
  fire(layoutBtn, 'click');
  assert.equal(start(name(4)), false, 'it has closed the menu');
  assert.equal(app.querySelector('.menu'), null);
  fire(pickBtn, 'click');
  assert.equal(start(name(4)), false);
  fire(pickBtn, 'click');
  assert.equal(start(corner(4), { pointerType: 'touch' }), true, 'a finger can take the corner');
});

test('near the edge the desk scrolls along; an instance that is deleted ends its drag', () => {
  adopt({ mode: 'free', sizes: Object.fromEntries([0, 1, 2, 3, 4].map((i) => [i, 'X'])) });
  show(...[0, 1, 2, 3, 4].map((i) => inst(i)));
  const from = spot(0);
  press(name(0), from);
  moveTo({ clientX: 300, clientY: 750 });
  tick();
  tick();
  assert.ok(desk.scrollTop > 0);
  const { scrollTop } = desk;
  moveTo({ clientX: 300, clientY: 400 });
  tick();
  assert.equal(desk.scrollTop, scrollTop);
  moveTo({ clientX: 300, clientY: 95 });
  tick();
  assert.ok(desk.scrollTop < scrollTop);
  show(...[1, 2, 3, 4].map((i) => inst(i)));
  moveTo({ clientX: 300, clientY: 300 });
  assert.equal(grid.classList.contains('is-moving'), false);
  assert.deepEqual([order(), receipt()], [[1, 2, 3, 4], undefined]);
});

test('the desk scrolls no further than its cards go, wherever the one that is dragged is', () => {
  show(...[0, 1, 2, 3, 4].map((i) => inst(i)));
  assert.ok(layoutNow().total < 650, 'everything is on one page');
  press(name(0), spot(0));
  moveTo({ clientX: 300, clientY: 750 });
  for (let n = 0; n < 5; n++) tick();
  assert.equal(desk.scrollTop, 0);
  desk.scrollTop = 90; // the wheel
  fire(desk, 'scroll');
  assert.equal(desk.scrollTop, 0);
  fire(win, 'blur');
});

test('a name that is dragged across a larger card changes places with it once', () => {
  adopt({ mode: 'free', sizes: { 0: 'S', 1: 'X' } });
  show(inst(0), inst(1));
  const places = () => layoutNow().tiles.map((t) => t.id);
  const from = spot(0);
  const to = by(spot(1), 200, 200);
  press(name(0), from);
  const seen = [places().join()];
  for (let k = 1; k <= 60; k++) {
    moveTo({ clientX: from.clientX + ((to.clientX - from.clientX) * k) / 60, clientY: from.clientY + ((to.clientY - from.clientY) * k) / 60 });
    if (places().join() !== seen.at(-1)) seen.push(places().join());
  }
  assert.deepEqual(seen, ['0,1', '1,0']);
  moveTo(from);
  assert.deepEqual(places(), [0, 1], 'over where it was taken from: back to that');
  letGo(from);
  pass(); // the click that came with it is over
});

test('whatever the sizes are: one spot, one order. No order comes twice on a straight way, and the way back leads back', () => {
  const mixed = [{ 0: 'L', 1: 'M', 2: 'M', 3: 'S', 4: 'S' }, { 0: 'X', 1: 'L', 2: 'M', 3: 'S', 4: 'S', 6: 'L', 7: 'M', 8: 'S', 9: 'M' }];
  for (const sizes of mixed) {
    adopt({ mode: 'free', sizes });
    const all = Object.keys(sizes).map(Number);
    show(...all.map((i) => inst(i)));
    for (const i of all) for (const other of all.filter((x) => x !== i)) {
      const from = spot(i);
      const to = spot(other);
      const places = () => layoutNow().tiles.map((t) => t.id).join();
      press(name(i), from);
      const seen = [places()];
      for (let k = 1; k <= 60; k++) {
        moveTo({ clientX: from.clientX + ((to.clientX - from.clientX) * k) / 60, clientY: from.clientY + ((to.clientY - from.clientY) * k) / 60 });
        if (places() !== seen.at(-1)) seen.push(places());
      }
      assert.equal(new Set(seen).size, seen.length, `${i} to ${other}: ${seen.join(' | ')}`);
      moveTo(from);
      assert.equal(places(), seen[0], `${i} from ${other} and back`);
      fire(win, 'blur');
    }
  }
});

test('a name that is taken near the lower edge scrolls nothing until the pointer goes nearer; Escape goes back to where it was', () => {
  adopt({ mode: 'free', sizes: Object.fromEntries([0, 1, 2, 3, 4].map((i) => [i, 'X'])) });
  show(...[0, 1, 2, 3, 4].map((i) => inst(i)));
  desk.scrollTop = 50;
  const from = { clientX: 300, clientY: 730 };
  press(name(0), from);
  moveTo(by(from, 0, -8));
  for (let n = 0; n < 5; n++) tick();
  assert.equal(desk.scrollTop, 50);
  moveTo(by(from, 0, 12));
  for (let n = 0; n < 5; n++) tick();
  const at60 = desk.scrollTop - 50;
  assert.ok(at60 > 0);
  desk.scrollTop = 50;
  for (let n = 0; n < 20; n++) tick(4); // a fast screen: the same way in the same time
  assert.ok(Math.abs(desk.scrollTop - 50 - at60) <= 3, `${at60} and ${desk.scrollTop - 50}`);
  fire(app, 'keydown', { key: 'Escape' });
  letGo(from);
  pass();
  assert.equal(desk.scrollTop, 50);
});

test('at the edge of the screen the corner still reaches every size', () => {
  globalThis.screen = { availLeft: 0, availWidth: 1180 };
  adopt({ mode: 'free', sizes: {} });
  show(...[0, 1, 2, 3].map((i) => inst(i)));
  const at = { clientX: 1155, clientY: 400, screenX: 1155 };
  press(corner(3), at);
  const seen = [];
  for (let x = 1; x <= 24; x++) { moveTo(by(at, x, 0)); if (seen.at(-1) !== sizes()[3]) seen.push(sizes()[3]); }
  assert.deepEqual(seen, ['M', 'L', 'X']);
  fire(win, 'blur');
  delete globalThis.screen;
});

test('+ and - change the size of the card with the focus, with the same word and the same way back', () => {
  adopt({ mode: 'free', sizes: { 1: 'M' } });
  show(inst(0), inst(1), inst(2));
  const key = (k, more, el = card(1).power) => fire(el, 'keydown', { key: k, ...more });
  key('+');
  assert.deepEqual([sizes()[1], receipt().title], ['L', '「实例 1」的卡片大小已改为「大」']);
  key('=');
  key('+');
  assert.equal(sizes()[1], 'X', 'there is nothing larger');
  key('-'); key('-'); key('-');
  assert.equal(sizes()[1], 'S');
  assert.equal(key('-').defaultPrevented, false);
  key('+', { ctrlKey: true });
  assert.equal(sizes()[1], 'S', 'that is the zoom of the page');
  const field = new Element('input');
  card(1).foot.append(field);
  key('+', {}, field);
  assert.equal(sizes()[1], 'S');
  field.remove();
  undo();
  assert.equal(sizes()[1], 'M');
  // the picture has the focus, and a small card has none
  const { screen } = card(1);
  screen.getClientRects = () => (sizes()[1] === 'S' ? [] : [1]);
  screen.focus();
  key('-', {}, screen);
  assert.deepEqual([sizes()[1], document.activeElement], ['S', card(1).power]);
  key('+');
  assert.deepEqual([sizes()[1], document.activeElement], ['M', card(1).power]);
  delete screen.getClientRects;
});

// ---- 多选

const dock = () => app.querySelector('.dock');
const button = (text) => dock().querySelectorAll('button').find((b) => b.textContent === text && !b.closest('.dock-row').hidden);
const isOff = (b) => b.getAttribute('aria-disabled') === 'true';
const picked = () => allCards().filter((c) => c.el.classList.contains('is-picked')).map((c) => c.i);
const pick = (...l) => { if (!isPicking()) fire(pickBtn, 'click'); for (const i of l) fire(card(i).el, 'click'); };
const posts = () => store.sent.filter(([m]) => m !== 'PUT').map(([m, path, body]) => [m, path.replace('/api/instances/', ''), body]);

test('多选: a click or a key on a card picks it, and nothing on the card does what it does otherwise', () => {
  show(on(0), inst(1), inst(2));
  assert.equal(dock().hidden, true);
  fire(pickBtn, 'click');
  assert.deepEqual([isPicking(), pickBtn.getAttribute('aria-pressed'), dock().hidden], [true, 'true', false]);
  assert.deepEqual(['开机', '后台开机', '关机', '批量设置', '删除'].map((x) => isOff(button(x))), [true, true, true, true, true]);
  const c = card(1);
  assert.ok([c.screen, c.state, c.foot, c.deck].every((x) => x.inert));
  assert.deepEqual([c.el.getAttribute('role'), c.el.getAttribute('aria-checked'), c.el.getAttribute('tabindex')], ['checkbox', 'false', '0']);
  fire(c.el, 'click');
  assert.deepEqual([picked(), c.el.getAttribute('aria-checked'), dock().querySelector('b').textContent], [[1], 'true', '已选择 1 台']);
  assert.ok(fire(card(2).el, 'keydown', { key: ' ' }).defaultPrevented);
  fire(card(2).el, 'keydown', { key: 'Enter' });
  assert.deepEqual(picked(), [1]);
  fire(button('全选'), 'click');
  assert.deepEqual(picked(), [0, 1, 2]);
  fire(button('取消全选'), 'click');
  assert.deepEqual([picked(), isPicking()], [[], true]);
  fire(card(0).el, 'click');
  fire(app, 'keydown', { key: 'Escape' });
  assert.deepEqual([isPicking(), picked(), dock().hidden, c.foot.inert, c.el.getAttribute('role')], [false, [], true, false, null]);
  pick(1);
  fire(button('完成'), 'click');
  assert.equal(isPicking(), false);
  assert.deepEqual(posts(), []);
});

test('开机 and 后台开机: what can start is started, the rest is one sentence', async () => {
  const some = [on(0), inst(1), inst(2, { status: 'starting', boot_progress: 100, running: true }), inst(3)];
  show(...some);
  pick(1, 3);
  fire(button('开机'), 'click');
  assert.deepEqual([posts(), isPicking(), receipt()], [[['POST', '1/start', {}], ['POST', '3/start', {}]], false, undefined], 'all of them: it is seen on the cards');
  await settle();
  S.jobs.clear();
  store.sent.length = 0;
  pick(0, 1);
  fire(button('后台开机'), 'click');
  assert.deepEqual([posts(), receipt().title], [[['POST', '1/start', { headless: true }]], '1 台正在开机，另外 1 台已在运行']);
  await settle();
  S.jobs.clear();
  dropReceipt(Number(receipt().key.slice(4)));
  renderGrid();
  pick(0, 1, 2);
  fire(button('开机'), 'click');
  assert.equal(receipt().title, '1 台正在开机，已跳过 2 台', 'one that is starting does not run yet');
});

test('开机 skips what a card would not simply start: another task, the bridge to put back, the early preview, an unfinished setup', async () => {
  const task = (kind, index) => S.jobs.set(kind, { id: kind, kind, index, state: 'running', progress: null, created_at: '2026-01-01T00:00:00Z' });
  task('clone', 2);
  const others = [inst(2), inst(3, { bridge_recovery: true }), inst(4, { legacy_next_image: true, engine: 'next', engine_caps: { known: true } }), inst(6, { status: 'create_failed' })];
  show(inst(1), ...others);
  pick(1, 2, 3, 4, 6);
  fire(button('开机'), 'click');
  assert.deepEqual([posts().map(([, x]) => x), receipt().title], [['1/start'], '1 台正在开机，已跳过 4 台']);
  await settle();
  dropReceipt(Number(receipt().key.slice(4)));
  store.sent.length = 0;
  show(...others);
  pick(2, 3, 4, 6);
  fire(button('开机'), 'click');
  assert.deepEqual([posts(), isPicking(), receipt().title], [[], true, '所选实例当前无法开机，请查看各实例的状态']);
  // the bridge that is tried again by itself is an ordinary start
  show(inst(3, { bridge_recovery: true, bridge_retry: true }));
  pick();
  fire(card(3).el, 'click');
  fire(card(3).el, 'click');
  fire(button('开机'), 'click');
  assert.deepEqual(posts().map(([, x]) => x), ['3/start']);
});

test('none of them can start: they run already, or components are missing', () => {
  show(on(0), on(1), inst(2));
  pick(0, 1);
  fire(button('开机'), 'click');
  assert.deepEqual([receipt().title, isPicking()], ['所选实例均已开机', true]);
  dropReceipt(Number(receipt().key.slice(4)));
  show(on(0), inst(1, { status: 'starting', boot_progress: 100, running: true }), inst(2));
  fire(button('开机'), 'click');
  assert.equal(receipt().title, '所选实例当前无法开机，请查看各实例的状态');
  dropReceipt(Number(receipt().key.slice(4)));
  S.check = { ready: false, items: [], engine_checks: [{ kind: 'classic', ready: false, missing: ['platform-tools'] }] };
  show(on(0), on(1), inst(2));
  fire(card(2).el, 'click');
  fire(button('开机'), 'click');
  assert.deepEqual([receipt().title, posts()], ['缺少必需组件，请先下载', []]);
});

test('关机: each with its three seconds; the ones that are off or starting are said', async () => {
  show(on(0), on(1), inst(2), inst(3, { status: 'starting', boot_progress: 100, running: true }));
  pick(0, 1, 2);
  fire(button('关机'), 'click');
  assert.deepEqual([posts(), receipt()], [[['POST', '0/stop', { grace: true }], ['POST', '1/stop', { grace: true }]], undefined], 'it can still be taken back');
  await settle();
  graceOver();
  assert.equal(receipt().title, '2 台正在关机，另外 1 台已关机');
  S.jobs.clear();
  dropReceipt(Number(receipt().key.slice(4)));
  show(on(0), inst(2), inst(3, { status: 'starting', boot_progress: 100, running: true }));
  pick(0, 2, 3);
  fire(button('关机'), 'click');
  await settle();
  graceOver();
  assert.equal(receipt().title, '1 台正在关机，已跳过 2 台');
  S.jobs.clear();
  dropReceipt(Number(receipt().key.slice(4)));
  updateMulti();
  pick(2);
  fire(button('关机'), 'click');
  assert.equal(receipt().title, '所选实例均已关机');
  dropReceipt(Number(receipt().key.slice(4)));
  fire(card(3).el, 'click');
  fire(button('关机'), 'click');
  assert.deepEqual([receipt().title, isPicking()], ['所选实例当前无法关机，请查看各实例的状态', true]);
});

test('关机 that is taken back for all of them says nothing; one that is going down does not count as running', async () => {
  show(on(0), on(1), inst(2));
  pick(0, 1, 2);
  fire(button('关机'), 'click');
  await settle();
  const [first, second] = [...S.jobs.values()];
  S.jobs.set(first.id, { ...first, state: 'canceled' });
  renderGrid();
  S.jobs.set(second.id, { ...second, progress: { step: 'stop' } });
  graceOver();
  assert.equal(receipt().title, '1 台正在关机，另外 1 台已关机');
  dropReceipt(Number(receipt().key.slice(4)));
  show(on(1, { busy: 'stopping' }), inst(2));
  pick(1);
  fire(button('开机'), 'click');
  assert.equal(receipt().title, '所选实例当前无法开机，请查看各实例的状态');
  dropReceipt(Number(receipt().key.slice(4)));
  stopPicking();
  S.jobs.clear();
  show(on(0), inst(2));
  pick(0, 2);
  fire(button('关机'), 'click');
  await settle();
  const job = [...S.jobs.values()][0];
  S.jobs.set(job.id, { ...job, state: 'canceled' });
  graceOver();
  assert.equal(receipt(), undefined);
});

test('关机 of several is one thing on the status line, and one click takes all of them back', async () => {
  const ids = [];
  const items = () => collect({ cancelJob: (id) => ids.push(id) }).filter((x) => x.drain);
  show(on(0), on(1), inst(2));
  pick(0, 1);
  fire(button('关机'), 'click');
  assert.deepEqual(items().map((x) => [x.title, x.acts.length]), [['2 台即将关机', 0]], 'sent, not answered: nothing to take back yet');
  await settle();
  const [x] = items();
  assert.deepEqual([items().length, x.title, x.acts.map((a) => a.text), x.members.map((m) => [m.title, m.word])], [1, '2 台即将关机', ['取消'], [['实例 0', '3 秒后关机'], ['实例 1', '3 秒后关机']]]);
  x.acts[0].run();
  assert.deepEqual(ids, [...S.jobs.keys()]);
  // taken back: a 关机 of each alone afterwards is its own
  for (const [id, job] of S.jobs) S.jobs.set(id, { ...job, state: 'canceled' });
  assert.deepEqual(items(), []);
  for (const i of [0, 1]) S.jobs.set('s' + i, { id: 's' + i, index: i, kind: 'stop', state: 'running', created_at: '2026-02-01T00:00:00Z', progress: { step: 'grace' } });
  assert.deepEqual(items().map((y) => y.title), ['实例 0', '实例 1']);
});

test('the only one is deleted and a new one gets its number: it is a new one', async () => {
  adopt({ mode: 'free', sizes: { 0: 'X' }, order: [0] });
  show(inst(0));
  pick(0);
  fire(button('删除'), 'click');
  later();
  fire(button('删除'), 'click');
  await settle();
  show();
  show(inst(0));
  assert.deepEqual([sizes(), how.sizes, how.order], [{ 0: 'M' }, {}, []]);
});

test('a long name is cut, not how many there are', () => {
  const long = '明日方舟官方服务器主账号每日任务专用实例一号机';
  show(inst(0, { title: long }), inst(1), inst(2));
  pick(0, 1, 2);
  fire(button('删除'), 'click');
  const b = dock().querySelectorAll('b')[1];
  assert.deepEqual([b.textContent, b.title.split('\n')[0]], ['删除「明日方舟官方服务器主账号每…」等 3 台？', long]);
});

test('删除 asks first: which ones, that it cannot be undone and what is skipped; the focus is on 取消', async () => {
  S.jobs.set('c', { id: 'c', kind: 'clone', index: 4, state: 'running', progress: null, created_at: '2026-01-01T00:00:00Z' });
  show(on(0), inst(1), inst(2), inst(3), inst(4));
  const title = () => dock().querySelectorAll('b')[1].textContent;
  const note = () => dock().querySelectorAll('.dock-row')[1].children[1].textContent;
  const ask = (...l) => { pick(...l); fire(button('删除'), 'click'); return [title(), note()]; };
  assert.deepEqual(ask(1), ['删除「实例 1」？', '实例中的全部数据将一并删除，且无法恢复']);
  assert.deepEqual([dock().querySelectorAll('.dock-row')[1].getAttribute('role'), document.activeElement.textContent], ['alertdialog', '取消']);
  fire(document.activeElement, 'keydown', { key: 'Escape' });
  assert.deepEqual([isPicking(), document.activeElement.textContent, button('删除').closest('.dock-row').getAttribute('role')], [true, '删除', 'toolbar'], 'Escape takes back the question only');
  assert.deepEqual(ask(0, 2), ['删除「实例 1」「实例 2」？', '实例中的全部数据将一并删除，且无法恢复。1 台尚未关机，将跳过。']);
  fire(button('取消'), 'click');
  assert.deepEqual(ask(3, 0, 4), ['删除「实例 1」等 3 台？', '实例中的全部数据将一并删除，且无法恢复。1 台正在执行其他操作，将跳过。']);
  fire(button('取消'), 'click');
  assert.equal(ask(0)[1], '实例中的全部数据将一并删除，且无法恢复。2 台当前无法删除，将跳过。');
  fire(button('删除'), 'click'); // the second one of a double click
  assert.deepEqual([posts(), button('取消') != null], [[], true]);
  later();
  fire(button('删除'), 'click');
  assert.equal(title(), '正在删除');
  fire(card(0).el, 'click');
  fire(app, 'keydown', { key: 'Escape' });
  assert.ok(isPicking() && picked().includes(0), 'nothing changes until it is done');
  await settle();
  assert.deepEqual(posts().map((x) => x.slice(0, 2)), [['DELETE', '1?confirm=1'], ['DELETE', '2?confirm=1'], ['DELETE', '3?confirm=1']]);
  assert.deepEqual([isPicking(), receipt().title, S.list.instances.map((x) => x.index)], [false, '已删除 3 台', [0, 4]]);
});

test('bulk deletion skips unavailable folders even if the drive returns before confirmation', async () => {
  show(inst(0, { storage_unavailable: true }), inst(1));
  pick(0);
  assert.deepEqual([button('删除').getAttribute('aria-disabled'), button('删除').title], ['true', '无法访问实例文件夹']);
  show(inst(0, { storage_unavailable: true, storage_removing: true }), inst(1));
  assert.deepEqual([button('删除').getAttribute('aria-disabled'), button('删除').title], ['true', '删除未完成']);
  pick(1);
  fire(button('删除'), 'click');
  assert.match(dock().textContent, /删除「实例 1」？.*1 台当前无法删除，将跳过/);
  show(inst(0), inst(1));
  later();
  fire(button('删除'), 'click');
  await settle();
  assert.deepEqual(posts().map((x) => x.slice(0, 2)), [['DELETE', '1?confirm=1']]);
});

test('while the question is open there may be fewer to delete, never more', async () => {
  show(on(0), inst(1), inst(2), inst(3));
  pick(0, 1, 2);
  fire(button('删除'), 'click');
  const said = () => [dock().querySelectorAll('b')[1].textContent, dock().querySelectorAll('.dock-row')[1].children[1].textContent];
  const before = said();
  assert.deepEqual(before, ['删除「实例 1」「实例 2」？', '实例中的全部数据将一并删除，且无法恢复。1 台尚未关机，将跳过。']);
  show(inst(0), inst(1), inst(2), inst(3)); // it has shut down meanwhile
  assert.deepEqual(said(), before);
  show(inst(0), on(1), inst(2), inst(3)); // another one was started
  assert.deepEqual(said(), ['删除「实例 2」？', '实例中的全部数据将一并删除，且无法恢复。2 台尚未关机，将跳过。']);
  show(inst(0), inst(1), inst(2), inst(3));
  later();
  fire(button('删除'), 'click');
  await settle();
  assert.deepEqual(posts().map((x) => x.slice(0, 2)), [['DELETE', '2?confirm=1']]);
});

test('no instance at all is no reason to forget their places; one that is gone leaves nothing behind, and nothing is saved', async () => {
  adopt({ mode: 'free', sizes: { 0: 'L', 1: 'S', 2: 'X' }, order: [2, 0, 1] });
  show(inst(0), inst(1), inst(2));
  show(); // the drive is away for a moment
  show(inst(0), inst(1), inst(2));
  assert.deepEqual([sizes(), layoutNow().tiles.map((t) => t.id)], [{ 0: 'L', 1: 'S', 2: 'X' }, [2, 0, 1]]);
  show(inst(0), inst(1));
  show(inst(0), inst(1), inst(2));
  assert.deepEqual([sizes(), layoutNow().tiles.map((t) => t.id)], [{ 0: 'L', 1: 'S', 2: 'M' }, [0, 1, 2]], 'a new one with the number');
  assert.equal(await saved(), undefined, 'the back end does that itself');
});

test('nothing that can be deleted: the button says why; one that the server refuses is named, the others are deleted', async () => {
  S.jobs.set('c', { id: 'c', kind: 'clone', index: 4, state: 'running', progress: null, created_at: '2026-01-01T00:00:00Z' });
  show(on(0), inst(1), inst(2), inst(3), inst(4));
  pick(4);
  assert.deepEqual([isOff(button('删除')), button('删除').title], [true, '当前操作完成后才能删除']);
  fire(card(0).el, 'click');
  assert.deepEqual([isOff(button('删除')), button('删除').title], [true, '关机后才能删除']);
  fire(button('删除'), 'click');
  assert.equal(dock().querySelectorAll('.dock-row')[1].hidden, true);
  fire(card(1).el, 'click');
  assert.deepEqual([isOff(button('删除')), button('删除').title], [false, '删除']);
  fire(card(2).el, 'click');
  store.refuse = { 1: '文件正在使用' };
  fire(button('删除'), 'click');
  later();
  fire(button('删除'), 'click');
  await settle();
  let told = receipt();
  assert.deepEqual([told.k, told.title, told.text], ['bad', '无法删除「实例 1」', '文件正在使用\n已删除 1 台']);
  dropReceipt(Number(told.key.slice(4)));
  store.refuse = { 1: '文件正在使用', 3: '目录不在了' };
  renderGrid();
  pick(1, 3);
  fire(button('删除'), 'click');
  later();
  fire(button('删除'), 'click');
  await settle();
  told = receipt();
  assert.deepEqual([told.title, told.text], ['2 台无法删除', '实例 1：文件正在使用\n实例 3：目录不在了']);
});

test('an instance that is deleted elsewhere is not picked any more; without any left 多选 ends', () => {
  show(inst(0), inst(1), inst(2));
  pick(0, 1);
  show(inst(1), inst(2));
  assert.deepEqual([picked(), dock().querySelector('b').textContent], [[1], '已选择 1 台']);
  fire(button('删除'), 'click');
  show(inst(2));
  assert.equal(isPicking(), false);
  pick();
  show(inst(2));
  assert.equal(isPicking(), true, 'none picked yet is no reason');
  show();
  assert.equal(isPicking(), false);
});

// ---- 查看画面

const large = () => grid.children.filter((x) => x.dataset.size === 'F').map((x) => x.card.i);
const keys = (i) => card(i).el.querySelectorAll('.key');
const key = (i, text) => keys(i).find((b) => b.title === text);
const escape = (el = app, more) => fire(el, 'keydown', { key: 'Escape', ...more });
const five = () => [on(0), on(1), inst(2), on(3), inst(4)];
// the picture of the large one is there; [width, height] of the screen
const picture = async (width = 4, height = 2, layout = 'preview') => {
  document.visibilityState = 'visible';
  store.shot = () => new Response(new Uint8Array(width * height * 4), {
    headers: { 'Content-Length': width * height * 4, 'X-Shot-Width': width, 'X-Shot-Height': height, 'X-Shot-Stride': width * 4, 'X-Shot-Rotation': 0, 'X-Shot-Layout': layout } });
  globalThis.ImageData = class {};
  fire(doc, 'visibilitychange');
  pass();
  await settle();
  document.visibilityState = 'hidden';
};

test('查看画面: from every arrangement and back to it, with the focus and the place the desk was scrolled to', () => {
  for (const mode of ['auto', 'free', 'list']) {
    adopt({ mode, sizes: { 0: 'X', 1: 'L', 3: 'X' } });
    show(...five());
    const was = JSON.stringify([order(), layoutNow()]);
    desk.scrollTop = 120;
    fire(card(3).show, 'click');
    assert.deepEqual([zoomed(), large(), order(), desk.scrollTop, grid.classList.contains('is-list')], [3, [3], [3, 0, 1, 2, 4], 0, false], mode);
    assert.ok([0, 1, 2, 4].every((i) => card(i).el.dataset.size === 'T'));
    focusOn(card(3).screen);
    assert.deepEqual([card(3).show.textContent, card(3).screen.getAttribute('role'), card(3).screen.getAttribute('aria-label')], ['收起', 'group', '「实例 3」的画面']);
    later();
    fire(card(3).show, 'click');
    later();
    assert.deepEqual([zoomed(), large(), desk.scrollTop, document.activeElement === card(3).show], [null, [], 120, true], mode);
    assert.equal(JSON.stringify([order(), layoutNow()]), was, mode);
    assert.equal(card(3).show.textContent, '查看画面');
    assert.equal(card(3).el.querySelector('.card-keys'), null, 'what only the large one has is gone');
  }
  assert.deepEqual(store.sent.filter(([m]) => m !== 'GET'), [], 'nothing of it is saved');
});

test('a small one changes places with the large one, whatever state it is in; the focus goes along', () => {
  show(...five());
  zoomIn(0);
  assert.deepEqual([0, 1, 2].map((i) => card(i).screen.getAttribute('aria-label')), ['「实例 0」的画面', '切换到「实例 1」，运行中', '切换到「实例 2」，已关机']);
  assert.equal(card(1).screen.title, '实例 1'); // there is little room for the name
  fire(card(2).screen, 'click');
  assert.deepEqual([large(), order(), card(2).acts.screen, S.pending], [[2], [2, 0, 1, 3, 4], 'start', {}], 'it is only shown, not started');
  focusOn(card(2).screen);
  assert.equal(card(2).el.querySelector('.card-keys').hidden, true, 'no picture, no icons for it');
  fire(card(1).title, 'click');
  assert.deepEqual([large(), card(2).el.querySelector('.card-keys'), keys(1).length], [[1], null, 5], 'the name is part of it');
  fire(card(0).screen, 'keydown', { key: 'Enter' });
  assert.deepEqual(large(), [0]);
});

test('the second click of a double click hits nothing that has just come under the pointer', () => {
  show(...five());
  fire(card(0).show, 'click', { detail: 1 });
  assert.ok(fire(card(0).show, 'click', { detail: 2 }).stopped);
  assert.deepEqual(large(), [0]);
  assert.ok(fire(card(1).screen, 'mousedown', { detail: 2 }).defaultPrevented, 'nor does it take the focus away');
  assert.equal(fire(card(1).screen, 'click', { detail: 0 }).stopped, false, 'a key is no second click');
});

test('Escape: a menu, the status line and a panel first, a dialog keeps it for itself; the large one is the last', () => {
  show(...five());
  zoomIn(0);
  fire(layoutBtn, 'click');
  assert.ok(app.querySelector('.menu'));
  escape(document.activeElement);
  assert.deepEqual([app.querySelector('.menu'), large()], [null, [0]]);
  for (const from of [card(0).more, card(0).screen, side]) { // opened by the pointer the focus stays on ⋯
    openPane({ id: 0 });
    from.focus();
    escape(from);
    assert.deepEqual([paneAt(), large()], [null, [0]]);
  }
  openPane({ id: 0 });
  assert.equal(escape(app, { isComposing: true }).defaultPrevented, false);
  assert.deepEqual([paneAt()?.id, large()], [0, [0]], 'that one is for the input method');
  closePane();
  const dialog = new Element('dialog');
  dialog.setAttribute('open', '');
  app.append(dialog);
  escape();
  assert.deepEqual(large(), [0]);
  dialog.remove();
  escape(card(0).screen);
  assert.deepEqual(large(), []);
  focusOn(card(0).show);
  assert.equal(escape().defaultPrevented, false);
});

test('the panel closes: the focus goes to what can be seen of its card', () => {
  show(...five());
  const close = () => { openPane({ id: 1 }, true); focusOn(side); escape(side); };
  close();
  focusOn(card(1).more);
  zoomIn(0);
  close();
  focusOn(card(1).screen, 'a small one has no ⋯:');
  assert.equal(card(1).screen.getAttribute('tabindex'), '0');
  zoomIn(1);
  close();
  focusOn(card(1).more);
  assert.deepEqual(large(), [1]);
});

test('多选 with the panel open: Escape is for the question, then for the panel, then for 多选', () => {
  show(...five());
  openPane({ id: 2 });
  fire(pickBtn, 'click');
  fire(card(2).el, 'click');
  const del = app.querySelector('.dock').querySelectorAll('button').find((b) => b.textContent === '删除');
  fire(del, 'click');
  assert.equal(document.activeElement.textContent, '取消');
  escape(document.activeElement);
  assert.deepEqual([document.activeElement === del, paneAt()?.id, isPicking()], [true, 2, true]);
  side.focus();
  escape(side);
  assert.deepEqual([paneAt(), isPicking()], [null, true]);
  focusOn(card(2).el, 'the buttons on it are inert:');
  escape(card(2).el);
  assert.equal(isPicking(), false);
  focusOn(pickBtn);
});

test('app.js sets them up in the order Escape closes them', async () => {
  const js = await readFile(new URL('../internal/ui/web/js/app.js', import.meta.url), 'utf8');
  const at = ['mountStatusLine(', 'initPane(', 'initMulti('].map((x) => js.indexOf(x));
  assert.ok(at[0] > 0 && at[0] < at[1] && at[1] < at[2], at.join());
});

test('while one is large nothing is dragged and no size changes; 多选 and 布局 put it back first', () => {
  show(...five());
  zoomIn(0);
  const before = JSON.stringify(layoutNow());
  const from = spot(0);
  for (const el of [name(0), corner(0), name(1)]) {
    press(el, from);
    moveTo(by(from, 200, 100));
    letGo(from);
  }
  fire(card(0).show, 'keydown', { key: '+' });
  assert.deepEqual([JSON.stringify(layoutNow()), how.mode, large()], [before, 'auto', [0]]);
  fire(pickBtn, 'click');
  assert.deepEqual([isPicking(), large(), card(0).screen.inert], [true, [], true]);
  zoomIn(1); // 查看画面 in the status line
  updateMulti();
  assert.deepEqual([isPicking(), large(), card(1).screen.inert], [false, [1], false]);
  fire(layoutBtn, 'click');
  fire(app.querySelector('.menu').querySelectorAll('button')[2], 'click');
  assert.deepEqual([how.mode, large(), grid.classList.contains('is-list')], ['list', [], true]);
  zoomIn(1);
  fire(layoutBtn, 'click');
  fire(app.querySelector('.menu').querySelectorAll('button')[3], 'click');
  assert.deepEqual([large(), sizes()[1]], [[], 'S']);
  undo();
  assert.equal(how.mode, 'list');
});

test('shut down, it stays where it is without a picture; started again it is there again; deleted, the cards come back', async () => {
  show(...five());
  desk.scrollTop = 30;
  zoomIn(0);
  await picture();
  const c = card(0);
  assert.deepEqual([c.screen.classList.contains('has-shot'), c.live.state.drawn, c.el.querySelector('.card-keys').hidden], [true, true, false]);
  c.power.focus();
  show(on(0, { busy: 'stopping' }), ...five().slice(1));
  assert.deepEqual([large(), c.screen.classList.contains('has-shot'), c.live.el.hidden, c.prog.textContent.includes('正在关机'), c.el.querySelector('.card-keys').hidden], [[0], false, true, true, true]);
  keys(0)[0].focus();
  show(inst(0), ...five().slice(1));
  assert.deepEqual([large(), c.power.textContent, c.show.textContent, c.acts.screen], [[0], '开机', '收起', 'start']);
  focusOn(c.screen, 'it does not go with the icons:');
  show(...five());
  await picture();
  assert.equal(c.screen.classList.contains('has-shot'), true);
  show(...five().slice(1));
  assert.deepEqual([large(), order(), desk.scrollTop], [[], [1, 2, 3, 4], 30]);
  show(...five());
  assert.deepEqual(large(), [], 'a new one with its number is an ordinary card');
});

test('打开窗口 under the large picture: by what the back end declares, else where windows can be arranged', () => {
  const caps = (show, more = {}) => ({ engine: 'next', engine_caps: { known: true, window_show: show }, ...more });
  show(on(0, caps(true)), on(1, caps(true, { window: false })), on(2, caps(false)));
  S.info = { window_start: true };
  const seen = () => [0, 1, 2].map((i) => { zoomIn(i); return !key(i, '打开窗口').hidden; });
  assert.deepEqual(seen(), [true, true, false]);
  zoomOut();
  S.info = { window_start: false }; // its program is not there: only a window that is open already
  assert.deepEqual(seen(), [true, false, false]);
  zoomOut();
  S.info = null;
});

test('a tap and the icons: what is sent, and what is said', async () => {
  show(on(0), on(1, { window: false, engine: 'next' }), on(2, { window: false }));
  S.list.arrange_windows_supported = true;
  zoomIn(0);
  assert.deepEqual(keys(0).map((b) => [b.title, b.getAttribute('aria-label') === b.title, isOff(b)]), [['返回', true, true], ['主页', true, true], ['最近任务', true, true], ['截图', true, true], ['打开窗口', true, false]]);
  store.sent.length = 0;
  fire(key(0, '返回'), 'click');
  fire(card(0).screen, 'click', { clientX: 740, clientY: 66 });
  assert.deepEqual(posts(), [], 'there is no picture yet');
  await picture(1280, 512);
  document.visibilityState = 'visible';
  later();
  store.sent.length = 0;
  fire(card(0).screen, 'pointerdown', { button: 0, clientX: 740, clientY: 66, timeStamp: 100 });
  fire(card(0).screen, 'pointerup', { clientX: 740, clientY: 66, timeStamp: 150 });
  fire(card(0).screen, 'click', { clientX: 740, clientY: 66, detail: 1 });
  const ripple = card(0).screen.querySelector('.ripple');
  assert.deepEqual([ripple.style.left, ripple.style.top], ['40px', '16px']);
  fire(card(0).screen, 'keydown', { key: 'Enter' });
  fire(key(0, '主页'), 'click');
  await settle();
  assert.deepEqual(posts(), [['POST', '0/input', { type: 'tap', x: 640, y: 256, layout: 'preview' }], ['POST', '0/input', { type: 'key', key: 'home' }]]);
  store.sent.length = 0;
  fire(key(0, '截图'), 'click');
  fire(key(0, '截图'), 'click');
  assert.deepEqual(posts(), [['POST', '0/screenshot', {}]], 'one at a time');
  await settle();
  assert.equal(receipt().title, '截图已保存到「图片」文件夹');
  receipt().acts.find((a) => a.text === '打开文件夹').run();
  assert.deepEqual(posts().at(-1), ['POST', '/api/open', { what: 'pictures' }]);
  fire(key(0, '打开窗口'), 'click');
  await settle();
  assert.deepEqual([posts().at(-1), receipt().title], [['POST', '0/window', {}], '已切换到「实例 0」的窗口']);
  // running in the background: the new engine can still get a window, the old one cannot; elsewhere than on Windows none
  zoomIn(1);
  fire(key(1, '打开窗口'), 'click');
  await settle();
  assert.equal(collect({}).filter((x) => x.key.startsWith('told'))[0].title, '已打开「实例 1」的窗口');
  zoomIn(2);
  assert.equal(key(2, '打开窗口').hidden, true);
  show(on(0));
  zoomIn(0);
  assert.equal(key(0, '打开窗口').hidden, true);
});

test('typing at the large picture: after a tap the keys go to Android, in the order of the taps, and no longer once it is closed', async () => {
  const touch = Object.getOwnPropertyDescriptor(navigator, 'maxTouchPoints');
  Object.defineProperty(navigator, 'maxTouchPoints', { value: 10, configurable: true });
  try {
    show(on(0, { window: false, engine: 'next' }), on(1));
    zoomIn(0);
    await picture(1280, 512);
    document.visibilityState = 'visible';
    later();
    const { screen } = card(0);
    const field = screen.querySelector('.typing');
    const empty = '\u200b'.repeat(8);
    // the page's timers: what is on its way, then the pause before the next request
    const pause = async () => { for (let k = 0; k < 4; k++) { await settle(); pass(); } };
    const change = async (text) => { field.value = text; fire(field, 'input'); await pause(); };
    const tap = () => { fire(screen, 'pointerdown', { clientX: 740, clientY: 66, timeStamp: 100 }); fire(screen, 'pointerup', { clientX: 740, clientY: 66, timeStamp: 150 }); };
    const bodies = () => posts().map((p) => p[2]);
    store.sent.length = 0;
    assert.equal(fire(screen, 'mousedown', {}).defaultPrevented, false);
    tap();
    focusOn(field, 'after a tap');
    assert.equal(field.inputMode, 'none', 'the screen keyboard does not cover the game');
    fire(field, 'focus');
    assert.equal(field.value, empty);
    assert.equal(fire(screen, 'mousedown', {}).defaultPrevented, true, 'the next tap leaves the focus where it is');
    await change(empty + 'a');
    const enter = fire(field, 'keydown', { key: 'Enter', keyCode: 13 });
    await pause();
    assert.equal(enter.stopped && enter.defaultPrevented, true, 'the card is no button now');
    fire(field, 'keydown', { key: 'ArrowLeft', keyCode: 37 });
    await pause();
    assert.deepEqual(bodies(), [{ type: 'tap', x: 640, y: 256, layout: 'preview' }, { type: 'typing', ops: [{ text: 'a' }] },
      { type: 'typing', ops: [{ key: 'enter', times: 1 }] }, { type: 'typing', ops: [{ key: 'left', times: 1 }] }]);
    // the answers are slow, and the next field is tapped meanwhile: what was typed before that arrives before it
    const answers = [];
    store.sent.length = 0;
    store.input = () => new Promise((r) => { answers.push(() => r({ ok: true, status: 200, headers: { get: () => 'application/json' }, json: async () => ({}) })); });
    await change(field.value + 'x');
    await change(field.value + 'y');
    tap();
    await change(field.value + 'z');
    for (let k = 0; k < 4; k++) { await pause(); answers.shift()?.(); }
    await pause();
    assert.deepEqual(bodies().map((b) => (b.type === 'typing' ? b.ops[0].text : b.type)), ['x', 'y', 'tap', 'z']);
    delete store.input;
    fire(key(0, '屏幕键盘'), 'click');
    assert.equal(field.inputMode, 'text');
    focusOn(field, 'the screen keyboard is asked for');
    // why nothing can be typed is said once, not at every letter
    store.input = (i, body) => ({ ok: body.type === 'typing_end', status: body.type === 'typing_end' ? 200 : 409, headers: { get: () => 'application/json' }, json: async () => ({ error: { code: 'busy', message: 'x', details: { reason: 'no_field' } } }) });
    const said = [];
    for (const c of 'bc') { await change(empty + c); said.push(receipt()?.title); }
    assert.deepEqual(said, ['请先在画面中点击要输入文字的位置', '请先在画面中点击要输入文字的位置']);
    delete store.input;
    store.sent.length = 0;
    const out = fire(field, 'keydown', { key: 'Escape', keyCode: 27 });
    assert.equal(out.defaultPrevented, true);
    await pause();
    assert.deepEqual([large(), screen.querySelector('.typing'), bodies()], [[], null, [{ type: 'typing_end' }]]);
  } finally {
    delete store.input;
    if (touch) Object.defineProperty(navigator, 'maxTouchPoints', touch); else delete navigator.maxTouchPoints;
  }
});
test('an instance that takes the fingers as they move: down, along and up, two at a time, and a key after them', async () => {
  S.info = { ...S.info, live_touch: true };
  try {
    show(on(0, { engine: 'next' }), on(1));
    zoomIn(0);
    await picture(1280, 512);
    document.visibilityState = 'visible';
    later();
    store.sent.length = 0;
    const { screen } = card(0);
    const point = (type, id, x, y) => fire(screen, type, { pointerId: id, isPrimary: id === 1, pointerType: 'touch', clientX: x, clientY: y, timeStamp: 1 });
    const pause = async () => { for (let k = 0; k < 3; k++) { await settle(); pass(); } };
    const said = () => posts().map((p) => p[2]).map((b) => (b.type === 'touch' ? [b.layout, ...b.fingers.map((f) => f.id)].join(' ') : b.key)).filter((v, i, all) => v !== all[i - 1]); // held still, it is said again
    point('pointerdown', 1, 740, 66);
    assert.ok(screen.querySelector('.ripple'));
    await pause();
    const { x, y } = posts()[0][2].fingers[0];
    assert.ok(Math.abs(x - 0.5) < 0.01 && Math.abs(y - 0.5) < 0.01);
    point('pointerdown', 2, 720, 66);
    await pause();
    point('pointermove', 1, 760, 66);
    await pause();
    assert.ok(posts().at(-1)[2].fingers[0].x > x + 0.2);
    point('pointerup', 1, 760, 66);
    point('pointerup', 2, 720, 66);
    fire(key(0, '返回'), 'click');
    await pause();
    await pause();
    assert.deepEqual(said(), ['preview 1', 'preview 1 2', 'preview 2', 'preview', 'back']);
    // it is put away with a finger on it: that is lifted
    store.sent.length = 0;
    point('pointerdown', 3, 740, 66);
    await pause();
    zoomOut();
    await pause();
    assert.deepEqual(said(), ['preview 3', 'preview']);
    // a short tap that waits behind a slow request is gone with the picture
    zoomIn(0);
    await picture(1280, 512);
    document.visibilityState = 'visible';
    later();
    store.sent.length = 0;
    const answers = [];
    store.input = () => new Promise((r) => { answers.push(() => r({ ok: true, status: 200, headers: { get: () => 'application/json' }, json: async () => ({}) })); });
    fire(key(0, '返回'), 'click');
    await settle();
    point('pointerdown', 4, 740, 66);
    point('pointerup', 4, 740, 66);
    zoomOut();
    for (let k = 0; k < 4; k++) { await pause(); answers.shift()?.(); }
    assert.deepEqual(said(), ['back']);
    // and so it is with the window minimized
    delete store.input;
    zoomIn(0);
    await picture(1280, 512);
    document.visibilityState = 'visible';
    later();
    store.sent.length = 0;
    store.input = () => new Promise((r) => { answers.push(() => r({ ok: true, status: 200, headers: { get: () => 'application/json' }, json: async () => ({}) })); });
    fire(key(0, '返回'), 'click');
    await settle();
    point('pointerdown', 5, 740, 66);
    point('pointerup', 5, 740, 66);
    document.visibilityState = 'hidden';
    fire(doc, 'visibilitychange');
    for (let k = 0; k < 4; k++) { await pause(); answers.shift()?.(); }
    assert.deepEqual(said(), ['back']);
  } finally {
    delete store.input;
    delete S.info.live_touch;
  }
});

test('typing, closed and opened again while the answers are slow: what was typed before arrives before the next tap', async () => {
  const answers = [];
  try {
    show(on(0, { window: false, engine: 'next' }), on(1));
    const open = async () => { zoomIn(0); await picture(1280, 512); document.visibilityState = 'visible'; later(); };
    const field = () => card(0).screen.querySelector('.typing');
    const tap = () => { for (const [type, timeStamp] of [['pointerdown', 100], ['pointerup', 150]]) fire(card(0).screen, type, { clientX: 740, clientY: 66, timeStamp }); };
    const change = (text) => { field().value += text; fire(field(), 'input'); };
    await open();
    tap();
    fire(field(), 'focus');
    for (let k = 0; k < 4; k++) { await settle(); pass(); }
    store.sent.length = 0;
    store.input = () => new Promise((r) => { answers.push(() => r({ ok: true, status: 200, headers: { get: () => 'application/json' }, json: async () => ({}) })); });
    change('a');
    await settle();
    change('b');
    zoomOut();
    await open();
    tap();
    fire(field(), 'focus');
    change('c');
    for (let k = 0; k < 8; k++) { await settle(); pass(); answers.shift()?.(); }
    await settle();
    assert.deepEqual(posts().map((p) => p[2]).map((b) => (b.type === 'typing' ? b.ops[0].text : b.type)), ['a', 'b', 'typing_end', 'tap', 'c']);
  } finally {
    delete store.input;
    for (const a of answers) a();
    zoomOut();
    for (let k = 0; k < 4; k++) { await settle(); pass(); }
  }
});
test('closed before a tap has been sent: neither it nor the text for the field it was on goes, and that is said', async () => {
  const answers = [];
  try {
    show(on(0, { window: false, engine: 'next' }), on(1));
    zoomIn(0);
    await picture(1280, 512);
    document.visibilityState = 'visible';
    later();
    const field = card(0).screen.querySelector('.typing');
    const tap = () => { for (const [type, timeStamp] of [['pointerdown', 100], ['pointerup', 150]]) fire(card(0).screen, type, { clientX: 740, clientY: 66, timeStamp }); };
    const change = (text) => { field.value += text; fire(field, 'input'); };
    tap();
    fire(field, 'focus');
    for (let k = 0; k < 4; k++) { await settle(); pass(); }
    store.sent.length = 0;
    store.input = () => new Promise((r) => { answers.push(() => r({ ok: true, status: 200, headers: { get: () => 'application/json' }, json: async () => ({}) })); });
    change('a');
    await settle();
    tap(); // another field
    change('secret');
    later();
    zoomOut();
    assert.match(receipt().title, /可能未发送/);
    for (let k = 0; k < 8; k++) { await settle(); pass(); answers.shift()?.(); }
    await settle();
    assert.deepEqual(posts().map((p) => p[2]).map((b) => (b.type === 'typing' ? b.ops[0].text : b.type)), ['a', 'typing_end']);
  } finally {
    delete store.input;
    for (const a of answers) a();
    zoomOut();
    for (let k = 0; k < 4; k++) { await settle(); pass(); }
  }
});
test('a picture that cannot be read: the card says so and a click tries again; a screen that is turned gets another place', async () => {
  show(...five());
  zoomIn(0);
  await picture();
  const c = card(0);
  const wide = layoutNow().tiles[0].h;
  await picture(2, 4);
  assert.ok(layoutNow().tiles[0].h > wide && layoutNow().ratio === 0.5, 'upright');
  store.shot = () => ({ ok: false, status: 500, headers: { get: () => '' }, json: async () => ({ error: { message: '取不到画面', advice: '检查组件' } }) });
  document.visibilityState = 'visible';
  for (let k = 0; k < 2; k++) {
    timers.splice(0).forEach((x) => x.fn());
    await settle();
  }
  assert.deepEqual([c.live.state.fails, c.screen.classList.contains('has-shot'), c.progText.textContent, c.progMore.textContent, c.screen.title], [2, false, '画面加载失败', '重试', '取不到画面\n检查组件']);
  assert.deepEqual([c.acts.screen, c.show.textContent, isOff(key(0, '截图'))], ['retry', '收起', true]);
  fire(c.screen, 'click');
  await picture(2, 4);
  assert.deepEqual([c.live.state.fails, c.screen.classList.contains('has-shot'), c.acts.screen], [0, true, 'tap']);
});

test('the settings of an instance are opened and the cards make room: its card is still to be seen', () => {
  adopt({ mode: 'free', sizes: { 0: 'L', 1: 'L', 2: 'L', 3: 'L' } });
  show(inst(0), inst(1), inst(2), inst(3));
  resized();
  desk.scrollTop = 0;
  const seen = (i) => { const t = layoutNow().tiles.find((x) => x.id === i); return t.y >= desk.scrollTop && t.y + t.h <= desk.scrollTop + desk.clientHeight; };
  openPane({ id: 3 });
  beside = 380;
  resized();
  assert.ok(seen(3), 'where it lies now is scrolled to');
  desk.scrollTop = 0;
  resized();
  assert.equal(desk.scrollTop, 0, 'after that the user scrolls');
  closePane();
  beside = 0;
  resized();
  assert.equal(desk.scrollTop, 0);
});

test('a drag on the enlarged live preview sends one swipe, not a tap at the release point', async () => {
  show(on(0));
  zoomIn(0);
  await picture(1280, 512);
  document.visibilityState = 'visible';
  later(); // a real gesture after the zoom transition
  store.sent.length = 0;
  const screen = card(0).screen;
  fire(screen, 'pointerdown', { clientX: 720, clientY: 58, timeStamp: 100 });
  fire(screen, 'pointermove', { clientX: 740, clientY: 66, timeStamp: 190, buttons: 1 });
  fire(screen, 'pointerup', { clientX: 760, clientY: 74, timeStamp: 280 });
  fire(screen, 'click', { clientX: 760, clientY: 74, detail: 1 });
  await settle();
  assert.deepEqual(posts(), [['POST', '0/input', { type: 'swipe', x: 320, y: 128, to_x: 959, to_y: 383, ms: 180, layout: 'preview' }]]);
});


test('cancellation and a card that stops during a preview gesture do not turn it into a click', async () => {
  show(on(0));
  zoomIn(0);
  await picture(1280, 512);
  const screen = card(0).screen;
  const start = () => fire(screen, 'pointerdown', { clientX: 720, clientY: 58, timeStamp: 100 });
  const end = () => {
    fire(screen, 'pointerup', { clientX: 760, clientY: 74, timeStamp: 280 });
    fire(screen, 'click', { clientX: 760, clientY: 74, detail: 1 });
  };
  store.sent.length = 0;
  start(); end(); // the zoom transition is still quiet
  assert.deepEqual(posts(), []);
  later();
  start();
  fire(screen, 'pointercancel');
  end();
  assert.deepEqual(posts(), []);
  start();
  assert.equal(screen.captured, 1);
  show(inst(0)); // the very same screen control is now a start button
  end();
  assert.deepEqual(posts(), []);
  start();
  fire(screen, 'click', { detail: 1 }); // an actual later click on the offline card still starts it
  assert.equal(posts().at(-1)[1], '0/start');
});


// Delay the actual input route so this exercises HTTP submission order, not merely invocation order.
const inputPosts = () => posts().filter(([, path]) => path.endsWith('/input')).map(([, path, body]) => [path, body.type]);
const deferInputs = () => {
  const waiting = [];
  store.input = (i, body) => new Promise((resolve) => waiting.push({ i, body, answer(ok = true) {
    resolve({ ok, status: ok ? 200 : 409, headers: { get: () => 'application/json' },
      json: async () => ok ? {} : { error: { code: 'busy', message: 'input failed' } } });
  } }));
  return waiting;
};
const dragPreview = (i) => {
  const screen = card(i).screen;
  fire(screen, 'pointerdown', { clientX: 720, clientY: 58, timeStamp: 100 });
  fire(screen, 'pointerup', { clientX: 760, clientY: 74, timeStamp: 2500 });
};
const tapPreview = (i) => {
  const screen = card(i).screen;
  fire(screen, 'pointerdown', { clientX: 740, clientY: 66, timeStamp: 3000 });
  fire(screen, 'pointerup', { clientX: 740, clientY: 66, timeStamp: 3050 });
};
const visiblePicture = async (...size) => { await picture(...size); document.visibilityState = 'visible'; };
const startPair = async (instances = [on(0)]) => {
  show(...instances); zoomIn(0); await visiblePicture(1280, 512); later(); store.sent.length = 0;
  const waiting = deferInputs();
  dragPreview(0); tapPreview(0); await settle();
  assert.deepEqual(inputPosts(), [['0/input', 'swipe']], 'tap cannot overtake the swipe');
  return waiting;
};
const release = async (waiting, ok = true) => { waiting.shift().answer(ok); await settle(); };
const first = [['0/input', 'swipe']];
const both = [...first, ['0/input', 'tap']];

test('preview input is sent in order while a real swipe request is awaiting its response', async () => {
  const waiting = await startPair();
  fire(keys(0)[1], 'click'); await settle();
  assert.deepEqual(inputPosts(), first, 'home cannot overtake the swipe');
  await visiblePicture(1280, 512); // new frame of the same layout
  await release(waiting); assert.deepEqual(inputPosts(), both);
  await release(waiting); assert.deepEqual(inputPosts(), [...both, ['0/input', 'key']]);
  await release(waiting);
});

test('an input error still allows the next queued input to be sent', async () => {
  const waiting = await startPair();
  await release(waiting, false); assert.deepEqual(inputPosts(), both);
  await release(waiting);
});

test('returning to the same visible preview does not send a queued gesture from before it was hidden', async () => {
  const waiting = await startPair();
  document.visibilityState = 'hidden'; fire(doc, 'visibilitychange');
  await visiblePicture(1280, 512); // same layout token and screen size after restore
  await release(waiting); assert.deepEqual(inputPosts(), first);
  tapPreview(0); await settle(); assert.deepEqual(inputPosts(), both);
  await release(waiting);
});

test('a different displayed instance can receive its own input; the old preview sends no queued tap', async () => {
  const waiting = await startPair([on(0), on(1)]);
  zoomIn(1); await visiblePicture(1280, 512); later();
  tapPreview(1); await settle();
  const expected = [...first, ['1/input', 'tap']];
  assert.deepEqual(inputPosts(), expected);
  await release(waiting); assert.deepEqual(inputPosts(), expected);
  await release(waiting);
});

test('a turned screen invalidates already queued coordinates, even if its original layout returns', async () => {
  const waiting = await startPair();
  // A 180-degree turn can keep the pixel dimensions and still change the layout token.
  await visiblePicture(1280, 512, 'turned'); await visiblePicture(1280, 512, 'preview');
  await release(waiting); assert.deepEqual(inputPosts(), first);
  tapPreview(0); await settle(); assert.deepEqual(inputPosts(), both);
  await release(waiting);
});

test('a stopped instance cannot receive an already queued preview gesture after it comes back', async () => {
  const waiting = await startPair();
  show(inst(0)); show(on(0)); await visiblePicture(1280, 512);
  await release(waiting); assert.deepEqual(inputPosts(), first);
  tapPreview(0); await settle(); assert.deepEqual(inputPosts(), both);
  await release(waiting);
});


test('a failed frame read invalidates waiting coordinates even when the preview recovers in the same orientation', async () => {
  const waiting = await startPair();
  store.shot = () => ({ ok: false, status: 500, headers: { get: () => '' },
    json: async () => ({ error: { message: 'screenshot failed' } }) });
  pass(); await settle();
  assert.equal(card(0).live.state.fails, 1);
  await visiblePicture(1280, 512);
  await release(waiting); assert.deepEqual(inputPosts(), first);
  tapPreview(0); await settle(); assert.deepEqual(inputPosts(), both);
  await release(waiting);
});


test('the preview rate is chosen only on the enlarged raw picture and follows the next enlarged card', async () => {
  show(on(0), on(1)); zoomIn(0); await visiblePicture(1280,512);
  const choice = i => card(i).el.querySelector('.preview-rate');
  const rate = choice(0);
  assert.equal(rate.value, '15');
  assert.deepEqual(rate.querySelectorAll('option').map(x => x.value), ['15','30','60']);
  rate.value = '60'; fire(rate,'change'); await settle(); pass(); await settle();
  assert.equal(choice(0).value,'60');
  zoomIn(1); await visiblePicture(1280,512);
  assert.equal(choice(0),null); assert.equal(choice(1).value,'60');
  choice(1).value='15';fire(choice(1),'change');await settle();
  zoomOut();
  S.info={live_screenshots:false};
  try {zoomIn(0); assert.equal(choice(0),null,'PNG preview does not offer raw FPS targets');}
  finally {zoomOut();S.info=null;}
});

test('a long press on the enlarged headless preview sends one same-point swipe before the next tap', async () => {
  show(on(0, { window: false, engine: 'next' }));
  zoomIn(0); await visiblePicture(1280, 512); later();
  store.sent.length = 0;
  const waiting = deferInputs();
  const screen = card(0).screen;
  fire(screen, 'pointerdown', { clientX: 720, clientY: 58, timeStamp: 100 });
  fire(screen, 'pointermove', { clientX: 724, clientY: 59, timeStamp: 300, buttons: 1 });
  fire(screen, 'pointerup', { clientX: 724, clientY: 59, timeStamp: 800 });
  fire(screen, 'click', { clientX: 724, clientY: 59, detail: 1 });
  await settle();
  const hold = ['POST', '0/input', { type: 'swipe', x: 320, y: 128, to_x: 320, to_y: 128, ms: 700, layout: 'preview' }];
  assert.deepEqual(posts(), [hold]);
  tapPreview(0); await settle();
  assert.deepEqual(posts(), [hold], 'a later tap cannot overtake the hold');
  await release(waiting);
  assert.deepEqual(posts(), [hold, ['POST', '0/input', { type: 'tap', x: 640, y: 256, layout: 'preview' }]]);
  await release(waiting);
});

for (const mode of ['list', 'free']) test('a drawn preview folded into ' + mode + ' releases its unused full-size still', async () => {
  adopt({ mode, sizes: { 0: 'S' } });
  show(on(0));
  assert.equal(sizes()[0], mode === 'list' ? 'R' : 'S');
  zoomIn(0);
  await picture(1280, 720);
  const c = card(0), old = c.live;
  assert.equal(old.state.drawn, true);
  zoomOut();
  assert.equal(sizes()[0], mode === 'list' ? 'R' : 'S');
  assert.equal(c.still, null, mode + ' has no picture');
  assert.ok(!c.screen.contains(old.el), 'the full-size canvas is detached');
  zoomIn(0);
  assert.notEqual(c.live, old);
  assert.equal(c.live.el.hidden, true, 'wait for the new picture, not a stale canvas');
  assert.equal(c.live.state.drawn, false);
  await picture(720, 1280);
  assert.deepEqual([c.live.state.drawn, c.live.el.width, c.live.el.height], [true, 720, 1280]);
  zoomOut();
  show();
});

test('picture-bearing cards retain their still between live and thumbnail; changing to list releases it', async () => {
  adopt({ mode: 'free', sizes: { 0: 'M', 1: 'M' } });
  show(on(0), on(1));
  zoomIn(0);
  await picture();
  const first = card(0).live;
  zoomIn(1);
  assert.equal(sizes()[0], 'T');
  assert.equal(card(0).still, first, 'a visible T card keeps the transition picture');
  assert.equal(first.el.hidden, false);
  await picture();
  const second = card(1).live;
  zoomOut();
  assert.equal(sizes()[1], 'M');
  assert.equal(card(1).still, second, 'a visible M card also keeps it until its thumbnail arrives');
  adopt({ mode: 'list' });
  renderGrid();
  assert.equal(card(0).still, null);
  assert.equal(card(1).still, null);
  assert.ok(!card(0).screen.contains(first.el) && !card(1).screen.contains(second.el));
});

test('an ordinary picture card still drops its transition image when its instance stops', async () => {
  adopt({ mode: 'free', sizes: { 0: 'M' } });
  show(on(0));
  zoomIn(0);
  await picture();
  const c = card(0), old = c.live;
  zoomOut();
  assert.equal(c.still, old);
  show(inst(0));
  assert.equal(c.still, null);
  assert.ok(!c.screen.contains(old.el));
  show(on(0));
  zoomIn(0);
  assert.equal(c.live.state.drawn, false);
  await picture();
  assert.equal(c.live.state.drawn, true);
});
