// node --test scripts/test_pane_ui.mjs: the panel on the right (pane.js), the settings page of an instance (pane-settings.js,
// inst-rows.js, edits.js). The pages behind its rows: test_pane_pages.mjs. The real modules, on as much of a page as they need.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { beforeEach, test } from 'node:test';

// ---- the page
class Target {
  constructor() { this.handlers = []; }
  addEventListener(type, fn, options = {}) {
    if (options.signal?.aborted) return;
    const x = { type, fn };
    this.handlers.push(x);
    options.signal?.addEventListener('abort', () => { this.handlers = this.handlers.filter((q) => q !== x); });
  }
}
class Text { constructor(data) { this.data = data; } get textContent() { return this.data; } }
class Element extends Target {
  constructor(tag) {
    super();
    Object.assign(this, { tagName: tag.toUpperCase(), childNodes: [], parentNode: null, attrs: new Map(), dataset: {}, style: {}, inert: false, scrollTop: 0, offsetWidth: 800, offsetHeight: 200, clientHeight: 600, scrollHeight: 600, v: '' });
    // out of node's sight: an assertion that fails writes out all it can reach, the whole page again and again until there is
    // no memory left. made keeps two elements different all the same
    this.made = Element.made = (Element.made || 0) + 1;
    for (const k of ['childNodes', 'parentNode', 'card', 'handlers']) Object.defineProperty(this, k, { value: this[k], writable: true });
    this.classList = {
      contains: (c) => this.className.split(' ').includes(c), add: (...l) => l.forEach((c) => this.classList.toggle(c, true)), remove: (...l) => l.forEach((c) => this.classList.toggle(c, false)),
      toggle: (c, on = !this.classList.contains(c)) => { const l = this.className.split(' ').filter((x) => x && x !== c); this.className = (on ? [...l, c] : l).join(' '); },
    };
  }
  scrollTo({ top }) { this.scrollTop = top; }
  get className() { return this.attrs.get('class') || ''; }
  set className(v) { this.attrs.set('class', v); }
  get id() { return this.attrs.get('id') || ''; }
  get title() { return this.attrs.get('title') || ''; }
  set title(v) { this.attrs.set('title', v); }
  get hidden() { return this.attrs.has('hidden'); }
  set hidden(v) { if (v) { this.attrs.set('hidden', ''); if (this.contains(document.activeElement)) document.activeElement = document.body; } else this.attrs.delete('hidden'); }
  get disabled() { return this.attrs.has('disabled'); }
  set disabled(v) { if (v) this.attrs.set('disabled', ''); else this.attrs.delete('disabled'); }
  get tabIndex() { return Number(this.attrs.get('tabindex') ?? (/^(BUTTON|INPUT|SELECT)$/.test(this.tagName) ? 0 : -1)); }
  set tabIndex(v) { this.attrs.set('tabindex', String(v)); }
  get children() { return this.childNodes.filter((n) => n instanceof Element); }
  get firstChild() { return this.childNodes[0] || null; }
  get firstElementChild() { return this.children[0] || null; }
  get lastChild() { return this.childNodes.at(-1) || null; }
  get lastElementChild() { return this.children.at(-1) || null; }
  get nextSibling() { const l = this.parentNode?.childNodes || []; return l[l.indexOf(this) + 1] || null; }
  get parentElement() { return this.parentNode; }
  get isConnected() { return document.body.contains(this); }
  get textContent() { return this.childNodes.map((n) => n.textContent).join(''); }
  set textContent(t) { this.childNodes = t === '' ? [] : [new Text(String(t))]; }
  get value() { return this.v; }
  set value(v) { this.v = String(v); }
  set innerHTML(t) { for (const [, c] of t.matchAll(/class="(\w+)"/g)) { const x = new Element('g'); x.className = c; this.append(x); } }
  hasAttribute(k) { return this.attrs.has(k); }
  getAttribute(k) { return this.attrs.get(k) ?? null; }
  setAttribute(k, v) { this.attrs.set(k, String(v)); if (k.startsWith('data-')) this.dataset[k.slice(5)] = String(v); }
  removeAttribute(k) { this.attrs.delete(k); }
  insertBefore(n, ref) {
    if (n.contains?.(document.activeElement) && n.parentNode) document.activeElement = document.body;
    n.remove?.();
    n.parentNode = this;
    this.childNodes.splice(ref ? this.childNodes.indexOf(ref) : this.childNodes.length, 0, n);
  }
  append(...l) { for (const n of l) this.insertBefore(typeof n === 'string' ? new Text(n) : n, null); }
  prepend(n) { this.insertBefore(n, this.firstChild); }
  before(n) { this.parentNode.insertBefore(n, this); }
  replaceChildren(...l) { for (const n of [...this.childNodes]) n.remove ? n.remove() : 0; this.childNodes = []; this.append(...l); }
  remove() { if (this.contains(document.activeElement)) document.activeElement = document.body; const p = this.parentNode; if (p) p.childNodes.splice(p.childNodes.indexOf(this), 1); this.parentNode = null; }
  contains(n) { for (; n; n = n.parentNode) if (n === this) return true; return false; }
  matches(q) {
    if (q.includes(':open')) return this === opened;
    return q.split(',').some((part) => {
      const last = part.trim().split(/\s+/).at(-1);
      const m = /^([a-z0-9]*)(#[\w-]+)?((?:\.[\w-]+)*)(?:\[([\w-]+)(?:="([^"]*)")?\])?$/.exec(last);
      if (!m) return false;
      const [, tag, id, cls, attr, value] = m;
      return (!tag || this.tagName === tag.toUpperCase()) && (!id || this.attrs.get('id') === id.slice(1)) && cls.split('.').filter(Boolean).every((c) => this.classList.contains(c))
        && (!attr || (value === undefined ? this.hasAttribute(attr) : this.getAttribute(attr) === value));
    });
  }
  closest(q) { for (let n = this; n instanceof Element; n = n.parentNode) if (n.matches(q)) return n; return null; }
  querySelectorAll(q) { return this.children.flatMap((c) => [...(c.matches(q) ? [c] : []), ...c.querySelectorAll(q)]); }
  querySelector(q) { return this.querySelectorAll(q)[0] || null; }
  focus() {
    const was = document.activeElement;
    if (was === this || this.inHidden()) return;
    document.activeElement = this;
    if (was instanceof Element) fire(was, 'focusout', { relatedTarget: this });
  }
  inHidden() { for (let n = this; n; n = n.parentNode) if (n.hidden) return true; return false; }
  select() { this.selected = true; }
  scrollIntoView() { this.seen = (this.seen || 0) + 1; }
  showModal() { this.open = true; }
  close() { this.open = false; }
  getClientRects() { return [1]; }
  getBoundingClientRect() { return { left: 700, top: 50, right: 780, bottom: 82, width: 80, height: 32 }; }
}
let opened = null; // a list that is open
const win = new Target();
const doc = new Target();
const server = { sent: [], answer: {}, refuse: {} };
let timers = [];
let frames = [];
const byId = {};
let clock = 0;
const realNow = performance.now.bind(performance);
performance.now = () => clock || realNow();
Object.assign(globalThis, {
  window: globalThis, innerWidth: 1180, innerHeight: 760, addEventListener: win.addEventListener.bind(win), matchMedia: () => ({ matches: false }),
  getComputedStyle: () => ({ paddingLeft: '18px', paddingRight: '18px', paddingTop: '4px', paddingBottom: '18px', marginBottom: '0px' }),
  requestAnimationFrame: (fn) => frames.push(fn), setInterval: () => 0, IntersectionObserver: class { observe() {} unobserve() {} },
  document: Object.assign(doc, { documentElement: new Element('html'), createElement: (t) => new Element(t), createElementNS: (_, t) => new Element(t), createTextNode: (t) => new Text(t), activeElement: null, visibilityState: 'hidden',
    getElementById: (id) => (byId[id] ||= new Element('input')), querySelector: (q) => document.body.querySelector(q) }),
  fetch: async (path, init) => {
    const body = init.body ? JSON.parse(init.body) : undefined;
    server.sent.push([init.method, path, body]);
    const key = (init.method || 'GET') + ' ' + path;
    if (server.refuse[key]) return { ok: false, status: 409, headers: { get: () => 'application/json' }, json: async () => ({ error: { code: 'busy', message: server.refuse[key] } }) };
    let answer = server.answer[key];
    if (typeof answer === 'function') answer = await answer(body);
    if (answer === undefined) {
      const i = Number(/instances\/(\d+)/.exec(path)?.[1] ?? -1);
      const now = S.list?.instances.find((x) => x.index === i);
      if (init.method === 'PATCH') answer = { instance: patched(now, body), applies_next_boot: now.running };
      else if (init.method === 'POST') answer = { id: 'j' + server.sent.length, index: i, kind: path.split('/').at(-1), state: 'running', created_at: '2026-01-01T00:00:00Z', progress: body?.grace ? { step: 'grace' } : null };
      else answer = {};
    }
    return { ok: true, status: 200, headers: { get: () => 'application/json' }, json: async () => answer };
  },
});
// what the server makes of a change: name and diagnostics are the instance's own, the density is kept as chosen
function patched(inst, { title, diagnostics, boss_key: key, dpi, data_disk_auto: auto, ...rest }) {
  return { ...inst, ...(title !== undefined && { title: title || inst.name }), ...(diagnostics !== undefined && { diagnostics }), ...(key !== undefined && { boss_key: key }),
    config: { ...inst.config, ...rest, ...(dpi && { dpi_setting: dpi }), ...(auto && { data_disk_mode: 'auto' }) } };
}
globalThis.setTimeout = (fn, ms) => { const t = { fn, ms }; timers.push(t); return t; };
globalThis.clearTimeout = (t) => { timers = timers.filter((x) => x !== t); };
// everything that is waiting: answers of the server, frames, short timers
async function settle() {
  for (let k = 0; k < 6; k++) {
    for (let n = 0; n < 4; n++) await new Promise((r) => { setImmediate(r); });
    const due = timers.filter((t) => !(t.ms > 500));
    timers = timers.filter((t) => t.ms > 500);
    for (const t of due) t.fn();
    for (const fn of frames.splice(0)) fn();
  }
}

const app = document.body = new Element('body');
const box = new Element('main');
const grid = new Element('div');
const host = new Element('aside');
document.documentElement = new Element('html');
app.append(box, host);
box.append(grid);
host.setAttribute('id', 'pane');
host.className = 'pane';
host.hidden = true;

function fire(target, type, more = {}) {
  const e = { type, target, detail: 1, button: 0, defaultPrevented: false, stopped: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; }, stopImmediatePropagation() { this.stopped = true; }, ...more };
  for (let n = target; n; n = n.parentNode) {
    if (e.stopped) return e;
    for (const x of n.handlers.filter((q) => q.type === type)) x.fn(e);
  }
  for (const n of [doc, win]) if (!e.stopped) for (const x of n.handlers.filter((q) => q.type === type)) x.fn(e);
  return e;
}

const i18n = await import('../internal/ui/web/js/i18n.js');
const { T } = await import('../internal/ui/web/js/copy.js');
const { S, subscribe } = await import('../internal/ui/web/js/store.js');
const { initUI } = await import('../internal/ui/web/js/ui.js');
const { h } = await import('../internal/ui/web/js/dom.js');
const { initGrid, renderGrid, allCards, moreOf } = await import('../internal/ui/web/js/cards.js');
const { adopt, desk } = await import('../internal/ui/web/js/desk.js');
const { initArrange } = await import('../internal/ui/web/js/arrange.js');
const { initPane, openPane, closePane, updatePane, paneAt } = await import('../internal/ui/web/js/pane.js');
const { PAGES } = await import('../internal/ui/web/js/pages.js');
const { settings } = await import('../internal/ui/web/js/pane-settings.js');
const edits = await import('../internal/ui/web/js/edits.js');
const batch = await import('../internal/ui/web/js/batch.js');
const { quickRows, moreRows, systemRows, powerRow, removal } = await import('../internal/ui/web/js/inst-rows.js');
const { collect, dropReceipt } = await import('../internal/ui/web/js/notices.js');
const { openDelete } = await import('../internal/ui/web/js/delete.js');

