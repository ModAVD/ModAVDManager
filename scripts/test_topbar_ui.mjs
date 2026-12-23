// Run: node --experimental-vm-modules --test scripts/test_topbar_ui.mjs
// The top bar's three entries (ModAVD/ModAVD#381, changed by the maintainer on 12-02): 组件 (电脑检查 and the required
// components above, the optional ones below), 问题反馈 (导出日志, 最近任务和消息) and 设置 (更新, 通用). No banner on
// the main page while the root cannot boot: the 组件 chip turns red and glows instead, and a refused 开机 opens 组件.
// Runs the page's own modules, stubbing only their browser / HTTP neighbours (the small DOM of test_kernelsu_ui.mjs).
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import vm from 'node:vm';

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

test('game import reflects parent selection in loaded and newly opened resource folders', async () => {
  const r = { dialogs: [], toasts: [], errors: [] };
  const imports = [];
  const resources = new Map([
    ['', [{ name: 'files', directory: true }, { name: 'files-extra', directory: true }]],
    ['files', [{ name: 'Unity', directory: true }, { name: 'save.dat', directory: false }]],
    ['files/Unity', [{ name: 'assets.bin', directory: false }]],
  ]);
  const { mod } = await load('game-import.js', {
    'dom.js': dom,
    'ui.js': dialogs(r),
    'i18n.js': { t: text => text },
    'store.js': { instance: i => ({ index: i }) },
    'format.js': { quoted: (_inst, i) => String(i), fmtBytes: n => String(n), importPartialHint: d => d.join(','), importUnreadableHint: n => String(n) },
    'actions.js': { importGames: (...args) => imports.push(JSON.parse(JSON.stringify(args))) },
    'api.js': {
      api: { get: async () => [{ kind: 'mumu', index: 2, installation: 'fixture', name: 'Source' }] },
      request: async (_method, _url, body) => body.path == null ? ['example.game'] : resources.get(body.path),
    },
  }, { AbortController });
  await mod.openGameImport(3);
  const { body, onSubmit } = r.dialogs[0].options;
  const source = all(body).find(el => el.tagName === 'SELECT');
  source.value = '0';
  await source.onchange();
  const [, game] = all(body).filter(el => el.tagName === 'INPUT');
  const check = path => all(body).find(el => el.getAttribute('aria-label') === path);
  const detail = name => all(body).find(el => el.tagName === 'DETAILS' && el.firstChild.textContent === name);
  const select = (input, checked) => { input.checked = checked; input.onchange(); };
  const expand = async tree => { tree.open = true; await tree.ontoggle(); };
  select(game, true);
  await expand(all(body).find(el => el.tagName === 'DETAILS'));
  const parent = check('files');
  const other = check('files-extra');
  select(parent, true);
  await expand(detail('files'));
  await expand(detail('Unity'));
  const unity = check('files/Unity');
  const save = check('files/save.dat');
  const asset = check('files/Unity/assets.bin');
  assert.deepEqual([unity, save, asset].map(el => [el.checked, el.disabled]), [[true, true], [true, true], [true, true]]);
  assert.deepEqual([other.checked, other.disabled], [false, false]);
  select(parent, false);
  assert.deepEqual([unity, save, asset].map(el => [el.checked, el.disabled]), [[false, false], [false, false], [false, false]]);
  select(unity, true);
  select(parent, true);
  assert.equal(detail('files').open, true);
  select(parent, false);
  assert.deepEqual([unity.checked, unity.disabled], [true, false]);
  assert.deepEqual([asset.checked, asset.disabled], [true, true]);
  select(parent, true);
  onSubmit();
  assert.deepEqual(imports, [[3, { player: 'mumu', source: 2, installation: 'fixture' },
    [{ package: 'example.game', overwrite: false, data: ['files'] }]]]);
  assert.deepEqual(r.errors, []);
});

// The dialog asks for the sources of its own instance (?target=) and sends that instance with every browse, so the
// back end can leave out a local source for a classic target (and refuse to start one): stubbed here the way the back
// end answers, a classic target 3 sees no local ModAVD source and a new-engine target 4 does.
test('game import lists the sources for its own target and browses with it', async () => {
  const run = async target => {
    const r = { dialogs: [], toasts: [], errors: [] };
    const urls = [];
    const browses = [];
    const { mod } = await load('game-import.js', {
      'dom.js': dom,
      'ui.js': dialogs(r),
      'i18n.js': { t: text => text },
      'store.js': { instance: i => ({ index: i }) },
      'format.js': { quoted: (_inst, i) => String(i), fmtBytes: n => String(n), importPartialHint: d => d.join(','), importUnreadableHint: n => String(n) },
      'actions.js': { importGames: noop },
      'api.js': {
        api: {
          get: async url => {
            urls.push(url);
            const local = url.endsWith('?target=4') ? [{ kind: 'modavd', index: 1, name: 'Local' }] : [];
            return [{ kind: 'mumu', index: 2, installation: 'fixture', name: 'Source' }, ...local];
          },
        },
        request: async (_method, _url, body) => { browses.push(JSON.parse(JSON.stringify(body))); return ['example.game']; },
      },
    }, { AbortController });
    await mod.openGameImport(target);
    const { body } = r.dialogs[0].options;
    const source = all(body).find(el => el.tagName === 'SELECT');
    const labels = all(source).filter(el => el.tagName === 'OPTION').map(el => el.textContent);
    return { urls, browses, labels, source, errors: r.errors };
  };
  const classic = await run(3);
  assert.deepEqual(classic.urls, ['/api/game-sources?target=3']);
  assert.equal(classic.labels.some(text => text.includes('本机 ModAVD')), false, classic.labels.join('|'));
  assert.equal(classic.labels.length, 2);
  const next = await run(4);
  assert.deepEqual(next.urls, ['/api/game-sources?target=4']);
  assert.equal(next.labels.some(text => text.includes('本机 ModAVD')), true, next.labels.join('|'));
  next.source.value = '1';
  await next.source.onchange();
  assert.deepEqual(next.browses, [{ player: 'modavd', source: 1, target: 4, names: true }]);
  assert.deepEqual(next.errors, []);
});
test('game import hint says a local instance moves the whole directories', async () => {
  const r = { dialogs: [], toasts: [], errors: [] };
  const { mod } = await load('game-import.js', {
    'dom.js': dom,
    'ui.js': dialogs(r),
    'i18n.js': { t: text => text },
    'store.js': { instance: i => ({ index: i }) },
    'format.js': { quoted: (_inst, i) => String(i), fmtBytes: n => String(n), importPartialHint: d => d.join(','), importUnreadableHint: n => String(n) },
    'actions.js': { importGames: noop },
    'api.js': {
      api: { get: async () => [{ kind: 'mumu', index: 2, installation: 'fixture', name: 'Source' },
        { kind: 'modavd', index: 0, name: 'Local' }] },
      request: async () => ['example.game'],
    },
  }, { AbortController });
  await mod.openGameImport(3);
  const { body } = r.dialogs[0].options;
  const source = all(body).find(el => el.tagName === 'SELECT');
  const hint = () => all(body).find(el => el.tagName === 'P').textContent;
  source.value = '0';
  await source.onchange();
  assert.match(hint(), /Android\/data 里勾选的文件夹会原样复制/);
  source.value = '1';
  await source.onchange();
  assert.match(hint(), /整份 Android\/data\/<包名> 和 Android\/obb\/<包名>/);
  assert.match(hint(), /覆盖导入/);
  assert.doesNotMatch(hint(), /勾选的文件夹会原样复制/);
  source.value = '0';
  await source.onchange();
  assert.match(hint(), /Android\/data 里勾选的文件夹会原样复制/);
  assert.deepEqual(r.errors, []);
});

// The confirm step of an import: one line with the time of the ticked apps and resource folders, asked of the back end at
// every change. A local ModAVD source's listing has the sizes, so they go back with the request; for MuMu and LDPlayer
// the back end counts them on the source, so the request names the apps and the folders. While it counts the line says
// so; an answer for an older tick is dropped; a request that fails only leaves the line out. The page's own words.
const tstub = { t: (text, vars) => vars ? text.replace(/\{(\w+)\}/g, (_, k) => vars[k]) : text };

async function estimateDialog({ estimate, rows, players = [{ kind: 'modavd', index: 1, name: 'Local' }] } = {}) {
  const r = { dialogs: [], toasts: [], errors: [], imports: [] };
  const estimates = [];
  const apps = [
    { package: 'a.game', name: 'A', apk_bytes: 1000, resource_bytes: 9000 },
    { package: 'b.game', name: 'B', apk_bytes: 100, resource_bytes: 0 },
  ];
  const resources = new Map([
    ['', [{ name: 'files', directory: true }, { name: 'obb', directory: true }]],
    ['files', [{ name: 'Unity', directory: true }, { name: 'save.dat', directory: false }]],
  ]);
  const { mod } = await load('game-import.js', {
    'dom.js': dom,
    'ui.js': dialogs(r),
    'i18n.js': tstub,
    'store.js': { instance: i => ({ index: i }) },
    'format.js': { quoted: (_inst, i) => String(i), fmtBytes: n => String(n), importPartialHint: d => d.join(','), importUnreadableHint: n => String(n) },
    'actions.js': { importGames: (...args) => r.imports.push(JSON.parse(JSON.stringify(args))) },
    'api.js': {
      api: { get: async () => players },
      request: async (method, url, body, opts) => {
        if (url === '/api/game-sources/estimate') {
          estimates.push({ body: JSON.parse(JSON.stringify(body)), signal: opts?.signal });
          return estimate(estimates.length - 1);
        }
        if (body.package == null && rows) return rows;
        if (body.player === 'modavd') return apps;
        return body.package == null ? ['a.game', 'b.game'] : resources.get(body.path);
      },
    },
  }, { AbortController });
  await mod.openGameImport(4);
  const { body } = r.dialogs[0].options;
  const source = all(body).find(el => el.tagName === 'SELECT');
  source.value = '0';
  await source.onchange();
  return {
    r, estimates, source, body,
    bodies: () => estimates.map(e => e.body),
    eta: all(body).find(el => el.className.includes('game-import-eta')),
    tick(index, checked = true) {
      const input = all(body).filter(el => el.tagName === 'INPUT' && !el.getAttribute('aria-label'))[index + 1]; // [0] is the overwrite box; the folders' boxes have a label
      input.checked = checked;
      input.onchange();
    },
    check: path => all(body).find(el => el.getAttribute('aria-label') === path),
    detail: name => all(body).find(el => el.tagName === 'DETAILS' && el.firstChild.textContent === name),
    async expand(tree) { tree.open = true; await tree.ontoggle(); },
    submit: () => r.dialogs[0].options.onSubmit(),
  };
}
const mumuPlayers = [{ kind: 'mumu', index: 2, installation: 'fixture', name: 'Source' }];

test('game import confirm step shows the time of the ticked apps of a local source', async () => {
  const d = await estimateDialog({ estimate: async () => ({ seconds: 300 }) });
  assert.ok(d.eta, 'the line is in the dialog');
  assert.equal(d.eta.hidden, true, 'nothing ticked: no line');
  d.tick(0);
  assert.equal(d.eta.hidden, false);
  assert.equal(d.eta.textContent, '正在估算…', 'while the answer is on its way');
  await turns();
  assert.equal(d.eta.textContent, '预计用时：约 5 分钟');
  assert.deepEqual(d.bodies(), [{ player: 'modavd', source: 1, target: 4,
    games: [{ package: 'a.game', apk_bytes: 1000, resource_bytes: 9000 }] }]);
  d.tick(1);
  await turns();
  assert.deepEqual(d.bodies()[1].games.map(g => g.package), ['a.game', 'b.game']);
  d.tick(0, false);
  d.tick(1, false);
  await turns();
  assert.equal(d.eta.hidden, true, 'nothing ticked again');
  assert.equal(d.estimates.length, 3, 'unticking the last one asks nothing');
  assert.deepEqual(d.r.errors, []);
});

test('game import estimate line: the words for a minute, minutes and hours', async () => {
  for (const [seconds, text] of [[20, '预计用时：不到 1 分钟'], [89, '预计用时：约 1 分钟'], [307, '预计用时：约 5 分钟'], [4500, '预计用时：约 1 小时 15 分钟'], [7200, '预计用时：约 2 小时']]) {
    const d = await estimateDialog({ estimate: async () => ({ seconds }) });
    d.tick(0);
    await turns();
    assert.equal(d.eta.textContent, text);
  }
});

test('game import estimate line keeps the answer of the last tick and gives up the ones before', async () => {
  const waiting = [];
  const d = await estimateDialog({ estimate: () => new Promise(resolve => waiting.push(resolve)) });
  d.tick(0);
  d.tick(1);
  await turns();
  assert.equal(d.estimates[0].signal.aborted, true, 'the first request is given up when the ticks change');
  assert.equal(d.estimates[1].signal.aborted, false);
  waiting[1]({ seconds: 600 }); // the answer for both apps comes first
  await turns();
  waiting[0]({ seconds: 120 }); // the one for the first app alone, late
  await turns();
  assert.equal(d.eta.textContent, '预计用时：约 10 分钟');
  // a source change drops what was in flight
  const late = [];
  const again = await estimateDialog({ estimate: () => new Promise(resolve => late.push(resolve)) });
  again.tick(0);
  again.source.value = '';
  await again.source.onchange();
  assert.equal(again.estimates[0].signal.aborted, true);
  late[0]({ seconds: 300 });
  await turns();
  assert.equal(again.eta.hidden, true);
});

// Closing the dialog gives the count up too: the page does not keep a request the back end would answer to nobody.
test('game import gives up the estimate request when the dialog closes', async () => {
  const waiting = [];
  const d = await estimateDialog({ estimate: () => new Promise(resolve => waiting.push(resolve)) });
  d.tick(0);
  await turns();
  assert.equal(d.estimates[0].signal.aborted, false, 'the count is on its way');
  d.r.dialogs[0].close();
  assert.equal(d.estimates[0].signal.aborted, true, 'closing the dialog gives up the count');
  waiting[0]({ seconds: 300 });
  await turns();
  assert.equal(d.eta.textContent, '正在估算…', 'a late answer changes nothing');
});

