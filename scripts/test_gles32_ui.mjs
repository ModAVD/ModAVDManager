// Run: node --experimental-vm-modules --test scripts/test_gles32_ui.mjs
// 报告 GLES 3.2（实验）in the manager's page (ModAVD/ModAVD#131): the instance menu's item, the question before the job,
// what is said when the job has ended (receipts.js). Runs the page's own modules, stubbing only their browser / HTTP neighbours.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import vm from 'node:vm';
import { zoomStub } from './zoom_stub.mjs';

const base = new URL('../internal/ui/web/js/', import.meta.url);
// every look at it is a second later, so no click counts as the second one of a double click (cards.js SETTLE_MS)
const slowClock = () => { let at = 0; return { now: () => (at += 1000) }; };

const noop = () => {};
const turn = () => new Promise(resolve => setImmediate(resolve));
// values made inside the page's realm compared by their content
const plain = x => JSON.parse(JSON.stringify(x));
const turns = async (n = 6) => { for (let k = 0; k < n; k++) await turn(); };

// A small DOM: what h(), the dialogs and the form code touch.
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
    this.classList = {
      toggle: (name, on) => {
        const names = new Set(this.className.split(' ').filter(Boolean));
        if (on) names.add(name); else names.delete(name);
        this.className = [...names].join(' ');
      },
      add: name => this.classList.toggle(name, true),
      remove: name => this.classList.toggle(name, false),
    };
  }
  append(...kids) {
    for (const kid of kids.flat(Infinity)) if (kid != null && kid !== false && kid !== '') this.childNodes.push(kid);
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
  dispatch(type) { return Promise.all((this.events.get(type) || []).map(fn => fn())); }
  querySelector(selector) { return all(this).find(x => selector.startsWith('#') ? x.id === selector.slice(1) : x.tagName.toLowerCase() === selector) || null; }
  focus() {}
  click() { this.clicked = (this.clicked || 0) + 1; }
}
const all = root => root.childNodes.flatMap(x => x instanceof Element ? [x, ...all(x)] : []);
const byText = (root, text) => all(root).find(x => x.tagName === 'BUTTON' && x.textContent.includes(text));

function h(tag, props, ...kids) {
  const el = new Element(tag);
  for (const [key, value] of Object.entries(props || {})) {
    if (key === 'checked') el.checked = !!value;
    else if (value == null || value === false) continue;
    else if (key === 'text') el.textContent = value;
    else if (key === 'value') el.value = value;
    else if (key === 'hidden') el.hidden = value;
    else if (key.startsWith('on') && typeof value === 'function') el.addEventListener(key.slice(2), value);
    else el.setAttribute(key, value === true ? '' : value);
  }
  el.append(...kids);
  return el;
}
const dom = {
  h, icon: () => h('svg'), btn: (cls, kids, fn, more) => h('button', { class: cls, onclick: fn, ...more }, kids),
  ibtn: (ic, text, fn) => h('button', { onclick: fn, 'aria-label': text }), keyed: noop, add: noop, hydrateIcons: noop,
  attr: (el, key, value) => value == null || value === false ? el.removeAttribute(key) : el.setAttribute(key, value),
  setText: (el, text) => { el.textContent = text == null ? '' : text; },
  showError: (el, e) => { el.textContent = e.message + (e.advice ? ' / ' + e.advice : ''); el.hidden = false; },
};