// a page of a page, as another file would add it
const steps = [];
PAGES['inst.one'] = { title: 'One', open: (ctx) => {
  const go = h('button', { 'data-page': 'one.two', onclick: () => ctx.go('one.two') });
  ctx.signal.addEventListener('abort', () => steps.push('aborted'));
  return { body: [go, h('p', { text: 'first' })], update: (inst) => steps.push('update ' + inst.title), close: () => steps.push('close') };
} };
PAGES['inst.one.two'] = { title: (inst) => 'Two of ' + inst.title, open: () => ({ body: h('p', { text: 'second' }), update() {} }) };

byId.toasts = new Element('div');
initUI();
initGrid(grid);
initArrange(grid, () => false);
initPane(host, PAGES, ({ id }) => moreOf(id) || grid.querySelector('.act-more'));
subscribe(() => { renderGrid(); updatePane(); });

// ---- instances
const NEXT = { known: true, clone: true, boot: true, resume: true, bridge: true, play_store: false, kernelsu: false, app_proxy: true, proxy_next_boot: true, app_keepalive: true,
  smart_memory_optimization: true, diagnostics: true, gles32: false, disk: { info: true, compact: true, grow: true }, keymap: true, keymap_manage: true,
  min_cpu: 1, max_cpu: 6, default_cpu: 6, min_memory_mb: 1024, max_memory_mb: 8192, default_memory_mb: 6144, memory_choices: [1024, 1536, 2048, 3072, 4096, 6144, 8192],
  min_fps: 15, max_fps: 500, default_fps: 60, fps_choices: [15, 30, 60, 75, 90, 100, 120, 144, 165, 180, 200, 240, 280, 300, 360, 480, 500] };
const UNKNOWN = { known: false, disk: {} };
const inst = (index, { config, ...more } = {}) => ({ index, name: 'mas_' + index, title: '实例 ' + index, status: 'offline', running: false, initialized: true, busy: '', bridge: 'installed', boss_key: 'Ctrl+Alt+Shift+' + index,
  data_space: { host_bytes: 23 * 2 ** 30 }, app_proxy: null, config: { cpu: 6, memory_mb: 6144, fps: 60, resolution: 720, data_disk_mode: 'auto', data_partition_gb: 256, sound: 'off', ...config }, ...more });
const next = (index, { config, ...more } = {}) => inst(index, { engine: 'next', engine_caps: NEXT, bridge: 'off', play_store: true, next_app_root: { enabled: false },
  config: { next_translator: 'auto', show_window_fps: false, device_profile: 'default', ...config }, ...more });
const ON = { status: 'online', running: true, window: true };
const show = async (...instances) => { S.list = { root: 'X:\\ModAVD', instances, keymap_supported: true, game_import_supported: true, preview_engines: true }; renderGrid(); updatePane(); await settle(); };
const change = async (i, more) => { S.list = { ...S.list, instances: S.list.instances.map((x) => (x.index === i ? { ...x, ...more, config: { ...x.config, ...more.config } } : x)) }; renderGrid(); updatePane(); await settle(); };
const job = (i, kind, more = {}) => { S.jobs.set('x' + i, { id: 'x' + i, index: i, kind, state: 'running', created_at: '2026-01-02T00:00:00Z', ...more }); };

// ---- what is on the page
const seen = (el) => !el.inHidden();
const all = (q) => host.querySelectorAll(q).filter(seen);
const groups = () => all('.sec').map((x) => x.querySelector('h3')?.childNodes[0].textContent).filter(Boolean);
const names = () => all('.line').map((x) => (x.querySelector('.line-name').children[0]).textContent);
const line = (name) => all('.line').find((x) => x.querySelector('.line-name').children[0].textContent === name);
const control = (name) => line(name).lastElementChild;
const later = (name) => { const mark = line(name).querySelector('.line-later'); return seen(mark) ? mark.textContent : ''; };
const button = (text, from = host) => from.querySelectorAll('button').filter(seen).find((x) => x.textContent === text);
const click = async (el, more) => { clock += 1000; fire(el, 'click', more); await settle(); };
const pick = async (name, value) => { const el = control(name); el.value = String(value); fire(el, 'change'); await settle(); };
const choose = async (label, text) => click(all('.radios').find((x) => x.getAttribute('aria-label') === label).children.find((x) => x.textContent === text));
const chosen = (label) => all('.radios').find((x) => x.getAttribute('aria-label') === label).children.find((x) => x.getAttribute('aria-checked') === 'true')?.textContent;
const values = (el) => el.querySelectorAll('option').map((x) => x.value).filter(Boolean);
const isOff = (el) => el.getAttribute('aria-disabled') === 'true';
const ask = () => all('.ask')[0];
const foot = () => all('.pane-foot')[0];
const more = (i) => allCards().find((c) => c.i === i).more;
const patches = () => server.sent.filter(([m]) => m === 'PATCH').map(([, path, body]) => [Number(/(\d+)$/.exec(path)[1]), body]);
const posts = () => server.sent.filter(([m]) => m === 'POST').map(([, path, body]) => [path, body]);
const said = () => JSON.stringify(collect({}).filter((x) => x.key.startsWith('told')));
const dialog = () => document.body.querySelectorAll('dialog').filter((x) => x.open).at(-1);
const key = (el, k, extra) => fire(el, 'keydown', { key: k, code: k, ...extra });

beforeEach(async () => {
  for (const d of document.body.querySelectorAll('dialog')) if (d.open) fire(d, 'close');
  closePane();
  for (const i of [0, 1, 2, 3]) edits.discard(i);
  for (const x of collect({}).filter((q) => q.key.startsWith('told'))) dropReceipt(Number(x.key.slice(4)));
  Object.assign(S, { jobs: new Map(), pending: {}, check: null, conn: 'open', info: null, components: { kernelsu: { install_supported: true, ready: true } }, proxyMarks: {} });
  Object.assign(server, { sent: [], refuse: {}, answer: { 'GET /api/boss-keys': { supported: true, taken: [] }, 'GET /api/instances/0/keymap': { enabled: true, activeProfileId: 'a', profiles: [{ id: 'a', name: '基建' }] } } });
  opened = null;
  steps.length = 0;
  document.activeElement = app;
  adopt({});
  await settle();
  server.sent.length = 0;
});

// ---- opening and closing
test('⋯ opens the panel beside the cards, once more closes it, that of another instance goes there', async () => {
  await show(next(0), inst(1));
  assert.equal(host.hidden, true);
  assert.deepEqual([more(0).getAttribute('aria-expanded'), more(0).getAttribute('aria-controls'), more(0).title, more(0).getAttribute('aria-label')], ['false', 'pane', '更多', '「实例 0」的设置']);
  await click(more(0));
  assert.equal(host.hidden, false);
  assert.equal(host.getAttribute('aria-label'), '「实例 0」，设置');
  const open = () => [0, 1].map((i) => allCards().find((c) => c.i === i).el.classList.contains('is-open'));
  assert.deepEqual([open(), more(0).getAttribute('aria-expanded')], [[true, false], 'true']);
  await click(more(1));
  assert.deepEqual([open(), host.querySelector('.pane-name').textContent], [[false, true], '实例 1']);
  await click(more(1));
  assert.deepEqual([host.hidden, open(), paneAt()], [true, [false, false], null]);
  await click(more(0));
  await click(host.querySelector('.pane-x'));
  assert.equal(host.hidden, true);
});

test('by the keyboard the focus goes into the panel, and back to ⋯ when it closes; the mouse does not move it', async () => {
  await show(next(0), inst(1));
  more(1).focus();
  await click(more(1), { detail: 0 });
  assert.ok(document.activeElement === host);
  button('应用').focus();
  const e = key(document.activeElement, 'Escape');
  await settle();
  assert.deepEqual([e.defaultPrevented, host.hidden, document.activeElement === more(1)], [true, true, true]);
  more(0).focus();
  await click(more(0));
  assert.ok(document.activeElement === more(0));
  assert.equal(key(more(0), 'Escape').defaultPrevented, true); // the focus is still on the card
  assert.deepEqual([host.hidden, document.activeElement === more(0)], [true, true]);
  assert.equal(key(more(0), 'Escape').defaultPrevented, false, 'closed, it takes no key');
  await click(more(0));
  opened = control('内存'); // Escape is for the open list
  opened.focus();
  const list = key(opened, 'Escape');
  assert.deepEqual([host.hidden, list.defaultPrevented, list.stopped], [false, false, true], 'nothing behind it closes either');
});

test('an instance that is being made or was not finished has no settings: ⋯ is off, and an open panel closes', async () => {
  await show(inst(0), inst(1, { status: 'create_failed' }), inst(2, { status: 'creating', running: true }));
  for (const i of [1, 2]) {
    assert.deepEqual([isOff(more(i)), more(i).title], [true, T.card.moreOff]);
    await click(more(i));
    assert.equal(openPane({ id: i }), false);
  }
  assert.equal(host.hidden, true);
  assert.equal(openPane({ id: 7 }), false, 'no such instance');
  openPane({ id: 0 });
  await change(0, { status: 'creating' });
  assert.equal(host.hidden, true);
});

test('the instance is deleted elsewhere: the panel closes, the focus is not lost and its changes are forgotten', async () => {
  await show(next(0), next(1));
  openPane({ id: 0 });
  await pick('内存', 4096);
  control('内存').focus();
  await show(next(1));
  assert.deepEqual([host.hidden, document.activeElement === more(1)], [true, true]);
  await show(next(0), next(1));
  openPane({ id: 0 });
  await settle();
  assert.deepEqual([control('内存').value, foot()?.textContent], ['6144', undefined]);
});

// ---- the page contract (pane.js): what another page can rely on
test('a page deeper: the arrow, the name behind the title, and back where it was', async () => {
  await show(next(0));
  assert.equal(openPane({ id: 0, page: 'nowhere' }), false);
  openPane({ id: 0, page: 'one' }, true);
  await settle();
  const title = () => [host.querySelector('h2').children.map((x) => x.textContent), host.querySelector('.pane-back').hidden];
  assert.deepEqual(title(), [['One', '实例 0'], false]);
  const body = host.querySelector('.pane-body');
  body.scrollTop = 140;
  const entry = host.querySelector('[data-page="one.two"]');
  entry.focus();
  steps.length = 0;
  await click(entry);
  assert.deepEqual([steps, title(), body.scrollTop, body.textContent], [['aborted', 'close'], [['Two of 实例 0', '实例 0'], false], 0, 'second']);
  assert.ok(document.activeElement === host.querySelector('.pane-back'));
  await click(host.querySelector('.pane-back'));
  assert.deepEqual([paneAt().page, body.scrollTop, document.activeElement?.getAttribute('data-page')], ['one', 140, 'one.two']);
  await change(0, { title: '新名字' });
  assert.equal(steps.at(-1), 'update 新名字');
  key(document.activeElement, 'Escape'); // a step back, then closed
  assert.deepEqual([paneAt().page, host.hidden], ['', false]);
  key(host, 'Escape');
  assert.equal(host.hidden, true);
});