test('game import estimate line is left out when the request fails, and never holds the import back', async () => {
  const failing = await estimateDialog({ estimate: async () => { throw new Error('boom'); } });
  failing.tick(0);
  assert.equal(failing.eta.textContent, '正在估算…');
  await turns();
  assert.equal(failing.eta.hidden, true);
  assert.deepEqual(failing.r.errors, [], 'a failed hint is not an error toast');
  assert.deepEqual(failing.r.toasts, []);
  failing.submit();
  assert.equal(failing.r.imports.length, 1, 'the import goes ahead');
  // after an answer, a failing tick hides the old line instead of keeping a stale time
  let n = 0;
  const flaky = await estimateDialog({ estimate: async () => { if (n++) throw new Error('boom'); return { seconds: 300 }; } });
  flaky.tick(0);
  await turns();
  assert.equal(flaky.eta.hidden, false);
  flaky.tick(1);
  await turns();
  assert.equal(flaky.eta.hidden, true);
  // an estimate that never comes (a source that counts for minutes) leaves the line saying so and the import free
  const slow = await estimateDialog({ estimate: () => new Promise(() => {}) });
  slow.tick(0);
  await turns();
  assert.equal(slow.eta.textContent, '正在估算…');
  slow.submit();
  assert.equal(slow.r.imports.length, 1);
  assert.equal(slow.estimates[0].signal.aborted, true, 'the import gives up the count the page waits for');
});

test('game import estimate of a MuMu or LDPlayer app: the app and its folders go to the back end', async () => {
  const d = await estimateDialog({ estimate: async () => ({ seconds: 700 }), players: mumuPlayers });
  assert.equal(d.eta.hidden, true);
  d.tick(0);
  assert.equal(d.eta.textContent, '正在估算…');
  await turns();
  assert.equal(d.eta.textContent, '预计用时：约 12 分钟');
  // an app with no folder picked still has its APK and OBB to move
  assert.deepEqual(d.bodies(), [{ player: 'mumu', source: 2, installation: 'fixture', target: 4, games: [{ package: 'a.game', data: [] }] }]);
  // ticking a folder in its tree asks again, with the folder; a parent covers what is below it
  await d.expand(all(d.body).find(el => el.tagName === 'DETAILS'));
  d.check('files').checked = true;
  d.check('files').onchange();
  await turns();
  assert.deepEqual(d.bodies().at(-1).games, [{ package: 'a.game', data: ['files'] }]);
  await d.expand(d.detail('files'));
  d.check('files/Unity').checked = true; // under a ticked parent: it is not sent on its own
  d.check('files/Unity').onchange();
  await turns();
  assert.deepEqual(d.bodies().at(-1).games, [{ package: 'a.game', data: ['files'] }]);
  d.check('files').checked = false;
  d.check('files').onchange();
  await turns();
  assert.deepEqual(d.bodies().at(-1).games, [{ package: 'a.game', data: ['files/Unity'] }]);
  // a second app joins; only ticked apps are asked about
  d.tick(1);
  await turns();
  assert.deepEqual(d.bodies().at(-1).games, [{ package: 'a.game', data: ['files/Unity'] }, { package: 'b.game', data: [] }]);
  // what the estimate asks is what the import sends
  d.submit();
  assert.deepEqual(d.r.imports[0][2], [{ package: 'a.game', overwrite: false, data: ['files/Unity'] }, { package: 'b.game', overwrite: false, data: [] }]);
  assert.equal(d.estimates.at(-1).signal.aborted, true, 'the count of the page is given up when the import starts');
  assert.deepEqual(d.r.errors, []);
});