// load(entry, stubs): the page module entry with every module named in stubs replaced (the others are the real ones).
async function load(entry, stubs, context = {}) {
  const ctx = vm.createContext({ performance: slowClock(), requestAnimationFrame: noop, setTimeout, clearTimeout, FormData, File, URLSearchParams, console, ...context });
  const cache = new Map();
  const sources = new Map(); // name -> the file's text (a promise), read once
  async function get(name) {
    if (cache.has(name)) return cache.get(name);
    const values = typeof stubs[name] === 'function' ? stubs[name](cache) : stubs[name];
    let text = '';
    if (!values) {
      if (!sources.has(name)) sources.set(name, readFile(new URL(name, base), 'utf8'));
      text = await sources.get(name);
      // two modules importing this one while its file was read: one instance (the page's S is shared that way)
      if (cache.has(name)) return cache.get(name);
    }
    const mod = values
      ? new vm.SyntheticModule(Object.keys(values), function() {
        for (const [k, v] of Object.entries(values)) this.setExport(k, v);
      }, { context: ctx })
      : new vm.SourceTextModule(text, { context: ctx });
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


// ---- the settings page of an instance (inst-rows.js)

// every entry of the settings page (inst-rows.js), with the actions behind one in its place
const entries = (m, inst) => [...m.quickRows(inst), ...m.moreRows(inst), ...m.systemRows(inst)].flatMap(x => x.items || [x]);

async function menuFor(inst, jobs = []) {
  const calls = [];
  const posts = [];
  const m = await load('inst-rows.js', {
    'api.js': { api: { post: async path => { posts.push(path); return { id: 'new', kind: 'start', index: 3, state: 'running' }; } } },
    'dom.js': dom,
    'format.js': Object.fromEntries(['label', 'ownTitle', 'defaultName', 'uptime', 'stripInst', 'pct', 'cfgText', 'quoted', 'dur', 'diskCompactText', 'diskReclaimText', 'gameStatusText', 'playStoreText', 'gles32Text', 'ksuText', 'softwareSetting', 'fmtBytes', 'shortBytes'].map(k => [k, noop])),
    'ui.js': { toast: noop, toastError: noop, copyText: noop, inDialog: () => false, openMenu: noop, openDialog: o => calls.push(o) },
    'delete.js': { openDelete: noop }, 'storage.js': { openStorage: noop }, 'boss-key.js': { openBossKey: noop }, 'model.js': { openModel: noop },
    'clone.js': { openClone: noop }, 'info.js': { openInfo: noop },
    'proxy.js': { openProxy: noop, markOf: noop },
    'viewer.js': { openLogs: noop }, 'zoom.js': zoomStub(),
    'panels.js': { openActivity: noop, runCheck: noop },
    'playstore.js': { openPlayStore: noop, openGSFID: noop },
    'kernelsu.js': { openKernelSU: noop, openKernelSUModules: noop },
    'gles32.js': { openGLES32: (i, action) => calls.push([i, action]), GLES32_NOTE: '只改报告的版本' },
  });
  for (const j of jobs) m.S.jobs.set(j.id, j);
  const row = { index: 3, status: 'offline', running: false, initialized: true, bridge: 'installed', ...inst };
  const items = entries(m.mod, row);
  // what the card's own power button says, and what it does (cards.js runs startOrRestore for 'start')
  const looks = m.ns('cardlook.js');
  const { power } = looks.look(row, looks.viewState(row));
  return { items, calls, posts, power, press: () => m.mod.startOrRestore(row), gl: items.find(x => /^OpenGL ES/.test(x.label || '')) };
}

test('an instance that reports 3.1 says so, and asks gles32.js for 3.2; it sits after the store', async () => {
  const { items, gl, calls } = await menuFor({});
  assert.equal(items.filter(x => /^OpenGL ES/.test(x.label || '')).length, 1);
  assert.equal(gl.value, '3.1');
  assert.ok(!gl.disabled);
  assert.equal(gl.title, '只改报告的版本');
  assert.ok(items.indexOf(gl) > items.findIndex(x => /Play 商店/.test(x.label || '')));
  gl.run();
  assert.deepEqual(calls, [[3, 'on']]);
});

test('an interrupted script allows a normal retry as well as explicit restore', async () => {
  const failed = [{ id: 's', index: 3, kind: 'start', state: 'failed' }];
  const pending = { bridge_recovery: true };
  // no plain boot while the recovery is pending: the card's button is the restore, and it asks first
  const cold = await menuFor(pending, failed);
  assert.deepEqual(plain([cold.power.act, cold.power.text]), ['start', '恢复并开机']);
  await cold.press();
  assert.equal(cold.calls.length, 1);
  assert.equal(cold.calls[0].actions.ok.textContent, '恢复并开机');
  assert.deepEqual(cold.posts, []);
  // the script was only interrupted: the button boots again without a question
  const script = await menuFor({ ...pending, bridge_retry: true }, failed);
  assert.deepEqual(plain([script.power.act, script.power.text]), ['start', '重新开机']);
  await script.press();
  assert.deepEqual(script.calls, []);
  assert.deepEqual(script.posts, ['/api/instances/3/start']);
  // the page repeats neither (the button is on the card)
  for (const m of [cold, script]) assert.ok(!m.items.some(x => /^(重新)?开机$/.test(x.label || '')));
  script.items.find(x => x.key === 'bridge').run();
  assert.equal(script.calls[0].actions.ok.textContent, '恢复并开机');
});

test('an instance that reports 3.2 goes back to 3.1', async () => {
  const { gl, calls } = await menuFor({ gles32: true, status: 'online', running: true });
  assert.equal(gl.value, '3.2');
  assert.ok(!gl.disabled);
  gl.run();
  assert.deepEqual(calls, [[3, 'off']]);
});

test('without the execution bridge 3.2 is off and says why; the way back still works', async () => {
  const off = await menuFor({ bridge: 'off' });
  assert.ok(off.gl.disabled);
  assert.equal(off.gl.title, '需要启用执行桥');
  const had = await menuFor({ bridge: 'off', gles32: true });
  assert.ok(!had.gl.disabled);
});

test('the item waits while the instance is being created, set up or busy with a job', async () => {
  for (const [inst, jobs] of [[{ status: 'creating', running: true }, []], [{ status: 'create_failed' }, []],
    [{}, [{ id: 'j9', kind: 'disk-compact', index: 3, state: 'running' }]],
    [{ gles32: true }, [{ id: 'j8', kind: 'gles32-off', index: 3, state: 'running' }]]]) {
    const { gl } = await menuFor(inst, jobs);
    assert.ok(gl.disabled, JSON.stringify(inst));
  }
});

test('bridge restore requires a pending update and an idle, stopped instance', async () => {
  const item = r => r.items.find(x => x.key === 'bridge');
  assert.equal(item(await menuFor({})), undefined);
  const pending = { bridge_recovery: true, gles32: true, play_store: true };
  const r = await menuFor(pending);
  assert.ok(!item(r).disabled);
  item(r).run();
  assert.equal(r.calls[0].actions.ok.textContent, '恢复并开机');
  assert.ok(item(await menuFor({ ...pending, running: true, status: 'online' })).disabled);
  assert.ok(item(await menuFor(pending, [{ id: 'b1', index: 3, kind: 'bridge-restore', state: 'running' }])).disabled);
});

// ---- the question (gles32.js)

async function dialog() {
  const r = { dialogs: [], errors: [], posts: [] };
  const m = await load('gles32.js', {
    'dom.js': dom,
    'ui.js': {
      openDialog: o => {
        const ctl = { options: o, onClose: [], closed: false, close() { if (!this.closed) { this.closed = true; for (const fn of this.onClose) fn(); } } };
        r.dialogs.push(ctl);
        return ctl;
      },
      toastError: e => r.errors.push(e),
    },
    'actions.js': { gles32: (i, action, onErr) => r.posts.push({ i, action, onErr }) },
  });
  m.S.list = { instances: [{ index: 3, name: 'mas_3', title: '明日方舟', status: 'online', running: true }, { index: 4, name: 'mas_4', title: '星铁', status: 'offline', running: false, play_store: true }] };
  return Object.assign(r, { open: m.mod.openGLES32, S: m.S });
}

test('开启 asks first, says it is an experiment and boots cold, and only then starts the job', async () => {
  const p = await dialog();
  p.open(3, 'on');
  const d = p.dialogs[0];
  assert.equal(d.options.title, '更改 OpenGL ES 版本？');
  const text = d.options.body.textContent;
  assert.match(text, /实验功能/);
  assert.match(text, /实际渲染仍是 3\.1/);
  assert.match(text, /冷启动一次/);
  assert.match(text, /会先关机/); // it is running
  assert.ok(!/清除数据/.test(text)); // no store on it
  assert.equal(p.posts.length, 0);
  p.open(3, 'on'); // a second click while it asks opens nothing more
  assert.equal(p.dialogs.length, 1);
  d.options.onSubmit();
  assert.equal(d.closed, true);
  assert.equal(p.posts.length, 1);
  assert.deepEqual(plain({ i: p.posts[0].i, action: p.posts[0].action }), { i: 3, action: 'on' });
  p.open(3, 'on'); // asking again is possible once it closed
  assert.equal(p.dialogs.length, 2);
});

test('an instance with the Play Store is told to clear the store\'s data; a closed one is booted in the background', async () => {
  const p = await dialog();
  p.open(4, 'on');
  const text = p.dialogs[0].options.body.textContent;
  assert.match(text, /Google Play 商店 → 存储，清除数据/);
  assert.match(text, /账号不会退出/);
  assert.match(text, /后台开机/);
});

test('关闭 asks with its own words; a refusal of the server is a toast', async () => {
  const p = await dialog();
  p.open(3, 'off');
  const d = p.dialogs[0];
  assert.equal(d.options.title, '更改 OpenGL ES 版本？');
  d.options.onSubmit();
  assert.equal(p.posts[0].action, 'off');
  const e = { code: 'not_ready', message: '没有执行桥', details: { reason: 'gles32_no_bridge' } };
  p.posts[0].onErr(e);
  assert.deepEqual(p.errors, [e]);
});

// ---- the outcome (actions.js, receipts.js, format.js)

async function actions() {
  const r = { toasts: [], posts: [], opened: [], dialogOpen: false };
  const m = await load('actions.js', {
    'api.js': { api: { post: async (path, body) => { r.posts.push({ path, body }); return { id: 'j1', kind: 'gles32-on', state: 'running', index: 3 }; }, get: async () => ({}) } },
    'ui.js': { toast: t => r.toasts.push(t), toastError: e => r.toasts.push({ error: e }), copyText: noop, inDialog: () => r.dialogOpen },
    'panels.js': { openActivity: id => r.opened.push(id), runCheck: noop },
    'zoom.js': zoomStub(),
  });
  m.S.list = { instances: [{ index: 3, name: 'mas_3', title: '明日方舟', status: 'online', running: true }] };
  return Object.assign(r, { mod: m.mod, S: m.S });
}

test('bridge restore posts an empty body and tells the user when updates resume', async () => {
  const a = await actions();
  await a.mod.restoreBridge(3);
  assert.deepEqual(plain(a.posts), [{ path: '/api/instances/3/bridge-restore', body: {} }]);
  a.mod.notifyJob({ id: 'j2', kind: 'bridge-restore', index: 3, state: 'done', result: {} });
  assert.equal(a.toasts[0].tone, 'ok');
  assert.match(a.toasts[0].title, /「明日方舟」已恢复执行桥并开机/);
  assert.match(a.toasts[0].text, /有新版本时会再次自动更新/);
});

test('a canceled update with recovery pending keeps the specific advice', async () => {
  const a = await actions();
  a.mod.notifyJob({ id: 'j3', kind: 'start', index: 3, state: 'canceled',
    error: { message: 'stopped', advice: 'restore', details: { reason: 'stopped', bridge_recovery: 'true' } } });
  assert.deepEqual(plain([a.toasts[0].tone, a.toasts[0].title, a.toasts[0].text]), ['warn', 'stopped', 'restore']);
  a.toasts[0].acts.find(x => x.text === '查看详情').run();
  assert.deepEqual(a.opened, ['j3']);
});

test('gles32 posts to gles32-on / gles32-off as an instance job', async () => {
  const a = await actions();
  await a.mod.gles32(3, 'on');
  await a.mod.gles32(3, 'off');
  assert.deepEqual(plain(a.posts.map(x => x.path)), ['/api/instances/3/gles32-on', '/api/instances/3/gles32-off']);
});

test('a finished 开启 says the version it reports now, and the store note when there is one', async () => {
  const a = await actions();
  const note = 'Play 商店会记着旧的设备信息；要它按新版本重新判断兼容，到 设置 → 应用 → Google Play 商店 → 存储，清除数据（账号不会退出）';
  a.mod.notifyJob({ id: 'j1', kind: 'gles32-on', index: 3, state: 'done', result: { state: 'on', enabled: true, prop: '196610', restarted: true, stopped: false, notes: [note] } });
  const t = a.toasts[0];
  assert.equal(t.tone, 'ok');
  assert.equal(t.title, '「明日方舟」的 OpenGL ES 版本已更改为 3.2');
  assert.equal(t.text, note);
  a.mod.notifyJob({ id: 'j2', kind: 'gles32-on', index: 3, state: 'done', result: { state: 'on', prop: '196610', restarted: true, notes: [] } });
  assert.equal(a.toasts[1].title, t.title);
  assert.ok(!a.toasts[1].text);
});

test('a 开启 that did not take is a warning with the activity link; a failed job names its kind over an open dialog', async () => {
  const a = await actions();
  a.mod.notifyJob({ id: 'j2', kind: 'gles32-on', index: 3, state: 'done', result: { state: 'pending-on', prop: '196609', stopped: true, notes: [] } });
  assert.equal(a.toasts[0].tone, 'warn');
  assert.match(a.toasts[0].text, /^请重试/);
  assert.match(a.toasts[0].title, /未能更改/);
  a.toasts[0].acts.find(x => x.text === '查看详情').run();
  assert.deepEqual(a.opened, ['j2']);
  const failed = { id: 'j3', kind: 'gles32-off', index: 3, state: 'failed', error: { message: '冷启动后对不上', advice: '再看一次' } };
  a.mod.notifyJob(failed); // on the page itself the status line has it (test_notices.mjs)
  assert.equal(a.toasts.length, 1);
  a.dialogOpen = true;
  a.mod.notifyJob(failed);
  assert.equal(a.toasts[1].tone, 'err');
  assert.match(a.toasts[1].title, /明日方舟.*更改 OpenGL ES 版本.*操作失败/);
  assert.equal(a.toasts[1].text, '冷启动后对不上\n再看一次');
  a.mod.notifyJob({ id: 'j4', kind: 'gles32-off', index: 3, state: 'done', result: { state: 'off', prop: '196609', restarted: true, notes: [] } });
  assert.equal(a.toasts[2].tone, 'ok');
  assert.equal(a.toasts[2].title, '「明日方舟」的 OpenGL ES 版本已更改为 3.1');
});