// ---- which rows there are
const PERF = ['内存', '处理器', '帧率', '分辨率', '显示大小（DPI）', '方向'];
test('Android 17: its rows, in this order', async () => {
  await show(next(0));
  openPane({ id: 0 });
  await settle();
  assert.deepEqual(host.querySelector('.quick').children.map((x) => x.textContent), ['应用', '导入游戏', '打开文件夹', '后台开机']);
  assert.deepEqual(groups(), ['卡片大小', '性能', '显示', '声音', '运行', '更多', '系统']);
  assert.deepEqual(names(), [...PERF, '保持应用运行', '智能优化内存', '显示帧率', '诊断模式', '按键映射', '应用代理', '存储空间', '老板键', '机型', '复制实例', 'ARM64 转译层', '应用 root 权限', '实例信息']);
  const value = (name) => line(name).querySelector('.line-value').textContent;
  assert.deepEqual(['按键映射', '应用代理', '存储空间', '老板键', '机型', '复制实例', '应用 root 权限', '实例信息'].map(value), ['基建', '已关闭', '已占用 23 GB', 'Ctrl+Alt+Shift+0', '系统默认', '', '已关闭', '']);
});

test('后台运行 and 打开窗口: the window of an Android 17 instance goes and comes back while it runs', async () => {
  await show(next(0), inst(1, ON));
  S.list.arrange_windows_supported = true;
  const row = () => quickRows(S.list.instances[0]).find((x) => x.key === 'window');
  assert.deepEqual([row().label, row().disabled], ['后台开机', false], 'it is off');
  await change(0, { status: 'starting', running: true });
  assert.deepEqual([row().label, row().disabled, row().title], ['后台开机', true, T.menu.taken], 'on its way');
  await change(0, ON);
  openPane({ id: 0 });
  await settle();
  server.sent.length = 0;
  assert.equal(button('后台运行').title, T.stage.winOffWhy);
  fire(button('后台运行'), 'click');
  fire(button('后台运行'), 'click');
  await settle();
  assert.deepEqual(server.sent.map(([method, path]) => [method, path]), [['DELETE', '/api/instances/0/window']], 'a double click is one');
  assert.equal(isOff(button('后台运行')), true, 'and takes none for a moment');
  for (const x of timers.filter((x) => x.ms === 800)) x.fn();
  await settle();
  await change(0, { window: false });
  assert.deepEqual([button('后台运行'), button('打开窗口').title], [undefined, T.stage.winOnWhy]);
  await click(button('打开窗口'));
  assert.deepEqual(server.sent.at(-1).slice(0, 2), ['POST', '/api/instances/0/window']);
  job(0, 'clone');
  assert.deepEqual([row().disabled, row().title], [true, T.menu.taken]);
  S.jobs.clear();
  for (const x of timers.filter((x) => x.ms === 800)) x.fn();
  await settle();
  assert.equal(row().disabled, false);
  await change(0, { busy: 'stopping' }); // shut down from the command line: no task here
  assert.deepEqual([row().disabled, row().title], [true, T.menu.taken]);
  await change(0, { busy: '' });
  assert.ok(!quickRows(S.list.instances[1]).some((x) => x.key === 'window'), 'Android 14 cannot');
  S.list.arrange_windows_supported = false;
  assert.equal(row(), undefined, 'only on Windows');
});

test('老板键: on Windows also without a tray icon for an instance that has one, else where the manager has them', async () => {
  await show(next(0), next(1, { boss_key: '' }));
  const there = (boss) => S.list.instances.map((x) => moreRows(x, { boss }).some((row) => row.key === 'boss'));
  for (const [capabilities, has] of [[undefined, true], [{ windows_features: true }, true], [{ windows_features: false }, false]]) { // undefined: an older back end
    S.list = { ...S.list, capabilities };
    assert.deepEqual([there(null), there(true), there(false)], [[has, false], [true, true], [has, false]], JSON.stringify(capabilities));
  }
});

test('Android 14: KernelSU, Play Store and OpenGL ES instead of what only the new one has', async () => {
  await show(inst(0, { app_proxy: { enabled: true, server: 'socks5://127.0.0.1:7890', apps: 2 }, boss_key: '' }));
  server.answer['GET /api/boss-keys'] = { supported: true, taken: [] };
  openPane({ id: 0 });
  await settle();
  assert.deepEqual(names(), [...PERF, '保持应用运行', '诊断模式', '按键映射', '应用代理', '存储空间', '老板键', 'KernelSU', 'Play 商店', 'OpenGL ES 版本', '实例信息']);
  const value = (name) => line(name).querySelector('.line-value').textContent;
  assert.deepEqual(['应用代理', '老板键', 'KernelSU', 'Play 商店', 'OpenGL ES 版本'].map(value), ['2 个应用', '未设置', '未启用', '未安装', '3.1']);
  await change(0, { kernelsu: true, play_store: true, gles32: true });
  assert.deepEqual(['KernelSU', 'Play 商店', 'OpenGL ES 版本'].map(value), ['已启用', '已安装', '3.2']);
  await change(0, { kernelsu: false, kernelsu_partial: true, play_store: false, play_store_partial: true });
  assert.deepEqual(['KernelSU', 'Play 商店'].map(value), ['未启用', '安装不完整']);
  await change(0, ON);
  S.proxyMarks = { 0: { index: 0, tone: 'err', text: 'x' } }; // something else is wrong with it: its page says what
  await change(0, {});
  assert.equal(value('应用代理'), '2 个应用');
  S.proxyMarks = { 0: { index: 0, tone: 'err', text: 'x', unreachable: true } };
  await change(0, {});
  assert.equal(value('应用代理'), '无法连接');
});

test('an engine this version does not know: nothing that would change the instance', async () => {
  await show(inst(0, { engine: 'later', engine_caps: UNKNOWN }));
  openPane({ id: 0 });
  await settle();
  assert.deepEqual([groups(), names()], [['卡片大小', '系统'], ['实例信息']]);
  assert.equal(host.querySelector('.pane-name').hidden, true, 'its name cannot be changed either');
  assert.match(host.querySelector('h2').textContent, /实例 0/);
  assert.deepEqual([isOff(button('后台开机')), button('后台开机').title, !!button('删除')], [true, T.card.engine, true]);
});

test('only where the manager, the root and the instance have it', async () => {
  await show(next(0));
  const more1 = () => moreRows(S.list.instances[0], {}).map((x) => x.key);
  assert.deepEqual(more1(), ['keymap', 'proxy', 'disk', 'boss', 'model', 'clone']);
  Object.assign(S.list, { keymap_supported: false, game_import_supported: false });
  await change(0, { boss_key: '', config: { device_profile: undefined }, engine_caps: { ...NEXT, clone: false, app_proxy: false, disk: { grow: true } } });
  assert.deepEqual(more1(), ['disk']);
  assert.deepEqual(moreRows(S.list.instances[0], { boss: true }).map((x) => x.key), ['disk', 'boss']);
  assert.deepEqual(quickRows(S.list.instances[0]).map((x) => x.key), ['apps', 'folder', 'window']);
  await change(0, { engine_caps: { ...NEXT, disk: {} } });
  assert.ok(!more1().includes('disk'));
  // KernelSU: only where its files are or can be had; an instance that has it keeps the way back
  S.components = null;
  assert.deepEqual(systemRows(inst(0)).map((x) => x.key), ['play', 'gles', 'info']);
  assert.deepEqual([{ kernelsu: true }, { kernelsu_partial: true }].map((x) => systemRows(inst(0, x)).find((r) => r.key === 'ksu')?.value), ['已启用', '未启用']);
  // the bridge: only where there is something to do about it
  assert.deepEqual([{}, { bridge_recovery: true }, { bridge: 'off' }].map((x) => systemRows(inst(0, x)).find((r) => r.key === 'bridge')?.value), [undefined, '更新失败', '已停用']);
  assert.deepEqual(['off', 'installed'].map((bridge) => systemRows(next(0, { bridge })).find((r) => r.key === 'bridge')?.value), [undefined, '已启用']);
});

// ---- the lists
const marked = (el) => el.querySelectorAll('option').filter((x) => x.children[1]).map((x) => [x.value, x.children[1].textContent]);
test('what can be chosen comes from the back end; the usual one is marked', async () => {
  await show(next(0), inst(1));
  openPane({ id: 0 });
  assert.deepEqual(values(control('内存')), ['1024', '1536', '2048', '2560', '3072', '3584', '4096', '4608', '5120', '5632', '6144', '6656', '7168', '7680', '8192']);
  assert.deepEqual(control('内存').querySelectorAll('optgroup').map((x) => [x.getAttribute('label'), x.children.length]), [['4 GB 以下，可能影响游戏运行', 6], ['4 GB 及以上', 9]]);
  assert.equal(control('内存').querySelectorAll('option')[2].textContent, '1.5 GB');
  assert.deepEqual(values(control('处理器')), ['1', '2', '3', '4', '5', '6']);
  assert.deepEqual(values(control('帧率')), NEXT.fps_choices.map(String));
  assert.deepEqual(control('帧率').querySelectorAll('optgroup').map((x) => x.getAttribute('label')), ['标准', '高帧率']);
  assert.deepEqual(['内存', '处理器', '帧率'].map((x) => marked(control(x))), [[['6144', '默认']], [['6', '默认']], [['60', '默认']]]);
  openPane({ id: 1 });
  assert.deepEqual(['内存', '处理器', '帧率'].map((x) => values(control(x)).join()), ['3072,4096,5120,6144,8192', '2,4,6', '15,30,60']);
  assert.deepEqual(control('内存').querySelectorAll('optgroup'), []);
  await change(1, { engine_caps: { ...NEXT, memory_choices: [2048, 4096] } }); // a host with its own steps
  assert.deepEqual(values(control('内存')), ['2048', '4096', '6144']);
});

test('what the instance has is in the list even when nobody offers it, and stays when something else is saved', async () => {
  await show(next(0, { config: { memory_mb: 2500, fps: 173, dpi_setting: 300 } }));
  openPane({ id: 0 });
  assert.deepEqual([control('内存').value, control('帧率').value, control('显示大小（DPI）').value], ['2500', '173', '300']);
  assert.ok(control('内存').querySelectorAll('option').some((x) => x.textContent === '2500 MB'));
  assert.equal(foot()?.textContent, undefined);
  await pick('处理器', 3);
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { cpu: 3 }]]);
});

test('what the instance has stays in the list while another one is chosen', async () => {
  await show(next(0, { config: { memory_mb: 5000, fps: 50, dpi_setting: 300 } }));
  openPane({ id: 0 });
  for (const [name, own, other] of [['内存', '5000', 4096], ['帧率', '50', 60], ['显示大小（DPI）', '300', 320]]) {
    await pick(name, other);
    assert.ok(values(control(name)).includes(own), name);
    await pick(name, own);
  }
  assert.equal(foot()?.textContent, undefined);
});

test('a frame rate that was saved wrong has to be chosen again', async () => {
  await show(next(0, { config: { fps: 60, fps_invalid: true } }));
  openPane({ id: 0 });
  assert.deepEqual([control('帧率').value, all('.tip')[0].textContent, foot()?.textContent], ['', T.set.fpsBad, undefined]);
  await pick('帧率', 60);
  assert.deepEqual([all('.tip').map((x) => x.textContent), foot().children[0].textContent], [[], '1 项修改尚未保存']);
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { fps: 60 }]]);
});

