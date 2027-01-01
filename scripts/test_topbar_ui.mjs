// Run: node --experimental-vm-modules --test scripts/test_topbar_ui.mjs
// The top bar (ModAVD/ModAVD#381, changed by the maintainer on 12-02): 组件, 问题反馈 and 设置, each a page of the panel
// (test_pane_manager.mjs). No banner on the main page while the root cannot boot: the 组件 entry turns red and glows instead,
// and a refused 开机 opens 组件. Then what else has no file of its own: importing and starting games, desktop hosts, key maps.
// Runs the page's own modules, stubbing only their browser / HTTP neighbours (the small DOM of test_kernelsu_ui.mjs).
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import vm from 'node:vm';
import { zoomStub } from './zoom_stub.mjs';

const web = new URL('../internal/ui/web/', import.meta.url);
const base = new URL('js/', web);
// every look at it is a second later, so no click counts as the second one of a double click (cards.js SETTLE_MS)
const slowClock = () => { let at = 0; return { now: () => (at += 1000) }; };

const noop = () => {};
const turns = async (n = 6) => { for (let k = 0; k < n; k++) await new Promise(resolve => setImmediate(resolve)); };

class Element {
  constructor(tag) {
    this.tagName = tag.toUpperCase();
    this.childNodes = [];
    this.attrs = new Map();
    this.events = new Map();
    this.dataset = {};
    this.style = {};
    this.checked = false;
    this.disabled = false;
    this.hidden = false;
    this.value = '';
    this.className = '';
    this.title = '';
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
    for (const kid of kids.flat(Infinity)) {
      if (kid == null || kid === false || kid === '') continue;
      if (kid instanceof Element) kid.parentNode = this;
      this.childNodes.push(kid);
    }
  }
  prepend(...kids) {
    const rest = this.childNodes;
    this.childNodes = [];
    this.append(...kids);
    this.childNodes.push(...rest);
  }
  replaceChildren(...kids) { this.childNodes = []; this.append(...kids); }
  get firstChild() { return this.childNodes[0] || null; }
  get firstElementChild() { return this.childNodes.find(x => x instanceof Element) || null; }
  get childElementCount() { return this.childNodes.filter(x => x instanceof Element).length; }
  get textContent() { return this.childNodes.map(x => x instanceof Element ? x.textContent : String(x)).join(''); }
  set textContent(text) { this.childNodes = [String(text)]; }
  setAttribute(key, value) {
    this.attrs.set(key, String(value));
    if (['id', 'name', 'type', 'class', 'title'].includes(key)) this[key === 'class' ? 'className' : key] = String(value);
    if (key.startsWith('data-')) this.dataset[key.slice(5)] = String(value);
  }
  getAttribute(key) { return this.attrs.get(key) ?? null; }
  hasAttribute(key) { return this.attrs.has(key); }
  removeAttribute(key) { this.attrs.delete(key); }
  addEventListener(type, fn) { this.events.set(type, [...(this.events.get(type) || []), fn]); }
  dispatch(type) { return Promise.all((this.events.get(type) || []).map(fn => fn())); }
  closest() { return null; }
  focus() { this.focused = true; }
  scrollIntoView() {}
}
const all = root => root.childNodes.flatMap(x => x instanceof Element ? [x, ...all(x)] : []);

function h(tag, props, ...kids) {
  const el = new Element(tag);
  for (const [key, value] of Object.entries(props || {})) {
    if (key === 'checked') el.checked = !!value;
    else if (value == null || value === false) continue;
    else if (key === 'text') el.textContent = value;
    else if (key === 'hidden') el.hidden = value;
    else if (key.startsWith('on') && typeof value === 'function') el.addEventListener(key.slice(2), value);
    else el.setAttribute(key, value === true ? '' : value);
  }
  el.append(...kids);
  return el;
}
const keyed = (parent, map, items, key, create, fill) => {
  for (const it of items) {
    if (!map.has(key(it))) map.set(key(it), create(it));
    fill(map.get(key(it)), it);
  }
  parent.replaceChildren(...items.map(it => map.get(key(it)).el));
};
const dom = {
  h, keyed, icon: name => h('svg', { 'data-name': name }), btn: (cls, kids, fn, more) => h('button', { class: cls, onclick: fn, ...more }, kids),
  ibtn: (ic, text, fn) => h('button', { onclick: fn, 'aria-label': text }), add: noop, hydrateIcons: noop,
  attr: (el, key, value) => value == null || value === false ? el.removeAttribute(key) : el.setAttribute(key, value),
  hide: (el, off) => { el.hidden = !!off; },
  setText: (el, text) => { el.textContent = text == null ? '' : text; },
  showError: (el, e) => { el.textContent = e.message + (e.advice ? ' / ' + e.advice : ''); el.hidden = false; },
};
const dialogs = r => ({
  openDialog: o => {
    const ctl = { options: o, onClose: [], closed: false, isTop() { return !this.closed; }, close() { if (!this.closed) { this.closed = true; for (const fn of this.onClose) fn(); } } };
    r.dialogs.push(ctl);
    return ctl;
  },
  closeDialog: (ctl, then) => { ctl.close(); then(); },
  toast: t => r.toasts.push(t), toastError: e => r.errors.push(e), copyText: noop, openMenu: noop,
});

