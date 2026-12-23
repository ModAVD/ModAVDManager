// Run: node --experimental-vm-modules --test scripts/test_create_cancel.mjs
// Execute the actual cards, the entries of the settings page and the actions, stubbing only their browser / HTTP dependencies.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import vm from 'node:vm';
import { zoomStub } from './zoom_stub.mjs';

// every look at it is a second later, so no click counts as the second one of a double click (cards.js SETTLE_MS)
const slowClock = () => { let at = 0; return { now: () => (at += 1000) }; };

async function harness() {
  const requests = [];
  const notices = [];
  const context = vm.createContext({ performance: slowClock(), requestAnimationFrame() {} });
  const base = new URL('../internal/ui/web/js/', import.meta.url);
  const cache = new Map();
  const noop = () => {};
  const stubs = {
    'api.js': { api: { post: async (path, body) => {
      requests.push({ path, body });
      return { id: 'j2', kind: 'stop', state: 'running', index: 3 };
    } } },
    'dom.js': Object.fromEntries(['h', 'icon', 'btn', 'ibtn', 'keyed', 'setText', 'attr'].map(k => [k, noop])),
    'ui.js': { toast: notice => notices.push(notice), toastError: e => { throw e; }, copyText: noop, openMenu: noop, openDialog: noop, inDialog: () => false },
    'delete.js': { openDelete: noop }, 'storage.js': { openStorage: noop }, 'boss-key.js': { openBossKey: noop }, 'model.js': { openModel: noop },
    'clone.js': { openClone: noop }, 'info.js': { openInfo: noop },
    'proxy.js': { openProxy: noop, markOf: noop },
    'viewer.js': { openLogs: noop }, 'zoom.js': zoomStub(),
    'panels.js': { openActivity: noop, runCheck: noop },
    'playstore.js': { openPlayStore: noop, openGSFID: noop },
    'kernelsu.js': { openKernelSU: noop, openKernelSUModules: noop },
    'gles32.js': { openGLES32: noop, GLES32_NOTE: '' },
    'disk-reclaim.js': { openDiskReclaim: noop },
    'land.js': { landscape: noop },
  };
  async function load(name) {
    if (cache.has(name)) return cache.get(name);
    const values = stubs[name];
    const text = values ? '' : await readFile(new URL(name, base), 'utf8');
    // two modules importing this one while its file was read: one instance (the page's S is shared that way)
    if (cache.has(name)) return cache.get(name);
    const mod = values
      ? new vm.SyntheticModule(Object.keys(values), function() {
        for (const [k, v] of Object.entries(values)) this.setExport(k, v);
      }, { context })
      : new vm.SourceTextModule(text, { context });
    cache.set(name, mod);
    return mod;
  }
  const cards = await load('cards.js');
  await cards.link(specifier => load(specifier.replace(/^\.\//, '')));
  await cards.evaluate();
  const state = cache.get('store.js').namespace.S;
  return { rows: cache.get('inst-rows.js').namespace, actions: cache.get('actions.js').namespace, state, requests, notices };
}

test('a late stop response cannot erase progress already received from the event stream', async () => {
  const { actions, state } = await harness();
  const job = { id: 'stop1', kind: 'stop', index: 3, state: 'running' };
  const progress = { step: 'stop', done: 0, message: '实例 3 正在准备关机' };
  actions.onJob({ ...job, progress });
  actions.onJob({ ...job, progress: null });
  assert.equal(state.jobs.get(job.id).progress, progress);
  actions.onJob({ ...job, state: 'done' });
  assert.equal(state.jobs.get(job.id).state, 'done');
});

// A start whose waiting was canceled goes on by itself, which is worth a word; one that a shutdown ended does not go on, and
// the card says 正在关机: no receipt, and above all not that it goes on.
test('a start that a shutdown ended is not said to go on; one that is only not waited for is', async () => {
  const h = await harness();
  const start = { kind: 'start', index: 3, state: 'canceled' };
  h.actions.notifyJob({ ...start, error: { message: '开机被关机打断', details: { reason: 'stopped' } } });
  assert.deepEqual(h.notices, []);
  h.actions.notifyJob(start);
  assert.deepEqual(h.notices.map(x => [x.tone, x.title]), [['info', '已停止等待，「emu-3」将继续开机']]);
});

// 取消 on the card of an instance that is being created.
const cancelable = async () => {
  const h = await pageHarness({ realActions: true, post: path => ({ id: path.includes('/jobs/') ? 'j1' : 'j2', kind: 'stop', state: 'running', index: 3 }) });
  h.creating = { ...h.inst, status: 'creating', running: true };
  return h;
};

test('cancel creation started by another process requests explicit graceful interruption', async () => {
  const h = await cancelable();
  const c = h.makeCard(h.creating);
  assert.equal(c.power.textContent, '取消');
  assert.equal(c.power.getAttribute('title'), '取消新建');
  assert.equal(c.power.getAttribute('aria-disabled'), null);
  c.power.dispatch('click');
  await turn();
  assert.equal(h.requests.length, 1);
  assert.equal(h.requests[0].path, '/api/instances/3/stop');
  assert.equal(h.requests[0].body.cancel_create, true);
  assert.notEqual(h.requests[0].body.force, true);
});

test('cancel this window creation cancels its own job', async () => {
  const h = await cancelable();
  h.state.jobs.set('j1', { id: 'j1', kind: 'create', index: 3, state: 'running' });
  const c = h.makeCard(h.creating);
  assert.equal(c.power.getAttribute('aria-disabled'), null);
  c.power.dispatch('click');
  await turn();
  assert.equal(h.requests.length, 1);
  assert.equal(h.requests[0].path, '/api/jobs/j1/cancel');
});

test('ordinary force stop does not opt into canceling creation', async () => {
  const h = await harness();
  await h.rows.powerRow({ index: 3, status: 'online', running: true }).run();
  assert.equal(h.requests[0].path, '/api/instances/3/stop');
  assert.equal(h.requests[0].body.force, true);
  assert.notEqual(h.requests[0].body.cancel_create, true);
});

test('开机 asks for the window, 后台开机 for none', async () => {
  const h = await pageHarness({ realActions: true, running: false, post: () => ({ id: 'j2', kind: 'start', state: 'running', index: 4 }) });
  const c = h.makeCard({ ...h.inst, status: 'offline', running: false });
  c.power.dispatch('click');
  await turn();
  const bare = h.module('inst-rows.js').powerRow(c.inst);
  assert.deepEqual([bare.force, bare.title, bare.disabled], [false, '开机，但不显示模拟器窗口', false]);
  bare.run();
  await turn();
  assert.deepEqual(h.requests.filter(r => r.method === 'POST').map(r => [r.path, r.body]), [['/api/instances/3/start', {}], ['/api/instances/3/start', { headless: true }]]);
});

test('关机 on the card asks the server to wait, 强制关机 does not', async () => {
  const h = await pageHarness({ realActions: true, post: () => ({ id: 'j2', kind: 'stop', state: 'running', index: 3 }) });
  const online = { ...h.inst, status: 'online', running: true };
  h.makeCard(online).power.dispatch('click');
  assert.equal(h.state.pending[3], 'grace', 'until the server answers');
  await turn();
  await h.module('inst-rows.js').powerRow(online).run();
  assert.deepEqual(h.requests.map(x => [x.path, x.body]), [['/api/instances/3/stop', { grace: true }], ['/api/instances/3/stop', { force: true }]]);
});

// Copying is for the new engine only: a copy of a classic instance would be another Android 14
// instance, which is retired. The engine's capabilities still hide an unsupported clone
// (ENGINE-DESIGN §7.13), and an unknown engine gets nothing that changes the instance.
test('copy instance only for the new engine', async () => {
  const h = await harness();
  const item = inst => h.rows.moreRows({ index: 3, status: 'offline', ...inst }).find(x => x.key === 'clone');
  assert.equal(item({}), undefined, 'classic: a copy would be another Android 14 instance');
  assert.equal(item({ engine: 'classic' }), undefined);
  assert.ok(item({ engine: 'next' }), 'next with no caps');
  assert.equal(item({ engine: 'next', engine_caps: { known: true, clone: false } }), undefined);
  assert.ok(item({ engine: 'next', engine_caps: { known: true, clone: true } }));
  assert.equal(item({ engine: 'other', engine_caps: { known: false, clone: false } }), undefined);
  h.state.list = { instances: [], preview_engines: true };
  assert.ok(item({ engine: 'next' }), 'the preview switch does not change it');
});

// Small browser boundary for the actual card update paths. No emulator or network is used. (The settings page: test_pane_ui.mjs.)
class Element {
  constructor(tag) {
    this.tagName = tag.toUpperCase();
    this.childNodes = [];
    this.parentNode = null;
    this.attrs = new Map();
    this.events = new Map();
    this.dataset = {};
    this.style = {};
    this.checked = false;
    this.disabled = false;
    this.value = '';
    this.className = '';
    this.classList = {
      toggle: (name, on) => {
        const names = new Set(this.className.split(' ').filter(Boolean));
        if (on) names.add(name); else names.delete(name);
        this.className = [...names].join(' ');
      },
      add: name => this.classList.toggle(name, true),
      remove: name => this.classList.toggle(name, false),
      contains: name => this.className.split(' ').includes(name),
    };
  }
  append(...kids) {
    for (const kid of kids.flat(Infinity)) if (kid != null && kid !== false) {
      this.childNodes.push(kid);
      if (kid instanceof Element) kid.parentNode = this;
    }
  }
  replaceChildren(...kids) { this.childNodes = []; this.append(...kids); }
  get textContent() { return this.childNodes.map(x => x instanceof Element ? x.textContent : String(x)).join(''); }
  set textContent(text) { this.childNodes = [String(text)]; }
  setAttribute(key, value) {
    this.attrs.set(key, String(value));
    if (['id', 'name', 'type', 'class'].includes(key)) this[key === 'class' ? 'className' : key] = String(value);
  }
  getAttribute(key) { return this.attrs.get(key) ?? null; }
  hasAttribute(key) { return this.attrs.has(key); }
  removeAttribute(key) { this.attrs.delete(key); }
  addEventListener(type, fn) { this.events.set(type, [...(this.events.get(type) || []), fn]); }
  dispatch(type) { for (const fn of this.events.get(type) || []) fn(); }
  querySelector(selector) { return descendants(this).find(x => selector.startsWith('#') ? x.id === selector.slice(1) : x.tagName.toLowerCase() === selector) || null; }
  focus() {}
}

function descendants(root) {
  return root.childNodes.flatMap(x => x instanceof Element ? [x, ...descendants(x)] : []);
}

async function pageHarness({ nextCaps, diagnostics = true, running = true, get, onCreateBatch = () => {}, notifyJob = () => {}, config, requestAnimationFrame = () => {}, markOf = () => null, openProxy = () => {}, openViewer = () => {}, start = () => {}, stop = () => {}, stopSoon = () => {}, resumeCreate = () => {}, realActions = false, post } = {}) {
  const requests = [], dialogs = [], toasts = [], errors = [], activity = [], acted = [], lights = new Map();
  const noop = () => {};
  // an action a card may ask for that has no option of its own: noted down as [name, ...arguments]
  const act = name => (...args) => { acted.push([name, ...args]); };
  const h = (tag, props, ...kids) => {
    const el = new Element(tag);
    for (const [key, value] of Object.entries(props || {})) {
      if (key === 'checked') el.checked = !!value;
      else if (value == null || value === false) continue;
      else if (key === 'text') el.textContent = value;
      else if (key === 'value') el.value = value;
      else if (key.startsWith('on')) el.addEventListener(key.slice(2), value);
      else if (key === 'hidden') el.hidden = value;
      else el.setAttribute(key, value);
    }
    el.append(...kids);
    return el;
  };
  const openDialog = options => {
    const form = h('form', null, options.body, options.actions?.ok);
    const ctl = { form, options, busy: false, onClose: [], closed: false,
      close() { if (!this.closed) { this.closed = true; for (const fn of this.onClose) fn(); } },
    };
    dialogs.push(ctl);
    return ctl;
  };
  // what cards.js's initGrid touches, so that makeCard builds a whole card
  const context = vm.createContext({ performance: slowClock(), requestAnimationFrame, setInterval: noop, addEventListener: noop,
    IntersectionObserver: class { observe() {} unobserve() {} },
    document: { visibilityState: 'hidden', addEventListener: noop, getElementById: () => h('input') } });
  const base = new URL('../internal/ui/web/js/', import.meta.url);
  const cache = new Map();
  let state;
  const stubs = {
    'api.js': { api: {
      get: async path => {
        requests.push({ method: 'GET', path });
        return get ? get() : {};
      },
      post: async (path, body) => {
        requests.push({ method: 'POST', path, body: body && JSON.parse(JSON.stringify(body)) });
        return post ? post(path, body) : {};
      },
    } },
    'dom.js': { h, icon: name => h('svg', { 'data-icon': name }), btn: (cls, kids, fn, more) => h('button', { class: cls, onclick: fn, ...more }, kids),
      ibtn: (ic, text, fn) => h('button', { onclick: fn, 'aria-label': text }), keyed: noop,
      attr: (el, key, value) => value == null || value === false ? el.removeAttribute(key) : el.setAttribute(key, value),
      setText: (el, text) => { el.textContent = text; },
      showError: (el, error) => { el.textContent = error.message; el.hidden = false; errors.push(error); },
    },
    'ui.js': { openDialog, toast: value => toasts.push(value), openMenu: noop, toastError: e => { throw e; }, copyText: noop, inDialog: () => dialogs.some(d => !d.closed) },
    'actions.js': realActions ? undefined : { copy: act('copy'), openFolder: act('openFolder'), stop, stopSoon, start, resumeCreate, onJob: noop, onCreateBatch, notifyJob,
      cancelCreate: act('cancelCreate'), cancelJob: act('cancelJob'), exportLogs: act('exportLogs'), restoreBridge: act('restoreBridge') },
    // the picture under the screenshot: how far it is lit is what a test reads
    'land.js': { landscape: () => { const el = h('svg', { class: 'land' }); return { el, light: p => lights.set(el, p) }; } },
    'proxy.js': { openProxy, markOf },
    'viewer.js': { openLogs: noop }, 'zoom.js': zoomStub(openViewer),
    // where 问题反馈 is opened at: [job, inst] (a task id; an instance number for a 新建失败 with no task)
    'panels.js': { openActivity: (job, inst) => activity.push([job ?? null, inst ?? null]), runCheck: noop },
    'delete.js': { openDelete: act('openDelete') }, 'storage.js': { openStorage: noop }, 'boss-key.js': { openBossKey: noop }, 'model.js': { openModel: noop },
    'clone.js': { openClone: noop }, 'info.js': { openInfo: noop },
    'playstore.js': { openPlayStore: noop, openGSFID: noop },
    'kernelsu.js': { openKernelSU: noop, openKernelSUModules: noop },
    'gles32.js': { openGLES32: noop, GLES32_NOTE: '' },
    'disk-reclaim.js': { openDiskReclaim: noop },
  };
  async function load(name) {
    if (cache.has(name)) return cache.get(name);
    const values = stubs[name];
    const text = values ? '' : await readFile(new URL(name, base), 'utf8');
    // two modules importing this one while its file was read: one instance (the page's S is shared that way)
    if (cache.has(name)) return cache.get(name);
    const mod = values
      ? new vm.SyntheticModule(Object.keys(values), function() {
        for (const [key, value] of Object.entries(values)) this.setExport(key, value);
      }, { context })
      : new vm.SourceTextModule(text + (name === 'cards.js' ? '\nexport { makeCard, updateCard, tick, cards };' : ''), { context });
    cache.set(name, mod);
    return mod;
  }
  const cards = await load('cards.js');
  await cards.link(specifier => load(specifier.replace(/^\.\//, '')));
  await cards.evaluate();
  state = cache.get('store.js').namespace.S;
  const forms = await load('forms.js');
  await forms.link(specifier => load(specifier.replace(/^\.\//, '')));
  await forms.evaluate();
  const inst = { index: 3, name: 'mas_3', title: 'mas_3', status: running ? 'online' : 'offline', running, initialized: true, diagnostics, boss_key: 'Ctrl+Alt+Shift+3',
    config: { memory_mb: 6144, cpu: 6, fps: 60, resolution: 1080, data_partition_gb: 64, ...config }, ports: {}, screencap: {} };
  if (nextCaps) Object.assign(inst, { engine: 'next', engine_caps: nextCaps });
  state.list = { instances: [inst] };
  return { context, requests, dialogs, toasts, errors, activity, acted, state, inst, forms: forms.namespace, update: cache.get('store.js').namespace.update,
    // a card as the grid builds it (makeCard), then patched with inst
    makeCard(inst) {
      if (!this.gridReady) { cards.namespace.initGrid(h('div')); this.gridReady = true; }
      const c = cards.namespace.makeCard(inst.index);
      cards.namespace.updateCard(c, inst);
      return c;
    },
    cards: cards.namespace,
    module: name => cache.get(name).namespace,
    lit: c => lights.get(c.land.el),
    setView: v => cards.namespace.setView(v),
    patchCard: (c, inst) => cards.namespace.updateCard(c, inst),
    cardsMap: () => cards.namespace.cards,
    tickCards: () => cards.namespace.tick(),
  };
}

const turn = () => new Promise(resolve => setImmediate(resolve));

// What a card says, read the way the page writes it.
const tip = el => el.getAttribute('title');
const off = el => el.getAttribute('aria-disabled');
const iconOf = el => descendants(el).find(x => x.tagName === 'SVG')?.getAttribute('data-icon');
const widths = bar => descendants(bar.el).filter(x => x.tagName === 'U').map(x => x.style.width);
const press = (el, key) => { for (const fn of el.events.get('keydown') || []) fn({ key, preventDefault() {} }); };
const FIRST = '首次开机需要初始化，约需 1 至 2 分钟';

test('diagnostics mode is a line on the hover text of the name; the list has room to say it, a screen reader hears it', async () => {
  const h = await pageHarness();
  const c = h.makeCard({ ...h.inst, diagnostics: false });
  assert.equal(tip(c.title), null);
  h.patchCard(c, { ...h.inst, title: 'Arknights Daily Main Account', diagnostics: false });
  assert.equal(tip(c.title), 'Arknights Daily Main Account');
  h.patchCard(c, { ...h.inst, title: 'Arknights Daily Main Account' });
  assert.equal(tip(c.title), 'Arknights Daily Main Account\n诊断模式');
  for (const view of ['card', 'list']) {
    h.setView(view);
    for (const status of ['online', 'offline']) {
      const inst = { ...h.inst, status, running: status === 'online' };
      h.patchCard(c, { ...inst, diagnostics: undefined });
      const plain = c.cfg.textContent;
      assert.equal(tip(c.title), null);
      assert.equal(c.diag.hidden, true);
      h.patchCard(c, inst);
      assert.equal(tip(c.title), '诊断模式');
      assert.equal(c.cfg.textContent, view === 'list' ? '诊断模式 · ' + plain : plain, 'no word on the card, so no card is taller for it');
      assert.deepEqual([c.diag.hidden, c.diag.className, c.diag.parentNode === c.state], [false, 'sr-only', true], 'a part of the state in words');
      assert.equal(tip(c.state), null);
    }
  }
  h.setView('card');
  // headless is a mark in the title line, not a word on the hover text
  h.patchCard(c, { ...h.inst, status: 'online', running: true, window: false });
  assert.equal(tip(c.title), '诊断模式');
  assert.equal(c.hmark.hidden, false);
});

// ModAVD/ModAVD#377: the card is the title and one config line, so running without a window is a small mark after
// the others in the title line (a monitor with a slash through it), not a line of its own.
test('cards mark a headless instance in the title line, after the KernelSU mark', async () => {
  const h = await pageHarness();
  const running = { ...h.inst, status: 'online', running: true, diagnostics: false };
  const c = h.makeCard({ ...running, window: false, play_store: true });
  const who = descendants(c.el).find((x) => x.className === 'card-who');
  const marks = descendants(c.el).find((x) => x.className === 'marks');
  assert.deepEqual(who.childNodes, [c.title, marks]);
  assert.deepEqual(marks.childNodes, [c.pmark, c.nmark, c.umark, c.kmark, c.hmark, c.adbTag]);
  assert.equal(c.hmark.className, 'mk');
  assert.equal(c.hmark.getAttribute('role'), 'img');
  assert.equal(iconOf(c.hmark), 'monitorOff');
  assert.equal(tip(c.hmark), '正在后台运行，未打开窗口');
  assert.equal(c.hmark.getAttribute('aria-label'), '正在后台运行，未打开窗口');
  assert.equal(c.hmark.hidden, false);
  assert.doesNotMatch(c.el.textContent, /后台|无头/, 'a mark, not a word');
  // it can be shut down here like any other
  assert.equal(c.acts.power, 'stop-soon');
  // with a window, stopped, creating, and a record that does not say: no mark
  for (const inst of [{ ...running, window: true }, { ...h.inst, status: 'offline', running: false, window: false }, { ...running }]) {
    h.patchCard(c, inst);
    assert.equal(c.hmark.hidden, true, JSON.stringify(inst));
  }
  h.patchCard(c, { ...running, window: false });
  assert.equal(c.hmark.hidden, false);
  h.patchCard(c, { ...h.inst, status: 'creating', running: true, window: false });
  assert.equal(c.hmark.hidden, true, 'a create in progress runs headless but is not marked');
});

// ModAVD/ModAVD#435: the card's ADB address is a small letter A mark after the title (the full address on hover and
// for screen readers, a click copies it), hidden without a port; the list writes the address out.
test('cards show the ADB letter mark and the config line', async () => {
  const h = await pageHarness();
  const c = h.makeCard({ ...h.inst, adb_address: '127.0.0.1:20011' });
  assert.equal(c.adbTag.textContent, 'A');
  assert.equal(c.adbTag.tagName, 'BUTTON');
  assert.equal(c.adbTag.hidden, false);
  assert.equal(tip(c.adbTag), '复制 ADB 地址 127.0.0.1:20011，供脚本和工具连接');
  assert.equal(c.adbTag.getAttribute('aria-label'), tip(c.adbTag));
  c.adbTag.dispatch('click');
  assert.deepEqual(h.acted, [['copy', '127.0.0.1:20011']]);
  assert.equal(c.addr.textContent, '127.0.0.1:20011');
  assert.equal(c.cfg.textContent, '6 核 · 6 GB · 60 帧');
  assert.equal(tip(c.cfg), '6 核 · 6 GB · 60 帧');
  // the size on the computer is on the line; a size limit the user set is on its hover text only
  h.patchCard(c, { ...h.inst, adb_address: '', config: { ...h.inst.config, data_disk_mode: 'manual' }, data_space: { host_bytes: 23 * 2 ** 30 } });
  assert.equal(c.cfg.textContent, '6 核 · 6 GB · 60 帧 · 已占用 23 GB');
  assert.equal(tip(c.cfg), '6 核 · 6 GB · 60 帧 · 存储容量上限 64 GB · 已占用 23 GB');
  assert.equal(c.adbTag.hidden, true);
  assert.equal(c.addr.textContent, '');
});

// Both engines bring the Google Play Store (or can install it), so the card no longer marks it.
test('cards have no Google Play Store mark', async () => {
  const h = await pageHarness();
  const shown = c => descendants(c.el).find((x) => x.className === 'marks').childNodes.filter(x => !x.hidden);
  assert.deepEqual(shown(h.makeCard({ ...h.inst, play_store: true })), []);
  assert.deepEqual(shown(h.makeCard({ ...h.inst, play_store: false })), []);
});

// ModAVD/ModAVD#305, #315: the marks after the name are single-glyph blocks (the rule is written in cards.js): a
// letter, a number or one icon, no words; the meaning is in title and aria-label. The proxy mark is the cat head
// alone, and looks like the other marks unless something is wrong.
test('the proxy mark is a cat-head button without words; only a problem gives it a state colour', async () => {
  const opened = [];
  let mark = { tone: 'ok', text: '已生效：2 个应用 → socks5://10.0.2.2:7890' };
  const h = await pageHarness({ markOf: () => mark, openProxy: i => opened.push(i) });
  const proxied = { ...h.inst, status: 'online', running: true, app_proxy: { enabled: true, server: 's', apps: 2 } };
  const c = h.makeCard(proxied);
  assert.equal(c.pmark.hidden, false);
  assert.equal(c.pmark.tagName, 'BUTTON');
  assert.equal(c.pmark.className, 'mk', 'working: no state colour, like the other marks');
  assert.equal(c.pmark.textContent, '', 'no words in the mark');
  assert.equal(c.pmark.childNodes.length, 1, 'the cat-head icon only');
  assert.equal(iconOf(c.pmark), 'cat');
  assert.equal(tip(c.pmark), '正在使用应用代理');
  assert.equal(c.pmark.getAttribute('aria-label'), '正在使用应用代理');
  // still a button: a click opens the dialog of this instance
  c.pmark.dispatch('click');
  assert.deepEqual(opened, [3]);
  // every tone markOf gives: ok and info are plain; whatever is not simply working says what it is
  for (const [tone, text, cls, says] of [['info', '正在读取状态', 'mk', '应用代理：正在读取状态'], ['warn', 'UDP 没试通', 'mk tone-warn', '应用代理：UDP 没试通'],
    ['err', '代理连不上', 'mk tone-err', '应用代理：代理连不上'], ['ok', '已生效', 'mk', '正在使用应用代理']]) {
    mark = { tone, text };
    h.patchCard(c, proxied);
    assert.equal(c.pmark.className, cls, tone);
    assert.equal(c.pmark.textContent, '', tone);
    assert.equal(tip(c.pmark), says, tone);
    assert.equal(c.pmark.getAttribute('aria-label'), says, tone);
  }
  mark = null;
  h.patchCard(c, { ...h.inst });
  assert.equal(c.pmark.hidden, true);
});

// ModAVD/ModAVD#463: the card view shows no status label in any state (the picture says it); the label stays in the DOM
// for screen readers (the sr-only styling is in the stylesheet, only in the card view) and takes no click, focus or
// hover text there. The list view shows it.
test('the card view has no visible status label in any state; the list view shows it', async () => {
  const h = await pageHarness({ diagnostics: false });
  const c = h.makeCard({ ...h.inst, status: 'online', running: true });
  const failed = { id: 'j9', index: 3, kind: 'start', state: 'failed', created_at: '2026-12-02T10:00:00Z', finished_at: '2026-12-02T10:00:02Z',
    error: { message: '原因', advice: '建议' } };
  const states = [
    [{ ...h.inst, status: 'online', running: true }, '运行中', 'on', []],
    [{ ...h.inst, status: 'offline', running: false }, '已关机', 'off', []],
    [{ ...h.inst, status: 'starting', running: true, busy: 'starting' }, '正在开机', 'busy', []],
    [{ ...h.inst, status: 'online', running: true, busy: 'stopping' }, '正在关机', 'stop', []],
    [{ ...h.inst, status: 'creating', running: true }, '正在新建 0%', 'busy', []],
    [{ ...h.inst, status: 'create_failed', running: false }, '新建未完成', 'bad', []],
    [{ ...h.inst, status: 'offline', running: false }, '开机失败', 'bad', [failed]],
  ];
  for (const [inst, text, st, jobs] of states) {
    h.state.jobs.clear();
    for (const j of jobs) h.state.jobs.set(j.id, j);
    h.patchCard(c, inst);
    assert.equal(c.word.textContent, text, 'the state name stays in the DOM for screen readers');
    assert.equal(c.el.dataset.st, st, text);
    assert.equal(c.state.className, 'card-state', text);
    assert.ok(!c.state.hidden, `${text}: never hidden from screen readers`);
    assert.equal(tip(c.state), null, text);
    assert.equal(c.state.getAttribute('role'), null, text);
    assert.equal(c.state.getAttribute('tabindex'), null, `${text}: the invisible label is not a tab stop`);
    h.activity.length = 0;
    c.state.dispatch('click');
    press(c.state, 'Enter');
    assert.deepEqual(h.activity, [], `${text}: the card view's label opens nothing`);
  }
  // the list view shows the label, and a failed one is the link to its task
  h.setView('list');
  h.patchCard(c, states.at(-1)[0]);
  assert.equal(c.state.className, 'card-state is-link');
  assert.equal(c.state.getAttribute('role'), 'button');
  assert.equal(c.state.getAttribute('tabindex'), '0');
  assert.equal(tip(c.state), '原因\n建议');
  c.state.dispatch('click');
  press(c.state, 'Enter');
  assert.deepEqual(h.activity, [['j9', null], ['j9', null]]);
  // one that did not fail is no link there either
  h.state.jobs.clear();
  h.patchCard(c, states[0][0]);
  assert.equal(c.state.className, 'card-state');
  assert.equal(c.state.getAttribute('tabindex'), null);
  c.state.dispatch('click');
  assert.equal(h.activity.length, 2);
  h.setView('card');
});
// ModAVD/ModAVD#377: nothing is under the config line but the buttons, in any state: no box for a failure, a first
// start, software rendering or a nearly full disk, so no state makes a card taller. What the boxes said is in hover texts.
const failedStart = { id: 'j9', index: 3, kind: 'start', state: 'failed', created_at: '2026-12-02T10:00:00Z', finished_at: '2026-12-02T10:00:02Z',
  error: { code: 'insufficient_memory', message: '电脑内存不足，模拟器分不到实例的内存', advice: '请关闭部分程序、调小实例内存' } };
// as the server sends it: its message and advice are the command line's, the card has its own words for people
const lowDisk = { state: 'low', free_bytes: 1.8 * 2 ** 30, total_bytes: 47 * 2 ** 30, message: '数据盘只剩 1.8 GB（共 47.0 GB）', advice: '改成自动扩盘：modavd set 3 --data-gb auto' };
const lowHost = { state: 'host_low', free_bytes: 0, total_bytes: 0, host_free_bytes: 12 * 2 ** 30, message: '宿主盘只剩 12.0 GB', advice: '腾出宿主盘的空间' };

test('no state puts a box under the card', async () => {
  const h = await pageHarness({ diagnostics: false });
  const states = [
    [{ ...h.inst, status: 'online', running: true }, []],
    [{ ...h.inst, status: 'offline', running: false }, [failedStart]],
    [{ ...h.inst, status: 'create_failed', running: false, initialized: false, creation_error: '模拟器退出了', creation_log: 'logs\\x.log' }, []],
    [{ ...h.inst, status: 'online', running: true, software_renderer: true }, []],
    [{ ...h.inst, status: 'offline', running: false, data_space: lowDisk }, []],
    [{ ...h.inst, status: 'offline', running: false, initialized: false }, []],
    [{ ...h.inst, status: 'offline', running: false, initialized: false, software_renderer: true, data_space: lowDisk }, [failedStart]],
  ];
  for (const [inst, jobs] of states) {
    h.state.jobs.clear();
    for (const j of jobs) h.state.jobs.set(j.id, j);
    const c = h.makeCard(inst);
    const part = cls => descendants(c.el).find(x => x.className === cls);
    assert.deepEqual(c.el.childNodes.slice(0, 5), [c.screen, c.state, c.foot, c.deck, c.bar.el], inst.status);
    assert.equal(c.deck.hidden, true, 'no row of apps without the room for it');
    // the tick of 多选 and the corner to drag lie over the card
    assert.deepEqual(c.el.childNodes.slice(5).map(x => x.className), ['card-pick', 'card-grip'], inst.status);
    assert.deepEqual(part('card-foot').childNodes.map(x => x.className), ['card-meta', 'card-addr', 'card-acts'], inst.status);
    assert.deepEqual(part('card-meta').childNodes.map(x => x.className), ['card-who', 'card-cfg'], inst.status);
    assert.deepEqual(part('card-acts').childNodes, [c.power, c.show, c.more], inst.status);
    assert.equal(c.cfg.textContent, '6 核 · 6 GB · 60 帧', 'the config line says the same in every state');
  }
  h.state.jobs.clear();
});

test('software rendering and a nearly full disk are lines on the name hover text', async () => {
  const h = await pageHarness({ diagnostics: false });
  const name = inst => tip(h.makeCard(inst).title);
  const driver = '无法使用显卡加速，游戏可能卡顿。请更新显卡驱动，然后重启此实例。';
  assert.equal(name({ ...h.inst }), null);
  assert.equal(name({ ...h.inst, software_renderer: true }), driver);
  assert.equal(name({ ...h.inst, gpu_mode: 'software', software_renderer: true }), driver);
  assert.equal(name({ ...h.inst, engine: 'next', gpu_mode: 'software', software_renderer: true }), '此实例设置为不使用显卡加速，游戏可能卡顿');
  // a record made with another render setting says nothing about the driver (ModAVD/ModAVD#612)
  assert.equal(name({ ...h.inst, engine: 'next', software_renderer: true, renderer_stale: true }), null);
  const low = '存储容量仅剩 1.8 GB\n存储容量用尽后，应用将无法保存数据。请在此实例的设置中提高容量上限，或删除不用的应用和游戏。';
  assert.equal(name({ ...h.inst, data_space: lowDisk }), low);
  // a data_space without a state (the disk is fine) adds nothing; a drive that is low is named when the root says which
  assert.equal(name({ ...h.inst, data_space: { state: '', free_bytes: 0, host_free_bytes: 400 * 2 ** 30, message: '', advice: '' } }), null);
  assert.equal(name({ ...h.inst, data_space: lowHost }), '磁盘仅剩 12 GB\n磁盘空间用尽后，实例将无法保存数据。请及时清理磁盘。');
  h.state.list.root = 'E:\\ModAVD';
  assert.equal(name({ ...h.inst, data_space: lowHost }), 'E 盘仅剩 12 GB\nE 盘空间用尽后，实例将无法保存数据。请及时清理 E 盘。');
  // after the name and the diagnostics line
  assert.equal(name({ ...h.inst, title: '星铁', diagnostics: true, software_renderer: true, data_space: lowDisk }),
    `星铁\n诊断模式\n${driver}\n${low}`);
  const c = h.makeCard({ ...h.inst, software_renderer: true, data_space: lowDisk });
  assert.equal(c.word.textContent, '运行中', 'the status name for screen readers does not carry them');
  assert.equal(c.screen.getAttribute('aria-label'), '查看「emu-3」的画面');
});

test('a failed boot or create: the reason is the screen hover text, and the screen opens 问题反馈 at the task', async () => {
  const started = [], resumed = [];
  const h = await pageHarness({ diagnostics: false, start: i => started.push(i), resumeCreate: i => resumed.push(i) });
  h.state.jobs.clear();
  h.state.jobs.set(failedStart.id, failedStart);
  const c = h.makeCard({ ...h.inst, status: 'offline', running: false });
  const reason = '电脑内存不足，模拟器分不到实例的内存\n请关闭部分程序、调小实例内存';
  assert.equal(c.el.dataset.st, 'bad');
  assert.equal(c.prog.hidden, false);
  assert.equal(c.prog.className, 'prog is-note');
  assert.equal(c.progText.textContent, '开机失败', 'the screen says it');
  assert.equal(c.progMore.textContent, '查看原因', 'and what a click does');
  assert.equal(c.progMore.hidden, false);
  assert.equal(c.steps.el.hidden, true, 'no bar: nothing is running');
  assert.equal(tip(c.screen), reason);
  assert.equal(c.screen.getAttribute('aria-label'), '「emu-3」，开机失败，查看原因');
  assert.equal(c.screen.getAttribute('role'), 'button');
  assert.equal(c.screen.getAttribute('tabindex'), '0');
  assert.equal(off(c.screen), null);
  // the label is not the way in on a card (no title, no tab stop); screen readers still read its text
  assert.equal(c.word.textContent, '开机失败');
  assert.equal(tip(c.state), null);
  assert.equal(c.state.getAttribute('tabindex'), null);
  // click, Enter and Space on the screen open 问题反馈 at the failed job (not a start); other keys do nothing
  c.screen.dispatch('click');
  for (const key of ['Enter', ' ', 'a']) press(c.screen, key);
  assert.deepEqual(h.activity, [['j9', null], ['j9', null], ['j9', null]]);
  assert.deepEqual(started, []);
  // the two buttons: start it again, and export the logs of this instance
  assert.deepEqual([c.power.textContent, off(c.power), c.show.textContent, off(c.show)], ['重新开机', null, '导出日志', null]);
  c.show.dispatch('click');
  assert.deepEqual(h.acted, [['exportLogs', 3]]);
  c.power.dispatch('click');
  assert.deepEqual(started, [3]);
  // with the diagnostics line: it is on the name's hover text, not the screen's
  h.patchCard(c, { ...h.inst, status: 'offline', running: false, diagnostics: true });
  assert.equal(tip(c.title), '诊断模式');
  assert.equal(tip(c.screen), reason);
  // nothing on the card closes it: it stays through updates, until a newer job (the next boot) starts
  h.patchCard(c, { ...h.inst, status: 'offline', running: false });
  assert.equal(c.progText.textContent, '开机失败');
  assert.equal(h.state.dismissed, undefined, 'there is no way to dismiss it any more');
  h.state.jobs.set('j10', { id: 'j10', index: 3, kind: 'start', state: 'running', created_at: '2026-12-02T10:05:00Z' });
  h.patchCard(c, { ...h.inst, status: 'starting', running: true, busy: 'starting' });
  assert.equal(c.word.textContent, '正在开机');
  assert.equal(tip(c.screen), '正在开机', 'the old reason is gone');
  assert.equal(c.screen.getAttribute('aria-label'), '「emu-3」，正在开机');
  assert.equal(c.screen.getAttribute('tabindex'), null);
  assert.equal(off(c.screen), 'true');
  h.activity.length = 0;
  c.screen.dispatch('click');
  assert.deepEqual(h.activity, [], 'a screen that is not a failure opens no 问题反馈');
  // a failed job of another kind is not a card state: the screen is the plain 开机 one and does not open 问题反馈
  h.state.jobs.clear();
  h.state.jobs.set('j11', { ...failedStart, id: 'j11', kind: 'install' });
  h.patchCard(c, { ...h.inst, status: 'offline', running: false });
  assert.equal(c.word.textContent, '已关机');
  assert.equal(c.el.dataset.st, 'off');
  assert.equal(c.screen.getAttribute('aria-label'), '将「emu-3」开机');
  c.screen.dispatch('click');
  assert.deepEqual(h.activity, []);
  assert.deepEqual(started, [3, 3]);

  // 新建未完成: the reason and the log on the screen's hover; its create job when there is one, else the instance's own row
  h.state.jobs.clear();
  const created = { ...h.inst, status: 'create_failed', running: false, initialized: false, creation_error: '后台开机做初始化时模拟器退出了', creation_log: 'logs\\mas_3.log' };
  const cf = h.makeCard(created);
  assert.equal(cf.word.textContent, '新建未完成');
  assert.equal(cf.progText.textContent, '新建未完成');
  assert.equal(cf.progMore.textContent, '查看原因');
  assert.equal(tip(cf.screen), '后台开机做初始化时模拟器退出了\n日志：logs\\mas_3.log');
  assert.equal(cf.screen.getAttribute('aria-label'), '「emu-3」，新建未完成，查看原因');
  cf.screen.dispatch('click');
  assert.deepEqual(h.activity, [[null, 3]]);
  h.state.jobs.set('j12', { ...failedStart, id: 'j12', kind: 'create' });
  h.patchCard(cf, created);
  cf.screen.dispatch('click');
  assert.deepEqual(h.activity, [[null, 3], ['j12', null]]);
  // the newest 新建 / 继续新建 task, failed or canceled, is the row (问题反馈 lists the instance as that task); a newer
  // task of another kind does not take its place
  h.state.jobs.set('j13', { ...failedStart, id: 'j13', kind: 'resume', state: 'canceled', created_at: '2026-12-02T10:01:00Z' });
  h.state.jobs.set('j14', { ...failedStart, id: 'j14', kind: 'disk-compact', state: 'done', created_at: '2026-12-02T10:02:00Z' });
  h.patchCard(cf, created);
  h.activity.length = 0;
  cf.screen.dispatch('click');
  assert.deepEqual(h.activity, [['j13', null]]);
  // no recorded reason: what can be done is the text
  h.patchCard(cf, { ...created, creation_error: '', creation_log: '' });
  assert.equal(tip(cf.screen), '新建在首次开机时中断。可以继续新建，或删除此实例。');
  // no 调小内存 link (it is on the task in 问题反馈), no dismiss button, no 详情 link: the buttons with words are the
  // two of the bottom row (ModAVD/ModAVD#663), not the A mark
  const buttons = descendants(cf.foot).filter(x => x.tagName === 'BUTTON' && x !== cf.adbTag).map(x => x.textContent.trim()).filter(Boolean);
  assert.deepEqual(buttons, ['继续新建', '删除']);
  assert.doesNotMatch(cf.el.textContent, /调小内存|不再显示|详情/);
  cf.power.dispatch('click');
  assert.deepEqual(resumed, [3]);
  h.acted.length = 0;
  cf.show.dispatch('click');
  assert.deepEqual(h.acted, [['openDelete', 3]], '删除 asks first (delete.js)');
  assert.deepEqual(h.requests, [], 'nothing is deleted by the click');
  h.state.jobs.clear();
});
test('the first start of a new instance is a line on the 开机 button hover text', async () => {
  const h = await pageHarness({ diagnostics: false, running: false });
  const first = h.makeCard({ ...h.inst, initialized: false });
  assert.equal(tip(first.power), FIRST);
  assert.equal(tip(h.makeCard({ ...h.inst, initialized: true }).power), null);
  // the button changes with the instance: having booted before, or a start under way, drops the line
  h.patchCard(first, { ...h.inst, initialized: true });
  assert.equal(tip(first.power), null);
  h.patchCard(first, { ...h.inst, initialized: false });
  assert.equal(tip(first.power), FIRST);
  h.patchCard(first, { ...h.inst, initialized: false, status: 'starting', running: true, busy: 'starting' });
  assert.equal(tip(first.power), '取消开机');
  // creating, and a create that failed (the button is 继续新建): no first-start line either
  assert.equal(tip(h.makeCard({ ...h.inst, initialized: false, status: 'creating', running: true }).power), '取消新建');
  assert.equal(tip(h.makeCard({ ...h.inst, initialized: false, status: 'create_failed' }).power), null);
});

// The styling the tests above rely on, read from the stylesheet: the state label is hidden the sr-only way (not
// display: none, which would take it from screen readers) and only where there is a picture; how high a card is comes from
// grid.js and what a state says lies on the picture; a mark is plain unless it carries tone-warn or tone-err.
test('the stylesheet hides the status label on the cards with a picture only, and no content makes a card higher', async () => {
  const css = await readFile(new URL('../internal/ui/web/app.css', import.meta.url), 'utf8');
  const rule = sel => {
    const i = css.indexOf('\n' + sel + ' {');
    assert.ok(i >= 0, sel);
    return css.slice(i, css.indexOf('}', i));
  };
  const srOnly = rule('.card:not([data-size="S"], [data-size="R"]) .card-state');
  assert.match(srOnly, /position: absolute; width: 1px; height: 1px/);
  assert.match(srOnly, /clip-path: inset\(50%\)/);
  assert.doesNotMatch(srOnly, /display|visibility/);
  assert.match(rule('.card-state'), /display: flex/);
  assert.doesNotMatch(css, /\n\.card-state[^{]*\{[^}]*(display: none|visibility: hidden)/);
  assert.match(rule('.card-state.is-link'), /cursor: pointer/);
  // the height is that of the desk's cells: the picture takes what the foot leaves, and nothing sticks out
  assert.match(rule('.card'), /position: absolute;[^}]*overflow: hidden/);
  assert.match(rule('.screen'), /flex: 1; min-height: 0/);
  assert.match(rule('.shot'), /object-fit: contain/, 'a picture is never cut');
  assert.match(css, /html\.kbd \.screen:focus-visible::after \{[^}]*outline: 3px solid var\(--coral\)/, 'the focus ring lies over the picture');
  assert.match(rule('.prog'), /position: absolute/, 'what a state says lies on the picture');
  assert.match(rule('.card-meta'), /height: 54px/);
  assert.match(rule('.card-who'), /height: 21px/);
  assert.match(rule('.marks'), /flex-wrap: wrap;.* height: 18px; overflow: clip/, 'marks that do not fit never make a second line, and nothing scrolls to them');
  assert.match(rule('.card-cfg'), /white-space: nowrap; overflow: hidden/);
  assert.match(rule('.card-acts'), /height: 44px/);
  assert.doesNotMatch(css, /\.notes\b|\.note \{|\.note-main|\.note-text|\.note-adv|\.note-links|\.is-list \.note\b/);
  // the name is never cut for the marks
  assert.match(rule('.card-title'), /flex: 0 0 auto; max-width: 100%; font-size: 15px/);
  // the marks: a thin frame, no ground, one size; the colour is for a problem only
  assert.match(rule('.mk'), /min-width: 18px; height: 18px/);
  assert.match(rule('.mk'), /background: none; box-shadow: inset 0 0 0 1px var\(--line-2\); color: var\(--ink-2\)/);
  assert.match(rule('.mk .ic'), /width: 13px; height: 13px/);
  assert.match(rule('.mk.tone-warn'), /var\(--warn-dot\)/);
  assert.match(rule('.mk.tone-err'), /var\(--alarm\)/);
  // one row of buttons for both views: the two with words share the width, 更多 keeps its own (ModAVD/ModAVD#663)
  assert.match(rule('.card-acts'), /display: flex/);
  assert.match(rule('.card-acts button'), /flex: 1 1 0/);
  assert.match(rule('.card-acts .act-more'), /flex: none; width: 34px/);
  assert.doesNotMatch(css, /\.card-acts( button|:not\([^)]*\)| \.act-\w+)* \{[^}]*display: none/, 'no view hides a button');
  // the list: one row per instance, without the picture
  assert.match(rule('.is-list .card'), /flex-direction: row/);
  assert.match(rule(':is([data-size="S"], [data-size="R"]) .screen'), /display: none/);
});

test('both views have the same power and screen controls, wired to the card', async () => {
  const opened = [], started = [];
  const h = await pageHarness({ openViewer: i => opened.push(i), start: i => started.push(i), running: false });
  const c = h.makeCard({ ...h.inst, status: 'offline', running: false });
  let n = 0;
  for (const view of ['card', 'list']) {
    h.setView(view);
    n++;
    h.patchCard(c, { ...h.inst, status: 'offline', running: false });
    const acts = descendants(c.el).find(x => x.className === 'card-acts');
    assert.deepEqual(acts.childNodes, [c.power, c.show, c.more], view);
    assert.equal(c.acts.power, 'start');
    c.power.dispatch('click');
    assert.equal(started.length, n, view);
    c.show.dispatch('click');
    assert.equal(opened.length, 2 * (n - 1), 'off: nothing to view');
    h.patchCard(c, { ...h.inst, status: 'online', running: true, window: true });
    c.show.dispatch('click');
    c.screen.dispatch('click');
    assert.equal(opened.length, 2 * n, view);
    assert.equal(c.screen.getAttribute('role'), 'button');
  }
  assert.deepEqual([...started, ...opened], [3, 3, 3, 3, 3, 3], 'always this instance');
});

// A card's screen is the one button over the picture: a second button inside it would bubble its click to the screen
// and open the viewer twice, so everything on it is decoration. What the two buttons under it do is not in 更多 again.
test('card screen: one button, decoration inside; the settings page has the start without a window', async () => {
  const opened = [], started = [], resumed = [];
  const h = await pageHarness({ openViewer: i => opened.push(i), start: i => started.push(i), resumeCreate: i => resumed.push(i), running: false });
  const c = h.makeCard({ ...h.inst, status: 'online', running: true });
  assert.equal(c.peek.tagName, 'SPAN');
  assert.equal(c.peek.getAttribute('aria-hidden'), 'true');
  assert.equal(c.peek.getAttribute('aria-label'), null);
  assert.deepEqual(descendants(c.screen).filter(x => x.tagName === 'BUTTON' || (x.events.get('click') || []).length), []);
  c.screen.dispatch('click');
  assert.deepEqual(opened, [3], 'one click, one viewer');
  // a failed create: the screen opens 问题反馈 (ModAVD/ModAVD#463); going on is the button
  const f = h.makeCard({ ...h.inst, status: 'create_failed', running: false, initialized: false });
  assert.equal(f.acts.power, 'resume');
  assert.equal(f.screen.getAttribute('tabindex'), '0');
  f.screen.dispatch('click');
  assert.deepEqual(resumed, []);
  assert.deepEqual(h.activity, [[null, 3]]);
  assert.deepEqual(started, []);
  h.activity.length = 0;
  // a stopped one starts, with the first start's line as the screen's hover text
  const s = h.makeCard({ ...h.inst, status: 'offline', running: false, initialized: false });
  assert.equal(tip(s.screen), FIRST);
  s.screen.dispatch('click');
  assert.deepEqual(started, [3]);
  h.patchCard(s, { ...h.inst, status: 'offline', running: false, initialized: true });
  assert.equal(tip(s.screen), null);
  h.patchCard(s, { ...h.inst, status: 'online', running: true, initialized: false });
  assert.equal(tip(s.screen), null);
  // every power action is one of the card's two buttons in both views; the start without a window is on the settings page,
  // where the button is 开机 or 重新开机
  const { powerRow } = h.module('inst-rows.js');
  const failedBoot = { ...h.inst, status: 'offline', running: false };
  const cases = [
    [{ ...h.inst, status: 'online', running: true }, 'stop-soon', '关机', []],
    [{ ...h.inst, status: 'create_failed', running: false }, 'resume', '继续新建', []],
    [failedBoot, 'start', '重新开机', [failedStart]],
    [failedBoot, 'start', '开机', []],
    [{ ...h.inst, status: 'creating', running: true }, 'cancel-create', '取消', []],
  ];
  for (const view of ['card', 'list']) {
    h.setView(view);
    for (const [inst, act, text, jobs] of cases) {
      h.state.jobs.clear();
      for (const j of jobs) h.state.jobs.set(j.id, j);
      h.patchCard(c, inst);
      assert.equal(c.acts.power, act, text);
      assert.equal(c.power.textContent, text);
      const { force, disabled } = powerRow(inst);
      assert.equal(!force && !disabled, act === 'start', `${view} ${text}`);
    }
  }
  h.state.jobs.clear();
  h.setView('card');
  assert.equal(powerRow({ ...h.inst, status: 'online', running: true }).force, true);
});

// ModAVD/ModAVD#663: the row of two equal buttons (the CSS, checked above): the left one follows the state, the right
// one is 查看画面, the same as the picture, or what a failure needs.
test('the card buttons: the left one follows the state, 查看画面 opens the viewer only while running', async () => {
  const opened = [], started = [], stopped = [], soon = [], resumed = [];
  const h = await pageHarness({ openViewer: i => opened.push(i), start: i => started.push(i), stop: (...a) => stopped.push(a), stopSoon: (...a) => soon.push(a), resumeCreate: i => resumed.push(i), running: false });
  const c = h.makeCard({ ...h.inst, status: 'offline', running: false });
  const walks = inst => { h.patchCard(c, inst); return [c.power.textContent, off(c.power), c.show.textContent, off(c.show)]; };
  // 已关机: 开机, clickable; 查看画面 is disabled, not hidden
  assert.deepEqual(walks({ ...h.inst, status: 'offline', running: false }), ['开机', null, '查看画面', 'true']);
  c.power.dispatch('click');
  assert.deepEqual(started, [3]);
  c.show.dispatch('click');
  assert.deepEqual(opened, [], 'a disabled 查看画面 opens nothing');
  // 正在开机: it can be canceled, which is a normal shutdown (never a forced one)
  assert.deepEqual(walks({ ...h.inst, status: 'starting', running: true, busy: 'starting' }), ['取消', null, '查看画面', 'true']);
  c.power.dispatch('click');
  assert.deepEqual(started, [3], 'no second start');
  assert.deepEqual(stopped, [[3]]);
  // the start is still on its way to the server: nothing to cancel yet
  h.state.pending[3] = 'start';
  assert.deepEqual(walks({ ...h.inst, status: 'offline', running: false }), ['取消', 'true', '查看画面', 'true']);
  c.power.dispatch('click');
  assert.deepEqual([started.length, stopped.length], [1, 1], 'a disabled button sends nothing');
  delete h.state.pending[3];
  // 运行中 (with a window): 关机, the one that can be taken back for three seconds; 查看画面 opens the viewer
  assert.deepEqual(walks({ ...h.inst, status: 'online', running: true, window: true }), ['关机', null, '查看画面', null]);
  c.power.dispatch('click');
  assert.deepEqual([stopped, soon], [[[3]], [[3]]]);
  c.show.dispatch('click');
  assert.deepEqual(opened, [3]);
  // 运行中 (headless): the same
  assert.deepEqual(walks({ ...h.inst, status: 'online', running: true, window: false }), ['关机', null, '查看画面', null]);
  c.show.dispatch('click');
  assert.deepEqual(opened, [3, 3]);
  // 正在关机: both disabled (the instance is still online, but it is going down)
  assert.deepEqual(walks({ ...h.inst, status: 'online', running: true, busy: 'stopping' }), ['正在关机', 'true', '查看画面', 'true']);
  c.power.dispatch('click');
  assert.deepEqual([stopped.length, soon.length], [1, 1]);
  // 正在新建: it can be canceled at any time
  assert.deepEqual(walks({ ...h.inst, status: 'creating', running: true }), ['取消', null, '查看画面', 'true']);
  c.power.dispatch('click');
  assert.deepEqual(h.acted, [['cancelCreate', 3]]);
  assert.deepEqual([stopped.length, soon.length], [1, 1], 'not as an ordinary shutdown');
  // bridging (the execution bridge's stop and cold start) is a boot that cannot be canceled
  assert.deepEqual(walks({ ...h.inst, status: 'online', running: true, busy: 'bridging' }), ['取消', 'true', '查看画面', 'true']);
  c.power.dispatch('click');
  assert.deepEqual([stopped.length, soon.length], [1, 1]);
  // 新建未完成: go on with it, or delete it
  assert.deepEqual(walks({ ...h.inst, status: 'create_failed', running: false, initialized: false }), ['继续新建', null, '删除', null]);
  c.power.dispatch('click');
  assert.deepEqual(resumed, [3]);
  // a version this manager does not know: 开机, disabled (the picture is not clickable either)
  assert.deepEqual(walks({ ...h.inst, status: 'offline', running: false, engine_caps: { known: false } }), ['开机', 'true', '查看画面', 'true']);
  c.power.dispatch('click');
  c.screen.dispatch('click');
  assert.deepEqual(started, [3]);
  assert.equal(off(c.screen), 'true');
  // the picture opens the viewer while running
  h.patchCard(c, { ...h.inst, status: 'online', running: true });
  c.screen.dispatch('click');
  assert.deepEqual(opened, [3, 3, 3]);
});

// A store job on a running (or shut down) instance has it to itself: the card says what is being done, not 运行中 / 已关机,
// and there is nothing to press.
test('a store job is named on the picture and the button, whatever the instance reads meanwhile', async () => {
  const stopped = [], started = [];
  const h = await pageHarness({ stop: i => stopped.push(i), start: i => started.push(i) });
  const c = h.makeCard({ ...h.inst, status: 'online', running: true });
  const run = (kind, inst) => {
    h.state.jobs.set('j20', { id: 'j20', index: 3, kind, state: 'running', created_at: '2026-12-02T10:05:00Z', progress: { step: 'x', done: 0, total: 1000 } });
    h.patchCard(c, { ...h.inst, ...inst });
  };
  const online = { status: 'online', running: true }, offline = { status: 'offline', running: false };
  // between the store's shutdown and boot it is offline, still with the store's name
  for (const [kind, name] of [['playstore-install', '正在安装 Play 商店'], ['playstore-uninstall', '正在卸载 Play 商店']]) for (const inst of [online, offline]) {
    run(kind, inst);
    assert.equal(c.el.dataset.st, 'busy');
    assert.equal(c.word.textContent, '正在处理');
    assert.equal(c.progText.textContent, name);
    assert.equal(c.progPercent.textContent, '', 'no stuck 0% while nothing says how far it is');
    assert.match(c.steps.el.className, /\broam\b/);
    assert.deepEqual([c.power.textContent, off(c.power), tip(c.power)], ['正在处理', 'true', name]);
    assert.deepEqual([off(c.show), tip(c.show)], ['true', name]);
    c.power.dispatch('click');
    c.screen.dispatch('click');
    assert.deepEqual([...stopped, ...started], []);
    // the list has no picture: the name takes the config line's place there
    h.setView('list');
    run(kind, inst);
    assert.equal(c.cfg.textContent, name);
    h.setView('card');
    run(kind, inst);
    assert.equal(c.cfg.textContent, '6 核 · 6 GB · 60 帧');
  }
  h.state.jobs.delete('j20');
});

// Two ways into the viewer, one judgment: the picture opens it exactly when 查看画面 does.
test('查看画面 opens the viewer exactly when the screen does', async () => {
  const opened = [];
  const h = await pageHarness({ openViewer: i => opened.push(i) });
  const c = h.makeCard({ ...h.inst, status: 'online', running: true });
  // [the button opened the viewer, the screen opened the viewer]
  const walk = (inst) => {
    h.patchCard(c, inst);
    const clicked = (el) => { const n = opened.length; el.dispatch('click'); return opened.length > n; };
    const screen = clicked(c.screen);
    const isView = c.show.textContent === '查看画面';
    const show = isView && clicked(c.show);
    if (isView) assert.equal(show, off(c.show) == null, 'the button does what it says');
    return [show, screen];
  };
  assert.deepEqual(walk({ ...h.inst, status: 'online', running: true }), [true, true], 'running');
  h.state.jobs.set('j21', { id: 'j21', index: 3, kind: 'install', state: 'running', created_at: '2026-12-02T10:05:00Z' });
  assert.deepEqual(walk({ ...h.inst, status: 'online', running: true }), [true, true], 'installing: still viewable');
  h.state.jobs.clear();
  // in between: online, but the picture is not a current one
  assert.deepEqual(walk({ ...h.inst, status: 'online', running: true, busy: 'stopping' }), [false, false], 'stopping');
  assert.deepEqual(walk({ ...h.inst, status: 'online', running: true, busy: 'bridging' }), [false, false], 'bridging');
  assert.deepEqual(walk({ ...h.inst, status: 'starting', running: true, busy: 'starting' }), [false, false], 'starting');
  assert.deepEqual(walk({ ...h.inst, status: 'creating', running: true }), [false, false], 'creating');
  assert.deepEqual(walk({ ...h.inst, status: 'offline', running: false }), [false, false], 'offline');
  assert.deepEqual(walk({ ...h.inst, status: 'create_failed', running: false, initialized: false }), [false, false], 'create failed');
});

// Clicking 关机: until the instance's status changes it is still online, but the stop is underway, so 查看画面 must not
// open the viewer; once it runs steadily again it does. For the first three seconds 取消 takes the shutdown back.
test('查看画面 waits while a shutdown is underway and opens again once running', async () => {
  const opened = [], stopped = [];
  const h = await pageHarness({ openViewer: i => opened.push(i), stopSoon: i => stopped.push(i) });
  const online = { ...h.inst, status: 'online', running: true };
  const c = h.makeCard(online);
  assert.equal(off(c.show), null);
  c.power.dispatch('click');
  assert.deepEqual(stopped, [3]);
  // the POST is in flight (S.pending, as run() sets it): the status has not changed yet
  const closed = (why) => {
    h.patchCard(c, online);
    assert.deepEqual([off(c.show), tip(c.show)], ['true', why]);
    c.show.dispatch('click');
    c.screen.dispatch('click');
    assert.deepEqual(opened, [], 'nothing opens the viewer while the stop runs');
  };
  h.state.pending[3] = 'grace';
  closed('3 秒后关机');
  assert.deepEqual([c.word.textContent, c.progText.textContent, c.power.textContent, off(c.power)], ['3 秒后关机', '3 秒后关机', '取消', 'true']);
  c.power.dispatch('click');
  assert.deepEqual([h.acted, stopped], [[], [3]], 'there is no task to cancel yet');
  // the server waits: 取消 cancels that task, it is no second shutdown
  delete h.state.pending[3];
  const task = { id: 'j22', index: 3, kind: 'stop', state: 'running', created_at: '2026-12-02T10:06:00Z' };
  h.state.jobs.set('j22', { ...task, progress: { step: 'grace', done: 0, total: 1000 } });
  closed('3 秒后关机');
  assert.deepEqual([c.power.textContent, off(c.power)], ['取消', null]);
  assert.match(c.steps.el.className, /\bdrain\b/);
  c.power.dispatch('click');
  assert.deepEqual([h.acted, stopped], [[['cancelJob', 'j22']], [3]]);
  // the three seconds are over and it shuts down, still online: too late to take it back
  h.state.jobs.set('j22', { ...task, progress: { step: 'stop', done: 0, total: 1000 } });
  closed('正在关机');
  assert.deepEqual([c.power.textContent, off(c.power)], ['正在关机', 'true']);
  assert.doesNotMatch(c.steps.el.className, /\bdrain\b/);
  c.power.dispatch('click');
  assert.equal(h.acted.length, 1);
  // a shutdown without the wait (强制关机) that is on its way to the server
  h.state.jobs.clear();
  h.state.pending[3] = 'stop';
  closed('正在关机');
  assert.equal(c.power.textContent, '正在关机');
  delete h.state.pending[3];
  // the stop is over and the instance runs steadily again
  h.state.jobs.delete('j22');
  h.patchCard(c, online);
  assert.equal(off(c.show), null);
  c.show.dispatch('click');
  assert.deepEqual(opened, [3]);
});

// A disabled button says why it is disabled.
test('a disabled card button says why on hover', async () => {
  const started = [], openedComponents = [];
  const h = await pageHarness({ start: i => started.push(i) });
  const c = h.makeCard({ ...h.inst, status: 'offline', running: false, initialized: true });
  assert.equal(tip(c.power), null);
  assert.equal(tip(c.show), '开机后即可查看画面');
  h.patchCard(c, { ...h.inst, status: 'starting', running: true, busy: 'starting' });
  assert.equal(tip(c.power), '取消开机', 'not disabled: what 取消 cancels');
  assert.equal(tip(c.show), '正在开机');
  // still online while going down / while the bridge restarts: it says what it is waiting for
  h.patchCard(c, { ...h.inst, status: 'online', running: true, busy: 'stopping' });
  assert.equal(tip(c.power), '正在关机');
  assert.equal(tip(c.show), '正在关机');
  h.patchCard(c, { ...h.inst, status: 'online', running: true, busy: 'bridging' });
  assert.equal(tip(c.show), '正在开机');
  h.patchCard(c, { ...h.inst, status: 'creating', running: true });
  assert.equal(tip(c.power), '取消新建');
  assert.equal(tip(c.show), '正在新建');
  // a version this manager does not know
  h.patchCard(c, { ...h.inst, status: 'offline', running: false, engine_caps: { known: false } });
  assert.equal(tip(c.power), '无法识别此实例的系统版本');
  assert.equal(tip(c.screen), '无法识别此实例的系统版本');
  assert.equal(off(c.power), 'true');
  // blocked by the root check: the button leads to 组件 and says why; nothing is started
  h.module('bootgate.js').setBootGateOpeners({ openComponents: () => openedComponents.push(1) });
  h.state.check = { ready: false };
  h.patchCard(c, { ...h.inst, status: 'offline', running: false });
  assert.equal(tip(c.power), '暂时无法开机，请在「组件」中查看原因');
  assert.equal(tip(c.screen), tip(c.power));
  assert.equal(off(c.power), null);
  c.power.dispatch('click');
  c.screen.dispatch('click');
  assert.equal(openedComponents.length, 2);
  assert.deepEqual(started, []);
  h.state.check = null;
  // a first start says what it will do
  h.patchCard(c, { ...h.inst, status: 'offline', running: false, initialized: false });
  assert.equal(tip(c.power), FIRST);
});

test('the second click of a double click does not reach what the button has become', async () => {
  const sent = [];
  const h = await pageHarness({ start: () => sent.push('start'), stop: () => sent.push('stop'), resumeCreate: () => sent.push('resume') });
  let now = 5000;
  h.context.performance = { now: () => now };
  const off = { ...h.inst, status: 'offline', running: false };
  const c = h.makeCard(off);
  c.power.dispatch('click');
  h.state.jobs.set('j1', { id: 'j1', index: 3, kind: 'start', state: 'running', created_at: '2026-12-14T10:00:00Z' });
  h.patchCard(c, { ...off, status: 'starting' });
  assert.equal(c.power.textContent, '取消');
  now += 250;
  c.power.dispatch('click');
  assert.deepEqual(sent, ['start']);
  now += 250;
  c.power.dispatch('click');
  assert.deepEqual(sent, ['start', 'stop']);
  // a key held down repeats itself: only the first counts
  let held = 0;
  for (const fn of c.power.events.get('keydown')) { fn({ key: 'Enter', repeat: true, preventDefault: () => held++ }); fn({ key: 'Enter', repeat: false, preventDefault: () => held++ }); }
  assert.equal(held, 1);
  // the other way round: a task that ends under the pointer
  h.state.jobs.clear();
  h.patchCard(c, off);
  now += 100;
  c.power.dispatch('click');
  assert.deepEqual(sent, ['start', 'stop']);
});

test('what the picture says is in its name for a screen reader, and the steps describe it', async () => {
  const h = await pageHarness();
  const c = h.makeCard({ ...h.inst, status: 'offline', running: false });
  h.state.check = { ready: false, items: [], engine_checks: [{ kind: 'classic', ready: false, missing: ['platform-tools'] }] };
  h.patchCard(c, { ...h.inst, status: 'offline', running: false });
  assert.equal(c.screen.getAttribute('aria-label'), '「emu-3」，已关机，下载组件');
  assert.equal(c.screen.getAttribute('aria-describedby') ?? null, null);
  h.state.check = null;
  h.patchCard(c, { ...h.inst, status: 'starting', boot_progress: 420 });
  assert.equal(c.screen.getAttribute('aria-describedby'), c.prog.id || c.prog.getAttribute('id'));
});

test('a 取消 that cannot be pressed says why, not what it would do', async () => {
  const h = await pageHarness();
  const c = h.makeCard({ ...h.inst, status: 'online', running: true, busy: 'bridging' });
  assert.equal(off(c.power), 'true');
  assert.equal(tip(c.power), '正在开机');
  h.state.pending[3] = 'start';
  h.patchCard(c, { ...h.inst, status: 'offline', running: false });
  assert.equal(off(c.power), 'true');
  assert.equal(tip(c.power), '正在开机');
});

test('the 取消 of a shutdown that is still being sent says why it cannot be pressed', async () => {
  const h = await pageHarness();
  h.state.pending[3] = 'grace';
  const c = h.makeCard({ ...h.inst, status: 'online', running: true });
  assert.equal(off(c.power), 'true');
  assert.equal(tip(c.power), '3 秒后关机');
});

// A card in 关机中 is still status 'online' and the backend still answers /screenshot: no frame may come back.
// Drives the page's own tick() with a fake fetch; the grid's keyed() is stubbed, so the card is put in the map here.
async function shotHarness() {
  const h = await pageHarness();
  const shots = [], revoked = [];
  let n = 0;
  Object.assign(h.context, {
    fetch: path => new Promise(resolve => shots.push({ path, answer: (status = 200, frameID = 'shm') => resolve({
      status, ok: status === 200, headers: { get: () => frameID }, blob: async () => ({}),
    }) })),
    URL: { createObjectURL: () => `blob:${++n}`, revokeObjectURL: url => revoked.push(url) },
    Image: class { async decode() {} },
    AbortSignal: { timeout: () => undefined },
  });
  Object.assign(h.context.document, { visibilityState: 'visible', hasFocus: () => true, querySelector: () => null });
  const live = { ...h.inst, status: 'online', running: true, window: false };
  const c = h.makeCard(live);
  c.visible = true;
  c.el.isConnected = true;
  const map = h.cardsMap();
  map.set(3, c);
  return { h, c, live, shots, revoked, allocated: () => n, tick: () => h.tickCards() };
}

test('card thumbnails use physical pixels and retain the displayed image on an unchanged frame', async () => {
  const { h, c, shots, revoked, tick } = await shotHarness();
  h.context.devicePixelRatio = 1.5;
  c.screen.clientWidth = 321;
  c.screen.clientHeight = 180;
  tick();
  assert.equal(shots[0].path, '/api/instances/3/screenshot?format=thumbnail&edge=482&after=');
  shots[0].answer(200, '123-t512');
  await turn(); await turn();
  assert.equal(c.url, 'blob:1');

  c.next = 0;
  tick();
  assert.equal(shots[1].path, '/api/instances/3/screenshot?format=thumbnail&edge=482&after=123-t512');
  shots[1].answer(204);
  await turn(); await turn();
  assert.equal(c.url, 'blob:1');
  assert.deepEqual(revoked, []);

  c.img.naturalWidth = 144;
  c.img.naturalHeight = 256;
  c.next = 0;
  tick();
  assert.equal(shots[2].path, '/api/instances/3/screenshot?format=thumbnail&edge=270&after=123-t512');
  shots[2].answer(409);
  await turn(); await turn();
  assert.equal(c.frameID, null);
  assert.deepEqual(revoked, ['blob:1']);
});

test('a card that enters 关机中 loses its thumbnail and is not polled again', async () => {
  const { h, c, live, shots, revoked, tick } = await shotHarness();
  tick();
  assert.equal(shots.length, 1);
  shots[0].answer();
  await turn(); await turn();
  assert.ok(c.url, 'the frame is shown while online');
  assert.ok(c.screen.className.split(' ').includes('has-shot'));
  h.patchCard(c, { ...live, busy: 'stopping' });
  assert.equal(c.url, null);
  assert.ok(!c.screen.className.split(' ').includes('has-shot'));
  assert.equal(c.img.getAttribute('src'), null);
  assert.deepEqual(revoked, ['blob:1']);
  assert.equal(shots.length, 1, 'updateCard does not fetch another frame');
  tick();
  assert.equal(shots.length, 1, 'tick skips a stopping card');
  // back to online (the stop was refused): polling resumes
  h.patchCard(c, live);
  tick();
  assert.equal(shots.length, 2);
});

test('a frame still in flight when the card enters 关机中 is discarded', async () => {
  const { h, c, live, shots, revoked, allocated, tick } = await shotHarness();
  tick();
  assert.equal(shots.length, 1);
  h.patchCard(c, { ...live, busy: 'stopping' });
  shots[0].answer();
  await turn(); await turn();
  assert.equal(c.url, null);
  assert.ok(!c.screen.className.split(' ').includes('has-shot'));
  assert.equal(allocated(), 0, 'a late frame never allocates a blob URL');
  assert.deepEqual(revoked, []);
  assert.equal(c.inflight, false);
});

test('a picture on its way or unreadable is said on the card, and a click tries again', async () => {
  const { c, shots, tick } = await shotHarness();
  assert.equal(c.progText.textContent, '正在加载画面');
  assert.equal(c.acts.screen, 'view');
  tick();
  shots[0].answer(500);
  await turn(); await turn();
  assert.equal(c.progText.textContent, '正在加载画面', 'one failure is not worth a word');
  c.next = 0;
  tick();
  shots[1].answer(500);
  await turn(); await turn();
  assert.equal(c.progText.textContent, '画面加载失败');
  assert.equal(c.progMore.textContent, '重试');
  assert.equal(c.el.dataset.st, 'on', 'the instance itself is fine');
  assert.equal(shots.length, 2, 'it waits before the next try');
  c.screen.dispatch('click');
  assert.equal(shots.length, 3);
  shots[2].answer();
  await turn(); await turn();
  assert.ok(c.url);
  assert.equal(c.prog.hidden, true, 'nothing lies on a live picture');
  assert.equal(c.acts.screen, 'view');
});

test('every mark after the name is one letter, the number 14 or one icon, never a word', async () => {
  const h = await pageHarness({ markOf: () => ({ tone: 'ok', text: 'x' }) });
  h.state.list.engines = [{ kind: 'next' }]; // the version is marked only where there is more than the old one
  const all = { ...h.inst, status: 'online', running: true, window: false, play_store: true, kernelsu: true, adb_address: '127.0.0.1:20011' };
  const classic = h.makeCard(all), next = h.makeCard({ ...all, engine: 'next' }), other = h.makeCard({ ...all, engine: 'other' });
  const glyphs = { pmark: '', nmark: '14', umark: '', kmark: 'K', hmark: '', adbTag: 'A' };
  const shown = c => Object.keys(glyphs).filter(name => !c[name].hidden);
  assert.deepEqual(shown(classic), ['pmark', 'nmark', 'kmark', 'hmark', 'adbTag']);
  assert.deepEqual(shown(next), ['pmark', 'kmark', 'hmark', 'adbTag'], 'the version new instances have is not marked');
  assert.deepEqual(shown(other), ['pmark', 'umark', 'kmark', 'hmark', 'adbTag']);
  for (const c of [classic, next, other]) for (const name of shown(c)) {
    const mark = c[name];
    assert.equal(mark.className, 'mk', name);
    assert.equal(mark.textContent, glyphs[name], name);
    assert.ok(mark.getAttribute('aria-label'), `${name} carries its meaning in aria-label`);
    assert.equal(tip(mark), mark.getAttribute('aria-label'), `${name} carries its meaning in title`);
    assert.equal(mark.childNodes.length, 1, `${name} is one glyph`);
    if (!glyphs[name]) assert.ok(iconOf(mark), `${name} is an icon`);
  }
  assert.equal(tip(classic.kmark), 'KernelSU 已启用');
  assert.equal(tip(classic.nmark), '安卓 14');
  assert.equal(tip(other.umark), '无法识别此实例的系统版本');
});

const optionValues = select => select.childNodes.map(x => x.value);

test('the new-instance dialog offers the performance presets and sends the selected values', async () => {
  // the form checks the new engine's components before it creates
  const h = await pageHarness({ running: false, get: () => ({ engine: 'next', components: [
    { id: 'platform-tools', installed: true }, { id: 'emulator', installed: true }, { id: 'system-image', installed: true }] }) });
  h.forms.openCreate();
  const create = h.dialogs.at(-1);
  const memory = create.form.querySelector('#c-memory_mb');
  const cpu = create.form.querySelector('#c-cpu');
  const fps = create.form.querySelector('#c-fps');
  assert.deepEqual(optionValues(memory), ['3072', '4096', '5120', '6144', '8192']);
  assert.equal(memory.value, '6144');
  assert.deepEqual(optionValues(cpu), ['2', '4', '6']);
  assert.equal(cpu.value, '6');
  assert.deepEqual(optionValues(fps), ['60', '30', '15']);
  assert.equal(fps.value, '60');
  assert.doesNotMatch(create.options.body.textContent, /15 只适合纯挂机/);
  memory.value = '4096';
  cpu.value = '4';
  fps.value = '15';
  create.options.onSubmit();
  await turn(); await turn(); await turn();
  const post = h.requests.find((x) => x.method === 'POST' && x.path === '/api/instances');
  assert.equal(post.body.memory_mb, 4096);
  assert.equal(post.body.cpu, 4);
  assert.equal(post.body.fps, 15);
  assert.equal(post.body.resolution, 1080);
  assert.equal(post.body.dpi, 280);
});

test('a batch from the new-instance dialog keeps the result message of every member', async () => {
  const batches = [];
  const h = await pageHarness({ running: false,
    get: () => ({ engine: 'next', components: [
      { id: 'platform-tools', installed: true }, { id: 'emulator', installed: true }, { id: 'system-image', installed: true }] }),
    post: () => ({ batch_id: 'b1', jobs: [{ id: 'j1', index: 4 }, { id: 'j2', index: 5 }] }),
    // members are watched before the batch is handed over: one may already have ended in this response
    onCreateBatch: (v) => { batches.push([v.batch_id, [...h.state.watch]]); } });
  h.forms.openCreate();
  const create = h.dialogs.at(-1);
  create.form.querySelector('#c-count').value = '2';
  create.options.onSubmit();
  await turn(); await turn(); await turn();
  assert.equal(h.requests.find((x) => x.method === 'POST' && x.path === '/api/instances').body.count, 2);
  assert.deepEqual(batches, [['b1', ['j1', 'j2']]]);
});

for (const terminal of ['done', 'failed']) {
  test(`a batch with ${terminal} members is told once, as a whole, on either side of the submit response`, async () => {
    const a = await harness();
    const member = (id, index) => ({ id, index, kind: 'create', batch_id: 'b1', state: 'running', batch_stage: 'queued' });
    const first = member('j1', 4), next = member('j2', 5);
    const result = { ...first, state: terminal, batch_stage: 'active', error: terminal === 'failed' ? { message: 'space' } : undefined };
    const f = await pageHarness({ running: false,
      get: () => ({ engine: 'next', components: ['platform-tools', 'emulator', 'system-image'].map(id => ({ id, installed: true })) }),
      post: () => { a.actions.onJob(result); return { batch_id: 'b1', jobs: [first, next] }; },
      onCreateBatch: a.actions.onCreateBatch, notifyJob: a.actions.notifyJob });
    // The form and the event handler use one store in the real page.
    f.state.jobs = a.state.jobs;
    f.state.watch = a.state.watch;
    f.forms.openCreate();
    const d = f.dialogs.at(-1);
    d.form.querySelector('#c-count').value = '2';
    d.options.onSubmit();
    await turn(); await turn(); await turn();
    // one member has ended: nothing is told yet (why one failed is in the status line meanwhile, notices.js)
    assert.equal(a.notices.length, 0);
    assert.equal(a.state.watch.has(first.id), false);
    assert.equal(a.state.watch.has(next.id), true);
    a.actions.onJob(result); // replayed after reconnect
    a.actions.onJob({ ...result, id: 'other', batch_id: 'b2' }); // submitted from a different window
    assert.equal(a.notices.length, 0);
    a.actions.onJob({ ...next, state: terminal, batch_stage: 'active' }); // normal event after the POST
    a.actions.onJob({ ...next, state: terminal, batch_stage: 'active' });
    assert.deepEqual(a.notices.map(x => [x.title, x.word || '']), [terminal === 'done' ? ['2 台均已新建', ''] : ['本批新建已结束', '已完成 0 台，失败 2 台']]);
    assert.equal(a.state.watch.size, 0);
  });
}

// The 数据盘加密 switch of the create form: only where the back end says the engine can leave /data plaintext, off by
// default (nothing is sent, the back end default is plaintext), on sends data_encryption 'encrypted'.
test('the new-instance dialog: data disk encryption switch is hidden when unsupported, off by default, and sends encrypted when on', async () => {
  const report = () => ({ engine: 'next', components: [
    { id: 'platform-tools', installed: true }, { id: 'emulator', installed: true }, { id: 'system-image', installed: true }] });
  const open = async (option) => {
    const h = await pageHarness({ running: false, get: report });
    h.state.list.engines = [{ kind: 'next', data_encryption_option: option }];
    h.forms.openCreate();
    return { h, create: h.dialogs.at(-1) };
  };
  const post = (h) => h.requests.find((x) => x.method === 'POST' && x.path === '/api/instances');

  let { h, create } = await open(undefined);
  assert.equal(create.form.querySelector('#c-encrypt'), null, 'hidden when the back end does not offer it');
  assert.doesNotMatch(create.options.body.textContent, /数据盘加密/);
  create.options.onSubmit();
  await turn(); await turn(); await turn();
  assert.equal(post(h).body.data_encryption, undefined);

  ({ h, create } = await open(true));
  const box = create.form.querySelector('#c-encrypt');
  assert.equal(box.checked, false, 'off by default');
  const text = create.options.body.textContent;
  assert.ok(text.includes('数据盘加密') && text.includes('关闭时 /data 以明文保存，可在电脑上直接读取和修复；建好后不能更改'), text);
  create.options.onSubmit();
  await turn(); await turn(); await turn();
  assert.equal(post(h).body.data_encryption, undefined, 'off sends nothing: the back end default');

  ({ h, create } = await open(true));
  create.form.querySelector('#c-encrypt').checked = true;
  create.options.onSubmit();
  await turn(); await turn(); await turn();
  assert.equal(post(h).body.data_encryption, 'encrypted');
});

// A running game import on its card: what is being done and how far, over the picture of an instance that goes on running.
const importJob = progress => ({ id: 'j20', index: 3, kind: 'import-game', state: 'running', created_at: '2026-12-14T10:00:00Z', progress });

test('a running import card shows what is done and how far, and the instance stays usable', async () => {
  const opened = [];
  const h = await pageHarness({ openViewer: i => opened.push(i) });
  const inst = { ...h.inst, status: 'online', running: true };
  for (const [progress, text, percent, fill] of [[{ step: 'copy', done: 500, total: 1000 }, '复制游戏数据', '50%', '50.0%'], [{ step: 'install', done: 999, total: 1000 }, '安装应用', '99%', '99.9%'],
    [{ step: 'estimate', done: 0, total: 1000 }, '准备导入', '', ''], [{ step: 'something new', done: 0, total: 1000 }, '正在导入游戏', '', '']]) {
    h.state.jobs.set('j20', importJob(progress));
    const c = h.makeCard(inst);
    assert.equal(c.el.dataset.st, 'on');
    assert.equal(c.word.textContent, '运行中');
    assert.equal(c.prog.hidden, false);
    assert.equal(c.progText.textContent, text);
    assert.equal(c.progPercent.textContent, percent, progress.step);
    assert.deepEqual(widths(c.steps), [fill]);
    assert.deepEqual(widths(c.bar), [fill], 'the list has the same bar');
    assert.deepEqual([c.power.textContent, off(c.power), off(c.show)], ['关机', null, null]);
    c.screen.dispatch('click');
    h.setView('list');
    h.patchCard(c, inst);
    assert.equal(c.cfg.textContent, '正在导入游戏', 'the list says it on the config line');
    h.setView('card');
  }
  assert.deepEqual(opened, [3, 3, 3, 3]);
});

test('a running import card shows the time left the server gives', async () => {
  const h = await pageHarness();
  for (const [remaining, text] of [[180, '剩余约 3 分钟'], [42, '剩余约 42 秒'], [undefined, '']]) {
    h.state.jobs.set('j20', importJob({ step: 'copy', message: '正在导入 example.game（5 / 10 MiB）', done: 500, total: 1000, remaining }));
    assert.equal(h.makeCard({ ...h.inst, status: 'online', running: true }).progLeft.textContent, text);
  }
});

test('an import card names the step and says how long it will take before anything is copied', async () => {
  const h = await pageHarness();
  for (const [progress, says] of [
    [{ step: 'precheck', done: 0, total: 1000 }, ['准备导入', '', '']],
    [{ step: 'estimate', done: 0, total: 1000, estimate: 300 }, ['准备导入', '约需 5 分钟', '']],
    [{ step: 'copy', done: 100, total: 1000, remaining: 120, estimate: 300 }, ['复制游戏数据', '剩余约 2 分钟', '10%']],
    [{ step: 'install', done: 900, total: 1000 }, ['安装应用', '', '90%']],
  ]) {
    h.state.jobs.set('j20', importJob(progress));
    const c = h.makeCard({ ...h.inst, status: 'online', running: true });
    assert.deepEqual([c.progText.textContent, c.progLeft.textContent, c.progPercent.textContent], says, progress.step);
  }
});

test('disk-reclaim card counts the whole job even during a nested boot, and never rounds up', async () => {
  const h = await pageHarness();
  const inst = { ...h.inst, status: 'starting', boot_progress: 920 };
  const j = { id: 'r1', index: 3, kind: 'disk-reclaim', state: 'running', created_at: '2026-12-14T10:00:00Z' };
  const show = (step, done) => {
    h.state.jobs.set(j.id, { ...j, progress: { step, done, total: 1000 } });
    return h.makeCard(inst);
  };
  // one segment per step: 35, 55 and 10 % of the job wide
  for (const [step, done, percent, text, fills] of [['reclaim_trim', 175, '17%', '回收空间', ['50.0%', '0.0%', '0.0%']],
    ['reclaim_compact', 475, '47%', '压缩存储文件', ['100.0%', '22.7%', '0.0%']], ['reclaim_restart', 999, '99%', '最后处理', ['100.0%', '100.0%', '99.0%']]]) {
    const c = show(step, done);
    assert.equal(c.el.dataset.st, 'busy');
    assert.equal(c.progPercent.textContent, percent, 'not the 92% of the boot inside it');
    assert.equal(c.progText.textContent, text);
    assert.deepEqual(widths(c.steps), fills);
    assert.deepEqual(widths(c.bar), fills);
    assert.equal(c.word.textContent, '正在处理 ' + percent);
    assert.equal(c.acts.power, 'cancel-job', 'it can be canceled');
    c.power.dispatch('click');
    assert.deepEqual(h.acted.pop(), ['cancelJob', 'r1']);
  }
  // before the first report nothing says how far it is: also not the boot's share
  const c = show('reclaim_boot', 0);
  assert.equal(c.progPercent.textContent, '');
  assert.match(c.steps.el.className, /\broam\b/);
});

test('create cards show only their own countdown and weighted bar, then hold where the step ends', async () => {
  const h = await pageHarness();
  let now = 10000;
  h.context.Date = class extends Date { static now() { return now; } };
  const progress = { step: 'launch', message: '模拟器已拉起（pid 34348）', done: 700, total: 1000,
    create_eta: { end_ms: 20500, total_ms: 20000 } };
  h.state.jobs.set('j3', { id: 'j3', index: 3, kind: 'create', state: 'running', progress });
  const a = h.makeCard({ ...h.inst, status: 'creating', engine: 'next' });
  const b = h.makeCard({ ...h.inst, index: 4, status: 'creating', creation_progress: 20,
    create_eta: { end_ms: 15000, total_ms: 10000 } });
  h.cardsMap().set(3, a);
  h.cardsMap().set(4, b);
  const says = c => [c.progText.textContent, c.progLeft.textContent, c.progPercent.textContent];
  assert.deepEqual(says(a), ['首次开机', '剩余约 11 秒', '70%'], 'the step in our words, not the message of the server');
  assert.deepEqual(widths(a.steps), ['100.0%', '91.7%', '0.0%', '0.0%']);
  assert.deepEqual(says(b), ['首次开机', '剩余约 5 秒', '50%']);
  assert.equal(h.lit(a), 0.7, 'the mountains are lit as far as the job is');
  now = 15000;
  h.tickCards();
  assert.deepEqual(says(a), ['首次开机', '剩余约 6 秒', '72%']);
  assert.deepEqual(says(b), ['完成并关机', '', '95%'], 'the clock ran out: no time left is made up');
  now = 30000;
  h.tickCards();
  assert.deepEqual(says(a), ['首次开机', '', '76%']);
  assert.deepEqual(widths(a.steps), ['100.0%', '100.0%', '0.0%', '0.0%']);
  assert.deepEqual(widths(a.bar), widths(a.steps), 'the list has the same bar');
  // the steps never go back, whatever the server names next
  progress.step = 'create';
  h.tickCards();
  assert.deepEqual(says(a), ['首次开机', '', '76%']);
});

test('the state in words counts with the bar of a creation between two reports', async () => {
  const h = await pageHarness();
  let now = 10000;
  h.context.Date = class extends Date { static now() { return now; } };
  const c = h.makeCard({ ...h.inst, status: 'creating', create_eta: { end_ms: 20000, total_ms: 20000 } });
  h.cardsMap().set(3, c);
  assert.equal(c.word.textContent, '正在新建 50%');
  now = 15000;
  h.tickCards();
  assert.equal(c.progPercent.textContent, '75%');
  assert.equal(c.word.textContent, '正在新建 75%');
});

test('failed create cleanup ignores the old instance countdown on both cards', async () => {
  const h = await pageHarness();
  let now = 10000;
  h.context.Date = class extends Date { static now() { return now; } };
  const progress = { step: 'create_stop', done: 320, total: 1000 };
  h.state.jobs.set('j3', { id: 'j3', index: 3, kind: 'create', state: 'running', progress });
  const card = h.makeCard({ ...h.inst, status: 'creating', create_eta: { end_ms: 15000, total_ms: 20000 } });
  h.cardsMap().set(3, card);
  const says = () => [card.progText.textContent, card.progLeft.textContent, card.progPercent.textContent];
  // the shutdown after a failure is not the last step of a good creation: the bar stays where the creation got to
  assert.deepEqual(says(), ['正在关机', '', '32%']);
  now = 30000;
  h.tickCards();
  assert.deepEqual(says(), ['正在关机', '', '32%']);
  assert.deepEqual(widths(card.steps), ['100.0%', '38.9%', '0.0%', '0.0%']);
  assert.deepEqual(widths(card.bar), widths(card.steps));
  progress.create_eta = { end_ms: 33000, total_ms: 20000 };
  h.tickCards();
  assert.deepEqual(says(), ['完成并关机', '剩余约 3 秒', '85%']);
});