// ---- changes that are not saved
test('changes stay with their instance: another one, closed and opened again', async () => {
  await show(next(0), next(1));
  openPane({ id: 0 });
  await pick('内存', 4096);
  await choose('方向', '竖屏');
  assert.equal(foot().children[0].textContent, '2 项修改尚未保存');
  openPane({ id: 1 });
  await settle();
  assert.deepEqual([control('内存').value, foot()?.textContent], ['6144', undefined]);
  await click(control('保持应用运行'));
  closePane();
  openPane({ id: 0 });
  await settle();
  assert.deepEqual([control('内存').value, chosen('方向'), foot().children[0].textContent], ['4096', '竖屏', '2 项修改尚未保存']);
  openPane({ id: 0, page: 'one' });
  openPane({ id: 0 });
  assert.equal(control('内存').value, '4096');
  await click(button('不保存'));
  assert.deepEqual([control('内存').value, chosen('方向'), foot()?.textContent], ['6144', '横屏', undefined]);
  openPane({ id: 1 });
  await settle();
  assert.equal(foot().children[0].textContent, '1 项修改尚未保存');
  assert.deepEqual(patches(), []);
});

test('back at what the instance has it is no change any more, also when that was changed elsewhere', async () => {
  await show(next(0, ON));
  openPane({ id: 0 });
  await pick('内存', 4096);
  await pick('内存', 6144);
  assert.equal(foot()?.textContent, undefined);
  await choose('方向', '竖屏');
  await change(0, { config: { orientation: 'portrait' } }); // the button in the title bar of the emulator
  assert.deepEqual([chosen('方向'), foot()?.textContent], ['竖屏', undefined]);
  await change(0, { config: { orientation: 'landscape' } });
  await pick('处理器', 4);
  assert.deepEqual(edits.patchOf(S.list.instances[0]).cpu, 4);
});

test('a change that was set back does not come up again when the instance is changed elsewhere', async () => {
  await show(next(0, ON));
  openPane({ id: 0 });
  await choose('方向', '竖屏');
  await choose('方向', '横屏');
  await change(0, { config: { orientation: 'portrait' } }); // the title bar of the emulator
  assert.deepEqual([chosen('方向'), foot()?.textContent], ['竖屏', undefined]);
  await choose('声音', '始终开启');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { sound: 'always' }]]);
  // set here, then the same elsewhere, then back there
  await pick('内存', 4096);
  await change(0, { config: { memory_mb: 4096 } });
  await change(0, { config: { memory_mb: 6144 } });
  assert.deepEqual([control('内存').value, foot()?.textContent], ['6144', undefined]);
  // the panel need not be open for it
  await pick('内存', 4096);
  closePane();
  await change(0, { config: { memory_mb: 4096 } });
  await change(0, { config: { memory_mb: 6144 } });
  openPane({ id: 0 });
  assert.equal(foot()?.textContent, undefined);
});

test('while a change is being saved the old value can be chosen again', async () => {
  await show(next(0));
  openPane({ id: 0 });
  await pick('内存', 4096);
  let done;
  server.answer['PATCH /api/instances/0'] = () => new Promise((r) => { done = r; });
  await click(button('保存'));
  await pick('内存', 6144);
  done({ instance: next(0, { config: { memory_mb: 4096 } }), applies_next_boot: false });
  await settle();
  assert.deepEqual([control('内存').value, foot().children[0].textContent], ['6144', '1 项修改尚未保存']);
});

test('a rotation in the window shows up here and is not undone by saving something else', async () => {
  await show(next(0, ON));
  openPane({ id: 0 });
  await pick('内存', 4096);
  await change(0, { config: { orientation: 'portrait' } });
  assert.equal(chosen('方向'), '竖屏');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { memory_mb: 4096 }]]);
});

// what each control sends: the names and values PATCH /api/instances/{i} takes
test('what is saved', async () => {
  const cases = [
    [() => pick('内存', 1536), { memory_mb: 1536 }],
    [() => pick('处理器', 1), { cpu: 1 }],
    [() => pick('帧率', 144), { fps: 144 }],
    [() => choose('分辨率', '1080p'), { resolution: 1080, dpi: 280 }],
    [() => pick('显示大小（DPI）', 320), { dpi: 320 }],
    [() => choose('方向', '竖屏'), { orientation: 'portrait' }],
    [() => choose('声音', '始终开启'), { sound: 'always' }],
    [() => choose('声音', '窗口打开时'), { sound: 'window' }],
    [() => click(control('保持应用运行')), { app_keepalive: true }],
    [() => click(control('智能优化内存')), { smart_memory_optimization: true }],
    [() => click(control('显示帧率')), { show_window_fps: true }],
    [() => pick('ARM64 转译层', 'google'), { next_translator: 'google' }],
  ];
  for (const [act, body] of cases) {
    server.sent.length = 0;
    await show(next(0));
    openPane({ id: 0 });
    await act();
    assert.ok(foot(), JSON.stringify(body));
    await click(button('保存'));
    assert.deepEqual(patches(), [[0, body]]);
    assert.equal(foot()?.textContent, undefined, 'nothing is left to save');
    closePane();
  }
});

// 应用安装器: what the choice does, what an instance really has, and another try after one that failed
test('应用安装器 says what is there and what is going to happen', async () => {
  const has = (installer, next_installer = 'installerx') => next(0, { installer, config: { next_installer } });
  const notes = [...Object.values(T.installer), ...Object.values(T.installer.why)];
  const said = () => all('.tip').map((x) => x.textContent).filter((x) => notes.includes(x));
  const cases = [
    [has({ actual: 'installerx', version: '26.09' }), 'installerx', []],
    [has({ actual: 'stock' }, 'auto'), 'stock', []],
    [has({ actual: 'stock' }), 'installerx', [T.installer.later]],
    [has({ actual: 'stock', reason: 'next_boot' }), 'installerx', [T.installer.later]],
    [has({ actual: 'stock', reason: 'kernelsu_off' }), 'installerx', [T.installer.why.kernelsu_off]],
    [has({ actual: 'stock', reason: 'boot_unfinished' }), 'installerx', [T.installer.why.boot_unfinished]],
    [has({ actual: 'installerx' }, 'stock'), 'stock', [T.installer.back]],
    [has({ actual: 'stock', reason: 'module_disabled' }), 'stock', [T.installer.why.module_disabled]],
    [has({ actual: 'stock', reason: 'module_disabled' }, 'stock'), 'stock', []],
    [has({ actual: 'stock', reason: 'boot_failed', failed: true }), 'stock', [T.installer.boot]],
    [has({ actual: 'stock', reason: 'mount_failed', failed: true }), 'stock', [T.installer.bad]],
    [has({ actual: 'unknown' }), 'installerx', []],
  ];
  for (const [it, value, tips] of cases) {
    await show(it);
    openPane({ id: 0 });
    await settle();
    assert.deepEqual([control('应用安装器').value, said()], [value, tips], JSON.stringify([it.installer, it.config.next_installer]));
    closePane();
  }
  // InstallerX failed or was turned off here: choosing it is a change, though modavd.toml still names it
  for (const off of [{ reason: 'boot_failed', failed: true }, { reason: 'module_disabled' }]) {
    await show(has({ actual: 'stock', ...off }));
    openPane({ id: 0 });
    server.sent.length = 0;
    await pick('应用安装器', 'installerx');
    assert.ok(all('.tip').some((x) => x.textContent === T.installer.on));
    await click(button('保存'));
    assert.deepEqual(patches(), [[0, { next_installer: 'installerx' }]]);
    closePane();
  }
  await show(has({ actual: 'installerx' }));
  openPane({ id: 0 });
  await pick('应用安装器', 'stock');
  assert.ok(all('.tip').some((x) => x.textContent === T.installer.off));
  closePane();
  await show(next(0)); // a host or an image without it
  openPane({ id: 0 });
  await settle();
  assert.ok(!names().includes('应用安装器'));
});

// 补帧 and 超分辨率: only where the window program has them, and what is missing for them is said
const FRAMES = (ready = {}, supported = true) => ({ kernelsu: { install_supported: true, ready: true }, frame_generation: { supported,
  runtimes: [['fsr', 'AMD FSR'], ['xess', 'Intel XeSS'], ['dlss', 'NVIDIA DLSS']].map(([id, name]) => ({ id, name, version: '1', ready: !!ready[id], download_bytes: 2 ** 20, license_url: 'https://example.com/' })) } });
const FRAMED = (more) => next(0, { config: { frame_generation: 'off', frame_multiplier: 2, super_resolution: 'off', ...more } });
const has = (name) => all('.line-name').some((x) => x.children[0].textContent === name && !x.closest('[hidden]'));
const capabilities = () => server.sent.filter((x) => JSON.stringify(x).includes('framegen-capabilities')).length;

test('补帧 is not there for a window program or an instance without it', async () => {
  S.components = FRAMES({}, false);
  await show(FRAMED());
  openPane({ id: 0 });
  assert.equal(has('补帧（测试）'), false);
  closePane();
  S.components = FRAMES();
  await show(next(0));
  openPane({ id: 0 });
  assert.equal(has('补帧（测试）'), false);
});

test('补帧 says what has to be downloaded, and is saved', async () => {
  S.components = FRAMES({ fsr: true });
  await show(FRAMED());
  openPane({ id: 0 });
  assert.equal(has('补帧倍率'), false);
  await pick('补帧（测试）', 'dlss');
  assert.ok(all('.notice').some((x) => x.textContent.includes('需要先下载 NVIDIA DLSS 组件')));
  assert.ok(all('.tip').some((x) => x.textContent === T.set.framesDlss));
  await pick('补帧（测试）', 'fsr');
  assert.ok(!all('.notice').some((x) => x.textContent.includes('需要先下载')));
  await pick('超分辨率（测试）', '1440p');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { frame_generation: 'fsr', super_resolution: '1440p' }]]);
  assert.equal(capabilities(), 0, 'nobody waits for the graphics cards for FSR');
});

test('more than 2 times is offered only where the graphics card can', async () => {
  S.components = FRAMES({ xess: true, dlss: true });
  server.answer['GET /api/components/framegen-capabilities'] = { capabilities: { xess: { available: true, max_multiplier: 4 }, dlss: { available: false, max_multiplier: 0 } } };
  await show(FRAMED());
  openPane({ id: 0 });
  await pick('补帧（测试）', 'xess');
  await settle();
  assert.equal(has('补帧倍率'), true);
  await pick('补帧倍率', 3);
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { frame_generation: 'xess', frame_multiplier: 3 }]]);
  await pick('补帧（测试）', 'dlss');
  assert.equal(has('补帧倍率'), false);
  assert.ok(all('.notice').some((x) => x.textContent.includes('此电脑的显卡不支持 NVIDIA DLSS')));
  assert.equal(capabilities(), 1, 'asked once');
});

test('graphics cards that could not be read are asked about again when the page is opened again, not before', async () => {
  S.components = FRAMES({ xess: true });
  S.components.frame_generation.runtimes[1].version = 'retry'; // not what an earlier test has the answer for
  await show(FRAMED({ frame_generation: 'xess' }));
  server.refuse['GET /api/components/framegen-capabilities'] = '无法检测显卡是否支持补帧';
  openPane({ id: 0 });
  await settle();
  await pick('超分辨率（测试）', '1440p');
  await settle();
  assert.deepEqual([capabilities(), has('补帧倍率')], [1, false]);
  closePane();
  server.refuse = {};
  server.answer['GET /api/components/framegen-capabilities'] = { capabilities: { xess: { available: true, max_multiplier: 3 } } };
  openPane({ id: 0 });
  await settle();
  assert.deepEqual([capabilities(), has('补帧倍率')], [2, true]);
  closePane();
  openPane({ id: 0 });
  await settle();
  assert.equal(capabilities(), 2, 'known now');
});

test('another resolution brings its density, and takes it back', async () => {
  await show(next(0, { config: { dpi_setting: 320 } }));
  openPane({ id: 0 });
  await choose('分辨率', '1080p');
  assert.deepEqual([control('显示大小（DPI）').value, all('.tip')[0].textContent], ['280', T.set.resTip]);
  await choose('分辨率', '720p');
  assert.deepEqual([control('显示大小（DPI）').value, all('.tip').map((x) => x.textContent), foot()?.textContent], ['320', [], undefined]);
  await choose('分辨率', '1080p');
  await pick('显示大小（DPI）', 320); // the one it has now: still sent, the two belong together
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { resolution: 1080, dpi: 320 }]]);
});