test('game import estimate line goes away with the ticks of a MuMu app, and a failing count leaves it out', async () => {
  let fail = false;
  const d = await estimateDialog({ estimate: async () => { if (fail) throw new Error('boom'); return { seconds: 90 }; }, players: mumuPlayers });
  d.tick(0);
  await turns();
  assert.equal(d.eta.textContent, '预计用时：约 2 分钟');
  fail = true;
  await d.expand(all(d.body).find(el => el.tagName === 'DETAILS'));
  d.check('obb').checked = true;
  d.check('obb').onchange();
  await turns();
  assert.equal(d.eta.hidden, true);
  d.tick(0, false);
  await turns();
  assert.equal(d.eta.hidden, true);
  assert.deepEqual(d.r.errors, []);
});
// The words of the line: the same numbers as emu.ImportDurationText (internal/emu/import_eta_test.go has this table).
test('import estimate words: under a minute, minutes, hours', async () => {
  const { mod } = await load('import-eta.js', { 'i18n.js': tstub });
  for (const [sec, text] of [[NaN, '不到 1 分钟'], [-4, '不到 1 分钟'], [0, '不到 1 分钟'], [1, '不到 1 分钟'], [59.9, '不到 1 分钟'], [60, '约 1 分钟'], [89, '约 1 分钟'],
    [90, '约 2 分钟'], [300, '约 5 分钟'], [307, '约 5 分钟'], [3569, '约 59 分钟'], [3570, '约 1 小时'], [3600, '约 1 小时'], [4800, '约 1 小时 20 分钟'],
    [4829, '约 1 小时 20 分钟'], [7500, '约 2 小时 5 分钟'], [Infinity, '约 100 小时'], [1e12, '约 100 小时']]) {
    assert.equal(mod.etaText(sec), text, String(sec));
  }
  assert.equal(mod.estimateText(300), '预计用时：约 5 分钟');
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

// ---- game picker

async function gamePicker(get, play) {
  const r = { dialogs: [] };
  const m = await load('play.js', {
    'api.js': { api: { get } }, 'dom.js': dom, 'ui.js': dialogs(r),
    'actions.js': { play }, 'format.js': { label: () => 'Device 3' },
  }, { AbortController });
  m.mod.openGame({ index: 3, status: 'online' });
  return r.dialogs[0];
}

test('play offers user packages, keeps a typed activity and sends one start', async () => {
  let reply, signal;
  const calls = [];
  const ctl = await gamePicker((path, opt) => {
    assert.equal(path, '/api/instances/3/packages');
    signal = opt.signal;
    return new Promise(resolve => { reply = resolve; });
  }, async (...args) => { calls.push(args); return { id: 'ok' }; });
  const { body, onSubmit } = ctl.options;
  const input = all(body).find(el => el.tagName === 'INPUT');
  input.value = 'com.manual.game/.Main';
  await input.dispatch('input');
  reply({ packages: [{ package: 'com.example.game', name: 'Example' }, { package: 'com.system', system: true }] });
  await turns();
  assert.equal(input.value, 'com.manual.game/.Main');
  assert.doesNotMatch(body.textContent, /com.system/);
  assert.match(body.textContent, /Example/);
  await Promise.all([onSubmit(), onSubmit()]);
  assert.deepEqual(calls, [[3, 'com.manual.game/.Main']]);
  assert.equal(ctl.closed, true);
  assert.equal(signal.aborted, true);
});

test('play picks a package, retains it on refusal and accepts manual input while offline', async () => {
  const calls = [];
  const ctl = await gamePicker(async () => ({ cached: true, packages: [{ package: 'com.example.game' }] }),
    async (...a) => { calls.push(a); });
  await turns();
  const { body, onSubmit } = ctl.options;
  assert.match(body.textContent, /上次记录的应用/);
  await all(body).find(el => el.tagName === 'BUTTON').dispatch('click');
  await onSubmit();
  assert.deepEqual(calls, [[3, 'com.example.game']]);
  assert.equal(ctl.closed, false);
  const manual = await gamePicker(async () => { throw Error('offline'); }, async (...a) => { calls.push(a); return {}; });
  await turns();
  assert.match(manual.options.body.textContent, /offline/);
  await manual.options.onSubmit();
  assert.equal(calls.length, 1);
  const input = all(manual.options.body).find(el => el.tagName === 'INPUT');
  input.value = ' com.manual.game ';
  await input.dispatch('input');
  await manual.options.onSubmit();
  assert.deepEqual(calls[1], [3, 'com.manual.game']);
});

// ---- panels.js: the two dialogs and the chip

// what the back end keeps for the page (GET / PUT /api/page-state), shared by the loads that pass the same one: the next start
// of the manager
const storage = (seen = []) => ({ seen });

async function panels({ running = null, kept = null } = {}) {
  const r = { dialogs: [], toasts: [], errors: [], fetches: 0, settings: [] };
  const m = await load('panels.js', {
    'pane.js': { openPane: (...a) => r.settings.push(a) },
    'dom.js': dom,
    'api.js': { api: { get: async path => (path === '/api/page-state' ? { seen: [...kept.seen] } : {}), post: async () => ({}),
      put: async (path, { see = [], unsee = [] }) => { assert.equal(path, '/api/page-state'); kept.seen = [...kept.seen.filter(k => ![...see, ...unsee].includes(k)), ...see].slice(-200); } } },
    'ui.js': dialogs(r),
    'diagnostics.js': {
      openComponentFetch: (o) => { r.fetches++; (r.fetchArgs ||= []).push(o); }, activeJob: kind => (running && running.kind === kind ? running : null), latestJob: () => null, progressText: () => '42%',
      createExportPanel: () => ({ body: h('div', { class: 'export-stub', text: 'EXPORT' }), dispose: noop }),
      loadDiagnostics: async () => {},
      storeBox: () => ({ el: h('section', { class: 'store-box', text: 'Google Play 商店服务' }) }), fillStoreBox: noop,
      ksuBox: () => ({ el: h('section', { class: 'store-box', text: 'KernelSU' }), download: h('button'), own: h('button') }), fillKSUBox: noop,
    },
    'actions.js': { openFolder: noop, cancelJob: noop },
  }, kept ? { addEventListener: noop, clearTimeout: noop, setTimeout: fn => { setImmediate(fn); } } : {});
  if (kept) await m.ns('pagestate.js').loadPageState(noop);
  return Object.assign(r, { P: m.mod, S: m.S, ns: m.ns });
}

const NEXT_IMAGE_NAME = '系统镜像 Android 37.0 Google Play x86_64';
const CLASSIC_IMAGE_NAME = '系统镜像 Android 14 Google APIs x86_64';

const READY = {
  ready: true,
  items: [{ id: 'accel', title: '硬件加速', ok: true, blocking: true, reason: 'ok' }, { id: 'components', title: '组件', ok: true, blocking: true, reason: 'ok' }],
  components: [{ id: 'adb', name: '平台工具（adb）', installed: true }, { id: 'image', name: '系统镜像', installed: true }],
};
const MISSING = {
  ready: false,
  items: [{ id: 'accel', title: '硬件加速', ok: true, blocking: true, reason: 'ok' },
    { id: 'components', title: '组件', ok: false, blocking: true, reason: '这个目录里缺少：平台工具（adb）、系统镜像 Android 37.0 Google Play x86_64', advice: '补全' },
    { id: 'gpu', title: '显卡', ok: false, blocking: true, reason: 'no gpu' }],
  components: [{ id: 'platform-tools', name: '平台工具（adb）', installed: false },
    { id: 'emulator', name: 'Android 模拟器（emulator）', installed: true },
    { id: 'system-image', name: NEXT_IMAGE_NAME, installed: false },
    { id: 'classic-system-image', name: CLASSIC_IMAGE_NAME, version: '14', installed: true }],
  system_image: { choice: false, satisfied_by: ['classic'], images: [
    { kind: 'next', name: NEXT_IMAGE_NAME, installed: false }, { kind: 'classic', name: CLASSIC_IMAGE_NAME, installed: true }] },
  engine_checks: [{ kind: 'classic', ready: true }, { kind: 'next', ready: false, missing: ['system-image'] }],
};
const OPTIONAL = { components: [], play_store: { ready: false }, kernelsu: { install_supported: true, ready: false, download_available: true } };

const titles = dlg => all(dlg.options.body).filter(x => x.tagName === 'H3').map(x => x.textContent);

test('组件 has 电脑检查 above (the items, the required components, 补全组件) and 可选组件 below (the store, KernelSU)', async () => {
  const p = await panels();
  p.S.check = MISSING;
  p.S.components = OPTIONAL;
  p.P.openComponents();
  const d = p.dialogs[0];
  assert.equal(d.options.title, '组件');
  assert.deepEqual(titles(d), ['电脑检查', '可选组件']);
  const [check, optional] = all(d.options.body).filter(x => x.tagName === 'SECTION' && x.className === 'manager-section');
  assert.match(check.textContent, /暂时不能开机/);
  assert.match(check.textContent, /必需组件/);
  assert.match(check.textContent, /补全组件/);
  assert.match(check.textContent, /平台工具（adb）/);
  assert.doesNotMatch(check.textContent, /Google Play 商店服务|KernelSU 组件/);
  assert.match(optional.textContent, /Google Play 商店服务/);
  assert.match(optional.textContent, /KernelSU/);
  // 补全组件 in the 组件 row opens the license dialog
  await all(check).find(x => x.tagName === 'BUTTON' && x.textContent === '补全组件').dispatch('click');
  assert.equal(p.fetches, 1);
});

// The Store files and KernelSU are for Android 14 instances: their rows show only while one exists.
test('the store and KernelSU rows show only while a classic instance exists', async () => {
  const onlyNext = await panels();
  onlyNext.S.check = READY;
  onlyNext.S.components = OPTIONAL;
  onlyNext.S.list = { engines: [{ kind: 'next' }], instances: [{ engine: 'next' }] };
  onlyNext.P.openComponents();
  assert.equal(onlyNext.P.showClassicOptions(onlyNext.S.list), false);
  const boxes = (p) => all(parts(p).optional).filter(x => x.className === 'store-box');
  assert.equal(boxes(onlyNext).length, 2);
  assert.ok(boxes(onlyNext).every(x => x.hidden), 'the store and KernelSU rows are hidden');

  const withClassic = await panels();
  withClassic.S.check = READY;
  withClassic.S.components = OPTIONAL;
  withClassic.S.list = { engines: [{ kind: 'next' }], instances: [{ engine: 'next' }, { engine: 'classic' }] };
  withClassic.P.openComponents();
  assert.equal(withClassic.P.showClassicOptions(withClassic.S.list), true);
  assert.ok(boxes(withClassic).every(x => !x.hidden), 'both rows are shown');
  // not read yet: keep the rows rather than lose a classic instance's options
  assert.equal(withClassic.P.showClassicOptions(null), true);
  // a host without the new engine (macOS, Linux) has classic instances only, and macOS cannot create any: an empty
  // folder still shows the store and KernelSU rows, the store download included
  const noNext = await panels();
  noNext.S.check = READY;
  noNext.S.components = OPTIONAL;
  noNext.S.list = { instances: [] };
  noNext.P.openComponents();
  assert.equal(noNext.P.showClassicOptions(noNext.S.list), true);
  assert.ok(boxes(noNext).every(x => !x.hidden), 'both rows are shown on an empty folder of a host without the new engine');
});

test('组件 opened while the root can boot lands on the top, with no item focused', async () => {
  const p = await panels();
  p.S.check = READY;
  p.S.components = OPTIONAL;
  p.P.openComponents();
  const focused = all(p.dialogs[0].options.body).filter(x => x.focused);
  assert.deepEqual(focused.map(x => x.textContent), ['电脑检查']);
});

test('组件 opened while components are missing lands on the 组件 row; a click event is no target', async () => {
  const p = await panels();
  p.S.check = MISSING;
  p.P.openComponents({ type: 'click' });
  const focused = all(p.dialogs[0].options.body).filter(x => x.focused);
  assert.equal(focused.length, 1);
  assert.equal(focused[0].tagName, 'LI');
  // the row only says how many: 必需组件 below names them, with 补全组件 (once, there)
  assert.match(focused[0].textContent, /^组件未通过缺 2 个必需组件$/);
  assert.doesNotMatch(focused[0].textContent, /补全组件|平台工具/);
});

// ---- the system image is a choice, Android 14 or Android 17 (ModAVD/ModAVD#576; images.js)

// A CheckResult as the page reads it: the required rows are the new engine's
// image (and, with classicRow, a classic instance's Android 14 image under its
// own id), and engine_checks has each engine's own gate. engine: true = the new
// engine is usable; 'marker' = its files are there but the marker does not
// match; false = no engine beyond classic.
// classicOnly: the root has classic instances only, so the new engine's image is no blocker (a hint for new instances)
const IMG = ({ classic = false, next = false, adb = true, engine = true, classicRow = false, classicOnly = false } = {}) => {
  const gate = (kind, image) => {
    const missing = [...(adb ? [] : ['platform-tools']), ...(image ? [] : ['system-image'])];
    // 'marker': every file is there but the engine's marker does not match: no id is missing, its emulator item fails
    return { kind, ready: !missing.length && !(kind === 'next' && engine === 'marker'), ...(missing.length ? { missing } : {}) };
  };
  const met = classicOnly ? adb && classic : adb && next && engine !== 'marker' && engine !== 'missing';
  const components = [
    { id: 'platform-tools', name: '平台工具（adb）', version: '37.0.1', installed: adb },
    { id: 'emulator', name: 'Android 模拟器（emulator）', installed: true },
    { id: 'system-image', name: NEXT_IMAGE_NAME, version: next ? '7' : '', installed: next },
  ];
  if (classicRow) components.push({ id: 'classic-system-image', name: CLASSIC_IMAGE_NAME, version: classic ? '14' : '', installed: classic });
  return {
    ready: met,
    items: [{ id: 'accel', title: '硬件加速', ok: true, blocking: true, reason: 'ok' },
      { id: 'components', title: '组件', ok: classicOnly ? adb && classic : adb && next, blocking: true, reason: met ? 'ok' : '这个目录里缺少：系统镜像', advice: met ? '' : '补全' },
      ...(classicOnly && !next ? [{ id: 'new-instance', title: '新建实例', ok: false, blocking: false, reason: '新建实例还缺：' + NEXT_IMAGE_NAME, advice: '补全' }] : [])],
    components,
    ...(engine ? { engine_checks: [gate('classic', classic), gate('next', next)] } : {}),
    ...(engine !== false ? { system_image: { choice: false, satisfied_by: [], images: [
      { kind: 'next', name: NEXT_IMAGE_NAME, installed: next },
      ...(classicRow ? [{ kind: 'classic', name: CLASSIC_IMAGE_NAME, installed: classic }] : []),
    ] } } : {}),
  };
};

const requiredRows = p => all(parts(p).groups[1]).filter(x => /comp-row/.test(x.className));
const rowCells = row => row.childNodes.map(x => x.textContent);
const optionalRows = p => all(parts(p).optional).filter(x => /\bcomp-row\b|\bopt-row\b/.test(x.className));

test('only Android 17 installed: no banner, no 暂时不能开机, the required image row is Android 17, Android 14 is optional', async () => {
  const p = await panels();
  const chip = h('button');
  p.S.check = IMG({ next: true });
  p.S.components = OPTIONAL;
  p.P.renderComponentsChip(chip);
  assert.ok(!chip.classList.contains('is-alarm'));
  assert.equal(chip.getAttribute('aria-label'), '组件');
  p.P.openComponents();
  const { check, optional, groups } = parts(p);
  const sum = all(check).find(x => /check-sum/.test(x.className));
  assert.match(sum.className, /tone-ok/);
  assert.equal(sum.textContent, '这台电脑可以开机');
  assert.doesNotMatch(check.textContent, /暂时不能开机|缺少|未通过/);
  assert.equal(groups[1].childNodes[0].childNodes[0].textContent, '必需组件3 / 3 已安装');
  assert.deepEqual(requiredRows(p).map(rowCells), [
    ['平台工具（adb）', '37.0.1', '已安装'],
    ['Android 模拟器（emulator）', '', '已安装'],
    [NEXT_IMAGE_NAME, '7', '已安装'],
  ]);
  assert.ok(!/comp-fetch/.test(all(groups[1]).filter(x => !x.hidden).map(x => x.className).join(' ')), 'no 补全组件');
  // No classic instance: the Android 14 image is not listed anywhere.
  assert.equal(optionalRows(p).some(x => /Android 14/.test(x.textContent)), false);
});

test('neither image installed: the required row is the new engine\'s, 缺少, 补全组件 offers its download', async () => {
  const p = await panels();
  p.S.list = { engines: [{ kind: 'next' }], instances: [] };
  const chip = h('button');
  p.S.check = IMG();
  p.S.components = OPTIONAL;
  p.P.renderComponentsChip(chip);
  assert.ok(chip.classList.contains('is-alarm'));
  assert.match(chip.getAttribute('aria-label'), /缺少的组件：系统镜像 Android 37\.0 Google Play x86_64/);
  p.P.openComponents();
  const { check, groups } = parts(p);
  assert.match(all(check).find(x => /check-sum/.test(x.className)).textContent, /暂时不能开机/);
  assert.equal(groups[1].childNodes[0].childNodes[0].textContent, '必需组件2 / 3 已安装');
  assert.deepEqual(requiredRows(p).map(rowCells)[2], [NEXT_IMAGE_NAME, '', '缺少']);
  const fetch = all(groups[1]).find(x => /comp-fetch/.test(x.className));
  assert.equal(fetch.hidden, false);
  assert.match(fetch.textContent, /Android 17 Google Play 镜像（约 2\.2 GB）/);
});

test('the Android 14 image is a required row only with a classic instance', async () => {
  for (const next of [false, true]) {
    const p = await panels();
    p.S.check = IMG({ classic: true, next });
    p.S.components = OPTIONAL;
    p.P.openComponents();
    // the image on disk alone adds nothing: the rows are the new engine's
    assert.deepEqual(requiredRows(p).map(rowCells)[2], [NEXT_IMAGE_NAME, next ? '7' : '', next ? '已安装' : '缺少']);
    assert.equal(requiredRows(p).some(x => /Android 14/.test(x.textContent)), false);
  }
  const p = await panels();
  p.S.check = IMG({ classic: false, next: true, classicRow: true });
  p.S.components = OPTIONAL;
  p.P.openComponents();
  assert.deepEqual(requiredRows(p).map(rowCells).at(-1), [CLASSIC_IMAGE_NAME, '安卓 14 镜像缺失，已不再提供下载', '缺少']);
});

test('only classic instances and only the Android 14 image: no alarm, no 暂时不能开机, a hint that new instances need Android 17', async () => {
  const p = await panels();
  const chip = h('button');
  p.S.check = IMG({ classic: true, classicRow: true, classicOnly: true });
  p.S.components = OPTIONAL;
  p.P.renderComponentsChip(chip);
  assert.ok(!chip.classList.contains('is-alarm'));
  assert.equal(chip.getAttribute('aria-label'), '组件');
  p.P.openComponents();
  const { check } = parts(p);
  const sum = all(check).find(x => /check-sum/.test(x.className)).textContent;
  assert.doesNotMatch(sum, /暂时不能开机/);
  assert.match(sum, /可以开机，有提示/);
  assert.match(check.textContent, /新建实例还缺/);
  // the Android 17 row is for new instances only: a quiet hint, not a red 缺少
  const row = requiredRows(p).find(x => rowCells(x)[0] === NEXT_IMAGE_NAME);
  assert.equal(rowCells(row)[2], '新建需要');
  assert.match(row.childNodes[2].className, /tone-idle/);
  assert.ok(!requiredRows(p).some(x => /tone-err/.test(x.childNodes[2].className)), 'no red row');
});
test('one healthy engine in a mixed root keeps Components quiet and shows the other warning', async () => {
  const p = await panels();
  const chip = h('button');
  p.S.check = IMG({ next: true, classic: true, classicRow: true });
  p.S.check.engine_checks[0].ready = false;
  p.S.check.items.push({ id: 'acceleration-classic', title: '经典引擎硬件虚拟化', ok: false, blocking: false, reason: '经典探测失败' });
  p.S.components = OPTIONAL;
  p.P.renderComponentsChip(chip);
  assert.equal(chip.classList.contains('is-alarm'), false);
  p.P.openComponents();
  const { check } = parts(p);
  assert.match(all(check).find(x => /check-sum/.test(x.className)).textContent, /可以开机，有提示/);
  assert.match(check.textContent, /经典引擎硬件虚拟化.*经典探测失败/);
});

test('a broken Next marker: the required rows stay the new engine\'s', async () => {
  const p = await panels();
  p.S.check = IMG({ next: true, engine: 'marker', classicRow: true });
  p.S.components = OPTIONAL;
  p.P.openComponents();
  const { check } = parts(p);
  assert.match(all(check).find(x => /check-sum/.test(x.className)).textContent, /暂时不能开机/);
  assert.deepEqual(requiredRows(p).map(rowCells).map(x => x[0]), ['平台工具（adb）', 'Android 模拟器（emulator）', NEXT_IMAGE_NAME, CLASSIC_IMAGE_NAME]);
});
// ---- 组件 in one style (ModAVD/ModAVD#381): a state is a pill at a row's right end, a group is a bordered list, a fold
// is fold.js's row with the chevron at its right end

const parts = p => {
  const body = p.dialogs[0].options.body;
  const [check, optional] = all(body).filter(x => x.tagName === 'SECTION' && x.className === 'manager-section');
  const groups = all(check).filter(x => /\bgroup\b/.test(x.className));
  return { body, check, optional, groups, rows: all(groups[0]).filter(x => x.tagName === 'LI'), folds: all(body).filter(x => x.tagName === 'DETAILS') };
};

test('every check row says its state with a pill at its right end and has no icon', async () => {
  const p = await panels();
  p.S.check = { ...MISSING, items: [...MISSING.items, { id: 'vulkan', title: '显卡 Vulkan', ok: false, blocking: false, reason: '没有 Vulkan', advice: '装驱动' }] };
  p.P.openComponents();
  const { rows } = parts(p);
  assert.equal(rows.length, 4);
  for (const row of rows) {
    assert.match(row.className, /\brow\b/);
    assert.ok(!all(row).some(x => x.tagName === 'SVG'), 'no icon in ' + row.textContent);
    const pills = all(row).filter(x => /\bpill\b/.test(x.className));
    assert.equal(pills.length, 1, row.textContent);
    assert.equal(row.childNodes[1], pills[0], 'right after the name');
  }
  const pill = row => all(row).find(x => /\bpill\b/.test(x.className));
  const by = title => rows.find(x => x.childNodes[0].textContent === title);
  assert.equal(pill(by('组件')).textContent, '未通过');
  assert.match(pill(by('组件')).className, /tone-err/);
  // a hint: yellow, not pulsing (nothing runs), and its hover text says it does not block
  assert.equal(pill(by('显卡 Vulkan')).textContent, '提示');
  assert.match(pill(by('显卡 Vulkan')).className, /tone-warn is-still/);
  assert.equal(pill(by('显卡 Vulkan')).title, '不影响开机');
  assert.equal(pill(by('硬件加速')).textContent, '通过');
  // the advice is the row's grey text, no box: what was found, then what to do
  assert.equal(by('显卡 Vulkan').childNodes[2].textContent, '没有 Vulkan。装驱动');
  assert.ok(!all(p.dialogs[0].options.body).some(x => /\badvice\b|ci-state|ci-ic/.test(x.className)));
  // the passed one is in the fold, not among the rows on top
  const [failed] = all(parts(p).groups[0]).filter(x => x.tagName === 'UL');
  assert.deepEqual(failed.childNodes.map(x => x.childNodes[0].textContent), ['组件', '显卡', '显卡 Vulkan']);
});

test('a host without the new engine: 补全组件 offers the classic download (about 1.5 GB)', async () => {
  const p = await panels();
  p.S.check = MISSING;
  p.S.components = OPTIONAL;
  p.P.openComponents();
  assert.match(parts(p).check.textContent, /先显示许可协议，同意后下载（约 1\.5 GB）/);
  assert.doesNotMatch(parts(p).check.textContent, /Android 17/);
});

test('三个框: the check items, 必需组件 with 补全组件 as its last row, 可选组件', async () => {
  const p = await panels();
  p.S.list = { engines: [{ kind: 'next' }], instances: [] };
  p.S.check = MISSING;
  p.S.components = OPTIONAL;
  p.P.openComponents();
  const { check, optional, groups } = parts(p);
  assert.equal(groups.length, 2, 'the check items and 必需组件 under 电脑检查');
  const [items, comps] = groups;
  assert.match(items.textContent, /其余 1 项已通过/);
  const fold = comps.childNodes[0];
  assert.equal(fold.tagName, 'DETAILS');
  assert.equal(fold.open, true, 'unfolded while one is missing');
  assert.equal(fold.childNodes[0].textContent, '必需组件2 / 4 已安装');
  const compRows = all(fold).filter(x => /comp-row/.test(x.className));
  assert.deepEqual(compRows.map(x => x.childNodes.at(-1).textContent), ['缺少', '已安装', '缺少', '已安装']);
  const last = fold.childNodes.at(-1);
  assert.match(last.className, /\brow comp-fetch\b/);
  assert.equal(last.hidden, false);
  assert.match(last.textContent, /先显示许可协议，同意后下载 Android 17 Google Play 镜像（约 2\.2 GB）/);
  assert.equal(all(check).filter(x => x.tagName === 'BUTTON' && x.textContent === '补全组件').length, 1, '补全组件 once');
  assert.ok(all(last).some(x => x.tagName === 'BUTTON' && x.textContent === '补全组件'));
  // the command line is not said here, and the lamp box is gone
  assert.doesNotMatch(check.textContent, /components fetch|modavd\.exe/);
  // when and 重新检查: one small line under the lists
  const foot = check.childNodes.at(-1).childNodes.at(-1);
  assert.match(foot.className, /check-foot/);
  assert.match(foot.textContent, /重新检查/);
  // 可选组件: one list
  const opt = all(optional).filter(x => /\bgroup\b/.test(x.className));
  assert.equal(opt.length, 1);
  assert.match(opt[0].textContent, /Google Play 商店服务/);
  assert.match(opt[0].textContent, /KernelSU/);
});

test('all passed: the verdict alone, quietly; one row 「N 项都已通过」 folded; 必需组件 folded, no 补全组件', async () => {
  const p = await panels();
  p.S.check = READY;
  p.P.openComponents();
  const { check, groups } = parts(p);
  const sum = all(check).find(x => /check-sum/.test(x.className));
  assert.match(sum.className, /tone-ok/);
  assert.equal(sum.textContent, '这台电脑可以开机');
  const [items, comps] = groups;
  const passed = items.childNodes.find(x => x.tagName === 'DETAILS');
  assert.ok(!passed.open);
  assert.equal(passed.childNodes[0].textContent, '2 项都已通过');
  assert.deepEqual(items.childNodes.find(x => x.tagName === 'UL').childNodes, [], 'nothing on top');
  assert.ok(!comps.childNodes[0].open);
  assert.equal(all(comps).find(x => /comp-fetch/.test(x.className)).hidden, true);
});

test('every fold of 组件 is the one of fold.js: the row, the chevron at its right end', async () => {
  const p = await panels();
  p.S.check = MISSING;
  p.S.components = OPTIONAL;
  p.P.openComponents();
  const { folds } = parts(p);
  assert.equal(folds.length, 2, '其余已通过 and 必需组件 (the optional rows are diagnostics.js stubs here)');
  for (const f of folds) {
    assert.match(f.className, /^fold\b/);
    const sum = f.childNodes[0];
    assert.equal(sum.tagName, 'SUMMARY');
    assert.equal(sum.className, 'row fold-head');
    assert.equal(sum.childNodes.at(-1).getAttribute('data-name'), 'chevron');
  }
  const js = await readFile(new URL('fold.js', base), 'utf8');
  assert.match(js, /h\('summary', \{ class: 'row fold-head' \}, head, icon\('chevron', 'fold-chev'\)\)/);
  // one style for the arrow, nowhere else a summary of its own
  const css = await text('app.css');
  assert.match(css, /\.fold\[open\] > \.fold-head > \.fold-chev \{ transform: rotate\(180deg\); \}/);
  assert.doesNotMatch(css, /\.passed summary|\.comps summary|\.ksu-details|\.job summary|\.store-box \{/);
  for (const name of ['panels.js', 'diagnostics.js']) {
    const src = await readFile(new URL(name, base), 'utf8');
    assert.doesNotMatch(src, /h\('summary'/, name + ' builds its folds with fold()');
  }
});

test('while components are fetched, the 组件 row and the missing ones say 正在补全, with the progress in 必需组件', async () => {
  const p = await panels({ running: { id: 'j1', kind: 'components', state: 'running' } });
  p.S.check = MISSING;
  p.P.openComponents();
  const { rows, groups } = parts(p);
  const comp = rows.find(x => x.childNodes[0].textContent === '组件');
  assert.equal(comp.childNodes[1].textContent, '正在补全');
  assert.match(comp.childNodes[1].className, /tone-warn/);
  assert.doesNotMatch(comp.childNodes[1].className, /is-still/);
  const compRows = all(groups[1]).filter(x => /comp-row/.test(x.className));
  assert.deepEqual(compRows.map(x => x.childNodes.at(-1).textContent), ['正在补全', '已安装', '正在补全', '已安装']);
  const fetch = all(groups[1]).find(x => /comp-fetch/.test(x.className));
  const running = all(fetch).find(x => /diag-running/.test(x.className));
  assert.equal(running.hidden, false);
  assert.match(running.textContent, /42%/);
});

test('the three dialogs keep their sections apart by space, not a line', async () => {
  const css = await text('app.css');
  assert.match(css, /\.manager-section \+ \.manager-section \{ margin-top: 28px; \}/);
  assert.doesNotMatch(css, /\.manager-section \+ \.manager-section \{[^}]*border/);
});

// Every test that opens 问题反馈. Remove it with the imports back in place.
test('问题反馈 has only 导出日志 and 最近任务和消息: no check, no components', async () => {
  const p = await panels();
  p.S.check = MISSING;
  p.P.openFeedback();
  const d = p.dialogs[0];
  assert.equal(d.options.title, '问题反馈');
  assert.deepEqual(titles(d), ['导出日志', '最近任务和消息']);
  assert.doesNotMatch(d.options.body.textContent, /电脑检查|必需组件|补全组件|可选组件/);
  assert.match(d.options.body.textContent, /EXPORT/);
  p.P.openActivity();
  assert.equal(p.dialogs.length, 1, 'the same dialog, at 最近任务和消息');
});

test('the 组件 chip glows red while the root cannot boot and says why; plain and unmarked once it can', async () => {
  const p = await panels();
  const chip = h('button');
  p.S.check = MISSING;
  p.P.renderComponentsChip(chip);
  assert.ok(chip.classList.contains('is-alarm'));
  assert.equal(chip.getAttribute('aria-label'), '组件 · 这个目录现在还不能开机。缺少的组件：平台工具（adb）、系统镜像 Android 37.0 Google Play x86_64。显卡未通过');
  assert.equal(chip.title, chip.getAttribute('aria-label'));
  // a blocking item other than the components alone
  p.S.check = { ready: false, items: [{ id: 'accel', title: '硬件加速', ok: false, blocking: true }], components: [] };
  p.P.renderComponentsChip(chip);
  assert.equal(chip.getAttribute('aria-label'), '组件 · 这个目录现在还不能开机。硬件加速未通过');
  p.S.check = READY;
  p.P.renderComponentsChip(chip);
  assert.ok(!chip.classList.contains('is-alarm'));
  assert.equal(chip.getAttribute('aria-label'), '组件');
  assert.doesNotMatch(chip.title, /就绪|通过/);
  // not checked yet (or the check failed to run): not red
  p.S.check = null;
  p.P.renderComponentsChip(chip);
  assert.ok(!chip.classList.contains('is-alarm'));
});

// ---- what went wrong and has not been looked at (problems.js, ModAVD/ModAVD#381): a failed task, a 新建失败 instance with
// no task. The status line lists it (test_notices.mjs); 问题反馈 opens at it, and listed there it is seen

const ROOT_INFO = { version: '0.1.0', root: { root: 'X:\\ModAVD' } };
const MEM = { code: 'insufficient_memory', message: '实例 3 启动失败：电脑内存不足', advice: '请关闭部分程序、调小实例内存' };
const inst = (index, title, more = {}) => ({ index, name: 'mas_' + index, title, status: 'offline', ...more });
const job = (id, kind, index, state, more = {}) => ({ id, kind, index, state, created_at: '2026-12-02T10:0' + id.slice(1) + ':00+01:00', ...more });

async function feedbackPage(o = {}) {
  const p = await panels(o);
  p.S.info = ROOT_INFO;
  p.S.list = { root: 'X:\\ModAVD', instances: [inst(3, '终末地'), inst(4, '星铁', { software_renderer: true, data_space: { state: 'low', message: '数据盘只剩 1 GB' } })] };
  p.problems = () => p.ns('problems.js').problems();
  p.unseen = () => Array.from(p.ns('problems.js').unseenProblems(), x => x.text); // what the status line still lists
  return p;
}

test('English game notices reflect the window result', async () => {
  const messages = JSON.parse(await readFile(new URL('../internal/i18n/locales/en/web.json', import.meta.url), 'utf8'));
  const { mod } = await load('format.js', {}, {
    document: { documentElement: {} },
    fetch: async () => ({ ok: true, json: async () => ({ language: 'en', messages }) }),
  });
  for (const [window, expected] of [
    ['timeout', /Timed out waiting/], ['unavailable', /Could not confirm/], ['drawn', /has drawn a frame/],
  ]) {
    assert.match(mod.gameStatusText({ game: { window } }), expected);
  }
});

// how a start with a game ended, and what both the receipt and the list say about it
const GAME_ENDS = [
  // what 问题反馈 says, and the receipt
  [{ window: 'timeout' }, /绘制超时/, '请在模拟器窗口中查看'],
  [{ window: 'unavailable' }, /尚未确认/, '请在模拟器窗口中查看'],
  [{ end: 'stopped', window: 'unavailable' }, /模拟器已退出/, '模拟器已退出'],
  [{ end: 'rebooted', window: 'unavailable' }, /Android 已重启/, '安卓系统已重启'],
  [{ end: 'disconnected' }, /失去连接/, '与实例的连接已断开'],
  [{ end: 'canceled' }, /已取消/, '已取消'],
];

test('game notices keep the end reason and window warnings', async () => {
  const notices = [], opened = [];
  const a = await load('actions.js', {
    'ui.js': { toast: item => notices.push(item), toastError: noop, copyText: noop, inDialog: () => false },
    'api.js': { api: {} },
    'panels.js': { openActivity: id => opened.push(['detail', id]), runCheck: noop },
    'viewer.js': { openViewer: i => opened.push(['view', i]) },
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
  for (const [game, , receipt] of GAME_ENDS) {
    const r = said({ warnings: ['setup', 'network'], result: { game, app: { ...app, ok: !game.end }, warnings: ['setup'] } });
    assert.equal(r.tone, 'warn');
    assert.equal(r.title, game.end ? '「终末地」的游戏已中断' : '「终末地」已打开应用，画面尚未显示');
    assert.equal(r.text, receipt);
    assert.deepEqual(r.leads, ['detail', 'j2']);
  }
});

test('recent jobs keep the end reason and the setup warnings of a start with a game', async () => {
  for (const [game, status] of GAME_ENDS) {
    const p = await feedbackPage();
    const j = job('j1', 'start', 3, 'done', { warnings: ['设置甲', '设置乙'], result: { game, app: { ok: !game.end }, warnings: ['设置甲'] } });
    p.S.jobs.set(j.id, j);
    p.P.openActivity(j.id);
    const { body } = p.dialogs[0].options;
    assert.match(body.textContent, status);
    const warns = all(body).find(x => x.className === 'job-warn');
    assert.equal(warns.hidden, false);
    assert.deepEqual(warns.childNodes.map(x => x.textContent), ['设置甲', '设置乙'], 'each once');
  }
});

test('a failed task is a problem not seen yet, named by its kind and instance; nothing failed: none', async () => {
  const p = await feedbackPage({ kept: storage() });
  assert.deepEqual(p.unseen(), []);
  p.S.jobs.set('j2', job('j2', 'start', 3, 'failed', { error: MEM }));
  assert.deepEqual(p.unseen(), ['开机「终末地」']);
  // a task of the root (no instance): its kind alone
  p.S.jobs.set('j3', job('j3', 'components', -1, 'failed', { error: { message: '下载失败' } }));
  assert.deepEqual(p.unseen(), ['补全组件', '开机「终末地」']);
});

test('canceled tasks, 软件渲染 and disk space are no problems; nor is anything while it is not known what was seen', async () => {
  const p = await feedbackPage({ kept: storage() });
  p.S.jobs.set('j1', job('j1', 'start', 3, 'canceled', { error: { code: 'canceled', message: '已停止等待' } }));
  p.S.jobs.set('j2', job('j2', 'stop', 4, 'done'));
  assert.deepEqual(p.unseen(), []);
  assert.equal(p.problems().length, 0);
  p.S.jobs.set('j3', job('j3', 'start', 3, 'failed', { error: MEM }));
  assert.equal(p.unseen().length, 1);
  const reading = p.ns('pagestate.js').loadPageState(noop);
  assert.deepEqual(p.unseen(), [], 'the back end has not answered yet');
  await reading;
  assert.equal(p.unseen().length, 1);
});

test('a click on 问题反馈 lands on the newest failure, with why, what to do and 调小内存; seen: remembered', async () => {
  const kept = storage();
  const p = await feedbackPage({ kept });
  p.S.jobs.set('j1', job('j1', 'stop', 4, 'failed', { error: { message: '关机超时', advice: '再试一次' } }));
  p.S.jobs.set('j2', job('j2', 'start', 3, 'failed', { error: MEM }));
  p.S.jobs.set('j3', job('j3', 'start', 4, 'running'));
  assert.equal(p.unseen().length, 2);
  p.P.openFeedback();
  const d = p.dialogs[0];
  assert.equal(d.options.title, '问题反馈');
  const focused = all(d.options.body).filter(x => x.focused);
  assert.equal(focused.length, 1);
  const row = focused[0];
  assert.equal(row.tagName, 'LI');
  assert.match(row.textContent, /^开机「终末地」/);
  assert.match(row.textContent, /失败/);
  assert.match(row.textContent, /实例 3 启动失败：电脑内存不足/);
  assert.match(row.textContent, /请关闭部分程序、调小实例内存/);
  // the advice is a plain line under the reason: no bordered box, no light bulb (as in 组件)
  const adv = all(row).filter(x => /\bjob-adv\b/.test(x.className || ''));
  assert.equal(adv.length, 1);
  assert.equal(adv[0].textContent, '请关闭部分程序、调小实例内存');
  assert.equal(adv[0].childNodes.length, 1, 'text only');
  assert.ok(!all(row).some(x => /\badvice\b/.test(x.className || '')), 'no advice box');
  const fix = all(row).find(x => x.tagName === 'BUTTON' && x.textContent === '调小内存');
  assert.ok(fix, '调小内存 on the 内存不够 failure');
  assert.match(fix.className, /link-btn/);
  await fix.dispatch('click');
  assert.deepEqual(JSON.parse(JSON.stringify(p.settings)), [[{ id: 3, field: 'memory_mb' }]]);
  assert.equal(d.closed, true, 'the settings are on the page behind it');
  // the other failure has no 调小内存
  const other = all(d.options.body).find(x => x.tagName === 'LI' && /^关机「星铁」/.test(x.textContent));
  assert.ok(!all(other).some(x => x.tagName === 'BUTTON' && x.textContent === '调小内存'));
  // seen: nothing left to say, and the back end keeps it
  assert.deepEqual(p.unseen(), []);
  await turns();
  // oldest first: the record is cut at its front
  assert.deepEqual(kept.seen, ['job:j1@' + p.S.jobs.get('j1').created_at, 'job:j2@' + p.S.jobs.get('j2').created_at]);
  // the next start of the manager: the same failures stay seen
  const q = await feedbackPage({ kept });
  for (const [k, v] of p.S.jobs) q.S.jobs.set(k, v);
  assert.deepEqual(q.unseen(), []);
  // a new failure is to be seen again; opened from elsewhere (the status line's 查看详情) it is seen too
  d.close();
  p.S.jobs.set('j4', job('j4', 'install', 3, 'failed', { error: { message: '安装失败' } }));
  assert.deepEqual(p.unseen(), ['安装 APK「终末地」']);
  p.P.openActivity('j4');
  assert.deepEqual(p.unseen(), []);
  // the same job id after the manager started over (ids start from j1 again) is a new failure
  p.dialogs.at(-1).close();
  p.S.jobs.set('j2', job('j2', 'start', 3, 'failed', { error: MEM, created_at: '2026-12-03T08:00:00+01:00' }));
  assert.deepEqual(p.unseen(), ['开机「终末地」']);
});

test('nothing unseen: 问题反馈 opens at the top as before', async () => {
  const p = await feedbackPage({ kept: storage() });
  p.S.jobs.set('j1', job('j1', 'start', 3, 'done'));
  p.P.openFeedback();
  const focused = all(p.dialogs[0].options.body).filter(x => x.focused);
  assert.deepEqual(focused.map(x => x.textContent), ['导出日志']);
});

test('a 新建失败 instance with no task is a problem, listed on top of 最近任务和消息 and landed on', async () => {
  const kept = storage();
  const p = await feedbackPage({ kept });
  const failed = inst(6, '命令行新建', { status: 'create_failed', creation_error: '首次初始化没做完：安卓开机超时', creation_log: 'X:\\ModAVD\\logs\\mas_6-create.log' });
  p.S.list.instances.push(failed);
  p.S.jobs.set('j1', job('j1', 'start', 3, 'done'));
  assert.deepEqual(p.unseen(), ['「命令行新建」']);
  p.P.openFeedback();
  const list = all(p.dialogs[0].options.body).find(x => x.tagName === 'UL' && x.className === 'jobs');
  const [top, next] = list.childNodes;
  assert.equal(top.focused, true);
  assert.match(top.className, /^job is-target$/, 'the row of a task, marked as the one landed on');
  assert.match(top.textContent, /^新建「命令行新建」新建失败首次初始化没做完：安卓开机超时可以继续新建，或删除此实例\n日志：X:\\ModAVD\\logs\\mas_6-create\.log$/);
  const pill = all(top).find(x => /\bpill\b/.test(x.className));
  assert.match(pill.className, /tone-err/);
  assert.match(next.textContent, /^开机「终末地」/);
  assert.deepEqual(p.unseen(), []);
  // one with a task of this manager behind it (failed or canceled) is that task's row, not a second one
  const q = await feedbackPage({ kept: storage() });
  q.S.list.instances.push(failed);
  q.S.jobs.set('j5', job('j5', 'create', 6, 'canceled', { error: { message: '已取消' } }));
  assert.deepEqual(q.unseen(), []);
  q.P.openFeedback();
  const rows = all(q.dialogs[0].options.body).find(x => x.tagName === 'UL' && x.className === 'jobs').childNodes;
  assert.equal(rows.length, 1);
  assert.match(rows[0].textContent, /^新建「命令行新建」/);
  assert.match(rows[0].textContent, /已取消/);
});

// A card's 开机失败 / 新建失败 label opens 问题反馈 through openActivity(job, inst): it lands there the way a click on
// 问题反馈 does (the row focused), never a second way of marking a row; only the one it was opened for is seen then
test('openActivity(job, inst) lands on the task, else on the 新建失败 instance row; only that one counts as seen', async () => {
  const p = await feedbackPage({ kept: storage() });
  const failed = inst(6, '命令行新建', { status: 'create_failed', creation_error: '首次初始化没做完：安卓开机超时' });
  p.S.list.instances.push(failed);
  p.S.jobs.set('j1', job('j1', 'start', 3, 'failed', { error: MEM }));
  p.S.jobs.set('j2', job('j2', 'stop', 4, 'done'));
  assert.equal(p.unseen().length, 2);
  // a 新建失败 with no task: the instance's own row on top, though a failed task is newer
  p.P.openActivity(null, 6);
  assert.equal(p.dialogs.length, 1);
  const focusedText = () => all(p.dialogs[0].options.body).filter(x => x.focused).map(x => x.textContent);
  const blur = () => { for (const x of all(p.dialogs[0].options.body)) x.focused = false; };
  // the row landed on is marked too (a mouse click shows no focus ring): one row at a time, none at the section's top
  const marked = () => all(p.dialogs[0].options.body).filter(x => x.classList?.contains('is-target')).map(x => x.textContent);
  let focused = focusedText();
  assert.equal(focused.length, 1);
  assert.match(focused[0], /^新建「命令行新建」新建失败/);
  assert.deepEqual(marked(), focused);
  assert.deepEqual(p.unseen(), ['开机「终末地」'], 'the other failure is listed too, but nobody asked for it');
  // the task's row; an id that is not listed falls back to the instance row, then to the section
  blur();
  p.P.openActivity('j1', 6);
  focused = focusedText();
  assert.match(focused[0], /^开机「终末地」/);
  assert.deepEqual(marked(), focused, 'the mark moved to the task');
  assert.deepEqual(p.unseen(), []);
  blur();
  p.P.openActivity('j99', 6);
  assert.match(focusedText()[0], /^新建「命令行新建」/);
  assert.deepEqual(marked(), focusedText());
  blur();
  p.P.openActivity('j99');
  assert.deepEqual(focusedText(), ['最近任务和消息']);
  assert.deepEqual(marked(), [], 'nothing is marked at the top of the section');
  assert.equal(p.dialogs.length, 1, 'the same dialog each time');
});

test('the row 问题反馈 lands on has one look for the mark', async () => {
  const css = await text('app.css');
  assert.equal([...css.matchAll(/\.job\.is-target\b/g)].length, 1);
});

test('the seen record keeps the last 200 keys', async () => {
  const kept = storage(Array.from({ length: 200 }, (_, k) => 'job:old' + k + '@'));
  const p = await feedbackPage({ kept });
  p.S.jobs.set('j1', job('j1', 'start', 3, 'failed', { error: MEM }));
  p.P.openFeedback();
  await turns();
  assert.equal(kept.seen.length, 200);
  assert.equal(kept.seen[0], 'job:old1@');
  assert.equal(kept.seen.at(-1), 'job:j1@' + p.S.jobs.get('j1').created_at);
});

test('more failures than are listed at once: the newest are kept, all of them are seen and stay so', async () => {
  const kept = storage();
  const p = await feedbackPage({ kept });
  const at = (n) => new Date(Date.UTC(2026, 11, 2, 8, 0, n)).toISOString();
  for (let n = 1; n <= 105; n++) p.S.jobs.set('j' + n, job('j' + n, 'start', 3, 'failed', { error: MEM, created_at: at(n) }));
  assert.equal(p.unseen().length, 100);
  assert.equal(p.problems().length, 100, 'what the record could not hold is not a problem to see');
  p.P.openFeedback();
  await turns();
  assert.equal(kept.seen.length, 100);
  assert.equal(kept.seen.at(-1), 'job:j105@' + at(105), 'the newest is in the record');
  assert.equal(kept.seen[0], 'job:j6@' + at(6));
  assert.deepEqual(p.unseen(), [], 'nothing is left unseen, so nothing stays on the status line or keeps redrawing');
  // one more failure: it is the one not seen, and it is the newest of the record
  p.dialogs.at(-1).close();
  p.S.jobs.set('j106', job('j106', 'start', 3, 'failed', { error: MEM, created_at: at(106) }));
  assert.equal(p.unseen().length, 1);
  p.P.openFeedback();
  assert.deepEqual(p.unseen(), []);
  await turns();
  assert.equal(kept.seen.at(-1), 'job:j106@' + at(106));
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
  assert.match(app, /\$\('feedbackChip'\)\.onclick = \(\) => openFeedback\(\);/);
  assert.match(app, /function render\(\) \{[\s\S]*\n {2}status\.update\(\);\n/, 'every change of the state reaches the status line');
  assert.equal([...app.matchAll(/feedbackChip/gi)].length, 1, 'opening it is all the page does with it');
  assert.match(app, /mountStatusLine\(head, /);
});

// ---- settings-page.js: 更新, 更新源, 颜色 and 通用

// paint.js paints the real page: here it keeps what was painted
const painter = (id = 'coral') => {
  const p = { painted: [], paint: x => { id = x; p.painted.push(x); }, currentColor: () => ({ id }), chip: () => ({ fill: p.fill, tick: '#EEEEEE' }), fill: '#111111', watch: new Set(), onPaint: fn => { p.watch.add(fn); return () => p.watch.delete(fn); } };
  return p;
};
const paintStub = ({ paint, currentColor, chip, onPaint } = painter()) => ({ paint, currentColor, chip, onPaint });

test('设置 opens with one check above update source, colour and general settings', async () => {
  const r = { dialogs: [], toasts: [], errors: [] };
  let checks = 0;
  const m = await load('settings-page.js', {
    'dom.js': dom,
    'ui.js': dialogs(r),
    'api.js': { api: {} },
    'paint.js': paintStub(),
    'update.js': { createUpdatePanel: () => ({ body: h('div'), source: h('div'), check: () => checks++, dispose: noop }) },
  });
  m.mod.openManagerSettings();
  const d = r.dialogs[0];
  assert.equal(d.options.title, '设置');
  // 颜色 has the name of the current colour at the end of its line
  assert.deepEqual(titles(d), ['更新', '更新源', '颜色珊瑚', '通用']);
  assert.equal(checks, 1);
  assert.doesNotMatch(d.options.body.textContent, /可选组件|Google Play|KernelSU/);
  assert.match(d.options.body.textContent, /根目录/);
});

test('颜色: a pick is on the page at once and saved, the default one as none; a refused save says so', async () => {
  const r = { dialogs: [], errors: [] };
  const puts = [];
  let fail = false;
  const page = painter();
  const m = await load('settings-page.js', {
    'dom.js': { ...dom, showError: (box, e) => r.errors.push(e.message) }, 'ui.js': dialogs(r), 'paint.js': paintStub(page),
    'api.js': { api: {
      get: async () => ({ enabled: true }),
      put: async (path, body) => { if (fail) throw new Error('refused'); puts.push([path, body.color]); },
    } },
    'update.js': { createUpdatePanel: () => ({ body: h('div'), source: h('div'), check: noop, dispose: noop }) },
  });
  m.mod.openManagerSettings();
  const swatches = all(r.dialogs[0].options.body).filter(el => el.getAttribute('role') === 'radio' && el.dataset.v);
  const swatch = id => swatches.find(el => el.dataset.v === id);
  const checked = () => swatches.filter(el => el.getAttribute('aria-checked') === 'true').map(el => el.dataset.v);
  assert.deepEqual(checked(), ['coral']);
  await swatch('sea').dispatch('click');
  await swatch('coral').dispatch('click');
  fail = true;
  await swatch('pine').dispatch('click');
  await turns();
  assert.deepEqual(page.painted, ['sea', 'coral', 'pine']);
  assert.deepEqual(puts, [['/api/theme', 'sea'], ['/api/theme', '']]);
  assert.deepEqual(checked(), ['pine']);
  assert.deepEqual(r.errors, ['refused']);
  // Windows goes dark while it is open: a swatch shows what its colour looks like now
  assert.equal(swatch('sea').style.background, '#111111');
  page.fill = '#222222';
  for (const fn of page.watch) fn();
  assert.equal(swatch('sea').style.background, '#222222');
  for (const fn of r.dialogs[0].onClose) fn();
  assert.equal(page.watch.size, 0);
});

test('使用统计 shows the saved choice, saves a change and goes back when saving fails', async () => {
  const r = { dialogs: [], errors: [] };
  let saved = true, fail = false;
  const m = await load('settings-page.js', {
    'dom.js': { ...dom, showError: (box, e) => r.errors.push(e.message) }, 'ui.js': dialogs(r), 'paint.js': paintStub(),
    'api.js': { api: {
      get: async () => ({ enabled: saved }),
      put: async (path, body) => {
        if (fail) throw new Error('refused');
        saved = body.enabled;
        return { enabled: saved };
      },
    } },
    'update.js': { createUpdatePanel: () => ({ body: h('div'), source: h('div'), check: noop, dispose: noop }) },
  });
  m.mod.openManagerSettings();
  const box = all(r.dialogs[0].options.body).find(el => el.id === 'boot-count');
  await new Promise(setImmediate);
  assert.equal(box.checked, true);
  assert.equal(box.disabled, false);
  box.checked = false;
  await box.dispatch('change');
  assert.equal(saved, false);
  assert.equal(box.checked, false);
  fail = true;
  box.checked = true;
  await box.dispatch('change');
  assert.equal(box.checked, false);
  assert.equal(box.disabled, false);
  assert.deepEqual(r.errors, ['refused']);
});

test('storage scans on demand, shows partial totals and cancels on close', async () => {
  const r = { dialogs: [] };
  const requests = [];
  const get = (path, { signal }) => new Promise((resolve, reject) => {
    requests.push({ path, signal, resolve });
    signal.addEventListener('abort', () => reject(new Error('aborted')));
  });
  const m = await load('settings-page.js', {
    'dom.js': dom, 'ui.js': dialogs(r), 'api.js': { api: { get } }, 'paint.js': paintStub(),
    'update.js': { createUpdatePanel: () => ({ body: h('div'), source: h('div'), check: noop, dispose: noop }) },
  }, { AbortController });
  m.S.list = { instances: [{ index: 2, title: 'Test game' }] };
  m.mod.openManagerSettings();
  const d = r.dialogs[0];
  const body = d.options.body;
  assert.equal(requests.length, 0);
  const button = all(body).find(el => el.tagName === 'BUTTON' && el.textContent === '查看用量');
  const pending = button.dispatch('click');
  assert.equal(button.disabled, true);
  await button.dispatch('click');
  assert.equal(requests.length, 1);
  assert.equal(requests[0].path, '/api/usage');
  requests[0].resolve({ total_bytes: 10240, free_bytes: null, instances_bytes: 9216,
    instances: [{ index: 2, total_bytes: 9216, data_bytes: 8192, overlay_bytes: 1024, other_bytes: 0 }],
    components_bytes: 1024, cache_bytes: 0, logs_bytes: 0, other_bytes: 0, unreadable: 3, skipped_links: 1 });
  await pending;
  assert.match(body.textContent, /根目录总占用10 KB磁盘剩余空间—全部实例9 KBTest game9 KB数据盘8 KB/);
  assert.match(body.textContent, /有 3 项无法读取.*已跳过 1 个链接/);
  assert.equal(button.disabled, false);
  const refresh = button.dispatch('click');
  assert.doesNotMatch(body.textContent, /Test game/);
  d.close();
  assert.ok(requests[1].signal.aborted);
  await refresh;
  assert.doesNotMatch(body.textContent, /aborted/);
});

// ---- cards.js: 开机 while the root cannot boot

async function cardPage(calls, starts, context = {}) {
  return load('cards.js', {
    'api.js': { api: {} },
    'dom.js': dom,
    'land.js': { landscape: () => ({ el: h('svg'), light: noop }) },
    'format.js': { label: inst => inst.title || 'emu-' + inst.index, ownTitle: noop, stripInst: noop, pct: noop, cfgText: () => '', fmtMem: () => '', shortBytes: noop, defaultName: noop, quoted: (_inst, i) => String(i), softwareSetting: noop },
    'actions.js': { start: i => starts.push(i), stop: noop, resumeCreate: noop },
    'ui.js': { openMenu: noop, toast: noop, openDialog: dialog => calls.push(dialog) },
    'delete.js': { openDelete: noop }, 'storage.js': { openStorage: noop }, 'boss-key.js': { openBossKey: noop }, 'model.js': { openModel: noop },
    'clone.js': { openClone: noop }, 'info.js': { openInfo: noop },
    'proxy.js': { openProxy: noop, markOf: noop },
    'viewer.js': { openViewer: noop, openLogs: noop },
    'panels.js': { openActivity: noop, runCheck: noop },
    'playstore.js': { openPlayStore: noop, openGSFID: noop },
    'kernelsu.js': { openKernelSU: noop, openKernelSUModules: noop },
    'gles32.js': { openGLES32: noop, GLES32_NOTE: '' },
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

test('the regular page still asks before restoring the bridge from the screen or power button', async () => {
  const calls = [], starts = [];
  const m = await cardPage(calls, starts);
  m.mod.initGrid(new Element('div'));
  m.S.check = { ready: true, items: [], components: [] };
  const card = m.mod.makeCard(3);
  m.mod.updateCard(card, { index: 3, status: 'offline', initialized: true, bridge_recovery: true });
  assert.equal(card.power.textContent, '恢复并开机');
  await card.screen.dispatch('click');
  await card.power.dispatch('click');
  assert.deepEqual(calls.map(d => d.title), ['恢复执行桥？', '恢复执行桥？']);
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

test('home shows only B, first from the list then from /api/info; an unknown B hides the label', async () => {
  const elements = new Map(), S = { list: null, info: null, conn: 'open', createBatches: new Map() };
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
  const info = new Promise(resolve => { answerInfo = resolve; });
  const routes = [];
  const title = new Element('h1'), close = new Element('button');
  const { mod: { fillCopy } } = await load('dom.js', {});
  Object.assign(title.dataset, { copy: 'top.inst' });
  get('html').dataset.theme = 'dark'; // written by the back end
  Object.assign(close.dataset, { copyLabel: 'top.close' });
  await load('app.js', {
    'dom.js': { ...dom, fillCopy },
    'paint.js': mocks('paint'), 'land.js': { landscape: () => ({ el: h('svg'), light: noop }) },
    'store.js': { S, subscribe: fn => { render = fn; }, update: () => render(), newestFirst: noop },
    'ui.js': { initUI: noop, toast: noop, radioRow: (_row, pick) => pick },
    'statusline.js': { mountStatusLine: () => ({ update: noop }) }, 'notices.js': { isStale: () => false },
    'api.js': { api: { get: route => {
      routes.push(route);
      if (route === '/api/info') return info;
      if (route === '/api/jobs') return Promise.resolve({jobs: []});
      throw Error('unexpected network request ' + route);
    } }, connectEvents: callbacks => { events = callbacks; return {}; } },
    'cards.js': mocks('initGrid renderGrid act moreOf'), 'desk.js': { desk: {}, adopt: noop }, 'pagestate.js': { loadPageState: async () => {} },
    'arrange.js': mocks('initArrange openLayout'), 'multi.js': mocks('initMulti updateMulti isPicking stopPicking'),
    'bootgate.js': mocks('bootGate bootGateFetch bootGateHint setBootGateOpeners'), 'classic-hint.js': mocks('maybeShowClassicHint'),
    'forms.js': mocks('openCreate'), 'delete.js': mocks('openDelete'), 'pages.js': { PAGES: {} }, 'pane.js': mocks('initPane openPane updatePane'), 'diagnostics.js': mocks('openComponentFetch'),
    'proxy.js': mocks('openProxy'), 'panels.js': mocks('runCheck openFeedback openComponents openActivity renderComponentsChip'),
    'viewer.js': mocks('openViewer openLogs'), 'update.js': mocks('loadUpdate onUpdate renderUpdatePill'),
    'settings-page.js': mocks('openManagerSettings'), 'theme.js': {normalTheme: v => v || 'system', syncTheme: async () => null},
    'actions.js': mocks('setOnStartQueued loadInstances reloadComponents onJob readCreateBatches refreshCreateBatchReads cancelCreateBatch loadCreateBatch'),
  }, { location: {search: ''}, window: {}, addEventListener: noop, setTimeout: noop,
    document: {getElementById: get, querySelector: get, querySelectorAll: (q) => (q === '[data-copy]' ? [title] : q === '[data-copy-label]' ? [close] : []), documentElement: get('html'), body: get('body')} });
  assert.equal(get('html').dataset.theme, 'dark', 'the theme the page came with stays');
  // the words of index.html
  assert.deepEqual([title.textContent, close.title, close.getAttribute('aria-label')], ['实例', '关闭', '关闭']);
  const label = get('ver'), shown = () => [label.hidden, label.textContent];
  const root = {version: '0.56.1', build_id: '0.55.0', next_version: '0.55.0'};
  events.instances({...root, instances: []});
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

test('the top bar has 组件, 问题反馈 and 设置 in that order; no banner on the main page', async () => {
  const html = await text('index.html');
  const top = html.slice(html.indexOf('<header'), html.indexOf('</header>'));
  // index.html has no words: data-copy names the text in copy.js, app.js writes it
  const { mod: { T } } = await load('copy.js', {});
  const words = path => path.split('.').reduce((o, k) => o?.[k], T);
  const entries = [...top.matchAll(/<button class="tc" id="(\w+)"[^>]*>\s*<span data-icon="(\w+)"><\/span><span class="lbl" data-copy="([\w.]+)"><\/span>\s*<\/button>/g)];
  assert.deepEqual(entries.map(x => [x[1], x[2], words(x[3])]), [['compChip', 'puzzle', '组件'], ['feedbackChip', 'feedback', '问题反馈'], ['updChip', 'gear', '设置']]);
  assert.equal([...top.matchAll(/class="tc"/g)].length, 3);
  const paths = [...html.matchAll(/data-copy(?:-label)?="([^"]+)"/g)].map(x => x[1]);
  assert.ok(paths.length > entries.length);
  for (const path of paths) assert.ok(typeof words(path) === 'string' && words(path), path);
  assert.doesNotMatch(html, /id="banner"|checkBadge/);
  const app = await text('js/app.js');
  assert.doesNotMatch(app, /renderBanner|checkBadge/);
  assert.match(app, /fillCopy\(document, T\);/);
  assert.match(app, /\$\('compChip'\)\.onclick = \(\) => openComponents\(\);/);
  // deep links: the old ?open=check opens 组件 too
  assert.match(app, /components: \(\) => openComponents\(\), check: \(\) => openComponents\(\)/);
  assert.match(app, /feedback: \(\) => openFeedback\(\)/);
  const panels = await text('js/panels.js');
  assert.doesNotMatch(panels, /renderBanner|bannerCheck/);
});

test('可更新 next to the version shows only while there is a newer release, names it and opens 设置 at the update', async () => {
  const html = await text('index.html');
  assert.match(html, /id="ver" hidden><\/span>\s*<button class="upd-pill" id="updPill"[^>]* hidden data-copy="top\.update"><\/button>/);
  const app = await text('js/app.js');
  assert.match(app, /renderUpdatePill\(\$\('updPill'\)\);/);
  assert.match(app, /\$\('updPill'\)\.onclick = \(\) => openManagerSettings\('update'\);/);
  const m = await load('update.js', { 'dom.js': dom, 'api.js': { api: {} }, 'ui.js': { openDialog: noop },
    'diagnostics.js': { activeJob: noop, latestJob: noop, progressText: noop }, 'actions.js': { onJob: noop, notifyJob: noop } });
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

test('组件: an item that did not pass shows all of its text; only the folded passed ones keep to three lines', async () => {
  const css = await text('app.css');
  const rule = (sel) => css.match(new RegExp('\\n' + sel.replace(/[.\\]/g, '\\$&') + ' \\{([^}]*)\\}'))[1];
  assert.doesNotMatch(rule('.row-desc'), /line-clamp|overflow: hidden/);
  assert.match(rule('.passed .row-desc'), /-webkit-line-clamp: 3; overflow: hidden/);
  assert.doesNotMatch(css, /\.check-item \.row-desc \{[^}]*clamp/);
  assert.match(rule('.job-adv'), /margin-top: 2px; color: var\(--ink-2\)/);
  assert.doesNotMatch(css, /\.job-err \.advice/);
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

test('the viewer says where to go while the root cannot boot', async () => {
  const js = await text('js/viewer.js');
  assert.match(js, /bootGateHint/);
  assert.match(await text('js/bootgate.js'), /T\.gate\.get : T\.gate\.any;/);
  assert.match(await text('js/copy.js'), /any: t\('暂时无法开机，请在「组件」中查看原因'\)/);
  await turns(1);
});

test('the live viewer retries an unchanged frame once at 30 fps and keeps the next frame due', async () => {
  const document = new Element('document');
  document.visibilityState = 'visible';
  document.removeEventListener = (type, fn) => {
    document.events.set(type, (document.events.get(type) || []).filter(handler => handler !== fn));
  };
  const timers = new Map();
  const requests = [];
  const timeouts = [];
  const callbacks = [];
  const draws = [];
  let nextTimer = 0, dialog, clock = 0;
  const visible = { index: 3, status: 'online', title: 'Test' };
  const { mod } = await load('viewer.js', {
    'api.js': { api: { get: (path, { signal }) => new Promise((resolve, reject) => {
      requests.push({ path, signal, resolve });
      signal.addEventListener('abort', () => reject(signal.reason), { once: true });
    }) } },
    'i18n.js': { t: text => text },
    'dom.js': { ...dom, h(tag, props, ...kids) {
      const el = h(tag, props, ...kids);
      if (tag === 'input') el.value = props.value; // the target-fps slider, as a browser reflects it
      if (tag === 'canvas') el.getContext = () => ({
        putImageData: image => draws.push(['pixels', [...image.data]]),
        setTransform: (...args) => draws.push(['transform', ...args]),
        drawImage: () => draws.push(['draw']),
      });
      return el;
    } },
    'store.js': { S: { info: {}, pending: {} }, subscribe: () => noop, instance: () => visible, rootBlocked: () => false },
    'bootgate.js': { bootGate: () => null, bootGateHint: () => '', openBootGate: noop },
    'ui.js': { openDialog: options => {
      dialog = options;
      return { subEl: { id: 'viewer-sub' }, onClose: callbacks };
    } },
    'format.js': { label: inst => inst.title },
    'actions.js': {},
    'bootview.js': { createBootScreen: () => ({ el: h('div'), update: noop }) },
    'panels.js': { openComponents: noop },
  }, {
    document, AbortController, performance: { now: () => clock },
    AbortSignal: {
      any: signals => AbortSignal.any(signals),
      timeout: ms => {
        const controller = new AbortController();
        timeouts.push({ expires: clock + ms, controller });
        return controller.signal;
      },
    },
    setTimeout: (fn, ms) => { timers.set(++nextTimer, { fn, ms }); return nextTimer; },
    clearTimeout: id => timers.delete(id),
    ImageData: class { constructor(data) { this.data = data; } },
  });
  const tick = () => {
    assert.equal(timers.size, 1);
    const [id, { fn }] = [...timers][0];
    timers.delete(id);
    return fn();
  };
  const nextDelay = () => [...timers.values()][0].ms;
  const frame = id => ({ status: 200,
    arrayBuffer: async () => Uint8Array.of(1, 2, 3, 0, 4, 5, 6, 0, 9, 9, 9, 9).buffer,
    headers: new Headers({ 'X-Shot-Frame': id, 'X-Shot-Width': '2', 'X-Shot-Height': '1',
      'X-Shot-Stride': '12', 'X-Shot-Rotation': '90' }) });
  mod.openViewer(3);
  let polling = tick();
  assert.match(requests[0].path, /\?format=rgba&after=$/);
  assert.equal(timers.size, 0, 'a request in flight must not queue another poll');
  requests[0].resolve(frame('frame-1'));
  clock = 10;
  await polling;
  // Default 15 fps: the next poll is due 66.7 ms after this one started, not after it finished.
  assert.ok(Math.abs(nextDelay() - (1000 / 15 - 10)) < 1e-9);
  const canvas = all(dialog.body).find(el => el.tagName === 'CANVAS');
  assert.deepEqual([canvas.width, canvas.height], [1, 2]);
  assert.deepEqual(draws, [['pixels', [1, 2, 3, 255, 4, 5, 6, 255]], ['transform', 0, -1, 1, 0, 0, 2], ['draw']]);
  clock = 78; // the timer fired late, as Windows rounds longer timers up to its 15.6 ms tick
  polling = tick();
  assert.match(requests.at(-1).path, /\?format=rgba&after=frame-1$/);
  clock = 80;
  requests.at(-1).resolve({ status: 204 });
  await polling;
  assert.ok(Math.abs(nextDelay() - (2000 / 15 - 80)) < 1e-9, 'a late timer must not push back the next frame');
  assert.equal(draws.length, 3, '204 must keep the canvas as it was');
  assert.equal(all(dialog.tools).some(el => el.classList.contains('viewer-status')), false);

  all(dialog.tools).find(el => el.tagName === 'INPUT').value = '30';
  const period = 1000 / 30;
  // One regular poll: wait for its timer, answer it `took` ms later, and return when it started.
  const slot = async (reply, took = 2) => {
    clock += nextDelay();
    const regular = clock;
    polling = tick();
    clock += took;
    requests.at(-1).resolve(reply);
    await polling;
    return regular;
  };
  const onCadence = regular => Math.abs(clock + nextDelay() - (regular + period)) < 1e-9;
  // The 15 fps slot above drew nothing, so this unchanged frame is not retried.
  let regular = await slot({ status: 204 });
  assert.notEqual(nextDelay(), 6, 'no retry unless the previous slot drew a new frame');
  assert.ok(onCadence(regular));
  await slot(frame('frame-2'));
  assert.equal(draws.length, 6);

  regular = await slot({ status: 204 });
  assert.equal(nextDelay(), 6, '30 fps may take one more sample after a new frame');
  clock += nextDelay();
  polling = tick();
  assert.match(requests.at(-1).path, /\?format=rgba&after=frame-2$/);
  assert.equal(timers.size, 0, 'the regular poll must wait for the retry to finish');
  clock += 1;
  requests.at(-1).resolve({ status: 204 });
  await polling;
  assert.ok(onCadence(regular), 'keep the next regular poll on its original cadence');
  // A still screen: from the second unchanged slot on, poll once per frame only.
  for (let n = 0; n < 2; n++) {
    regular = await slot({ status: 204 });
    assert.notEqual(nextDelay(), 6, 'only the first of several unchanged slots is retried');
    assert.ok(onCadence(regular), 'wait for the next regular poll instead');
  }
  assert.equal(draws.length, 6);

  // A new frame from a regular poll allows the retry again.
  await slot(frame('frame-3'));
  assert.equal(draws.length, 9);
  regular = await slot({ status: 204 });
  assert.equal(nextDelay(), 6);
  clock += nextDelay();
  polling = tick();
  assert.match(requests.at(-1).path, /\?format=rgba&after=frame-3$/);
  clock += 1;
  requests.at(-1).resolve(frame('frame-4'));
  await polling;
  assert.ok(onCadence(regular), 'keep the next regular poll on its original cadence');
  assert.equal(draws.length, 12, 'a new frame received on the retry is drawn');

  // So does a new frame from the retry.
  await slot({ status: 204 }, 0);
  assert.equal(nextDelay(), 6, 'a new frame from the retry allows the next retry');
  clock += period + 1;
  polling = tick();
  requests.at(-1).resolve(frame('frame-5'));
  await polling;
  assert.ok(Math.abs(nextDelay() - (period - 1)) < 1e-9, 'a late retry timer takes the regular slot');
  assert.equal(draws.length, 15);

  await slot({ status: 204 }, period - 3);
  assert.match(requests.at(-1).path, /\?format=rgba&after=frame-5$/);
  assert.ok(Math.abs(nextDelay() - 3) < 1e-9, 'skip the retry when the next regular poll is too close');
  await slot(frame('frame-6'));
  assert.equal(draws.length, 18);

  clock += nextDelay();
  const due = clock + period;
  polling = tick();
  clock += 25;
  requests.at(-1).resolve({ status: 204 });
  await polling;
  clock += nextDelay();
  polling = tick();
  const slowRetry = requests.at(-1);
  const { expires, controller } = timeouts.at(-1);
  assert.ok(expires <= due && due - expires < 1, 'a retry must time out by the next regular poll');
  clock = due;
  controller.abort(new DOMException('Retry ran out of time', 'TimeoutError'));
  await polling;
  assert.equal(slowRetry.signal.aborted, true);
  slowRetry.resolve(frame('too-late'));
  assert.equal(draws.length, 18);
  assert.equal(nextDelay(), 0, 'do not back off after an optional retry times out');

  regular = await slot({ status: 204 });
  assert.match(requests.at(-1).path, /\?format=rgba&after=frame-6$/);
  assert.ok(onCadence(regular), 'a retry that timed out drew nothing, so the next unchanged slot is not retried');
  await slot(frame('frame-7'));
  await slot({ status: 204 });
  assert.equal(nextDelay(), 6);
  const requestCount = requests.length;
  document.visibilityState = 'hidden';
  await document.dispatch('visibilitychange');
  assert.equal(timers.size, 0, 'hiding also cancels a scheduled retry');
  assert.equal(requests.length, requestCount);

  document.visibilityState = 'visible';
  await document.dispatch('visibilitychange');
  polling = tick();
  document.visibilityState = 'hidden';
  await document.dispatch('visibilitychange');
  await polling;
  assert.equal(requests.at(-1).signal.aborted, true);
  assert.equal(timers.size, 0);
  document.visibilityState = 'visible';
  await document.dispatch('visibilitychange');
  polling = tick();
  callbacks.forEach(fn => fn());
  await polling;
  assert.equal(requests.at(-1).signal.aborted, true);
  assert.equal(timers.size, 0);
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

test('offline keymap creates, duplicates, renames, and deletes profiles only on save', async () => {
  const r = { dialogs: [], errors: [], toasts: [] };
  const uploads = [];
  const exported = [];
  const downloads = [];
  let ids = 0;
  let config = { width: 1280, height: 720, orientation: 'portrait' };
  let saved = { schemaVersion: 1, revision: 7, enabled: true, activeProfileId: 'old', profiles: [{
    id: 'old', name: 'Arcade', viewport: { displayId: 0, width: 1280, height: 720, rotation: 0 },
    bindings: [{ id: 'tap', trigger: { type: 'button', device: 'keyboard', code: 'KeyQ' },
      action: { type: 'tap', point: [0.2, 0.5], durationMs: 50 } }],
  }] };
  const ui = dialogs(r);
  const setup = ui.openDialog;
  ui.openDialog = options => {
    const ctl = setup(options);
    const close = ctl.close.bind(ctl);
    ctl.close = async () => { if (!options.beforeClose || await options.beforeClose()) close(); };
    return ctl;
  };
  const { mod } = await load('keymap.js', {
    'api.js': { api: {
      get: async (path, options) => {
        if (!options?.raw) return structuredClone(saved);
        downloads.push(path);
        return { blob: async () => 'native exchange' };
      },
      put: async (path, data) => {
        uploads.push([path, structuredClone(data)]);
        if (data.revision !== saved.revision) {
          throw Object.assign(new Error('Revision conflict'), { details: { reason: 'revision_conflict' } });
        }
        saved = { ...structuredClone(data), revision: saved.revision + 1 };
        return structuredClone(saved);
      },
      post: async (path, draft, options) => {
        assert.equal(path, '/api/keymap/draft-export');
        assert.equal(options.raw, true);
        exported.push(structuredClone(draft));
        return { blob: async () => 'native exchange' };
      },
    } },
    'dom.js': { ...dom, h(tag, props, ...kids) {
      const el = h(tag, props, ...kids);
      if (props?.value !== undefined) el.value = String(props.value);
      if (tag === 'a') el.click = noop;
      if (el.type === 'number') {
        Object.defineProperty(el, 'validity', { get: () => ({ valid: /^\d+$/.test(el.value) && +el.value >= 1 && +el.value <= 16384 }) });
      }
      return el;
    } },
    'i18n.js': { t: (text, vars) => text.replace('{name}', vars?.name ?? '{name}') },
    'store.js': { S: {}, instance: () => ({ config }) },
    'format.js': { quoted: () => 'Instance 1' },
    'ui.js': ui,
  }, { structuredClone, setTimeout: noop, crypto: { randomUUID: () => 'fresh-' + ++ids },
    URL: { createObjectURL: () => 'blob:profile', revokeObjectURL: noop } });
  await mod.openKeymap(1);
  const main = r.dialogs[0];
  const content = () => all(main.options.body);
  const button = name => [...content(), main.options.actions.ok].find(el => el.tagName === 'BUTTON' && el.textContent === name);
  const [list, active] = content().filter(el => el.tagName === 'SELECT');
  const options = () => list.childNodes.map(el => el.textContent);
  const select = id => { list.value = id; list.onchange(); };
  const confirm = async (pending, title, accept) => {
    const alert = r.dialogs.at(-1);
    assert.equal(alert.options.alert, true);
    assert.equal(alert.options.title, title);
    if (accept) await alert.options.actions.ok.dispatch('click');
    else await alert.close();
    await pending;
  };
  const edit = async (buttonName, name) => {
    await button(buttonName).dispatch('click');
    const form = r.dialogs.at(-1).options;
    const input = all(form.body).find(el => el.type === 'text');
    if (name !== undefined) input.value = name;
    form.onSubmit();
    return form;
  };

  for (const [width, height, orientation, angle] of [
    [1280, 720, 'landscape', '0'],
    [720, 1280, 'portrait', '0'],
    [720, 1280, 'landscape', '270'],
  ]) {
    config = { width, height, orientation };
    await button('新建方案…').dispatch('click');
    const form = r.dialogs.at(-1);
    const fields = all(form.options.body);
    assert.deepEqual(fields.filter(el => el.type === 'number').map(el => el.value),
      orientation === 'portrait' ? ['720', '1280'] : ['1280', '720']);
    assert.equal(fields.find(el => el.tagName === 'SELECT').value, angle);
    form.close();
  }
  config = { width: 1280, height: 720, orientation: 'portrait' };
  await edit('复制方案…');
  assert.deepEqual(options(), ['Arcade', 'Arcade (2)']);
  assert.notEqual(list.value, 'old');
  assert.equal(active.value, 'old');
  await edit('重命名方案…', 'Named draft');
  const create = await edit('新建方案…', 'Portrait');
  assert.deepEqual(all(create.body).filter(el => el.type === 'number').map(el => el.value), ['720', '1280']);
  assert.equal(all(create.body).find(el => el.tagName === 'SELECT').value, '90');
  assert.equal(active.value, 'old');
  await edit('新建方案…', 'Unused');
  await confirm(button('删除方案…').dispatch('click'), '从草稿中删除方案“Unused”？', true);
  assert.equal(active.value, 'old');
  select('old');
  assert.equal(button('导出所选方案').disabled, false);
  await confirm(button('删除方案…').dispatch('click'), '从草稿中删除方案“Arcade”？', false);
  assert.ok(options().includes('Arcade'));
  await confirm(button('删除方案…').dispatch('click'), '从草稿中删除方案“Arcade”？', true);
  assert.deepEqual(options(), ['Named draft', 'Portrait']);
  assert.equal(active.value, '');
  const copy = list.childNodes.find(el => el.textContent === 'Named draft');
  select(copy.value);
  assert.equal(button('导入方案').disabled, true);
  assert.equal(button('导出所选方案').disabled, true);
  assert.equal(uploads.length, 0);
  assert.equal(button('导出草稿').hidden, true);

  // Another writer advances the on-disk revision while the dialog is open.
  saved = { ...saved, revision: 8, showHints: true };
  await button('保存').dispatch('click');
  assert.deepEqual(options(), ['Named draft', 'Portrait']);
  assert.equal(list.value, copy.value);
  assert.ok(content().some(el => !el.hidden && el.textContent === 'Revision conflict'));
  assert.equal(saved.profiles[0].name, 'Arcade');
  await confirm(main.close(), '放弃未保存的方案修改？', false);
  assert.equal(main.closed, false);
  await confirm(button('重新加载').dispatch('click'), '放弃未保存的方案修改？', false);
  assert.ok(options().includes('Named draft'));

  assert.equal(button('导出草稿').hidden, false);
  await button('导出草稿').dispatch('click');
  assert.equal(uploads[0][0], '/api/instances/1/keymap?revision=7');
  assert.deepEqual(exported[0], uploads[0][1]);
  assert.equal(saved.revision, 8);
  assert.equal(exported[0].enabled, false);
  assert.equal(exported[0].profiles[0].id, copy.value);
  assert.notEqual(exported[0].profiles[0].bindings[0].id, 'tap');
  assert.deepEqual(exported[0].profiles[1].viewport, { displayId: 0, width: 720, height: 1280, rotation: 90 });
  await confirm(button('重新加载').dispatch('click'), '放弃未保存的方案修改？', true);
  assert.deepEqual(options(), ['Arcade']);
  assert.equal(button('导出草稿').hidden, true);
  assert.equal(button('导入方案').disabled, false);
  await edit('重命名方案…', 'Retained profile');
  await edit('复制方案…', 'Benched');
  const bench = list.value;
  await button('保存').dispatch('click');
  assert.equal(uploads[1][0], '/api/instances/1/keymap?revision=8');
  assert.equal(saved.revision, 9);
  assert.equal(saved.profiles[0].name, 'Retained profile');
  assert.equal(saved.activeProfileId, 'old');
  assert.equal(saved.enabled, true);
  select('old');
  select(bench);
  assert.equal(button('保存').disabled, true);
  await button('导出所选方案').dispatch('click');
  assert.deepEqual(downloads, ['/api/instances/1/keymap/export?profile=' + bench + '&revision=9']);
  active.value = bench;
  active.onchange();
  await button('保存').dispatch('click');
  assert.equal(saved.activeProfileId, bench);
  assert.equal(saved.enabled, true);
  await main.close();
  assert.equal(main.closed, true);
});

test('Next previews native profiles, selects only the imported copy, and recovers a disabled guest-key selection', async () => {
  const r = { dialogs: [], errors: [], toasts: [] };
  const base = '/api/instances/1/keymap';
  const old = { id: 'old', name: 'Current', bindings: [] };
  const guest = { id: 'copy', name: 'Imported', viewport: { width: 720, height: 1280, rotation: 90 },
    bindings: [{ action: { type: 'guestKey', key: 'ESCAPE' } }] };
  let saved = { revision: 5, enabled: true, activeProfileId: 'old', profiles: [old] };
  const instance = { engine: 'next', window: true, config: { width: 1280, height: 720, orientation: 'landscape' } };
  const caps = { source: 'live', protocol: 1, execute: ['guestKey.v1'], edit: [], guestKeys: ['ESCAPE'],
    runtime: { state: 'active', activeProfileId: 'old', appliedRevision: 5 } };
  let writes = 0, previewed;
  const { mod } = await load('keymap.js', {
    'api.js': { api: {
      get: async path => path === base ? structuredClone(saved) : structuredClone(caps),
      post: async (path, data) => {
        if (path === '/api/keymap/native-preview') {
          previewed = data;
          return { profiles: [guest] };
        }
        assert.equal(path, base + '/import?revision=5');
        assert.equal(data, previewed);
        writes++;
        return { ...saved, revision: 6, profiles: [old, guest] };
      },
      put: async (path, draft) => {
        assert.equal(path, base + '?revision=7');
        assert.equal(draft.activeProfileId, '');
        assert.equal(draft.enabled, false);
        assert.equal(draft.profiles[0].name, 'Imported');
        writes++;
        return { ...draft, revision: 8 };
      },
    } },
    'dom.js': dom, 'ui.js': dialogs(r), 'format.js': { quoted: () => 'Next' },
    'store.js': { S: {}, instance: () => instance },
    'i18n.js': { t: (s, vars) => s.replace(/\{(\w+)\}/g, (_, k) => vars[k]) },
  }, { Blob, structuredClone });
  await mod.openKeymap(1);
  const { body, actions } = r.dialogs[0].options;
  const file = all(body).find(x => x.type === 'file');
  const [editing, active] = all(body).filter(x => x.tagName === 'SELECT');
  assert.match(body.textContent, /「Current」已生效（版本 5）/);
  file.files = [new Blob(['fixture'])];
  for (const accept of [false, true]) {
    const pending = file.onchange();
    await turns();
    const dialog = r.dialogs.at(-1);
    assert.match(dialog.options.body.textContent, /客体 Esc.*Android 返回/);
    assert.match(dialog.options.body.textContent, /检查并适配/);
    assert.equal(dialog.options.actions.ok.disabled, !accept);
    if (accept) await dialog.options.actions.ok.dispatch('click');
    else {
      assert.match(dialog.options.body.textContent, /请打开支持 Android 返回/);
      dialog.close();
      caps.edit.push('guestKey.v1');
    }
    await pending;
    assert.equal(writes, accept ? 1 : 0);
    assert.equal(editing.value, accept ? 'copy' : 'old');
    assert.equal(active.value, 'old');
  }
  assert.match(body.textContent, /已保存版本 6.*「Current」.*版本 5/);
  saved = { schemaVersion: 1, revision: 7, enabled: true, activeProfileId: 'copy', profiles: [guest] };
  delete caps.runtime;
  const reload = all(body).find(x => x.textContent === '重新加载');
  instance.window = false;
  for (const source of ['offline', 'unknown']) {
    caps.source = source;
    await reload.dispatch('click');
    assert.doesNotMatch(body.textContent, /旧版窗口不会加载|更新窗口组件/);
  }
  instance.window = true;
  await reload.dispatch('click');
  assert.match(body.textContent, /旧版窗口不会加载含 Android 返回的方案.*更新窗口组件.*不启用/);
  assert.equal(writes, 1);
  caps.source = 'live';
  caps.runtime = { state: 'active', activeProfileId: 'copy', appliedRevision: 7 };
  await reload.dispatch('click');
  assert.match(body.textContent, /「Imported」已生效/);
  assert.doesNotMatch(body.textContent, /旧版窗口不会加载/);
  caps.runtime = { state: 'guest_stopped' };
  saved = { revision: 7, enabled: false, activeProfileId: 'copy', profiles: [guest] };
  await all(body).find(x => x.textContent === '重新加载').dispatch('click');
  assert.match(body.textContent, /模拟器已暂停或断开连接/);
  assert.doesNotMatch(body.textContent, /已生效/);
  const clear = all(body).find(x => x.textContent === '清除停用方案的选择');
  assert.equal(clear.hidden, false);
  await clear.dispatch('click');
  assert.equal(clear.hidden, true);
  await actions.ok.dispatch('click');
  assert.equal(writes, 2);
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
    { ...event('KeyX'), isComposing: true }, { ...event('KeyE'), metaKey: true }, event('Numpad1')]) {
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
    { op: 'tap', slot: 7, point: [0, 1e-8], durationMs: 40 },
    { op: 'hold', slot: 2, point: [0.5, 1], durationMs: 10000 },
    { op: 'swipe', slot: 3, from: [0.1, 0.2], to: [0.8, 0.7], durationMs: 1 },
    { op: 'touchDown', slot: 0, point: [0, 0] }, { op: 'wait', durationMs: 25 },
    { op: 'touchMove', slot: 0, point: [0.5, 1] }, { op: 'releaseMacroTouches' }];
  const text = mod.commandsFor(steps);
  assert.deepEqual(JSON.parse(JSON.stringify(mod.parseCommands(text).steps)), steps);
  assert.deepEqual([...mod.parseCommands('\n  tap 0 .3 .25 20\n\n wait 10').lines], [2, 4]);
  for (const bad of ['wait 0', 'wait 1.1', 'tap 0 1.1 1 40', 'touchDown 8 0 0', 'tap -1 .5 .5 5',
    'touchUp 0 1', 'swipe 0 0 0 1 1', 'wait Infinity', 'hold 0 0 0 10001', 'loop', 'constructor 1']) {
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
    'keymap-bindings.js': { keys: () => [], keyLabel: noop, macroSummary: noop, captureKey: () => h('div'), reservedShortcut: noop },
    'keymap-macro-commands.js': { editCommands: noop },
    'i18n.js': { t: (s, vars) => s.replace(/\{(\w+)\}/g, (_, k) => vars[k]) },
  }, { structuredClone, crypto: { randomUUID: () => 'fresh' } });
  mod.openMacroLibrary({ path, saved, writable: true, releaseWritable: true,
    save: async doc => { committed = doc; return true; } });
  const { body, actions } = r.dialogs[0].options;
  all(body).find(el => el.tagName === 'FIELDSET').querySelectorAll = () => [];
  const recover = all(body).find(el => el.textContent === '从备份取回…');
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

test('Next confirms migration once before the first native macro import and restores only by explicit choice', async () => {
  const r = { dialogs: [], errors: [], toasts: [] };
  const src = JSON.parse(await readFile(new URL('../internal/keymap/testdata/two-fingers.modavd-macro.json', import.meta.url)));
  const saved = { schemaVersion: 1, revision: 2, enabled: false, activeProfileId: '', profiles: [] };
  const calls = [];
  const base = '/api/instances/1/keymap';
  const features = ['keymap.v1', 'keymap.v2', 'macro.once.v2'];
  const { mod } = await load('keymap.js', {
    'api.js': { api: {
      get: async path => path === base ? saved : { protocol: 1, source: 'live', runtime: { state: 'disabled' },
        execute: features, edit: features, guestKeys: [] },
      post: async path => {
        if (path === '/api/keymap/native-preview') return src;
        calls.push(path);
        return path.includes('restore-v1') ? { ...saved, revision: 4 }
          : { ...saved, revision: 3, v1BackupRevision: 2, schemaVersion: 2, macros: src.macros };
      },
    } },
    'dom.js': dom, 'ui.js': dialogs(r), 'format.js': { quoted: () => 'Next' },
    'store.js': { S: {}, instance: () => ({ engine: 'next', config: { width: 1280, height: 720 } }) },
    'i18n.js': { t: (s, vars) => s.replace(/\{(\w+)\}/g, (_, k) => vars[k]) },
  }, { Blob, structuredClone });
  await mod.openKeymap(1);
  const { body } = r.dialogs[0].options;
  const input = all(body).find(el => el.type === 'file');
  input.files = [new Blob([JSON.stringify(src)])];
  for (const ok of [false, true]) {
    const action = input.onchange();
    await turns();
    const dialog = r.dialogs.at(-1);
    assert.match(dialog.options.body.textContent, /双指交错.*7 步.*160 毫秒.*旧版无法读取/);
    if (ok) await dialog.options.actions.ok.dispatch('click');
    else dialog.close();
    await action;
    assert.equal(calls.length, ok ? 1 : 0);
  }
  assert.equal(calls[0], base + '/import?revision=2&upgrade=2');
  assert.match(body.textContent, /宏已导入宏库，尚未绑定按键/);
  const restore = all(body).find(el => el.textContent === '恢复 v1…');
  assert.equal(restore.hidden, false);
  const pending = restore.dispatch('click');
  await turns();
  await r.dialogs.at(-1).options.actions.ok.dispatch('click');
  await pending;
  assert.equal(calls[1], base + '/restore-v1?revision=3');
  assert.equal(restore.hidden, true);
});

test('offline restore retries with mapping off only after a separate confirmation', async () => {
  const r = { dialogs: [], errors: [], toasts: [] };
  const base = '/api/instances/1/keymap', restoreURL = base + '/restore-v1?revision=8';
  const saved = { schemaVersion: 2, revision: 8, v1BackupRevision: 4, profiles: [], macros: [], enabled: false, activeProfileId: '' };
  const calls = [];
  const { mod } = await load('keymap.js', {
    'api.js': { api: {
      get: async path => path === base ? saved : { source: 'offline' },
      post: async path => {
        calls.push(path);
        if (path === restoreURL) throw { details: { reason: 'restore_requires_disable' } };
        return { schemaVersion: 1, revision: 9, profiles: [], enabled: false, activeProfileId: '' };
      },
    } },
    'dom.js': dom, 'ui.js': dialogs(r), 'format.js': { quoted: () => 'Next' },
    'store.js': { S: {}, instance: () => ({ engine: 'next', config: { width: 1280, height: 720 } }) },
    'i18n.js': { t: s => s },
  }, { Blob, structuredClone });
  await mod.openKeymap(1);
  const { body } = r.dialogs[0].options;
  const restore = all(body).find(el => el.textContent === '恢复 v1…');
  for (const accept of [false, true]) {
    const pending = restore.dispatch('click');
    await turns();
    await r.dialogs.at(-1).options.actions.ok.dispatch('click');
    await turns();
    const confirm = r.dialogs.at(-1);
    assert.equal(confirm.options.actions.ok.textContent, '停用映射并恢复');
    if (accept) await confirm.options.actions.ok.dispatch('click');
    else confirm.close();
    await pending;
    assert.equal(restore.hidden, accept);
    if (!accept) assert.deepEqual(calls, [restoreURL]);
  }
  assert.deepEqual(calls, [restoreURL, restoreURL, restoreURL + '&disabled=1']);
  assert.match(body.textContent, /已恢复原方案，按键映射已停用/);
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

// Same visible title is not the selection key, and a missing label must not repeat the ID.
for (const kind of ['mumu', 'ldplayer', 'modavd']) {
  test(kind + ': import picker shows launcher names but submits package IDs', async () => {
    const rows = [{ package: 'a.game', name: '同名' }, { package: 'b.game', name: '同名' },
      { package: 'c.unnamed' }, { package: 'd.same', name: 'd.same' }, 'e.legacy',
      { package: 'f.tag', name: '<b>游戏</b>' }];
    const d = await estimateDialog({ players: [{ kind, index: 1, name: 'Source' }], rows, estimate: async () => ({ seconds: 1 }) });
    const label = id => all(d.body).find(el => el.tagName === 'LABEL' && el.textContent.includes(id));
    for (const id of ['a.game', 'b.game']) assert.ok(label(id).textContent.includes('同名（' + id + '）'));
    for (const id of ['c.unnamed', 'd.same', 'e.legacy']) assert.equal(label(id).textContent.split(id).length, 2);
    assert.ok(label('f.tag').textContent.includes('<b>游戏</b>（f.tag）'));
    assert.equal(all(label('f.tag')).some(el => el.tagName === 'B'), false);
    d.tick(1); await turns(); d.submit();
    assert.equal(d.bodies().at(-1).games[0].package, 'b.game');
    assert.equal(d.r.imports[0][2][0].package, 'b.game');
  });
}