async function load(entry, stubs, context = {}) {
  const ctx = vm.createContext({ performance: slowClock(), requestAnimationFrame: fn => setImmediate(fn), setTimeout, clearTimeout, setInterval: noop, URLSearchParams, console,
    matchMedia: () => ({ matches: true }), ...context });
  const cache = new Map();
  const sources = new Map();
  async function get(name) {
    if (cache.has(name)) return cache.get(name);
    const values = stubs[name];
    const extra = name === 'cards.js' ? '\nexport { makeCard, updateCard, shoot, tick, cards };' : '';
    let text = '';
    if (!values) {
      if (!sources.has(name)) sources.set(name, readFile(new URL(name, base), 'utf8'));
      text = await sources.get(name);
      if (cache.has(name)) return cache.get(name);
    }
    const mod = values
      ? new vm.SyntheticModule(Object.keys(values), function() {
        for (const [k, v] of Object.entries(values)) this.setExport(k, v);
      }, { context: ctx })
      : new vm.SourceTextModule(text + extra, { context: ctx });
    cache.set(name, mod);
    return mod;
  }
  const mod = await get(entry);
  // linked once, from the entry: it takes its imports along, and nothing is instantiated before all of them are there
  await mod.link(specifier => get(specifier.replace(/^\.\//, '')));
  await mod.evaluate();
  const ns = name => cache.get(name)?.namespace;
  return { mod: mod.namespace, ns, S: ns('store.js')?.S };
}


const inst = (index, title, more = {}) => ({ index, name: 'mas_' + index, title, status: 'offline', ...more });
const job = (id, kind, index, state, more = {}) => ({ id, kind, index, state, created_at: '2026-12-02T10:0' + id.slice(1) + ':00+01:00', ...more });

// how a start with a game ended, and what the receipt says about it
const GAME_ENDS = [
  [{ window: 'timeout' }, '请在模拟器窗口中查看'],
  [{ window: 'unavailable' }, '请在模拟器窗口中查看'],
  [{ end: 'stopped', window: 'unavailable' }, '模拟器已退出'],
  [{ end: 'rebooted', window: 'unavailable' }, '安卓系统已重启'],
  [{ end: 'disconnected' }, '与实例的连接已断开'],
  [{ end: 'canceled' }, '已取消'],
];

test('game notices keep the end reason and window warnings', async () => {
  const notices = [], opened = [];
  const a = await load('actions.js', {
    'ui.js': { toast: item => notices.push(item), toastError: noop, copyText: noop, inDialog: () => false },
    'api.js': { api: {} },
    'panels.js': { openActivity: id => opened.push(['detail', id]), runCheck: noop },
    'zoom.js': zoomStub(i => opened.push(['view', i])),
  });
  a.S.list = { instances: [inst(3, '终末地')] };
  // what a start is told as, and where its one button leads
  const said = more => {
    a.mod.notifyJob(job('j2', 'start', 3, 'done', more));
    assert.equal(notices.length, 1);
    const { tone, title, text = '', acts } = notices.pop();
    assert.equal(acts.length, 1);
    acts[0].run();
    return { tone, title, text, leads: opened.pop() };
  };
  const app = { ok: true, package: 'com.example.game' };
  assert.deepEqual(said({ result: { game: { window: 'drawn' }, app, warnings: ['setup'] } }),
    { tone: 'warn', title: '「终末地」已开机', text: 'setup', leads: ['detail', 'j2'] });
  assert.deepEqual(said({ result: { game: { window: 'drawn' }, app, first_boot: true, total_seconds: 27 } }),
    { tone: 'ok', title: '「终末地」已打开游戏', text: '', leads: ['view', 3] });
  // the same warning in the task and in its result counts once
  assert.equal(said({ warnings: ['setup', 'network'], result: { game: { window: 'drawn' }, app, warnings: ['setup'] } }).text, 'setup\nnetwork');
  for (const [game, receipt] of GAME_ENDS) {
    const r = said({ warnings: ['setup', 'network'], result: { game, app: { ...app, ok: !game.end }, warnings: ['setup'] } });
    assert.equal(r.tone, 'warn');
    assert.equal(r.title, game.end ? '「终末地」的游戏已中断' : '「终末地」已打开应用，画面尚未显示');
    assert.equal(r.text, receipt);
    assert.deepEqual(r.leads, ['detail', 'j2']);
  }
});

test('only 组件 glows (one animation); 问题反馈 stays plain, what went wrong is in the status line; no dot, no count', async () => {
  const html = await text('index.html');
  // the maintainer on 12-02: 「不要数字和红点」: the red of the chip is the whole signal
  assert.doesNotMatch(html, /feedbackBadge|compBadge|actBadge|feedback-tools/);
  const css = await text('app.css');
  assert.doesNotMatch(css, /actBadge|feedback-tools/);
  assert.equal([...css.matchAll(/@keyframes [\w-]*alarm\b/g)].length, 1);
  assert.equal([...css.matchAll(/animation: [\w-]*alarm\b/g)].length, 1);
  assert.doesNotMatch(css, /is-blocked|is-failed|feedback-alarm/);
  const app = await text('js/app.js');
  assert.match(app, /renderComponentsChip\(\$\('compChip'\)\);/);
  assert.match(app, /feed: \{ chip: \$\('feedbackChip'\), open: \(byKey\) => openFeedback\(byKey\) \}/);
  assert.match(app, /function render\(\) \{[\s\S]*\n {2}status\.update\(\);\n/, 'every change of the state reaches the status line');
  assert.equal([...app.matchAll(/feedbackChip/gi)].length, 1, 'opening it is all the page does with it');
  assert.match(app, /mountStatusLine\(head, /);
});

// ---- cards.js: 开机 while the root cannot boot

async function cardPage(calls, starts, context = {}, more = {}) {
  return load('cards.js', {
    'api.js': { api: {} },
    'dom.js': dom,
    'land.js': { landscape: () => ({ el: h('svg'), light: noop }) },
    'format.js': { label: inst => inst.title || 'emu-' + inst.index, ownTitle: noop, stripInst: noop, pct: noop, cfgText: () => '', fmtMem: () => '', shortBytes: noop, diskUsage: noop, defaultName: noop, quoted: (_inst, i) => String(i), softwareSetting: noop },
    'actions.js': { start: i => starts.push(i), stop: noop, resumeCreate: noop },
    'ui.js': { openMenu: noop, toast: noop, openDialog: dialog => calls.push(dialog) },
    'delete.js': { openDelete: noop },
    'proxy.js': { markOf: noop },
    'zoom.js': zoomStub(),
    'panels.js': { openActivity: noop, runCheck: noop },
    ...more,
  }, {
    AbortController, AbortSignal,
    ...context,
    IntersectionObserver: class { observe() {} unobserve() {} },
    addEventListener: noop,
    document: { getElementById: () => new Element('input'), addEventListener: noop, visibilityState: 'visible', hasFocus: () => true, querySelector: () => null },
  });
}

test('a card while the root cannot boot says to go to 组件 and opens it, starting nothing', async () => {
  const calls = [];
  const starts = [];
  const m = await cardPage(calls, starts);
  // where a blocked boot leads is wired by app.js in the page; here it is what the test collects
  m.ns('bootgate.js').setBootGateOpeners({ openComponents: (...a) => calls.push(a), toast: noop });
  m.mod.initGrid(new Element('div'));
  m.S.check = { ready: false, items: [], components: [] };
  const card = m.mod.makeCard(3);
  m.mod.updateCard(card, { index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', initialized: true, adb_address: '' });
  const power = card.power;
  assert.ok(all(card.el).includes(power));
  // not 开机: the button names what it does, so it is not disabled; why is its hover text
  assert.equal(card.acts.power, 'gate');
  assert.equal(power.textContent, '查看帮助');
  assert.equal(power.getAttribute('aria-disabled'), null);
  assert.equal(power.getAttribute('title'), '暂时无法开机，请在「组件」中查看原因');
  await power.dispatch('click');
  assert.equal(calls.length, 1);
  await card.screen.dispatch('click');
  assert.equal(calls.length, 2, 'the picture leads there too');
  assert.deepEqual(starts, []);
  // components are missing: the button says what to do about it
  m.S.check = { ready: false, items: [], components: [], engine_checks: [{ kind: 'classic', ready: false, missing: ['platform-tools'] }] };
  m.mod.updateCard(card, { index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', initialized: true, adb_address: '' });
  assert.equal(power.textContent, '下载组件');
  await power.dispatch('click');
  assert.equal(calls.length, 3);
  assert.deepEqual(starts, []);
  // the root can boot again: 开机 starts it
  m.S.check = { ready: true, items: [], components: [] };
  m.mod.updateCard(card, { index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', initialized: true, adb_address: '' });
  assert.equal(card.acts.power, 'start');
  assert.equal(power.textContent, '开机');
  assert.equal(power.getAttribute('title'), null);
  await power.dispatch('click');
  assert.deepEqual(starts, [3]);
  assert.equal(calls.length, 3);
});

test('the bridge that has to be restored leads to its page from the screen and the power button, starting nothing', async () => {
  const calls = [], starts = [];
  const m = await cardPage([], starts, {}, { 'pane.js': { openPane: where => calls.push(where), togglePane: noop, paneAt: () => null } });
  m.mod.initGrid(new Element('div'));
  m.S.check = { ready: true, items: [], components: [] };
  const card = m.mod.makeCard(3);
  m.mod.updateCard(card, { index: 3, status: 'offline', initialized: true, bridge_recovery: true });
  assert.equal(card.power.textContent, '恢复并开机');
  await card.screen.dispatch('click');
  await card.power.dispatch('click');
  assert.deepEqual(calls.map(w => [w.id, w.page, w.field].join()), ['3,bridge,go', '3,bridge,go']);
  assert.deepEqual(starts, []);
});

test('an instance waiting for the bridge restore leads to 组件 as well while the root cannot boot', async () => {
  const calls = [], starts = [];
  const m = await cardPage(calls, starts);
  m.ns('bootgate.js').setBootGateOpeners({ openComponents: () => calls.push({ title: 'components' }), toast: noop });
  m.mod.initGrid(new Element('div'));
  m.S.check = { ready: false, items: [], components: [] };
  const card = m.mod.makeCard(3);
  m.mod.updateCard(card, { index: 3, status: 'offline', initialized: true, bridge_recovery: true });
  await card.screen.dispatch('click');
  await card.power.dispatch('click');
  assert.deepEqual(calls.map(d => d.title), ['components', 'components']);
  assert.deepEqual(starts, []);
});

const desktopHost = {
  start: noop, stop: noop, resumeCreate: noop, copy: noop, menu: () => [], activity: noop,
  openViewer: noop, frame: () => ({ status: 204 }),
};

test('desktop requires a complete adapter and owns boot checks', async () => {
  const starts = [];
  const m = await cardPage([], []);
  assert.throws(() => m.mod.initGrid(new Element('div'), { ...desktopHost, menu: null }), /menu/);
  m.mod.initGrid(new Element('div'), { ...desktopHost, start: i => starts.push(i) });
  m.S.check = { ready: false, items: [], components: [] };
  const card = m.mod.makeCard(3);
  const inst = { index: 3, initialized: true, status: 'offline' };
  m.mod.updateCard(card, inst);
  await card.screen.dispatch('click');
  await card.power.dispatch('click');
  assert.deepEqual(starts, [3, 3]);
  // the failed check is not the desktop's: the card is an ordinary one that is off
  assert.equal(card.word.textContent, '已关机');
  assert.equal(card.power.textContent, '开机');
});

test('desktop cards send actions to the adapter', async () => {
  const starts = [], actions = [];
  const m = await cardPage([], starts);
  m.mod.initGrid(new Element('div'), {
    ...desktopHost,
    start: i => actions.push(['start', i]),
    stop: i => actions.push(['stop', i]),
    openViewer: i => actions.push(['view', i]),
    menu: row => { actions.push(['menu', row.session]); return []; },
    copy: address => actions.push(['copy', address]),
  });
  m.S.check = { ready: true, items: [], components: [] };
  const card = m.mod.makeCard(3);
  const row = { index: 3, name: 'mas_3', initialized: true };
  m.mod.updateCard(card, { ...row, status: 'offline' });
  await card.screen.dispatch('click');
  await card.power.dispatch('click');
  m.mod.updateCard(card, { ...row, running: true, status: 'online', session: 7, adb_address: 'test-address' });
  await card.screen.dispatch('click');
  await card.show.dispatch('click');
  await card.more.dispatch('click');
  await card.adbTag.dispatch('click');
  await card.power.dispatch('click');
  assert.deepEqual(actions, [['start', 3], ['start', 3], ['view', 3], ['view', 3], ['menu', 7], ['copy', 'test-address'], ['stop', 3]]);
  assert.deepEqual(starts, []);
});

test('a pending desktop frame cannot occupy the new session, even when the id is reused', async () => {
  const pending = [];
  const m = await cardPage([], []);
  m.mod.initGrid(new Element('div'), {
    ...desktopHost,
    frame: (row, signal) => new Promise(resolve => pending.push({ signal, resolve })),
  });
  const card = m.mod.makeCard(3);
  const show = session => m.mod.updateCard(card, { index: 3, initialized: true, running: true, status: 'online', session });
  show(1);
  const first = m.mod.shoot(card);
  show(2);
  show(1);
  assert.equal(card.inflight, false);
  assert.equal(pending[0].signal.aborted, true);
  const second = m.mod.shoot(card);
  pending[0].resolve({ status: 409 });
  await first;
  assert.ok(card.inflight);
  assert.equal(card.hold, null);
  assert.equal(card.next, 0);
  card.gone();
  assert.equal(pending[1].signal.aborted, true);
  pending[1].resolve({ status: 503 });
  await second;
  assert.equal(card.inflight, false);
  assert.equal(card.fail, 0);
});

test('unresponsive native frame requests time out and back off', async () => {
  let timeout;
  const m = await cardPage([], [], {
    setTimeout: (fn, ms) => { assert.equal(ms, 8000); timeout = fn; return 1; },
  });
  m.mod.initGrid(new Element('div'), { ...desktopHost, frame: () => new Promise(() => {}) });
  const card = m.mod.makeCard(3);
  m.mod.updateCard(card, { index: 3, initialized: true, running: true, status: 'online', session: 42 });
  const pending = m.mod.shoot(card);
  timeout();
  await pending;
  assert.equal(card.inflight, false);
  assert.equal(card.fail, 1);
  assert.ok(card.next > Date.now());
});

test('a desktop 409 survives polling and a completed capture releases its timer and listener', async () => {
  let captures = 0, timers = 0, listeners = 0;
  class Capture extends AbortController {
    constructor() {
      super();
      const s = this.signal;
      const add = s.addEventListener.bind(s), remove = s.removeEventListener.bind(s);
      s.addEventListener = (...args) => { listeners++; add(...args); };
      s.removeEventListener = (...args) => { listeners--; remove(...args); };
    }
  }
  const m = await cardPage([], [], {
    AbortController: Capture, AbortSignal: {},
    setTimeout: () => ++timers, clearTimeout: () => timers--,
  });
  m.mod.initGrid(new Element('div'), { ...desktopHost, frameInterval: 0, frame: () => {
    captures++;
    return { status: 409 };
  } });
  const card = m.mod.makeCard(3);
  card.visible = true;
  m.mod.cards.set(3, card);
  const refresh = session => {
    const row = { index: 3, initialized: true, running: true, status: 'online', session };
    m.S.list = { instances: [row] };
    m.mod.updateCard(card, row);
    m.mod.tick();
  };
  refresh(7);
  await turns();
  assert.equal(card.next, card.last);
  refresh(7);
  await turns();
  assert.equal(captures, 1);
  refresh(8);
  await turns();
  assert.deepEqual([captures, timers, listeners], [2, 0, 0]);
});

test('late desktop frames cannot display, hold or delay the next session', async () => {
  const revoked = [];
  let frame, decode = noop;
  const m = await cardPage([], [], {
    URL: { createObjectURL: b => b, revokeObjectURL: url => revoked.push(url) },
    Image: class { async decode() { decode(); } },
  });
  m.mod.initGrid(new Element('div'), { ...desktopHost, frame: row => frame(row), frameInterval: 5000 });
  const card = m.mod.makeCard(3);
  card.el.isConnected = true;
  let session = 0;
  const restart = () => {
    const row = { index: 3, initialized: true, running: true, status: 'online', session: ++session };
    m.S.list = { instances: [row] };
    m.mod.updateCard(card, row);
  };
  const ready = () => {
    assert.equal(card.url, null);
    assert.equal(card.inflight, false);
    assert.equal(card.hold, null);
    assert.equal(card.fail, 0);
    assert.equal(card.last, 0);
    assert.equal(card.next, 0);
  };
  restart();
  const image = row => ({ ok: true, blob: async () => row.session });
  for (const reply of [image, () => ({ status: 409 }), () => ({ status: 503 }), async () => { throw Error('expired'); }]) {
    frame = reply;
    const pending = m.mod.shoot(card);
    restart();
    await pending;
    ready();
  }
  frame = row => ({ ok: true, blob: async () => { restart(); return row.session; } });
  await m.mod.shoot(card);
  ready();
  assert.deepEqual(revoked, []);
  // A session can change after a blob URL is allocated but before decode finishes.
  frame = image;
  const stale = session;
  decode = restart;
  await m.mod.shoot(card);
  ready();
  assert.deepEqual(revoked, [stale]);
  decode = noop;
  const current = session;
  frame = row => ({ ...image(row), headers: { get: () => 'live' } });
  await m.mod.shoot(card);
  assert.equal(card.frameID, 'live');
  assert.equal(card.url, current);
  assert.equal(card.next - card.last, 5000);
  restart();
  ready();
  assert.deepEqual(revoked, [stale, current]);
  assert.equal(card.frameID, null);
});

// ---- the page itself: index.html, app.js, app.css, dom.js

test('first card reads begin before app.js, are consumed once and leave errors retryable', async () => {
  const html = await readFile(new URL('index.html', web), 'utf8');
  assert.match(html, /<script type="module" src="\/js\/first-load\.js"><\/script>\s*<script type="module" src="\/js\/app\.js">/);
  const reads = [];
  const m = await load('first-load.js', {}, { FormData, fetch: async path => {
    reads.push(path);
    if (reads.length === 1) return new Response(null, { status: 401 });
    return Response.json(path === '/api/instances' ? { instances: [] } : { layout: { mode: 'list' } });
  } });
  await turns(); // both reads finish before their consumers load
  const { api } = m.ns('api.js');
  assert.deepEqual(reads, ['/api/instances', '/api/page-state']);
  assert.equal((await api.get('/api/page-state')).layout.mode, 'list');
  await assert.rejects(api.get('/api/instances'), e => e.status === 401);
  assert.equal(reads.length, 2);
  assert.deepEqual((await api.get('/api/instances')).instances, []);
  assert.equal(reads.length, 3);
});

test('only the initial list yields to an instance event during the request', async () => {
  let finish;
  const a = await load('actions.js', {
    'api.js': { api: { get: () => new Promise(resolve => { finish = resolve; }) } },
    'ui.js': { toast: noop, toastError: noop, copyText: noop, inDialog: () => false },
    'panels.js': { openActivity: noop, runCheck: noop },
    'zoom.js': zoomStub(noop),
  });
  const read = a.mod.loadInstances();
  const live = { instances: [inst(1, 'One', { status: 'online' })] };
  a.S.list = live;
  finish({ instances: [] });
  await read;
  assert.equal(a.S.list, live);

  const refresh = a.mod.loadInstances();
  a.S.list = { instances: [inst(1, 'One', { status: 'offline' })] };
  const removed = { instances: [] };
  finish(removed);
  await refresh;
  assert.equal(a.S.list, removed);
});

test('home shows only B and offers Cancel import while the archive job runs', async () => {
  const elements = new Map(), S = { list: null, info: null, pending: {}, conn: 'open', createBatches: new Map(), jobs: new Map(), watch: new Set() };
  const get = id => {
    if (!elements.has(id)) {
      const el = new Element('span');
      el.children = el.childNodes;
      elements.set(id, el);
    }
    return elements.get(id);
  };
  const mocks = keys => Object.fromEntries(keys.split(' ').map(k => [k, noop]));
  let render = noop, events, answerInfo;
  const canceled = [];
  const info = new Promise(resolve => { answerInfo = resolve; });
  const routes = [];
  const title = new Element('h1'), close = new Element('button');
  const { mod: { fillCopy } } = await load('dom.js', {});
  Object.assign(title.dataset, { copy: 'top.inst' });
  get('html').dataset.theme = 'dark'; // written by the back end
  Object.assign(close.dataset, { copyLabel: 'top.close' });
  await load('app.js', {
    'dom.js': { ...dom, fillCopy },
    'paint.js': mocks('paint'),
    'store.js': { S, lastJob: (i) => [...S.jobs.values()].find((j) => j.index === i && j.state === 'running'),
      instanceArchiveOffered: () => !!S.list?.instance_archive_supported, subscribe: fn => { render = fn; }, update: () => render(), newestFirst: noop },
    'ui.js': { initUI: noop, toast: noop, radioRow: (_row, pick) => pick },
    'statusline.js': { mountStatusLine: () => ({ update: noop }) }, 'notices.js': { isStale: () => false },
    'api.js': { api: { get: route => {
      routes.push(route);
      if (route === '/api/info') return info;
      if (route === '/api/jobs') return Promise.resolve({jobs: []});
      throw Error('unexpected network request ' + route);
    } }, connectEvents: callbacks => { events = callbacks; return {}; } },
    'cards.js': mocks('initGrid renderGrid act moreOf'), 'desk.js': { desk: {}, adopt: noop }, 'pagestate.js': { loadPageState: async () => {} }, 'apps.js': mocks('appsChanged'),
    'arrange.js': mocks('initArrange openLayout'), 'multi.js': mocks('initMulti updateMulti isPicking leavePicking batchButton'),
    'bootgate.js': mocks('bootGate bootGateFetch bootGateHint setBootGateOpeners'), 'classic-hint.js': mocks('maybeShowClassicHint'),
    'draft.js': mocks('draft'), 'draft-card.js': mocks('initDraft openDraft allOptions tend'), 'blank.js': { initBlank: () => noop }, 'delete.js': mocks('openDelete'), 'pages.js': { PAGES: {} }, 'pane.js': mocks('initPane openPane closePane updatePane paneAt'), 'phone.js': mocks('onPhone loadPhone phoneSupported refusePhone cutPhone answerFar'),
    'drop.js': mocks('initDrop'), 'panels.js': mocks('runCheck openFeedback openComponents openComponentFetch openActivity openManagerSettings renderComponentsChip'),
    'zoom.js': zoomStub(), 'update.js': mocks('loadUpdate onUpdate renderUpdatePill'),
    'theme.js': {normalTheme: v => v || 'system', syncTheme: async () => null},
    'actions.js': { ...mocks('setOnStartQueued loadInstances reloadComponents onJob readCreateBatches refreshCreateBatchReads cancelCreateBatch loadCreateBatch'),
      cancelJob: (id) => canceled.push(id) },
  }, { location: {search: ''}, window: {}, addEventListener: noop, setTimeout: noop,
    document: {getElementById: get, querySelector: get, querySelectorAll: (q) => (q === '[data-copy]' ? [title] : q === '[data-copy-label]' ? [close] : []), documentElement: get('html'), body: get('body')} });
  assert.equal(get('html').dataset.theme, 'dark', 'the theme the page came with stays');
  // the words of index.html
  assert.deepEqual([title.textContent, close.title, close.getAttribute('aria-label')], ['实例', '关闭', '关闭']);
  const label = get('ver'), shown = () => [label.hidden, label.textContent];
  const root = {version: '0.56.1', build_id: '0.55.0', next_version: '0.55.0'};
  events.instances({...root, instances: []});
  assert.equal(get('importInstanceBtn').hidden, true);
  events.instances({...root, instance_archive_supported: true, instances: []});
  assert.equal(get('importInstanceBtn').hidden, false);
  assert.equal(get('importInstanceBtn').disabled, false);
  S.pending[-1] = 'import-instance';
  render();
  assert.equal(get('importInstanceBtn').disabled, true);
  assert.equal(get('cancelImportBtn').hidden, true);
  delete S.pending[-1];
  const job = { id: 'j12', index: -1, kind: 'import-instance', state: 'running' };
  S.jobs.set(job.id, job);
  events.instances({...root, instances: []});
  assert.equal(get('cancelImportBtn').hidden, true);
  events.instances({...root, instance_archive_supported: true, instances: []});
  assert.equal(get('importInstanceBtn').hidden, true);
  assert.equal(get('cancelImportBtn').hidden, false);
  get('cancelImportBtn').onclick();
  assert.deepEqual(canceled, ['j12']);
  job.state = 'canceled';
  render();
  assert.equal(get('cancelImportBtn').hidden, true);
  assert.equal(get('importInstanceBtn').disabled, false);
  assert.equal(get('importInstanceBtn').hidden, false);
  S.jobs.set('other', { id: 'other', index: -1, kind: 'components', state: 'running' });
  render();
  assert.equal(get('cancelImportBtn').hidden, true);
  assert.equal(get('importInstanceBtn').disabled, true);
  S.jobs.clear();
  assert.deepEqual(shown(), [false, '0.56.1']);
  answerInfo({version: '1.0.0', root});
  await turns();
  assert.deepEqual(shown(), [false, '0.56.1']);
  S.info = {version: '1.0.0', root: {...root, version: ''}};
  render();
  assert.deepEqual(shown(), [true, '']);
  assert.deepEqual(routes, ['/api/info', '/api/jobs']);
});

const text = name => readFile(new URL(name, web), 'utf8');
// ic_fluent_puzzle_piece_20_regular.svg of microsoft/fluentui-system-icons (MIT), the path data unchanged
const FLUENT_PUZZLE_20_REGULAR = 'M11 3C10.3096 3 9.75 3.55964 9.75 4.25V5H6.5C6.22386 5 6 5.22386 6 5.5V8.75H5.25C4.55964 8.75 4 9.30964 4 10C4 10.6904 4.55964 11.25 5.25 11.25H6V14.5C6 14.7761 6.22386 15 6.5 15H9.75V15.75C9.75 16.4404 10.3096 17 11 17C11.6904 17 12.25 16.4404 12.25 15.75V15H15.5C15.7761 15 16 14.7761 16 14.5V12.25H15.25C14.0074 12.25 13 11.2426 13 10C13 8.75736 14.0074 7.75 15.25 7.75H16V5.5C16 5.22386 15.7761 5 15.5 5H12.25V4.25C12.25 3.55964 11.6904 3 11 3ZM8.76373 4C8.88809 2.87501 9.84186 2 11 2C12.1581 2 13.1119 2.87501 13.2363 4H15.5C16.3284 4 17 4.67157 17 5.5V8.75H15.25C14.5596 8.75 14 9.30964 14 10C14 10.6904 14.5596 11.25 15.25 11.25H17V14.5C17 15.3284 16.3284 16 15.5 16H13.2363C13.1119 17.125 12.1581 18 11 18C9.84186 18 8.88809 17.125 8.76373 16H6.5C5.67157 16 5 15.3284 5 14.5V12.2363C3.87501 12.1119 3 11.1581 3 10C3 8.84186 3.87501 7.88809 5 7.76373V5.5C5 4.67157 5.67157 4 6.5 4H8.76373Z';

test('the top bar has 手机访问, 组件, 问题反馈 and 设置 in that order; no banner on the main page', async () => {
  const html = await text('index.html');
  const top = html.slice(html.indexOf('<header'), html.indexOf('</header>'));
  // index.html has no words: data-copy names the text in copy.js, app.js writes it
  const { mod: { T } } = await load('copy.js', {});
  const words = path => path.split('.').reduce((o, k) => o?.[k], T);
  const entries = [...top.matchAll(/<button class="tc" id="(\w+)"[^>]*>\s*<span data-icon="(\w+)"><\/span><span class="lbl" data-copy="([\w.]+)"><\/span>\s*<\/button>/g)];
  assert.deepEqual(entries.map(x => [x[1], x[2], words(x[3])]), [['phoneChip', 'phone', '手机访问'], ['compChip', 'puzzle', '组件'], ['feedbackChip', 'feedback', '问题反馈'], ['updChip', 'gear', '设置']]);
  assert.equal([...top.matchAll(/class="tc"/g)].length, 4);
  assert.match(top, /id="phoneChip"[^>]* hidden>/, 'only shown once the back end says that this system can do it');
  const paths = [...html.matchAll(/data-copy(?:-label)?="([^"]+)"/g)].map(x => x[1]);
  assert.ok(paths.length > entries.length);
  for (const path of paths) assert.ok(typeof words(path) === 'string' && words(path), path);
  assert.doesNotMatch(html, /id="banner"|checkBadge/);
  const app = await text('js/app.js');
  assert.doesNotMatch(app, /renderBanner|checkBadge/);
  assert.match(app, /fillCopy\(document, T\);/);
  assert.match(app, /comp: \{ chip: \$\('compChip'\), open: \(byKey\) => openComponents\('', byKey\) \}/);
  // deep links: the old ?open=check opens 组件 too
  assert.match(app, /components: \(\) => openComponents\(\), check: \(\) => openComponents\(\)/);
  assert.match(app, /feedback: \(\) => openFeedback\(\)/);
  assert.match(app, /phone: \(\) => phoneRead\.then\(\(\) => phoneSupported\(\) && openPane\(\{ kind: 'phone' \}\)\)/, 'only once it is known that this system can do it');
  const panels = await text('js/panels.js');
  assert.doesNotMatch(panels, /renderBanner|bannerCheck/);
});

test('可更新 next to the version shows only while there is a newer release, names it and opens 设置 at the update', async () => {
  const html = await text('index.html');
  assert.match(html, /id="ver" hidden><\/span>\s*<button class="upd-pill" id="updPill"[^>]* hidden data-copy="top\.update"><\/button>/);
  const app = await text('js/app.js');
  assert.match(app, /renderUpdatePill\(\$\('updPill'\)\);/);
  assert.match(app, /\$\('updPill'\)\.onclick = \(\) => openManagerSettings\('update'\);/);
  const m = await load('update.js', { 'api.js': { api: {} }, 'diagnostics.js': { activeJob: noop, latestJob: noop, startJob: noop } });
  const pill = new Element('button');
  m.mod.renderUpdatePill(pill);
  assert.equal(pill.hidden, true);
  m.S.update = { update_available: true, latest_version: 'v9.9.9' };
  m.mod.renderUpdatePill(pill);
  assert.equal(pill.hidden, false);
  assert.equal(pill.title, '有新版本 ModAVD 9.9.9');
  m.S.update = { update_available: false, latest_version: 'v9.9.9' };
  m.mod.renderUpdatePill(pill);
  assert.equal(pill.hidden, true);
});

test('the chip glows about once a second, and only stays red under reduced motion', async () => {
  const css = await text('app.css');
  // the ring of box-shadow is there without the animation too: it is what stays under reduced motion
  assert.match(css, /\n\.tc\.is-alarm \{[^}]*color: var\(--alarm\); box-shadow: inset [^;]*var\(--alarm\);[^}]*animation: alarm 1\.1s ease-in-out infinite;/);
  assert.match(css, /\n\.tc\.is-alarm:hover \{[^}]*color: var\(--alarm\);/);
  // the icon takes the colour of the entry: no rule gives it one of its own
  assert.doesNotMatch(css, /\.tc[^{},]*\.ic \{[^}]*color:/);
  assert.match(css, /@keyframes alarm \{ 50% \{ box-shadow:/);
  const reduced = css.slice(css.indexOf('@media (prefers-reduced-motion: reduce)'));
  assert.match(reduced.slice(0, reduced.indexOf('\n}\n')), /\.tc\.is-alarm \{ animation: none !important;/);
  assert.doesNotMatch(css, /#banner|\.banner \{|\.banner-actions/);
});

test('the icons: a puzzle piece for 组件, a speech bubble with an exclamation mark for 问题反馈', async () => {
  const js = await text('js/dom.js');
  // 组件 is the Extensions puzzle piece of the Edge toolbar: Fluent UI System Icons, Puzzle Piece 20 Regular (MIT), filled
  // and scaled from its 20x20 canvas to the 24x24 one; its credit is in NOTICE
  assert.match(js, /\n {2}puzzle: '<path fill="currentColor" stroke="none" transform="scale\(1\.2\)" d="M11 3C10\.3096 3 9\.75 3\.55964 /);
  assert.match(js, /Fluent UI System Icons "Puzzle Piece 20 Regular" \(MIT, Copyright \(c\) Microsoft Corporation; see NOTICE\)/);
  const d = js.match(/\n {2}puzzle: '<path [^']*? d="([^"]+)"/)[1];
  assert.equal(d, FLUENT_PUZZLE_20_REGULAR);
  assert.match(await readFile(new URL('../NOTICE', import.meta.url), 'utf8'), /internal\/ui\/web\/js\/dom\.js[^]*Puzzle Piece[^]*Copyright \(c\) Microsoft Corporation\./);
  assert.match(js, /\n {2}feedback: '<path d="M6 4\.25h12[^']*"\/><path d="M12 7\.6v3\.5M12 13\.35h\.01"\/>'/);
});

// ---- keymap.js: offline profile drafts and revision conflicts

test('a guarded dialog keeps Escape cancelable and releases the toast host on native close', async () => {
  const body = h('body'), host = h('div');
  // Track where the browser moves the single toast host when a modal opens or closes.
  function append(node) {
    if (node === host) host.parentNode = this;
  }
  body.append = append;
  Object.defineProperty(host, 'children', { get: () => host.childNodes });
  const told = []; // what the status line gets instead
  const { mod } = await load('ui.js', {
    'notices.js': { tell: item => told.push(item) },
    'dom.js': { ...dom, h(tag, props, ...kids) {
      const el = h(tag, props, ...kids);
      if (tag === 'dialog') Object.assign(el, { append, showModal: noop, remove: noop });
      return el;
    } },
    'i18n.js': { t: text => text, cap: text => text },
  }, { document: { body, getElementById: () => host }, setTimeout: noop, clearTimeout: noop });
  mod.initUI();
  let finish, prompts = 0, closed = 0;
  const dlg = mod.openDialog({ title: 'Draft', beforeClose: () => {
    prompts++;
    return new Promise(resolve => { finish = resolve; });
  } });
  dlg.onClose.push(() => closed++);
  const escape = () => {
    const e = { key: 'Escape', preventDefault() { this.defaultPrevented = true; } };
    for (const handle of dlg.el.events.get('keydown')) handle(e);
    assert.equal(e.defaultPrevented, true);
  };
  for (let i = 1; i <= 3; i++) {
    escape();
    escape();
    assert.equal(prompts, i);
    finish(false);
    await turns(1);
    assert.ok(dlg.isTop());
    assert.equal(host.parentNode, dlg.el);
  }
  // the page behind the dialog is inert: what is said now is said inside it
  assert.equal(mod.inDialog(), true);
  mod.toast({ title: 'Inside' });
  assert.deepEqual(host.childNodes.map(x => all(x).find(y => y.className === 'toast-title').textContent), ['Inside']);
  assert.equal(told.length, 0);
  await dlg.el.dispatch('close');
  assert.equal(closed, 1);
  assert.equal(dlg.isTop(), false);
  assert.equal(host.parentNode, body);
  // no dialog any more: the status line has it
  assert.equal(mod.inDialog(), false);
  mod.toast({ title: 'Outside', text: 'Why', advice: 'What to do' });
  assert.deepEqual(told.map(x => [x.title, x.text]), [['Outside', 'Why\nWhat to do']]);
  assert.equal(host.childNodes.length, 1);
});

test('key capture takes the physical code and modifiers at press and commits only on its own release', async () => {
  const { mod } = await load('keymap-bindings.js', {
    'dom.js': dom, 'ui.js': { openDialog: noop }, 'i18n.js': { t: s => s },
  });
  const select = { value: 'KeyA' };
  const mods = ['Control', 'Shift', 'Alt'].map(value => ({ value }));
  const error = {};
  const { record } = mod.captureKey(select, mods, error);
  const event = (code, keys = []) => ({ code, getModifierState: m => keys.includes(m), preventDefault: noop, stopPropagation: noop });
  await record.dispatch('click');
  record.onkeydown({ ...event('KeyG', ['Control', 'Shift']), key: 'g' });
  record.onkeydown({ ...event('KeyH'), repeat: true });
  record.onkeyup(event('ShiftLeft'));
  assert.equal(select.value, 'KeyA');
  record.onkeyup(event('KeyG'));
  assert.equal(select.value, 'KeyG');
  assert.deepEqual(mods.map(m => m.checked), [true, true, false]);
  await record.dispatch('click');
  for (const rejected of [event('Escape', ['Control']), event('Tab', ['Alt']), event('KeyZ', ['AltGraph']),
    { ...event('KeyX'), isComposing: true }, { ...event('KeyE'), metaKey: true }, event('Numpad10'), event('F4', ['Alt']), event('F11')]) {
    record.onkeydown(rejected);
    record.onkeyup(rejected);
    assert.equal(select.value, 'KeyG');
  }
  record.onkeydown(event('Escape'));
  record.onblur();
  record.onkeyup(event('Escape'));
  assert.equal(select.value, 'KeyG');
  await record.dispatch('click');
  record.onkeydown(event('Escape'));
  record.onkeyup(event('Escape'));
  assert.equal(select.value, 'Escape');
  assert.ok(mods.every(m => !m.checked));
  await record.dispatch('click');
  record.onkeydown(event('Numpad1'));
  record.onkeyup(event('Digit1'));
  assert.equal(select.value, 'Escape');
  record.onkeyup(event('Numpad1'));
  assert.equal(select.value, 'Numpad1');
});

test('the native macro preview uses independent fingers and exact release boundaries', async () => {
  const { mod } = await load('keymap-macro-steps.js', { 'dom.js': dom, 'i18n.js': { t: s => s } });
  const fixture = JSON.parse(await readFile(new URL('../internal/keymap/testdata/two-fingers.modavd-macro.json', import.meta.url)));
  const steps = fixture.macros[0].onPress;
  const at = ms => [...mod.contactsAt(steps, ms).keys()];
  assert.deepEqual(at(0), [0]);
  assert.deepEqual(at(39), [0]);
  assert.deepEqual(at(40), [0, 1]);
  assert.deepEqual(at(119), [0, 1]);
  assert.deepEqual(at(120), [0]);
  assert.deepEqual(at(160), []);
  const swipe = mod.newStep('swipe');
  const spans = input => JSON.parse(JSON.stringify(mod.contactSpans(input)));
  assert.deepEqual(spans(steps), [[0, [[0, 160]]], [1, [[40, 120]]]]);
  assert.deepEqual(spans([...steps.slice(0, 4), { op: 'releaseMacroTouches' }, swipe]),
    [[0, [[0, 120], [120, 220]]], [1, [[40, 120]]]]);
  assert.deepEqual(spans([mod.newStep('wait')]), []);
  assert.deepEqual(JSON.parse(JSON.stringify(mod.contactSpans(steps.slice(0, 3), true))),
    [[0, [[0, null]]], [1, [[40, null]]]]);
  assert.deepEqual(JSON.parse(JSON.stringify(mod.contactSpans([steps[0]], true))), [[0, [[0, null]]]]);
  assert.equal(mod.contactsAt([swipe], 50).get(0)[0], 0.5);
  assert.equal(mod.contactsAt([swipe], 100).size, 0);
  assert.equal(mod.contactsAt([mod.newStep('tap')], 39).size, 1);
  assert.equal(mod.contactsAt([mod.newStep('tap')], 40).size, 0);
  assert.equal(mod.contactsAt([...steps.slice(0, 4), { op: 'releaseMacroTouches' }], 120).size, 0);
});

test('the instruction view round trips native data and identifies bad lines without skipping them', async () => {
  const { mod } = await load('keymap-macro-commands.js', {
    'dom.js': dom, 'api.js': { api: {} }, 'ui.js': { openDialog: noop }, 'i18n.js': { t: s => s },
  });
  const fixture = JSON.parse(await readFile(new URL('../internal/keymap/testdata/two-fingers.modavd-macro.json', import.meta.url)));
  const steps = [...fixture.macros[0].onPress,
    { op: 'systemKey', key: 'HOME' }, { op: 'systemKey', key: 'BACK' },
    { op: 'tap', slot: 7, point: [0, 1e-8], durationMs: 40 },
    { op: 'hold', slot: 2, point: [0.5, 1], durationMs: 10000 },
    { op: 'swipe', slot: 3, from: [0.1, 0.2], to: [0.8, 0.7], durationMs: 1 },
    { op: 'touchDown', slot: 0, point: [0, 0] }, { op: 'wait', durationMs: 25 },
    { op: 'touchMove', slot: 0, point: [0.5, 1] }, { op: 'releaseMacroTouches' }];
  const text = mod.commandsFor(steps);
  assert.deepEqual(JSON.parse(JSON.stringify(mod.parseCommands(text).steps)), steps);
  assert.deepEqual([...mod.parseCommands('\n  tap 0 .3 .25 20\n\n wait 10').lines], [2, 4]);
  for (const bad of ['wait 0', 'wait 1.1', 'tap 0 1.1 1 40', 'touchDown 8 0 0', 'tap -1 .5 .5 5',
    'touchUp 0 1', 'swipe 0 0 0 1 1', 'wait Infinity', 'systemKey ESCAPE', 'systemKey HOME extra', 'systemKey', 'hold 0 0 0 10001', 'loop', 'constructor 1']) {
    assert.throws(() => mod.parseCommands('wait 10\n\n' + bad), e => e.line === 3);
  }
  assert.throws(() => mod.parseCommands('wait 1\n'.repeat(257)), e => e.line === 257);
});

test('extracting a tap sequence creates an independent, unbound macro without moving its source point', async () => {
  const { mod } = await load('keymap-macros.js', {
    'dom.js': dom, 'api.js': { api: {} }, 'ui.js': { openDialog: noop }, 'i18n.js': { t: s => s },
  });
  const profile = { name: '原'.repeat(128), viewport: { displayId: 0, width: 1280, height: 720, rotation: 0 } };
  const binding = { trigger: { type: 'button', code: 'KeyR', modifiers: ['Shift'] },
    action: { type: 'sequence', steps: [{ type: 'tap', point: [0.25, 0.5], durationMs: 40 },
      { type: 'wait', durationMs: 120 }, { type: 'tap', point: [0.75, 0.5], durationMs: 60 }] } };
  const m = mod.sequenceMacro(profile, binding);
  assert.ok([...m.name].length <= 128 && m.name.endsWith(' · Shift + R'));
  assert.equal(m.trigger, undefined);
  assert.deepEqual([...m.onPress].map(s => [s.op, s.slot, s.durationMs]),
    [['tap', 0, 40], ['wait', undefined, 120], ['tap', 0, 60]]);
  m.onPress[0].point[0] = 1;
  assert.equal(binding.action.steps[0].point[0], 0.25);
});

test('macro run settings preserve the pending profile, key and modifiers', async () => {
  const r = { dialogs: [] };
  const viewport = { displayId: 0, width: 1280, height: 720, rotation: 0 };
  const tap = () => ({ op: 'tap', slot: 0, point: [0.5, 0.5], durationMs: 40 });
  const saved = { schemaVersion: 2, profiles: [{ id: 'p', name: '战斗', viewport, bindings: [] }],
    macros: [{ id: 'm', name: '连招', mode: 'once', reentry: 'ignore', viewport, onPress: [tap()] }] };
  const { mod } = await load('keymap-macros.js', {
    'dom.js': dom, 'api.js': { api: {} }, 'ui.js': dialogs(r), 'i18n.js': { t: s => s },
    'keymap-macro-steps.js': { newStep: tap, stepEditor() {
      const actions = h('div');
      return { controls: actions, actions, draw: noop, stop: noop };
    } },
  }, { structuredClone, crypto: { randomUUID: () => 'new' } });
  let committed;
  mod.openMacroLibrary({ saved, writable: true, releaseWritable: true, controlsWritable: true,
    save: async d => { committed = d; return true; } });
  const { body, actions } = r.dialogs[0].options;
  all(body).find(el => el.tagName === 'FIELDSET').querySelectorAll = () => [];
  const field = label => all(body).find(el => el.getAttribute('aria-label') === label);
  const button = text => all(body).find(el => el.tagName === 'BUTTON' && el.textContent === text);
  field('绑定到方案').value = 'p';
  field('触发键').value = 'KeyG';
  const ctrl = all(body).find(el => el.type === 'checkbox');
  ctrl.value = 'Control';
  ctrl.checked = true;
  for (const [label, value] of [['运行方式', 'holdLoop'], ['停止条件', 'duration'], ['运行方式', 'once'],
    ['运行中重按', 'restart'], ['运行中重按', 'ignore']]) {
    const select = field(label);
    select.value = value;
    select.onchange();
    assert.equal(field(label), select, 'keep the focused control mounted');
    assert.equal(field('绑定到方案').value, 'p');
    assert.equal(field('触发键').value, 'KeyG');
  }
  await button('绑定').dispatch('click');
  assert.equal(button('删除宏').disabled, true);
  await actions.ok.dispatch('click');
  assert.equal(committed.profiles.length, 1);
  const trigger = committed.profiles[0].bindings[0].trigger;
  assert.deepEqual([trigger.code, ...trigger.modifiers], ['KeyG', 'Control']);
});

test('backup recovery previews the selected revision as an unbound draft until save', async () => {
  const r = { dialogs: [], errors: [], toasts: [] };
  const src = JSON.parse(await readFile(new URL('../internal/keymap/testdata/two-fingers.modavd-macro.json', import.meta.url)));
  const path = '/api/instances/1/keymap';
  const saved = { schemaVersion: 1, revision: 14, profiles: [], enabled: false, activeProfileId: '' };
  const calls = [];
  let committed;
  const { mod } = await load('keymap-macros.js', {
    'api.js': { api: { get: async url => {
      calls.push(url);
      return url.endsWith('/macro-backups') ? [13, 6] : structuredClone(src);
    } } },
    'dom.js': dom, 'ui.js': dialogs(r),
    'keymap-macro-steps.js': { newStep: noop, stepEditor: () => ({ actions: h('div'), draw: noop, stop: noop }) },
    'keymap-bindings.js': { usesExtendedKeys: () => false, usesWheelAim: () => false, isWheel: () => false, keys: () => [], keyLabel: noop, macroSummary: noop, captureKey: () => h('div'), reservedShortcut: noop, takenBy: noop, macroTrigger: noop, needsMacroControls: () => false },
    'keymap-macro-commands.js': { editCommands: noop },
    'i18n.js': { t: (s, vars) => s.replace(/\{(\w+)\}/g, (_, k) => vars[k]) },
  }, { structuredClone, crypto: { randomUUID: () => 'fresh' } });
  mod.openMacroLibrary({ path, saved, writable: true, releaseWritable: true,
    save: async doc => { committed = doc; return true; } });
  const { body, actions } = r.dialogs[0].options;
  all(body).find(el => el.tagName === 'FIELDSET').querySelectorAll = () => [];
  const recover = all(body).find(el => el.textContent === '从备份取回');
  for (const accept of [false, true]) {
    const pending = recover.dispatch('click');
    await turns();
    const chooser = r.dialogs.at(-1);
    const select = all(chooser.options.body).find(el => el.tagName === 'SELECT');
    assert.match(select.textContent, /版本 13.*版本 6/);
    select.value = '6';
    if (accept) await chooser.options.actions.ok.dispatch('click');
    else chooser.close();
    await pending;
    assert.equal(actions.ok.disabled, !accept);
    assert.equal(committed, undefined);
  }
  assert.deepEqual(calls, [path + '/macro-backups', path + '/macro-backups', path + '/macro-backups/6']);
  assert.match(body.textContent, /已提取 1 个宏到草稿/);
  await actions.ok.dispatch('click');
  assert.equal(saved.macros, undefined);
  assert.equal(committed.schemaVersion, 2);
  assert.equal(committed.revision, 14);
  assert.equal(committed.macros[0].id, 'fresh');
  assert.deepEqual(committed.macros[0].onPress, src.macros[0].onPress);
  assert.equal(committed.profiles.length, 0);
});

test('vendor keymap previews an LD reference and confirms partial import', async () => {
  const requests = [];
  const r = { dialogs: [], errors: [], toasts: [] };
  const en = JSON.parse(await readFile(new URL('../internal/i18n/locales/en/web.json', import.meta.url), 'utf8'));
  let language = 'zh';
  let imported;
  let mumuCandidate;
  const { mod } = await load('keymap-vendor.js', {
    'api.js': { api: { post: async (route, body) => {
      requests.push([route, body]);
      const params = new URLSearchParams(route.split('?')[1]);
      const permitted = params.get('keyboardLayout') === 'us-qwerty';
      if (route.startsWith('/api/instances/7/keymap/vendor-preview?')) {
        if (params.get('vendor') === 'mumu') {
          return { candidate: mumuCandidate, rows: [
            { row: 1, kind: 'Click', key: 'KeyA', supported: !!mumuCandidate, reason: 'unverified_behavior' },
          ] };
        }
        return { source: 'ldplayer', family: 'ldplayer-keyboard-mappings-json', partial: true,
          viewport: { width: 1280, height: 720, rotation: 0 },
          candidate: permitted ? { profiles: [{ bindings: [
            { action: { type: 'hold', point: [0.5, 0.0282] } },
            { action: { type: 'ldPlayerJoystick', center: [0.2, 0.7] } },
          ] }] } : undefined,
          candidateHash: permitted ? 'candidate-hash' : undefined,
          rows: [
            { row: 1, kind: 'ClassKeyboardCurve', key: 'Digit1', supported: permitted, reason: 'keyboard_layout_required' },
            { row: 2, kind: 'ClassKeyboardDisc', keys: ['KeyW', 'KeyS', 'KeyA', 'KeyD'], supported: permitted, reason: 'keyboard_layout_required' },
            { row: 3, kind: 'ClassKeyboardDisc', keys: ['KeyQ', 'KeyE', 'KeyZ', 'KeyC'], supported: false, reason: 'invalid_geometry' },
            { row: 4, kind: 'ClassKeyboardMacros', key: 'Space', supported: false, reason: 'unsupported_action',
              features: ['key_reference', 'key_release', 'multi_touch', 'unknown_feature'],
              references: [{ key: 'BracketLeft', row: 3 }, { key: 'Digit0' }],
              macroBasis: { width: 1024, height: 768, rotation: 0 },
              macroTimeline: [
                { line: 2, phase: 'down', offsetMs: 0, op: 'press-N', slot: 3, from: [0, 80] },
                { line: 4, phase: 'up', offsetMs: 0, op: 'key-up', key: 'BracketLeft', targetRow: 3 },
                { line: 5, phase: 'up', offsetMs: 0, op: 'wait', waitMs: 24 },
                { line: 6, phase: 'up', offsetMs: 24, op: 'touch', from: [12, 13], to: [15, 16], touchTimeMs: 50 },
              ],
              diagnostics: [{ line: 2, code: 'unverified_aspect_ratio' }, { line: 5, code: 'missing_target' },
                { line: 9, code: 'future_diagnostic' }] },
            { row: 5, kind: 'ClassKeyboardPoint', key: 'KeyD', supported: permitted, features: ['fixed_point'] },
            { row: 6, kind: 'ClassKeyboardMacros', key: 'KeyR', supported: false, reason: 'incompatible_retrigger', features: ['tap_sequence'] },
            { row: 7, kind: 'UnknownVendorAction', key: 'MouseBack', supported: false },
            { row: 8, kind: 'ClassKeyboardMacros', key: 'KeyF', supported: false, reason: 'incompatible_shared_touch',
              references: [{ key: 'Digit1', row: 1 }], diagnostics: [{ line: 3, code: 'incompatible_shared_touch' }] },
            { row: 9, kind: 'ClassKeyboardMacros', key: 'KeyG', supported: false, reason: 'incompatible_shared_touch' },
            { row: 10, kind: 'ClassKeyboardMacros', key: 'KeyH', supported: false, reason: 'unverified_behavior',
              macroBasis: { width: 640, height: 480, rotation: 0 }, sourcePoint: [0, 719],
              diagnostics: [{ line: 2, code: 'unmapped_tap_retrigger' }] },
            { row: 11, kind: 'ClassKeyboardMacros', key: 'KeyJ', supported: false, reason: 'unverified_behavior',
              macroBasis: { width: 1280, height: 720, rotation: 0 }, sourcePoint: [300, 240],
              macroTimeline: [{ line: 4, phase: 'down', offsetMs: 0, op: 'touch', from: [300, 240], touchTimeMs: 40 }],
              diagnostics: [{ line: 4, code: 'unmapped_touch_time' }] },
            { row: 12, kind: 'ClassKeyboardMacros', key: 'KeyP', supported: false, reason: 'runtime_capability_required' },
            { row: 13, kind: 'ClassKeyboardCurve', key: 'Digit0', supported: false, reason: 'incompatible_key_cancel' },
            ...[[12.5, 31], [8], [1, 2, 3], [1280, 720], '1,2'].map((sourcePoint, i) =>
              ({ row: 14 + i, kind: 'ClassKeyboardMacros', supported: false, reason: 'unverified_behavior', sourcePoint })),
          ] };
      }
      return { revision: 12 };
    } } },
    'dom.js': { ...dom, h(tag, props, ...kids) {
      const el = h(tag, props, ...kids);
      if (tag === 'select') el.value = el.firstChild?.getAttribute('value') ?? '';
      return el;
    } },
    'i18n.js': { t: (text, vars) => (language === 'en' ? en[text] ?? text : text)
      .replace(/\{(\w+)\}/g, (token, name) => vars?.[name] ?? token), enumComma: () => '、' },
    'ui.js': dialogs(r),
  }, { Blob });
  mod.openVendorKeymapImport('/api/instances/7/keymap', 11, doc => { imported = doc; });
  const dialog = r.dialogs[0];
  const controls = all(dialog.options.body);
  const inputs = type => controls.filter(el => el.type === type);
  const [vendor, , , , , rotation] = controls.filter(el => el.tagName === 'SELECT');
  const { left: preview, ok: apply } = dialog.options.actions;
  assert.equal(vendor.value, 'ldplayer');
  assert.equal(rotation.value, '0');
  assert.deepEqual(rotation.childNodes.map(el => el.textContent), ['0°']);
  assert.equal(vendor.childNodes[1].textContent, 'MuMu（仅预览）');
  const file = inputs('file')[0];
  vendor.value = 'mumu';
  await vendor.dispatch('change');
  assert.equal(apply.hidden, true);
  assert.deepEqual(rotation.childNodes.map(el => el.textContent), ['选择方向', '0°', '90°', '180°', '270°']);
  rotation.value = '90';
  const [width, height] = inputs('number');
  const display = controls.find(el => el.tagName === 'DIV' && all(el).includes(width) && all(el).includes(rotation) && !all(el).includes(vendor));
  assert.equal(display.hidden, false);
  width.value = '1280';
  height.value = '720';
  for (const input of [width, height]) input.validity = { valid: true };
  file.files = [Object.assign(new Blob(['fixture']), { name: 'mumu.json' })];
  await preview.dispatch('click');
  assert.equal(apply.hidden, true);
  assert.equal(apply.disabled, true);
  assert.ok(controls.some(el => el.textContent === '此 MuMu 方案仅可预览。'));
  await apply.dispatch('click');
  assert.equal(requests.length, 1);
  mumuCandidate = { profiles: [{}] };
  await preview.dispatch('click');
  assert.equal(apply.hidden, false);
  assert.equal(apply.disabled, false);
  requests.length = 0;
  vendor.value = 'ldplayer';
  await vendor.dispatch('change');
  assert.equal(rotation.value, '0');
  assert.equal(apply.hidden, false);
  assert.equal(display.hidden, true);
  assert.ok(file.hidden);
  let picked = false;
  file.click = () => { picked = true; };
  await controls.find(el => el.tagName === 'BUTTON' && el.textContent === '选择方案文件…').dispatch('click');
  assert.ok(picked);
  file.files = [Object.assign(new Blob(['fixture']), { name: 'profile.kmp' })];
  await file.dispatch('change');
  assert.ok(controls.some(el => el.textContent === 'profile.kmp'));
  await preview.dispatch('click');
  assert.equal(apply.disabled, true);
  assert.equal(apply.hidden, true);
  assert.ok(controls.some(el => el.textContent.includes('源画面 1280 × 720')));
  const cells = () => all(dialog.options.body).filter(el => el.tagName === 'TD').map(el => el.textContent);
  for (const label of ['普通按键', '1', '方向盘', 'W、S、A、D', '空格', '固定点', '宏连续点按', '未知操作', '鼠标后退键']) {
    assert.ok(cells().includes(label), label);
  }
  assert.ok(cells().includes('宏松键步骤、多指触控引用 [（第 3 项）、0'));
  const details = () => all(dialog.options.body).filter(el => el.tagName === 'DIV').map(el => el.textContent);
  assert.ok(details().includes('宏基准 1024 × 768'));
  const timeline = all(dialog.options.body).find(el => el.tagName === 'DETAILS');
  assert.ok(timeline.textContent.includes('按下阶段第 2 行 · 0 毫秒 · press-3 (0, 80)'));
  assert.ok(timeline.textContent.includes('松开阶段第 4 行 · 0 毫秒 · key-up [（第 3 项）'));
  assert.ok(details().includes('第 5 行 · 0 毫秒 · 等待 24 毫秒'));
  assert.ok(details().includes('第 6 行 · 24 毫秒 · touch (12, 13) → (15, 16)，时间参数 50 毫秒'));
  assert.ok(details().includes('第 4 行 · 0 毫秒 · touch (300, 240)，时间参数 40 毫秒'));
  assert.deepEqual(details().filter(s => s.startsWith('源画面落点')), ['源画面落点（0, 719）', '源画面落点（300, 240）']);
  assert.ok(details().includes('宏第 2 行 · 尚未验证能同时保留短触点和密集重按的原生点按设置'));
  assert.ok(details().includes('宏第 4 行 · touch 的第三个参数不能直接用作原生点按的触点持续时长'));
  assert.ok(details().includes('宏第 2 行 · 纵横比不同时的坐标换算尚未验证'));
  assert.ok(details().includes('宏第 5 行 · 未找到引用的按键'));
  assert.ok(!cells().some(text => text.includes('future_diagnostic') || text.includes('宏第 9 行')));
  assert.ok(cells().includes('运行时重按行为不兼容'));
  assert.ok(cells().includes('操作类型不受支持'));
  assert.ok(cells().includes('当前实例未确认支持客体 Escape'));
  assert.ok(cells().includes('雷电在失焦后仍保持 Escape 按下'));
  assert.ok(cells().includes('宏第 3 行 · 在雷电中，别名键与目标键共用一个触点，松开任一键就会抬起该触点'));
  assert.ok(cells().includes('在雷电中，别名键与目标键共用一个触点，松开任一键就会抬起该触点'));
  assert.ok(controls.some(el => el.textContent.includes('需确认美式 QWERTY 键盘布局')));
  assert.ok(controls.some(el => el.textContent.includes('摇杆中心或半径无效')));
  assert.equal(requests.length, 1);
  const [qwerty, partial] = inputs('checkbox');
  qwerty.checked = true;
  await inputs('file')[0].dispatch('change');
  assert.equal(qwerty.checked, false);
  qwerty.checked = true;
  await qwerty.dispatch('change');
  await preview.dispatch('click');
  assert.ok(cells().includes('可转换'));
  assert.ok(cells().includes('按住（50%, 2.82%）'));
  assert.ok(cells().includes('方向盘中心（20%, 70%）'));
  assert.ok(cells().includes('待处理'));
  assert.ok(cells().includes('仅预览'));
  assert.ok(controls.some(el => el.textContent.includes('可转换 3 项，待处理 1 项，可改写 0 项，仅预览 14 项')));
  assert.ok(controls.some(el => el.textContent.includes('省略 15 项')));
  assert.equal(apply.disabled, true);
  await apply.dispatch('click');
  assert.equal(requests.length, 2);
  partial.checked = true;
  await partial.dispatch('change');
  await preview.dispatch('click');
  assert.equal(partial.checked, false);
  assert.equal(apply.disabled, true);
  partial.checked = true;
  await partial.dispatch('change');
  assert.equal(apply.disabled, false);
  await apply.dispatch('click');
  const [route, bytes] = requests[3];
  const request = new URL(route, 'http://localhost');
  assert.equal(request.pathname, '/api/instances/7/keymap/import');
  assert.deepEqual(Object.fromEntries(request.searchParams), {
    vendor: 'ldplayer', rotation: '0', keyboardLayout: 'us-qwerty', revision: '11', allowPartial: '1', candidateHash: 'candidate-hash',
  });
  assert.equal(bytes, requests[2][1]);
  assert.equal(await bytes.text(), 'fixture');
  assert.equal(imported.revision, 12);

  language = 'en';
  await preview.dispatch('click');
  assert.ok(cells().includes('Repeated presses during playback are incompatible'));
  assert.ok(cells().includes('Guest Escape support has not been confirmed for this instance'));
  assert.ok(cells().includes('LDPlayer keeps Escape pressed after focus loss'));
  assert.ok(details().includes('Macro size 1024 × 768'));
  assert.ok(details().some(s => s.includes('touch (12, 13) → (15, 16), time argument 50 ms')));
  assert.deepEqual(details().filter(s => s.startsWith('Source display point')), ['Source display point (0, 719)', 'Source display point (300, 240)']);
  assert.ok(details().includes('Macro line 2 · No native tap setting has been verified to preserve both the short contact and closely spaced presses'));
  assert.ok(details().includes("Macro line 4 · The third touch argument cannot be used directly as the native tap's contact duration"));
  assert.ok(details().includes('Macro line 2 · Coordinate mapping between these aspect ratios is unverified'));
  assert.ok(details().includes('Macro line 5 · Referenced key not found'));
  assert.ok(cells().includes('Macro line 3 · In LDPlayer, the alias and target key share one touch. Releasing either key lifts that touch.'));
  assert.ok(cells().includes('In LDPlayer, the alias and target key share one touch. Releasing either key lifts that touch.'));

  mod.openVendorKeymapImport('/api/instances/7/keymap', 11, () => {}, undefined, true);
  const next = r.dialogs.at(-1);
  all(next.options.body).find(el => el.type === 'file').files =
    [Object.assign(new Blob(['fixture']), { name: 'profile.kmp' })];
  const nextCells = () => all(next.options.body).filter(el => el.tagName === 'TD').map(el => el.textContent);
  await next.options.actions.left.dispatch('click');
  assert.ok(nextCells().includes('Android Back support has not been confirmed for this instance'));
  assert.ok(!nextCells().includes('Guest Escape support has not been confirmed for this instance'));
  language = 'zh';
  await next.options.actions.left.dispatch('click');
  assert.ok(nextCells().includes('当前实例未确认支持 Android 返回'));
});

test('selected LD rewrites download a separate file and cannot enter instance import', async () => {
  const r = { dialogs: [] }, downloads = [], requests = [];
  const preview = {
    source: 'ldplayer', candidate: { profiles: [{}] }, candidateHash: 'compatible', draftHash: 'complete',
    partial: true, rows: [
      { row: 1, kind: 'ClassKeyboardPoint', key: 'KeyD', supported: true },
      { row: 2, kind: 'ClassKeyboardMacros', key: 'KeyG', reason: 'incompatible_retrigger',
        rewrite: { type: 'sequence', steps: [{ type: 'tap', durationMs: 2 }, { type: 'wait', durationMs: 28 }, { type: 'tap', durationMs: 2 }] } },
      { row: 3, kind: 'ClassKeyboardCurve', key: 'Digit5', reason: 'incompatible_key_cancel',
        rewrite: { type: 'guestKey', key: 'ESCAPE', mode: 'hold' } },
    ],
  };
  const { mod } = await load('keymap-vendor.js', {
    'api.js': { api: { post: async (route, body, options) => {
      requests.push({ route, body, options });
      if (route.includes('/vendor-preview?')) return preview;
      assert.ok(route.startsWith('/keymap/vendor-draft?'));
      return 'download';
    } } },
    'dom.js': dom,
    'i18n.js': { t: (s, vars) => s.replace(/\{(\w+)\}/g, (_, k) => vars[k]), enumComma: () => '、' },
    'ui.js': dialogs(r),
  }, { Blob });
  mod.openVendorKeymapImport('/keymap', 27, () => assert.fail('unexpected import'), (...args) => downloads.push(args));
  const { body, actions } = r.dialogs[0].options;
  const inputs = type => all(body).filter(el => el.type === type);
  const [vendor, mode] = all(body).filter(el => el.tagName === 'SELECT');
  vendor.value = 'ldplayer';
  mode.value = 'file';
  await vendor.dispatch('change');
  const [file] = inputs('file');
  file.files = [new Blob(['source'])];
  const [layout, consent] = inputs('checkbox');
  layout.checked = true;
  await actions.left.dispatch('click');
  const choices = () => inputs('checkbox').filter(el => el !== layout && el !== consent);
  const [tap, hold] = choices();
  assert.ok(!tap.checked && !hold.checked);
  assert.ok(body.textContent.includes('等待 28 毫秒'));
  const choose = async (control, value) => { control.checked = value; await control.dispatch('change'); };
  await choose(consent, true);
  await choose(tap, true);
  assert.equal(actions.ok.textContent, '另存改写方案');
  assert.equal(consent.checked, false);
  await actions.ok.dispatch('click');
  assert.equal(requests.length, 1);
  await choose(consent, true);
  await actions.ok.dispatch('click');
  const params = new URLSearchParams(requests[1].route.split('?')[1]);
  assert.equal(params.get('draftHash'), 'complete');
  assert.deepEqual(params.getAll('rewrite'), ['2']);
  assert.equal(params.get('allowPartial'), '1');
  assert.ok(!params.has('revision') && !params.has('candidateHash'));
  assert.equal(requests[1].body, requests[0].body);
  assert.equal(requests[1].options.raw, true);
  assert.deepEqual(downloads, [['download', 'ldplayer-modified.modavd-keymap.json']]);
  assert.equal(r.dialogs[0].closed, false);
  await choose(hold, true);
  assert.equal(actions.ok.disabled, false);
  await actions.ok.dispatch('click');
  assert.deepEqual(new URLSearchParams(requests[2].route.split('?')[1]).getAll('rewrite'), ['2', '3']);
  await file.dispatch('change');
  assert.equal(actions.ok.disabled, true);
  assert.equal(actions.ok.textContent, '导入方案');
  await actions.left.dispatch('click');
  assert.ok(choices().every(el => !el.checked));
  assert.equal(layout.checked, false);
  const { key, kind, row, reason } = preview.rows[1];
  Object.assign(preview, { candidate: null, draftHash: '', rows: [{ key, kind, row, reason }] });
  await actions.left.dispatch('click');
  assert.ok(body.textContent.includes('确认布局并重新预览'));
  assert.equal(actions.ok.disabled, true);
});

test('the conversion report keeps row diagnostics without embedding input, paths, coordinates or hashes', async () => {
  const { mod } = await load('keymap-vendor.js', {
    'dom.js': dom, 'ui.js': { openDialog: noop }, 'api.js': { api: {} },
    'i18n.js': { t: s => s, enumComma: () => ',' },
  });
  const report = mod.conversionReport({
    source: 'ldplayer', sourceHash: 'private', candidateHash: 'private', sourceInstall: 'private', family: 'fixture',
    rows: [{ row: 1, supported: true, key: 'KeyD', sourcePoint: [60, 70] },
      { row: 2, reason: 'incompatible_retrigger', rewrite: { point: [0.2, 0.3] },
        diagnostics: [{ line: 9, code: 'missing_target', text: 'private' }],
        references: [{ row: 1, key: 'KeyD' }], macroTimeline: [{ op: 'private' }] }],
  }, ['direct', 'rewrite']);
  assert.equal(report.counts.direct, 1);
  assert.equal(report.counts.rewrite, 1);
  assert.equal(report.rows[1].diagnostics[0].line, 9);
  assert.deepEqual([...report.rows[1].references], [1]);
  assert.doesNotMatch(JSON.stringify(report), /private|KeyD|point|sourcePoint|macroTimeline|Hash/);
});

test('Next counts direct rows as omissions for a macros-only download and never writes the instance', async () => {
  const r = { dialogs: [] }, routes = [], downloads = [];
  const { mod } = await load('keymap-vendor.js', {
    'api.js': { api: { post: async route => {
      routes.push(route);
      if (route.includes('/vendor-preview?')) return {
        draftHash: 'review', macroDraft: true, partial: true, candidate: { profiles: [{}] },
        rows: [
          { row: 1, kind: 'ClassKeyboardPoint', key: 'KeyD', supported: true },
          { row: 2, kind: 'ClassKeyboardMacros', key: 'KeyR', reason: 'incompatible_retrigger',
            rewrite: { type: 'sequence', steps: [{ type: 'tap', durationMs: 2 }, { type: 'wait', durationMs: 10 }, { type: 'tap', durationMs: 2 }] } },
          { row: 3, kind: 'ClassKeyboardCurve', key: 'Digit0', reason: 'incompatible_key_cancel',
            rewrite: { type: 'guestKey', key: 'ESCAPE', mode: 'hold' } },
        ] };
      assert.ok(route.startsWith('/keymap/vendor-draft?'));
      return 'macros';
    } } },
    'dom.js': dom, 'ui.js': dialogs(r),
    'i18n.js': { t: (s, vars) => s.replace(/\{(\w+)\}/g, (_, k) => vars[k]), enumComma: () => '、' },
  }, { Blob });
  mod.openVendorKeymapImport('/keymap', 9, () => assert.fail('unexpected write'), (...args) => downloads.push(args), true);
  const { body, actions } = r.dialogs[0].options;
  const fields = type => all(body).filter(el => el.type === type);
  const [vendor, mode] = all(body).filter(el => el.tagName === 'SELECT');
  vendor.value = 'ldplayer';
  mode.value = 'file';
  await vendor.dispatch('change');
  fields('file')[0].files = [new Blob(['source'])];
  const [layout, consent, only] = fields('checkbox');
  layout.checked = true;
  await actions.left.dispatch('click');
  const [, tap, hold] = fields('checkbox');
  const choose = async control => { control.checked = true; await control.dispatch('change'); };
  await choose(tap);
  assert.match(body.textContent, /确认省略其余 1 项操作/);
  await choose(consent);
  await choose(only);
  assert.match(body.textContent, /确认省略其余 2 项操作/);
  assert.equal(consent.checked, false);
  assert.equal(actions.ok.disabled, true);
  await choose(consent);
  await actions.ok.dispatch('click');
  const params = new URLSearchParams(routes[1].split('?')[1]);
  assert.equal(params.get('macros'), '1');
  assert.deepEqual(params.getAll('rewrite'), ['2']);
  assert.equal(params.get('allowPartial'), '1');
  assert.equal(params.has('revision'), false);
  assert.deepEqual(downloads, [['macros', 'ldplayer-modified.modavd-macro.json']]);
  await choose(hold);
  assert.equal(only.checked, false);
  assert.equal(actions.ok.textContent, '另存改写方案');
});

test('Next offers Android Back only as an explicit file rewrite and discards stale consent', async () => {
  const r = { dialogs: [] }, routes = [];
  const { mod } = await load('keymap-vendor.js', {
    'api.js': { api: { post: async route => {
      routes.push(route);
      if (route.includes('/vendor-preview?')) return { draftHash: 'live', rows: [
        { row: 1, kind: 'ClassKeyboardMacros', key: 'KeyF', reason: 'incompatible_key_output',
          rewrite: { type: 'guestKey', key: 'ESCAPE', mode: 'pulse' } },
        { row: 2, kind: 'ClassKeyboardPoint', reason: 'unsupported_options' },
      ] };
      throw Object.assign(new Error('stale preview'), { status: 409 });
    } } },
    'dom.js': dom, 'ui.js': dialogs(r),
    'i18n.js': { t: (s, vars) => s.replace(/\{(\w+)\}/g, (_, k) => vars[k]), enumComma: () => '、' },
  }, { Blob });
  mod.openVendorKeymapImport('/keymap', 4, () => assert.fail('unexpected import'), noop, true);
  const { body, actions } = r.dialogs[0].options;
  const [vendor, mode] = all(body).filter(x => x.tagName === 'SELECT');
  vendor.value = 'ldplayer';
  mode.value = 'file';
  await vendor.dispatch('change');
  all(body).find(x => x.type === 'file').files = [new Blob(['source'])];
  await actions.left.dispatch('click');
  assert.match(body.textContent, /短按 Esc 改为短按 Android 返回/);
  assert.equal(actions.ok.hidden, true);
  const filter = all(body).filter(x => x.tagName === 'SELECT').at(-1);
  const search = all(body).find(x => x.type === 'search');
  const visible = () => all(body).filter(x => x.tagName === 'TR' && x.dataset.kind && !x.hidden);
  filter.value = 'macro';
  await filter.dispatch('change');
  assert.equal(visible().length, 1);
  search.value = 'z';
  await search.dispatch('input');
  assert.equal(visible().length, 0);
  search.value = 'f';
  await search.dispatch('input');
  assert.equal(visible()[0].dataset.kind, 'rewrite');
  const [, pulse, consent] = all(body).filter(x => x.type === 'checkbox');
  assert.equal(pulse.checked, false);
  pulse.checked = true;
  await pulse.dispatch('change');
  assert.equal(actions.ok.hidden, false);
  assert.equal(actions.ok.disabled, true);
  consent.checked = true;
  await consent.dispatch('change');
  await actions.ok.dispatch('click');
  assert.match(routes[1], /^\/keymap\/vendor-draft\?.*rewrite=1/);
  assert.equal(consent.checked, false);
  assert.equal(actions.ok.disabled, true);
  assert.match(body.textContent, /stale preview/);
});

test('Next pasted macro previews are read-only and invalidated on input or vendor change', async () => {
  const r = { dialogs: [] }, requests = [];
  const { mod } = await load('keymap-vendor.js', {
    'api.js': { api: { post: async (route, body) => {
      requests.push([route, await body.text()]);
      return { rows: [{ row: 1, kind: 'ClassKeyboardMacros', diagnostics: [{ line: 2, code: 'missing_target' }] }] };
    } } },
    'dom.js': dom, 'ui.js': dialogs(r),
    'i18n.js': { t: (s, vars) => s.replace(/\{(\w+)\}/g, (_, k) => vars[k]), enumComma: () => '、' },
  }, { Blob });
  mod.openVendorKeymapImport('/keymap', 4, () => assert.fail('unexpected import'), noop, true);
  const { body, actions } = r.dialogs[0].options;
  const [vendor, mode] = all(body).filter(x => x.tagName === 'SELECT');
  const macro = all(body).find(x => x.tagName === 'TEXTAREA');
  const report = all(body).find(x => x.className === 'vendor-keymap-report');
  vendor.value = 'ldplayer';
  mode.value = 'macro';
  await mode.dispatch('change');
  assert.equal(macro.hidden, false);
  macro.value = 'ondown\nkey f';
  await actions.left.dispatch('click');
  assert.equal(actions.ok.hidden, true);
  assert.match(body.textContent, /宏第 2 行 · 未找到引用的按键/);
  let range;
  macro.setSelectionRange = (...args) => { range = args; };
  await all(body).find(x => x.tagName === 'BUTTON' && x.textContent.startsWith('宏第 2 行')).dispatch('click');
  assert.equal(macro.value.slice(...range), 'key f');
  await actions.ok.dispatch('click');
  assert.deepEqual(requests, [['/api/keymap/ldplayer-macro-preview', macro.value]]);
  await macro.dispatch('input');
  assert.equal(report.hidden, true);
  vendor.value = 'mumu';
  await vendor.dispatch('change');
  assert.equal(mode.value, 'file');
  assert.equal(macro.hidden, true);
});

test('local vendor keymap stays scoped to the selected install and reviewed source', async () => {
  const r = { dialogs: [], errors: [], toasts: [] };
  const imports = [];
  const { mod } = await load('keymap-vendor.js', {
    'api.js': { api: {
      get: async route => {
        assert.equal(route.split('?')[0], '/api/keymap/vendor-sources');
        const params = new URLSearchParams(route.split('?')[1]);
        assert.equal(params.get('vendor'), 'ldplayer');
        const install = params.get('sourceInstall');
        if (!install) return ['a', 'b'].map(id => ({ id, path: `Fixture ${id}` }));
        if (!params.has('sourceIndex')) return [{ index: 2, name: `Instance ${install}` }];
        assert.equal(params.get('sourceIndex'), '2');
        return [{ id: `file-${install}`, name: 'org.example.game_1280x720.kmp', shared: true }];
      },
      post: async (route, body) => {
        assert.equal(body, undefined);
        const params = new URLSearchParams(route.split('?')[1]);
        assert.equal(params.get('sourceIndex'), '2');
        assert.equal(params.get('sourceFile'), `file-${params.get('sourceInstall')}`);
        if (route.startsWith('/api/instances/1/keymap/vendor-preview?')) {
          return { source: 'ldplayer', candidate: { profiles: [{}] }, rows: [], sourceHash: `hash-${params.get('sourceInstall')}`, candidateHash: `candidate-${params.get('sourceInstall')}` };
        }
        assert.equal(params.get('sourceInstall'), 'b');
        assert.equal(params.get('sourceHash'), 'hash-b');
        assert.equal(params.get('candidateHash'), 'candidate-b');
        assert.equal(params.get('revision'), '11');
        return { revision: 12 };
      },
    } },
    'dom.js': dom,
    'i18n.js': { t: text => text, enumComma: () => '、' },
    'ui.js': dialogs(r),
  });
  mod.openVendorKeymapImport('/api/instances/1/keymap', 11, doc => imports.push(doc));
  const { options } = r.dialogs[0];
  const controls = all(options.body);
  const [vendor, mode, install, instance, scheme, rotation] = controls.filter(el => el.tagName === 'SELECT');
  const choose = async (select, value) => { select.value = value; await select.dispatch('change'); };
  const { left: preview, ok: apply } = options.actions;
  await choose(vendor, 'ldplayer');
  await choose(mode, 'installed');
  await choose(rotation, '0');
  assert.deepEqual(install.childNodes.map(el => el.textContent), ['选择安装', 'Fixture a', 'Fixture b']);
  await choose(install, 'a');
  await choose(instance, '2');
  assert.equal(scheme.childNodes[1].getAttribute('value'), 'file-a');
  await choose(scheme, 'file-a');
  await preview.dispatch('click');
  assert.equal(apply.disabled, false);
  await choose(install, 'b');
  assert.equal(apply.disabled, true);
  assert.equal(scheme.value, '');
  await choose(instance, '2');
  assert.equal(scheme.childNodes[1].getAttribute('value'), 'file-b');
  await choose(scheme, 'file-b');
  await preview.dispatch('click');
  await apply.dispatch('click');
  assert.deepEqual(imports, [{ revision: 12 }]);
});