test('while it runs, what waits for the next start says so; the receipt too', async () => {
  await show(next(0, ON));
  openPane({ id: 0 });
  assert.deepEqual(['内存', '显示帧率'].map(later), ['', '']);
  await pick('内存', 4096);
  await click(control('显示帧率'));
  await choose('声音', '窗口打开时');
  assert.deepEqual(['内存', '处理器', '显示帧率'].map(later), [T.save.tagNext, '', T.save.tagWin]);
  const mark = line('内存').querySelector('.line-later');
  assert.equal(control('内存').getAttribute('aria-describedby'), mark.getAttribute('id'));
  assert.deepEqual(all('.tip').map((x) => x.textContent), [T.set.sndTip]);
  await click(button('保存'));
  assert.match(said(), /已保存，下次开机后生效/);
  assert.equal(later('内存'), '');
});

test('智能优化内存 is there within seconds: nothing has to wait for a start', async () => {
  await show(next(0, ON));
  openPane({ id: 0 });
  await click(control('智能优化内存'));
  assert.deepEqual([later('智能优化内存'), foot().children[0].textContent], ['', '1 项修改尚未保存']);
});

test('while it is off nothing has to wait', async () => {
  await show(next(0));
  openPane({ id: 0 });
  await pick('内存', 4096);
  assert.equal(later('内存'), '');
  await click(button('保存'));
  assert.match(said(), /已保存"/);
  assert.doesNotMatch(said(), /下次开机/);
});

test('saving that fails says why and keeps the changes; one at a time', async () => {
  await show(next(0));
  openPane({ id: 0 });
  await pick('内存', 4096);
  server.refuse['PATCH /api/instances/0'] = '实例正忙';
  await click(button('保存'));
  assert.match(said(), /实例正忙/);
  assert.deepEqual([control('内存').value, isOff(button('保存'))], ['4096', false]);
  server.refuse = {};
  let done;
  server.answer['PATCH /api/instances/0'] = () => new Promise((r) => { done = r; });
  await click(button('保存'));
  assert.ok(isOff(button('保存')) && isOff(button('不保存')));
  await click(button('保存'));
  await click(button('不保存'));
  await pick('处理器', 2); // meanwhile: stays a change
  done({ instance: next(0, { config: { memory_mb: 4096 } }), applies_next_boot: false });
  await settle();
  assert.equal(patches().length, 2, 'the refused one and one more');
  assert.deepEqual([foot().children[0].textContent, control('处理器').value], ['1 项修改尚未保存', '2']);
});

test('news about the instances does not touch what the user is at', async () => {
  await show(next(0, ON), next(1));
  openPane({ id: 0 });
  await settle();
  const select = control('内存');
  const options = select.querySelectorAll('option');
  select.focus();
  host.querySelector('.pane-body').scrollTop = 300;
  await change(1, { title: '别的' });
  await change(0, { status: 'offline', running: false });
  assert.ok(control('内存') === select);
  assert.ok(select.querySelectorAll('option').every((x, k) => x === options[k]), 'the list is not built anew');
  assert.deepEqual([document.activeElement === select, host.querySelector('.pane-body').scrollTop], [true, 300]);
  opened = select; // an open list waits with its new steps
  await change(0, { engine_caps: { ...NEXT, max_memory_mb: 4096 } });
  assert.equal(values(select).length, 15);
  opened = null;
  await change(0, {});
  assert.equal(values(select).length, 8, 'and what it has now');
  // a question stays, too
  await click(button('删除'));
  await change(1, { title: '又' });
  assert.match(ask().textContent, /将删除「实例 0」/);
});

// ---- the name
test('the name is changed in its place', async () => {
  await show(next(0), inst(1, { title: 'mas_1' }));
  openPane({ id: 0 });
  const name = host.querySelector('.pane-name');
  const input = host.querySelector('.pane-rename').querySelector('input');
  await click(name);
  assert.deepEqual([input.value, document.activeElement === input, input.selected, name.inHidden(), input.getAttribute('placeholder')], ['实例 0', true, true, true, 'emu-0']);
  input.value = '  主号 ';
  await change(0, { status: 'online', running: true }); // news come in while it is typed
  assert.deepEqual([input.value, document.activeElement === input], ['  主号 ', true]);
  key(input, 'Enter', { isComposing: true });
  assert.equal(name.inHidden(), true, 'Enter belongs to the input method');
  key(input, 'Enter');
  await settle();
  assert.deepEqual([patches(), name.textContent, document.activeElement === name], [[[0, { title: '主号' }]], '主号', true]);
  // Escape takes it back and only that
  await click(name);
  input.value = 'x';
  key(input, 'Escape');
  await settle();
  assert.deepEqual([patches().length, name.textContent, host.hidden], [1, '主号', false]);
  // leaving the field keeps it; not when only the window has lost the focus
  await click(name);
  input.value = '小号';
  fire(input, 'focusout', { relatedTarget: null });
  await settle();
  assert.equal(patches().length, 1);
  button('应用').focus();
  await settle();
  assert.deepEqual(patches().at(-1), [0, { title: '小号' }]);
  // the same again sends nothing; an empty one goes back to the default
  await click(name);
  key(input, 'Enter');
  await click(name);
  input.value = '';
  key(input, 'Enter');
  await settle();
  assert.deepEqual([patches().length, patches().at(-1), name.textContent], [3, [0, { title: '' }], 'emu-0']);
  // another instance is opened with the field open: it was meant for this one
  await click(name);
  input.value = '晚到';
  openPane({ id: 1 });
  await settle();
  assert.deepEqual([patches().at(-1), host.querySelector('.pane-name').textContent], [[0, { title: '晚到' }], 'emu-1']);
  server.refuse['PATCH /api/instances/1'] = '名称太长了';
  await click(host.querySelector('.pane-name'));
  host.querySelector('.pane-rename').querySelector('input').value = 'y';
  key(host.querySelector('.pane-rename').querySelector('input'), 'Enter');
  await settle();
  assert.match(said(), /名称太长了/);
  assert.equal(host.querySelector('.pane-name').textContent, 'emu-1');
});

test('a name that could not be saved is still there', async () => {
  await show(next(0), next(1));
  openPane({ id: 0 });
  const name = () => host.querySelector('.pane-name');
  const field = () => host.querySelector('.pane-rename').querySelector('input');
  server.refuse['PATCH /api/instances/0'] = '正在更新';
  await click(name());
  field().value = '新的名字';
  key(field(), 'Enter');
  await settle();
  assert.match(said(), /正在更新/);
  assert.deepEqual([field().value, field().inHidden(), document.activeElement === field()], ['新的名字', false, true]);
  // Escape gives it up
  key(field(), 'Escape');
  await settle();
  await click(name());
  assert.equal(field().value, '实例 0');
  // the panel shows another one by the time the answer comes: it is there at the next click
  field().value = '又一个';
  openPane({ id: 1 });
  await settle();
  assert.equal(field().inHidden(), true, 'not in the panel of the other one');
  await click(name());
  assert.equal(field().value, '实例 1');
  openPane({ id: 0 });
  await settle();
  assert.equal(name().textContent, '实例 0');
  await click(name());
  assert.equal(field().value, '又一个');
  server.refuse = {};
  key(field(), 'Enter');
  await settle();
  assert.deepEqual([patches().at(-1), name().textContent], [[0, { title: '又一个' }], '又一个']);
  await click(name());
  assert.equal(field().value, '又一个');
  key(field(), 'Escape');
});

// ---- the size of the card
test('the size of the card follows and changes the desk; a list has none', async () => {
  await show(next(0), inst(1));
  openPane({ id: 0 });
  await choose('卡片大小', '特大');
  assert.deepEqual([desk.mode, desk.sizes[0], chosen('卡片大小')], ['free', 'X', '特大']);
  assert.match(said(), /「实例 0」的卡片大小已改为「特大」/);
  collect({}).find((x) => x.key.startsWith('told')).acts[0].run(); // 撤销
  await settle();
  assert.notEqual(chosen('卡片大小'), '特大');
  adopt({ mode: 'list' });
  await change(0, {});
  assert.ok(!groups().includes('卡片大小'));
});

// ---- 诊断模式
const PREVIEW = 'GET /api/instances/0/diagnostics/preview';
test('diagnostics: on at once; off asks first what goes, then says what went', async () => {
  await show(next(0, ON));
  openPane({ id: 0 });
  await settle();
  server.sent.length = 0;
  const flip = () => click(control('诊断模式'));
  await flip();
  assert.deepEqual(server.sent, [['PATCH', '/api/instances/0', { diagnostics: true }]]);
  assert.equal(control('诊断模式').getAttribute('aria-checked'), 'true');
  server.answer[PREVIEW] = { index: 0, files: 12, bytes: 186 * 2 ** 20 };
  await flip();
  assert.equal(ask().children[0].textContent, '关闭后将清理 12 个日志文件（186 MB），且无法恢复');
  assert.deepEqual([patches().length, control('诊断模式').getAttribute('aria-checked'), document.activeElement.textContent], [1, 'true', '取消']);
  key(document.activeElement, 'Escape');
  await settle();
  assert.deepEqual([ask()?.textContent, host.hidden, document.activeElement === control('诊断模式')], [undefined, false, true]);
  await flip();
  await click(button('取消', ask()));
  assert.equal(patches().length, 1);
  server.answer['PATCH /api/instances/0'] = { instance: next(0, ON), diagnostics_cleanup: { files: 2, bytes: 4 * 2 ** 20 }, warnings: ['有一个文件未能删除'] };
  await flip();
  await click(button('关闭并清理'));
  assert.deepEqual(patches().at(-1), [0, { diagnostics: false }]);
  assert.match(said(), /已关闭诊断模式，并清理 4 MB 日志/);
  assert.match(said(), /有一个文件未能删除/);
  assert.equal(ask()?.textContent, undefined);
  assert.equal(server.sent.filter(([, path]) => path.endsWith('/preview')).length, 3, 'read again every time');
});

test('diagnostics: nothing to delete, nothing to ask; what cannot be read changes nothing', async () => {
  await show(next(0, { diagnostics: true }));
  openPane({ id: 0 });
  await settle();
  for (const bad of [null, { index: 4, files: 1, bytes: 0 }, { index: 0, files: -1, bytes: 0 }, { index: 0, files: 1, bytes: 1.5 }]) {
    server.answer[PREVIEW] = () => bad;
    await click(control('诊断模式'));
    assert.deepEqual([patches(), ask()?.textContent, isOff(control('诊断模式'))], [[], undefined, false]);
    assert.match(said(), /无法读取要清理的日志/);
  }
  server.answer[PREVIEW] = { index: 0, files: 0, bytes: 0 };
  await click(control('诊断模式'));
  assert.deepEqual(patches(), [[0, { diagnostics: false }]]);
  assert.match(said(), /已关闭诊断模式/);
});

test('the panel is closed while the logs are counted: nothing is changed', async () => {
  await show(next(0, { diagnostics: true }));
  openPane({ id: 0 });
  await settle();
  let answer;
  server.answer[PREVIEW] = () => new Promise((r) => { answer = r; });
  await click(control('诊断模式'));
  assert.ok(isOff(control('诊断模式')));
  closePane();
  answer({ index: 0, files: 3, bytes: 10 });
  await settle();
  assert.deepEqual([patches(), host.hidden], [[], true]);
});

// ---- questions in their place
// the second click of a double click: at the same place, a moment later
const again = async (text, ms) => { clock += ms; fire(button(text, ask()), 'click'); await settle(); };
test('a double click on what asks is not the answer, too', async () => {
  const sent = () => server.sent.filter(([m]) => m !== 'GET');
  await show(next(0), next(1, ON), next(2, { diagnostics: true }));
  server.answer['GET /api/instances/2/diagnostics/preview'] = { index: 2, files: 3, bytes: 10 };
  for (const [i, asks, yes] of [[0, () => button('删除'), '删除'], [1, () => button('删除'), '关机'], [1, () => button('强制关机'), '强制关机'], [2, () => control('诊断模式'), '关闭并清理']]) {
    openPane({ id: i });
    await settle();
    await click(asks());
    for (const ms of [130, 250, 300]) await again(yes, ms);
    assert.deepEqual([sent(), !!ask()], [[], true], yes);
    await again(yes, 100); // meant
    assert.equal(sent().length, 1, yes);
    closePane();
    S.jobs.clear();
    server.sent.length = 0;
    await show(next(0), next(1, ON), next(2, { diagnostics: true }));
  }
  // the same for the dialog of a card
  await show(inst(3, { status: 'create_failed' }));
  openDelete(3);
  await settle();
  clock += 600;
  fire(dialog().querySelector('form'), 'submit');
  await settle();
  assert.deepEqual(sent(), []);
});

test('the answer does not lie where the button was that asked', async () => {
  await show(next(0, ON));
  openPane({ id: 0 });
  await settle();
  const at = (left, right, top = 684) => () => ({ left, right, top, bottom: top + 34, width: right - left, height: 34 });
  const place = async (text, left, right) => {
    button(text).focus(); // as a click does
    button(text).getBoundingClientRect = at(left, right);
    clock += 1000;
    fire(button(text), 'click');
    for (const x of host.querySelectorAll('.ask')) x.querySelectorAll('button')[1].getBoundingClientRect = at(1064, 1118, 672);
    await settle();
    const isLeft = ask().classList.contains('is-left');
    await click(button('取消', ask()));
    return isLeft;
  };
  assert.equal(await place('删除', 977, 1132), true);
  assert.equal(await place('强制关机', 814, 969), false);
  assert.equal(await place('删除', 977, 1132), true);
  assert.match(readFileSync(new URL('../internal/ui/web/app.css', import.meta.url), 'utf8'), /\.ask\.is-left > div \{ justify-content: flex-start;/);
});

test('a question that goes by itself leaves the focus in the panel', async () => {
  await show(next(0, ON));
  openPane({ id: 0 });
  await settle();
  button('强制关机').focus();
  await click(button('强制关机'), { detail: 0 });
  assert.equal(document.activeElement.textContent, '取消');
  await change(0, { status: 'offline', running: false });
  assert.deepEqual([document.activeElement.textContent, isOff(document.activeElement)], ['强制关机', true]);
  key(document.activeElement, 'Escape');
  assert.equal(host.hidden, true);
  // the switch of 诊断模式, and one whose row has gone with it
  for (const [gone, to] of [[{ diagnostics: false }, () => control('诊断模式')], [{ engine_caps: { ...NEXT, diagnostics: false } }, () => host]]) {
    await show(next(0, { diagnostics: true }));
    server.answer[PREVIEW] = { index: 0, files: 3, bytes: 10 };
    openPane({ id: 0 });
    await settle();
    control('诊断模式').focus();
    await click(control('诊断模式'));
    assert.equal(document.activeElement.textContent, '取消');
    await change(0, gone);
    assert.ok(document.activeElement === to());
    closePane();
  }
  // the focus is elsewhere by then: it stays there
  await show(next(0, ON));
  openPane({ id: 0 });
  await click(button('强制关机'));
  button('应用').focus();
  await change(0, { status: 'offline', running: false });
  assert.equal(document.activeElement.textContent, '应用');
});

test('后台运行 that has just become 后台开机 does not start it, nor does 强制关机 on one that is off', async () => {
  await show(next(0, ON));
  S.list.arrange_windows_supported = true;
  await change(0, {});
  openPane({ id: 0 });
  await settle();
  clock += 1000;
  assert.ok(button('后台运行'));
  await change(0, { status: 'offline', running: false });
  clock += 60;
  fire(button('后台开机'), 'click');
  await settle();
  assert.deepEqual(posts(), []);
  // it is off, but the page does not say so yet
  await change(0, ON);
  clock += 1000;
  S.list = { ...S.list, instances: [next(0)] };
  fire(button('强制关机'), 'click');
  await settle();
  assert.deepEqual([posts(), ask()?.textContent], [[], undefined]);
  // the same for 删除: 关机 was clicked
  await change(0, ON);
  await click(button('删除'));
  clock += 1000;
  S.list = { ...S.list, instances: [next(0)] };
  fire(button('关机', ask()), 'click');
  await settle();
  assert.equal(server.sent.some(([m]) => m === 'DELETE'), false);
  await click(button('取消', ask()));
  await click(button('强制关机'));
  assert.deepEqual([posts(), ask()?.textContent], [[], undefined]);
  await click(button('后台开机'));
  assert.equal(posts().length, 1);
});

// ---- 后台开机 / 强制关机
test('off: 后台开机 on top, by the judgment of the card; on: 强制关机 at the end, asked in its place', async () => {
  await show(next(0));
  openPane({ id: 0 });
  await settle();
  assert.ok(host.querySelector('.quick').children.includes(button('后台开机')));
  assert.deepEqual([button('后台开机').title, isOff(button('强制关机')), button('强制关机').title], [T.card.bareWhy, true, T.set.forceOff]);
  await click(button('后台开机'));
  assert.deepEqual(posts(), [['/api/instances/0/start', { headless: true }]]);
  S.jobs.clear();
  await change(0, ON);
  server.sent.length = 0;
  assert.deepEqual([isOff(button('强制关机')), button('后台开机')], [false, undefined]);
  await click(button('强制关机'));
  assert.equal(ask().children[0].textContent, T.set.forceAsk);
  assert.deepEqual([posts(), button('删除')?.textContent], [[], undefined], 'the question takes the place of both');
  await click(button('取消', ask()));
  assert.equal(document.activeElement.textContent, '强制关机');
  await click(button('强制关机'));
  await click(button('强制关机', ask()));
  assert.deepEqual(posts(), [['/api/instances/0/stop', { force: true }]]);
  assert.equal(ask()?.textContent, undefined);
  // it went off by itself while it was asked
  S.jobs.clear();
  await change(0, {});
  await click(button('强制关机'));
  await change(0, { status: 'offline', running: false });
  assert.deepEqual([ask()?.textContent, !!button('后台开机')], [undefined, true]);
});

test('后台开机 is off where the card could not start it, and says why', async () => {
  const at = (x) => { const r = powerRow(x); return [r.force, r.disabled, r.title]; };
  await show(next(0));
  assert.deepEqual(at(next(0)), [false, false, T.card.bareWhy]);
  assert.deepEqual(at(inst(0, { bridge_recovery: true })), [false, true, T.menu.mended]);
  assert.deepEqual(at(inst(0, { bridge_recovery: true, bridge_retry: true })), [false, false, T.card.bareWhy]);
  assert.deepEqual(at(next(0, { engine_caps: { ...NEXT, boot: false } })), [false, true, T.card.cant]);
  assert.deepEqual(at(next(0, { legacy_next_image: true })).slice(1), [true, T.card.old]);
  S.check = { ready: false, engine_checks: [{ kind: 'next', ready: false, missing: ['system-image'] }] };
  assert.deepEqual(at(next(0)), [false, true, T.gate.get]);
  S.check = null;
  job(0, 'clone');
  assert.deepEqual(at(next(0)), [false, true, T.menu.taken]);
});

test('an export or copy holds boot locks but a stopped instance never offers 强制关机', async () => {
  await show(next(0));
  openPane({ id: 0 });
  await settle();
  for (const kind of ['export-instance', 'clone', 'disk-compact']) {
    job(0, kind);
    await change(0, { busy: 'bridging' });
    assert.ok(isOff(button('强制关机')));
    assert.ok(isOff(button('后台开机')));
    await click(button('后台开机'));
    assert.equal(ask(), undefined);
    assert.deepEqual(posts(), []);
  }
  S.jobs.clear();
  await change(0, { busy: 'bridging' }); // the lock outlives the job in the last status snapshot
  assert.ok(isOff(button('后台开机')));
  await change(0, { busy: '' });
  assert.ok(!isOff(button('后台开机')));
});

// ModAVD/ModAVD#352: an instance that reads 正在关机 only because its guest stopped answering and nobody stops it
// (closing_itself) may stay so for as long as its emulator hangs; 强制关机 stays open there. A stop that is running (ours,
// the command line's: no closing_itself) keeps it grey.
test('强制关机 stays open on an instance that is going down by itself or hangs', async () => {
  await show(next(0));
  const hung = next(0, { status: 'starting', running: true, busy: 'stopping', closing_itself: true });
  const off = (x) => { const r = powerRow(x); assert.equal(r.force, true); return r.disabled; };
  assert.equal(off(hung), false);
  assert.equal(off({ ...hung, closing_itself: undefined }), true);
  job(0, 'stop');
  assert.equal(off(hung), true);
  S.jobs.clear();
  S.pending[0] = 'stop';
  assert.equal(off(hung), true);
  S.pending = {};
  job(0, 'start'); // a start of this page still runs: a stop is taken next to it
  assert.equal(off(hung), false);
  job(0, 'stop', { progress: { step: 'grace' } }); // 关机 was clicked and can still be taken back
  assert.equal(off(next(0, ON)), true);
});

// ---- 删除
test('删除 says what goes and deletes after that one answer', async () => {
  await show(next(0), inst(1));
  openPane({ id: 0 });
  await settle();
  await click(button('删除'));
  assert.deepEqual([ask().children[0].textContent, ask().classList.contains('is-bad'), document.activeElement.textContent], ['将删除「实例 0」及其中的游戏、登录状态等全部数据，且无法恢复', true, '取消']);
  server.refuse['DELETE /api/instances/0?confirm=1'] = '文件被占用';
  await click(button('删除', ask()));
  assert.match(said(), /文件被占用/);
  assert.ok(!isOff(button('删除', ask())), 'it can be tried again');
  server.refuse = {};
  let done;
  server.answer['DELETE /api/instances/0?confirm=1'] = () => new Promise((r) => { done = r; });
  await click(button('删除', ask()));
  assert.ok(isOff(button('正在删除', ask())));
  await click(button('正在删除', ask()));
  key(ask(), 'Escape');
  assert.ok(ask(), 'it is on its way');
  done({});
  await settle();
  assert.deepEqual([S.list.instances.map((x) => x.index), host.hidden, document.activeElement === more(1)], [[1], true, true]);
  assert.match(said(), /已删除「实例 0」/);
  assert.equal(server.sent.filter(([m]) => m === 'DELETE').length, 2);
});

test('删除 of one that is not off leads there first', async () => {
  await show(next(0, ON));
  openPane({ id: 0, field: 'delete' });
  await settle();
  assert.deepEqual([ask().children[0].textContent, !!button('关机', ask())], [T.multi.delOn, true]);
  await click(button('关机', ask()));
  assert.deepEqual(posts(), [['/api/instances/0/stop', { grace: true }]]);
  assert.ok(isOff(button('正在关机', ask())));
  S.jobs.clear();
  clock += 1000;
  await change(0, { status: 'offline', running: false }); // now it is off: the same button deletes
  fire(button('删除', ask()), 'click'); // a click right as it turned is not meant for that
  await settle();
  assert.equal(server.sent.some(([m]) => m === 'DELETE'), false);
  await click(button('删除', ask()));
  assert.equal(server.sent.some(([m]) => m === 'DELETE'), true);
});

test('删除 while it starts, or while something else is done to it', async () => {
  await show(next(0));
  const at = (x) => { const r = removal(x); return [!!r.ok, r.text, r.yes, !!r.disabled]; };
  const starting = next(0, { status: 'starting', running: true, busy: 'starting' });
  job(0, 'start');
  assert.deepEqual(at(starting), [false, T.set.delBoot, '停止开机', false]);
  removal(starting).run();
  await settle();
  assert.deepEqual(posts(), [['/api/instances/0/stop', { force: false }]]);
  job(0, 'disk-reclaim');
  assert.deepEqual(at(next(0)), [false, T.multi.delBusy, '删除', true]);
  assert.deepEqual(at(next(0, ON)), [false, T.multi.delBusy, '删除', true]);
  S.jobs.clear();
  assert.deepEqual(at(next(0, { ...ON, busy: 'stopping' })), [false, T.multi.delOn, '正在关机', true]);
});

test('删除 on a card asks in a dialog with the same words: there the panel cannot be opened', async () => {
  await show(inst(0, { status: 'create_failed' }));
  openDelete(0);
  await settle();
  assert.match(dialog().textContent, /将删除「实例 0」/);
  assert.ok(!dialog().querySelector('input'), 'nothing to tick');
  clock += 1000;
  fire(dialog().querySelector('form'), 'submit');
  await settle();
  assert.deepEqual([S.list.instances, ...server.sent.at(-1).slice(0, 2)], [[], 'DELETE', '/api/instances/0?confirm=1']);
});

async function checkDeletionRetry(extra, target, reason) {
  const pending = next(0, { storage_unavailable: true, storage_removing: true, engine_caps: {}, ...extra });
  await show(pending);
  openDelete(0);
  assert.equal(dialog(), undefined);
  assert.equal(button('移除登记', grid), undefined);
  await click(button('继续删除', grid));
  assert.match(dialog().textContent, /将删除「实例 0」的实例文件夹并释放编号，且无法恢复/);
  assert.doesNotMatch(dialog().textContent, /移除登记|不会改动/);
  const submit = async () => { fire(dialog().querySelector('form'), 'submit'); await settle(); };
  const writes = () => server.sent.filter(([m]) => m === 'DELETE' || m === 'POST').map((x) => x.slice(0, 2));
  await submit();
  assert.deepEqual(writes(), [], 'an accidental double click must not confirm');
  const url = '/api/instances/0?confirm=1&resume_storage=' + target;
  server.refuse['DELETE ' + url] = reason;
  clock += 1000;
  await submit();
  assert.ok(dialog().textContent.includes(reason));
  assert.deepEqual(S.list.instances, [pending]);
  server.refuse = {};
  await show({ ...pending });
  await submit();
  assert.deepEqual(writes(), [['DELETE', url], ['DELETE', url]]);
  assert.deepEqual(S.list.instances, []);
  assert.equal(dialog(), undefined);
}

test('finishing an external deletion requires its own confirmation and never falls back to ordinary deletion',
  () => checkDeletionRetry({}, '1', '文件被占用'));
test('continuing a local deletion uses the confirmed folder ID, including on retry',
  () => checkDeletionRetry({ local_removal_id: 'a+b/c&d' }, 'local.a%2Bb%2Fc%26d', '文件夹不为空'));
test('deleting the remaining files uses the confirmed deletion attempt, including on retry',
  () => checkDeletionRetry({ delete_pending_id: 'first' }, 'pending.first', '文件被占用'));

test('a storage confirmation cannot switch actions or outlive the original instance', async () => {
  const missing = next(0, { storage_unavailable: true, engine_caps: {} });
  const pending = { ...missing, storage_removing: true };
  const local = { ...pending, local_removal_id: 'first' };
  const partial = { ...pending, delete_pending_id: 'first' };
  for (const [from, to] of [
    [missing, pending], [pending, missing], [pending, next(0)], [pending, { ...pending, busy: 'clone' }],
    [pending, local], [local, pending], [local, next(0)], [local, { ...local, local_removal_id: 'second' }],
    [pending, partial], [partial, local], [local, partial], [partial, next(0)], [partial, { ...partial, delete_pending_id: 'second' }],
  ]) {
    await show(from);
    await click(button(from.storage_removing ? '继续删除' : '移除登记', grid));
    await show(to);
    clock += 1000;
    fire(dialog().querySelector('form'), 'submit');
    await settle();
    assert.equal(dialog(), undefined);
  }
  assert.deepEqual(server.sent.filter(([method]) => method === 'DELETE' || method === 'POST'), []);
});

test('a late local deletion response leaves the replacement card intact', async () => {
  const local = next(0, { storage_unavailable: true, storage_removing: true, local_removal_id: 'first' });
  await show(local);
  await click(button('继续删除', grid));
  let done;
  server.answer['DELETE /api/instances/0?confirm=1&resume_storage=local.first'] = () => new Promise((r) => { done = r; });
  clock += 1000;
  fire(dialog().querySelector('form'), 'submit');
  await settle();
  const replacement = { ...local, local_removal_id: 'second' };
  await show(replacement);
  done({});
  await settle();
  assert.deepEqual(S.list.instances, [replacement]);
  assert.equal(dialog(), undefined);
});

test('a missing folder can only be unregistered after separate confirmation', async () => {
  await show(next(0, { storage_unavailable: true, engine_caps: {} }));
  openDelete(0);
  assert.equal(dialog(), undefined);
  await click(button('移除登记', grid));
  assert.match(dialog().textContent, /检查磁盘/);
  assert.match(dialog().textContent, /只移除「实例 0」在本机的登记并释放编号.*不会改动外部文件夹中的任何数据.*无法自动恢复登记/);
  fire(dialog().querySelector('form'), 'submit');
  await settle();
  assert.deepEqual(posts(), [], 'an accidental second click does nothing');
  const url = '/api/instances/0/forget-storage';
  server.refuse['POST ' + url] = '实例正忙';
  clock += 1000;
  fire(dialog().querySelector('form'), 'submit');
  await settle();
  assert.match(dialog().textContent, /实例正忙/);
  assert.equal(S.list.instances.length, 1);
  server.refuse = {};
  server.answer['POST ' + url] = { index: 0 };
  server.answer['GET /api/instances'] = { ...S.list, instances: [next(1)] };
  fire(dialog().querySelector('form'), 'submit');
  await settle();
  assert.deepEqual(posts(), Array(2).fill([url, { confirm_forget_storage: true }]));
  assert.equal(server.sent.some(([method]) => method === 'DELETE'), false);
  assert.deepEqual(S.list.instances.map((x) => x.index), [1]);
  assert.equal(dialog(), undefined);
});

test('a moved installation suggests the original folder and a recovered instance cannot be unregistered', async () => {
  await show(next(0, { storage_unavailable: true, storage_root_moved: true, engine_caps: {} }));
  await click(button('移除登记', grid));
  assert.match(dialog().textContent, /原安装位置打开 ModAVD/);
  assert.doesNotMatch(dialog().textContent, /检查磁盘/);
  fire(dialog(), 'cancel', { cancelable: true });
  await settle();
  await click(button('移除登记', grid));
  await show(next(0));
  clock += 1000;
  fire(dialog().querySelector('form'), 'submit');
  await settle();
  assert.equal(dialog(), undefined);
  assert.deepEqual(server.sent.filter(([method]) => method === 'DELETE' || method === 'POST'), []);
});

// ---- what leads somewhere
test('several actions behind a button are picked from a menu', async () => {
  await show(inst(0, { play_store: true }));
  openPane({ id: 0 });
  await settle();
  await click(button('应用'));
  assert.deepEqual([paneAt().page, document.body.querySelector('.menu')], ['apps', null], 'a page of its own');
});

test('what needs it on or off says so and does nothing', async () => {
  await show(next(0, ON), next(1));
  openPane({ id: 0 });
  await settle();
  openPane({ id: 1 });
  await settle();
  assert.equal(isOff(button('导入游戏')), false, 'its page says what is needed first');
});

test('the root switch: what cannot be changed says why under its name', async () => {
  const root = (state) => systemRows(next(0, { next_app_root: state })).find((x) => x.key === 'root');
  assert.deepEqual([root({ enabled: true }).value, root({ enabled: true }).page, root({ enabled: true }).note], ['已开启', 'root', '']);
  assert.deepEqual([root({ blocked: true }).note, root({ unreadable: true, enabled: true }).value], [T.menu.ksu, '']);
  assert.match(root({ unreadable: true }).note, /当前授权保持不变/);
  assert.match(root({ settings_invalid: true, cleanup_pending: true }).note, /无法自动收回授权/);
  assert.match(root({ cleanup_pending: true }).note, /下次开机时收回/);
  await show(next(0, { next_app_root: { blocked: true } }));
  openPane({ id: 0 });
  assert.match(line('应用 root 权限').textContent, /需要启用 KernelSU/);
});

test('a link to one setting goes there', async () => {
  await show(next(0));
  openPane({ id: 0, field: 'memory_mb' });
  await settle();
  assert.deepEqual([document.activeElement === control('内存'), line('内存').seen], [true, 1]);
  openPane({ id: 0, field: 'nothing' });
  assert.ok(document.activeElement === control('内存'));
});

test('what a dialog changed is read again when it closes', async () => {
  await show(next(0));
  openPane({ id: 0 });
  await settle();
  server.answer['GET /api/instances/0/keymap'] = { enabled: false, activeProfileId: 'a', profiles: [{ id: 'a', name: '基建' }] };
  openDelete(0);
  await settle();
  fire(dialog(), 'cancel', { cancelable: true });
  await settle();
  assert.equal(line('按键映射').querySelector('.line-value').textContent, '未启用');
});

// ---- the styles
test('the panel has its own column beside the desk; no style is written into the page', () => {
  const css = readFileSync(new URL('../internal/ui/web/app.css', import.meta.url), 'utf8');
  const rule = (sel) => css.slice(css.indexOf(`\n${sel} {`)).split('}')[0];
  assert.match(rule('.app'), /grid-template-columns: minmax\(0, 1fr\) auto/);
  assert.match(rule('.pane'), /grid-area: 3 \/ 2/);
  assert.match(css, /@container desk \(max-width: 864px\)/, 'a row of the list goes by the room it has');
  const html = readFileSync(new URL('../internal/ui/web/index.html', import.meta.url), 'utf8');
  assert.match(html, /<\/main>\s*<aside class="pane" id="pane" role="region" tabindex="-1" hidden><\/aside>/, 'after the cards, for the Tab key');
  assert.doesNotMatch(html, /style=/);
  assert.equal(PAGES.inst, settings);
});

test('one core is not several', async () => {
  const messages = JSON.parse(readFileSync(new URL('../internal/i18n/locales/en/web.json', import.meta.url), 'utf8'));
  server.answer['GET /api/locale'] = { language: 'en', preference: 'en', system: 'en', messages };
  await i18n.loadLocale();
  assert.deepEqual([1, 2].map(T.unit.core), ['1 core', '2 cores']);
  server.answer['GET /api/locale'] = { language: 'zh-CN', preference: 'zh-CN', system: 'zh-CN', messages: {} };
  await i18n.loadLocale();
  assert.deepEqual([1, 2].map(T.unit.core), ['1 核', '2 核']);
});

test('one file on its way is not several', () => {
  const messages = JSON.parse(readFileSync(new URL('../internal/i18n/locales/en/web.json', import.meta.url), 'utf8'));
  assert.doesNotMatch(messages['正在传输 {n} 个文件（{size}）'].replace('{n}', '1'), /\b1 \w+s\b/);
});

// ---- host GPU selection (Windows capability from /api/info)
const GPU1 = 'vk:10de:28e0:' + 'a'.repeat(32);
const GPU2 = 'vk:8086:a788:' + 'b'.repeat(32);
const hostGpus = { supported: true, devices: [{ key: GPU1, name: 'NVIDIA RTX' }, { key: GPU2, name: 'Intel Graphics' }] };

test('host GPU: only a capable backend offers it, directly under frame rate', async () => {
  await show(next(0));
  openPane({ id: 0 });
  await settle();
  assert.equal(line('显卡'), undefined);
  assert.equal(server.sent.some(([, path]) => path === '/api/host-gpus'), false, 'no probe without the capability');
  S.info = { host_gpu_supported: false };
  await change(0, {});
  assert.equal(line('显卡'), undefined);

  S.info = { host_gpu_supported: true };
  server.answer['GET /api/host-gpus'] = hostGpus;
  await show(next(0));
  closePane();
  openPane({ id: 0 });
  await settle();
  assert.equal(server.sent.filter(([, path]) => path === '/api/host-gpus').length, 1);
  const shown = names();
  assert.equal(shown.indexOf('显卡'), shown.indexOf('帧率') + 1, 'the GPU row sits immediately below frame rate');
  assert.deepEqual(values(control('显卡')), ['auto', GPU1, GPU2]);
  assert.equal(control('显卡').value, 'auto', 'missing host_gpu reads as auto');
  assert.equal('host_gpu' in S.list.instances[0].config, false);
});

test('host GPU: a string draft is sent as one field and waits for the next boot while running', async () => {
  S.info = { host_gpu_supported: true };
  server.answer['GET /api/host-gpus'] = hostGpus;
  await show(next(0, { ...ON, config: { host_gpu: 'auto' } }));
  openPane({ id: 0 });
  await settle();
  await pick('显卡', GPU1);
  assert.equal(edits.changed(S.list.instances[0]).includes('host_gpu'), true);
  assert.strictEqual(edits.valueOf(S.list.instances[0], 'host_gpu'), GPU1);
  assert.equal(later('显卡'), T.save.tagNext);
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { host_gpu: GPU1 }]]);
  assert.strictEqual(edits.saved(S.list.instances[0], 'host_gpu'), GPU1);
  assert.equal(later('显卡'), '');
});

