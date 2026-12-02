// Run: node --experimental-vm-modules --test scripts/test_kernelsu_ui.mjs
// KernelSU (实验) in the manager's page (ModAVD/ModAVD#124): the page offers it only where the root does (GET
// /api/components kernelsu: ready, or download_available), an instance that has it keeps 移除, and the question
// before 启用 and the block in 电脑检查 say what it risks and the way back. Runs the page's own modules, stubbing only
// their browser / HTTP neighbours (the same small DOM as test_playstore_ui.mjs).
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import vm from 'node:vm';

const base = new URL('../internal/ui/web/js/', import.meta.url);
const noop = () => {};
const turn = () => new Promise(resolve => setImmediate(resolve));
const turns = async (n = 6) => { for (let k = 0; k < n; k++) await turn(); };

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
    for (const kid of kids.flat(Infinity)) if (kid != null && kid !== false && kid !== '') this.childNodes.push(kid);
  }
  replaceChildren(...kids) { this.childNodes = []; this.append(...kids); }
  get firstChild() { return this.childNodes[0] || null; }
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
  closest() { return null; }
  focus() {}
  scrollIntoView() {}
  click() { this.clicked = (this.clicked || 0) + 1; }
}
const all = root => root.childNodes.flatMap(x => x instanceof Element ? [x, ...all(x)] : []);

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
const dialogs = r => ({
  openDialog: o => {
    const ctl = { options: o, onClose: [], closed: false, close() { if (!this.closed) { this.closed = true; for (const fn of this.onClose) fn(); } } };
    r.dialogs.push(ctl);
    return ctl;
  },
  toast: t => r.toasts.push(t), toastError: e => r.errors.push(e), copyText: noop, openMenu: noop,
});
const FORMAT = ['label', 'ownTitle', 'defaultName', 'uptime', 'stripInst', 'pct', 'cfgText', 'quoted', 'dur', 'diskInfoText', 'diskTrimText', 'diskCompactText', 'playStoreText', 'gles32Text', 'ksuText', 'clock', 'parseTime', 'stopMethod', 'fmtBytes'];