test('host GPU: a saved key missing from the list stays visible and can be reset to auto', async () => {
  const gone = 'vk:1002:1234:' + 'c'.repeat(32);
  S.info = { host_gpu_supported: true };
  server.answer['GET /api/host-gpus'] = hostGpus;
  await show(next(0, { config: { host_gpu: gone } }));
  openPane({ id: 0 });
  await settle();
  assert.strictEqual(edits.saved(S.list.instances[0], 'host_gpu'), gone);
  assert.equal(control('显卡').value, gone);
  assert.deepEqual(values(control('显卡')), ['auto', GPU1, GPU2, gone]);
  assert.equal(control('显卡').querySelectorAll('option').find((x) => x.value === gone).textContent, T.set.gpuMissingItem);
  assert.ok(all('.tip').some((x) => x.textContent === T.set.gpuMissing));
  await pick('显卡', 'auto');
  assert.equal(control('显卡').value, 'auto');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { host_gpu: 'auto' }]]);
});

test('host GPU: an empty list is not a failed probe, and a failed probe says why', async () => {
  S.info = { host_gpu_supported: true };
  server.answer['GET /api/host-gpus'] = { supported: true, devices: [] };
  await show(next(0));
  openPane({ id: 0 });
  await settle();
  assert.deepEqual(values(control('显卡')), ['auto']);
  assert.ok(all('.tip').some((x) => x.textContent === T.set.gpuNone));
  await change(0, { config: { host_gpu: GPU1 } });
  assert.equal(control('显卡').value, GPU1, 'the saved key is not cleared when enumeration is empty');
  assert.equal(control('显卡').querySelectorAll('option').find((x) => x.value === GPU1).textContent, T.set.gpuMissingItem);

  server.answer['GET /api/host-gpus'] = { supported: true, devices: [], error: '无法枚举显卡：Vulkan 探测失败' };
  closePane();
  openPane({ id: 0 });
  await settle();
  assert.equal(control('显卡').value, GPU1, 'the saved key is kept when the probe fails');
  assert.deepEqual(values(control('显卡')), ['auto', GPU1]);
  assert.equal(control('显卡').querySelectorAll('option').find((x) => x.value === GPU1).textContent, T.set.gpuMissingItem);
  assert.ok(all('.tip').some((x) => x.textContent === T.set.gpuReadFailedDetail('无法枚举显卡：Vulkan 探测失败')));
  assert.equal(all('.tip').some((x) => x.textContent === T.set.gpuNone), false, 'a failed probe is not reported as no cards');
  await pick('显卡', 'auto');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { host_gpu: 'auto' }]]);
});

test('graphics backend: there where it is declared and KernelSU is ready for OpenGL, and one that is set can be taken back', async () => {
  S.info = {};
  const linux = (config) => next(0, { engine_caps: { ...NEXT, graphics_backends: ['vulkan', 'opengl'] }, config });
  const open = async (instance, options) => {
    server.sent.length = 0;
    server.answer['GET /api/instances/0/device-options'] = { profile_available: false, device_profiles: [], ...options };
    closePane();
    await show(instance);
    openPane({ id: 0 });
    await settle();
  };
  await open(next(0), { opengl_available: true });
  assert.equal(line(T.set.gfx), undefined, 'not declared');
  await open(linux({}), { opengl_available: true });
  assert.equal(line(T.set.gfx), undefined, 'this instance has no choice');
  await open(linux({ graphics_backend: 'vulkan' }), {});
  assert.equal(line(T.set.gfx), undefined, 'only one to choose from');

  await open(linux({ graphics_backend: 'vulkan' }), { opengl_available: true });
  assert.deepEqual(values(control(T.set.gfx)), ['vulkan', 'opengl']);
  await pick(T.set.gfx, 'opengl');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { graphics_backend: 'opengl' }]]);

  await open(linux({ graphics_backend: 'opengl' }), {});
  assert.equal(control(T.set.gfx).value, 'opengl');
  await pick(T.set.gfx, 'vulkan');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { graphics_backend: 'vulkan' }]]);
});