// load(entry, stubs): the page module entry with every module named in stubs replaced (the others are the real ones).
async function load(entry, stubs, context = {}) {
  const ctx = vm.createContext({ requestAnimationFrame: fn => setImmediate(fn), setTimeout, clearTimeout, FormData, File, URLSearchParams, console,
    matchMedia: () => ({ matches: true }), ...context });
  const cache = new Map();
  const sources = new Map();
  async function get(name) {
    if (cache.has(name)) return cache.get(name);
    const values = stubs[name];
    const extra = name === 'cards.js' ? '\nexport { menuItems, makeCard, updateCard };' : '';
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
    await mod.link(specifier => get(specifier.replace(/^\.\//, '')));
    return mod;
  }
  const mod = await get(entry);
  await mod.evaluate();
  const ns = name => cache.get(name)?.namespace;
  return { mod: mod.namespace, ns, S: ns('store.js')?.S };
}

// The kernelsu object of GET /api/components: the official module not published (no download), the files imported
// from the command line (ready), the official module published (download_available).
const KSU = {
  none: { install_supported: true, ready: false, download_available: false, kernel_version: '6.1.23', version: '', files: [] },
  ready: { install_supported: true, ready: true, download_available: false, kernel_version: '6.1.23', version: '3.3.1', files: [] },
  download: { install_supported: true, ready: false, download_available: true, kernel_version: '6.1.23', version: '', files: [] },
  mac: { install_supported: false, ready: false, download_available: false, kernel_version: '', version: '', files: [] },
};
const components = ksu => (ksu === undefined ? null : { root: 'X', components: [], play_store: null, kernelsu: ksu });

// ---- the instance menu (cards.js)

async function menuFor(ksu, inst = {}, context = {}) {
  const calls = [];
  const m = await load('cards.js', {
    'api.js': { api: {} },
    'dom.js': dom,
    'format.js': Object.fromEntries(FORMAT.map(k => [k, noop])),
    'ui.js': { toast: noop, toastError: noop, copyText: noop, openMenu: noop },
    'forms.js': { openSettings: noop, openDelete: noop },
    'proxy.js': { openProxy: noop, markOf: noop },
    'viewer.js': { openViewer: noop, openLogs: noop },
    'panels.js': { openActivity: noop, runCheck: noop },
    'playstore.js': { openPlayStore: noop, openGSFID: noop },
    'kernelsu.js': { openKernelSU: (i, action) => calls.push([i, action]), openKernelSUModules: i => calls.push([i, 'modules']) },
    'gles32.js': { openGLES32: noop, GLES32_NOTE: '' },
  }, context);
  m.S.list = { game_import_supported: true, instances: [] };
  m.S.components = components(ksu);
  const items = m.mod.menuItems({ i: 3, inst: { index: 3, status: 'offline', running: false, initialized: true, bridge: 'installed', ...inst } }).filter(Boolean);
  // spread: an array of this realm (the page's arrays compare unequal to ours)
  return { calls, cards: m.mod, ksu: [...items.filter(x => /KernelSU/.test(x.label || '')).map(x => x.label)] };
}

test('the card marks a configured KernelSU instance and hides the mark after removal', async () => {
  const { cards } = await menuFor(KSU.ready, {}, {
    IntersectionObserver: class { observe() {} },
    setInterval: noop,
    addEventListener: noop,
    document: { getElementById: () => new Element('input'), addEventListener: noop },
  });
  cards.initGrid(new Element('div'));
  const card = cards.makeCard(3);
  const inst = { index: 3, status: 'offline', initialized: true };
  cards.updateCard(card, { ...inst, kernelsu: true });
  const mark = all(card.el).find(el => el.className === 'kmark');
  assert.equal(mark.hidden, false);
  // a single-glyph block (see the rule in cards.js): the letter K, the name only in title and aria-label
  assert.equal(mark.textContent, 'K');
  assert.equal(mark.getAttribute('title'), '已配置 KernelSU');
  assert.equal(mark.getAttribute('aria-label'), '已配置 KernelSU');

  cards.updateCard(card, { ...inst, kernelsu_partial: true });
  assert.equal(mark.hidden, true);
  cards.updateCard(card, inst);
  assert.equal(mark.hidden, true);
});

test('without the official module or imported files, no instance menu offers KernelSU', async () => {
  for (const state of [undefined, 'none', 'mac']) {
    const { ksu } = await menuFor(state && KSU[state]);
    assert.deepEqual(ksu, [], String(state));
  }
});

test('with the files imported, or the official module downloadable, the menu offers 启用 KernelSU', async () => {
  for (const state of ['ready', 'download']) {
    const m = await menuFor(KSU[state]);
    assert.deepEqual(m.ksu, ['启用 KernelSU（实验）…'], state);
  }
});

test('an instance that has KernelSU keeps its items, 移除 above all, whatever the root offers', async () => {
  const on = await menuFor(KSU.none, { kernelsu: true });
  assert.deepEqual(on.ksu, ['导入 KernelSU 模块…', '移除 KernelSU…']);
  const partial = await menuFor(KSU.none, { kernelsu_partial: true });
  assert.deepEqual(partial.ksu, ['移除 KernelSU…']);
  const offered = await menuFor(KSU.ready, { kernelsu_partial: true });
  assert.deepEqual(offered.ksu, ['启用 KernelSU（实验）…', '移除 KernelSU…']);
});

// ---- 电脑检查 (panels.js): the KernelSU block

async function check(ksu) {
  const r = { dialogs: [], toasts: [], errors: [], boxes: [] };
  const box = () => ({ el: h('section'), download: h('button'), own: h('button'), get: h('button') });
  const m = await load('panels.js', {
    'dom.js': dom,
    'api.js': { api: { get: async () => ({ ready: true, items: [], components: [] }) } },
    'ui.js': dialogs(r),
    'diagnostics.js': {
      openComponentFetch: noop, activeJob: () => null, latestJob: () => null, progressText: () => '',
      loadDiagnostics: async () => {}, storeBox: box, fillStoreBox: noop,
      ksuBox: () => { const b = box(); r.boxes.push(b); return b; }, fillKSUBox: b => { b.filled = (b.filled || 0) + 1; },
    },
    'format.js': { ...Object.fromEntries(FORMAT.map(k => [k, noop])), KIND: {}, KIND_ICON: {}, STATE: {}, STATE_TONE: {} },
    'actions.js': { openFolder: noop, cancelJob: noop },
  });
  m.S.components = components(ksu);
  m.mod.openCheck({ ksu: true });
  await turns();
  return { ...r, S: m.S, ksu: r.boxes[0] };
}

test('电脑检查 shows the KernelSU block only where the root offers it', async () => {
  for (const [state, shown] of [['none', false], ['mac', false], ['ready', true], ['download', true]]) {
    const c = await check(KSU[state]);
    assert.equal(c.ksu.el.hidden, !shown, state);
    assert.equal(!!c.ksu.filled, shown, state);
  }
});

// ---- the block itself (diagnostics.js)

async function ksuBlock(ksu) {
  const r = { dialogs: [], toasts: [], errors: [], posts: [] };
  const m = await load('diagnostics.js', {
    'dom.js': dom,
    'api.js': { api: { get: async () => components(ksu), post: async path => { r.posts.push(path); return { id: 'j1', kind: 'ksu-import', index: -1, state: 'running' }; } } },
    'ui.js': dialogs(r),
    'panels.js': { openCheck: noop },
    'actions.js': { onJob: noop, notifyJob: noop, cancelJob: noop, importAdvice: e => e.advice || '' },
  });
  m.S.components = components(ksu);
  return { ...r, b: m.mod.ksuBox(), D: m.mod };
}

test('KernelSU component status shows the acquisition source and the LKM verification independently', async () => {
  const official = await ksuBlock({ ...KSU.ready, source: 'download', lkm_verification: 'official' });
  assert.match(official.b.state.textContent, /正式发布的校验值/);
  assert.match(official.b.state.textContent, /通过下载取得/);

  const local = await ksuBlock({ ...KSU.ready, source: 'import', lkm_verification: 'trusted' });
  assert.match(local.b.state.textContent, /仅按本地记录的校验值/);
  assert.match(local.b.state.textContent, /通过导入取得/);
  assert.doesNotMatch(local.b.state.textContent, /正式发布的校验值/);

  const legacy = await ksuBlock({ ...KSU.ready, source: '', lkm_verification: 'official' });
  assert.match(legacy.b.state.textContent, /内核模块来源未知/);
  assert.match(legacy.b.state.textContent, /正式发布的校验值/);
});

test('the block says what enabling risks and the way back, and names no module', async () => {
  const { b, D } = await ksuBlock(KSU.download);
  const text = b.el.textContent;
  assert.match(text, /游戏和应用可能检测到 root/);
  assert.match(text, /拒绝运行或处罚账号/);
  assert.match(text, /以 root 运行/);
  assert.match(text, /「移除 KernelSU…」/);
  assert.match(text, /modavd ksu <编号> uninstall/);
  assert.doesNotMatch(text, /ReZygisk|LSPosed|Zygisk|Vector/);
  assert.ok(text.includes(D.KSU_RISK));
});

test('the block says the known shutdown issue and links it', async () => {
  const { b } = await ksuBlock(KSU.download);
  const text = b.el.textContent;
  assert.match(text, /已知问题/);
  assert.match(text, /每次关机会多等几秒/);
  assert.match(text, /磁盘检查/);
  assert.match(text, /ModAVD\/ModAVD#309/);
  assert.doesNotMatch(text, /\{issue\}|不会丢/);
  const link = all(b.el).find(x => x.tagName === 'A' && x.getAttribute('href') === 'https://github.com/ModAVD/ModAVD/issues/309');
  assert.ok(link, 'a link to the issue');
  assert.equal(link.textContent, 'ModAVD/ModAVD#309');
  assert.equal(link.getAttribute('target'), '_blank');
});

test('the block says the known performance issue and links it', async () => {
  const { b } = await ksuBlock(KSU.download);
  const text = b.el.textContent;
  assert.match(text, /系统调用会变慢/);
  assert.match(text, /性能会比不启用时低一些/);
  assert.match(text, /ModAVD\/ModAVD#311/);
  assert.doesNotMatch(text, /\{issue\}|%/); // no placeholder left, no figure
  const link = all(b.el).find(x => x.tagName === 'A' && x.getAttribute('href') === 'https://github.com/ModAVD/ModAVD/issues/311');
  assert.ok(link, 'a link to the issue');
  assert.equal(link.textContent, 'ModAVD/ModAVD#311');
  assert.equal(link.getAttribute('target'), '_blank');
  assert.equal(link.getAttribute('rel'), 'noopener noreferrer');
  // each known issue on its own line, the performance one after the shutdown one
  const span = all(b.el).find(x => x.childNodes.includes(link));
  const kids = [...span.childNodes];
  const i309 = kids.findIndex(x => x.tagName === 'A' && x.textContent === 'ModAVD/ModAVD#309');
  const i311 = kids.indexOf(link);
  assert.ok(i309 >= 0 && i311 > i309, 'performance issue after the shutdown one');
  assert.ok(kids.slice(i309 + 1, i311).some(x => x.tagName === 'BR'), 'on its own line');
});

test('下载 KernelSU 组件 can be clicked only when the official module can be downloaded', async () => {
  const off = await ksuBlock(KSU.ready);
  assert.equal(off.b.download.disabled, true);
  const on = await ksuBlock(KSU.download);
  assert.equal(on.b.download.disabled, false);
  await on.b.download.dispatch('click');
  assert.deepEqual(on.posts, ['/api/components/fetch-ksu']);
});

// ---- the question before 启用 (kernelsu.js)

async function kernelsu(ksu) {
  const r = { dialogs: [], toasts: [], errors: [], checks: [], posts: [] };
  let S;
  const m = await load('kernelsu.js', {
    'dom.js': dom,
    'api.js': { api: { get: async () => ({ modules: [] }) } },
    'ui.js': dialogs(r),
    'format.js': { quoted: (inst, i) => `「实例 ${i}」` },
    'diagnostics.js': { loadDiagnostics: async () => { S.components = components(ksu); }, ksuRiskNote: () => h('div', { text: '风险说明（替身）' }) },
    'panels.js': { openCheck: o => r.checks.push(o) },
    'actions.js': { ksuInstall: (i, onErr) => r.posts.push(['install', i, onErr]), ksuUninstall: (i, purge) => r.posts.push(['uninstall', i, purge]) },
  });
  S = m.S;
  S.list = { instances: [{ index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', running: false }] };
  return { ...r, open: m.mod.openKernelSU };
}

test('启用 asks with the risks and the way back; 移除 does not repeat them', async () => {
  const k = await kernelsu(KSU.ready);
  await k.open(3, 'install');
  assert.equal(k.dialogs.length, 1);
  const body = k.dialogs[0].options.body.textContent;
  assert.match(body, /风险说明（替身）/);
  assert.match(body, /实验功能/);
  assert.equal(k.dialogs[0].options.focus, '.dlg-foot .btn-ghost'); // not the issue link in the warning
  k.dialogs[0].options.onSubmit();
  assert.equal(k.posts[0][0], 'install');
  await k.open(3, 'uninstall');
  assert.doesNotMatch(k.dialogs[1].options.body.textContent, /风险说明/);
});

test('启用 without the files leads to the block, which may download them', async () => {
  const k = await kernelsu(KSU.download);
  await k.open(3, 'install');
  assert.equal(k.dialogs.length, 0);
  assert.equal(k.posts.length, 0);
  assert.equal(k.checks.length, 1);
  assert.match(k.toasts[0].text, /下载或导入/);
});