async function openCustomDisplay() {
  await show(next(0, { config: { resolution: 0, width: 1600, height: 900, dpi: 280, dpi_setting: 0 } }));
  openPane({ id: 0 });
  const height = all('.input').find((x) => x.getAttribute('aria-label') === T.set.height);
  assert.equal(height.value, '900');
  return async (value) => {
    height.value = value;
    fire(height, 'input');
    await settle();
  };
}

test('custom dimensions travel as a pair even when only one changes', async () => {
  const setHeight = await openCustomDisplay();
  await setHeight('701');
  await click(button('保存'));
  assert.equal(patches().length, 0);
  await setHeight('700');
  assert.equal(control(T.set.dpi).value, '240');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { width: 1600, height: 700 }]]);
});

test('custom dimensions keep a manual choice of the previous automatic DPI', async () => {
  const setHeight = await openCustomDisplay();
  await setHeight('700');
  assert.equal(control(T.set.dpi).value, '240');
  await pick(T.set.dpi, 280);
  assert.equal(control(T.set.dpi).value, '280');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { width: 1600, height: 700, dpi: 280 }]]);
});

test('custom dimensions keep a manual DPI while typing a new height', async () => {
  const setHeight = await openCustomDisplay();
  await pick(T.set.dpi, 240);
  for (const value of ['8', '80', '800']) await setHeight(value);
  assert.equal(control(T.set.dpi).value, '240');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { width: 1600, height: 800, dpi: 240 }]]);
});

test('custom dimensions save a fixed DPI even when it matches the new automatic value', async () => {
  const setHeight = await openCustomDisplay();
  await pick(T.set.dpi, 240);
  await setHeight('700');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { width: 1600, height: 700, dpi: 240 }]]);

  await setHeight('900');
  assert.equal(control(T.set.dpi).value, '240');
  await click(button('保存'));
  assert.deepEqual(patches()[1], [0, { width: 1600, height: 900 }]);
});

test('batch DPI fixes every automatic custom canvas, including the one already showing 240', async (t) => {
  const custom = (index, height, dpi, dpi_setting = 0) =>
    next(index, { config: { resolution: 0, width: 1600, height, dpi, dpi_setting } });
  await show(custom(0, 900, 280), custom(1, 700, 240), custom(2, 700, 240, 240));
  batch.picks.on = true;
  for (const i of [0, 1, 2]) batch.picks.numbers.add(i);
  t.after(() => { batch.picks.on = false; batch.picks.numbers.clear(); batch.forgetAll(); });
  openPane({ kind: 'batch' });
  const dpi = all('select').find((x) => x.getAttribute('aria-label') === T.set.dpi);
  assert.equal(dpi.value, '');
  assert.deepEqual(batch.changedKeys(), []);
  dpi.value = '240';
  fire(dpi, 'change');
  await settle();
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { dpi: 240 }], [1, { dpi: 240 }]]);

  openPane({ id: 1 });
  const height = all('.input').find((x) => x.getAttribute('aria-label') === T.set.height);
  height.value = '900';
  fire(height, 'input');
  await settle();
  assert.equal(control(T.set.dpi).value, '240');
  await click(button('保存'));
  assert.deepEqual(patches()[2], [1, { width: 1600, height: 900 }]);
});

test('leaving custom discards the draft edges before saving a preset', async () => {
  await show(next(0));
  openPane({ id: 0 });
  await choose(T.set.res, T.set.custom);
  await choose(T.set.res, '1080p');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { resolution: 1080, dpi: 280 }]]);
});

const preset = (resolution, dpi_setting) => next(0, { config: { resolution, width: resolution === 1080 ? 1920 : 1280, height: resolution, dpi: dpi_setting || (resolution === 1080 ? 280 : 240), dpi_setting } });
const typeSize = async (...edges) => {
  for (const [k, value] of edges.entries()) {
    const field = all('.input').find((x) => x.getAttribute('aria-label') === [T.set.width, T.set.height][k]);
    field.value = value;
    fire(field, 'input');
  }
  await settle();
};

test('a preset turned into a custom size leaves its usual DPI behind', async () => {
  await show(preset(720, 240));
  openPane({ id: 0 });
  await choose(T.set.res, T.set.custom);
  await typeSize('2560', '1440');
  assert.equal(control(T.set.dpi).value, '280');
  await typeSize('1280', '600');
  assert.equal(control(T.set.dpi).value, '240');
  await typeSize('2560', '1440');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { width: 2560, height: 1440, dpi: 0 }]]);
});

test('a DPI chosen by hand stays with a custom size, picked before or after it', async () => {
  await show(preset(720, 320));
  openPane({ id: 0 });
  await choose(T.set.res, T.set.custom);
  await typeSize('2560', '1440');
  assert.equal(control(T.set.dpi).value, '320');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { width: 2560, height: 1440 }]]);

  edits.discard(0);
  server.sent.length = 0;
  await show(preset(720, 240));
  await choose(T.set.res, T.set.custom);
  await typeSize('2560', '1440');
  await pick(T.set.dpi, 160);
  await typeSize('1600', '900');
  assert.equal(control(T.set.dpi).value, '160');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { width: 1600, height: 900, dpi: 160 }]]);
});

test('back at the saved preset nothing is left to save', async () => {
  const inst = preset(1080, 280);
  await show(inst);
  openPane({ id: 0 });
  await choose(T.set.res, T.set.custom);
  await typeSize('1600', '900');
  await choose(T.set.res, '1080p');
  assert.deepEqual(edits.changed(inst), []);
  assert.equal(control(T.set.dpi).value, '280');
});
