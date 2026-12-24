// node --test scripts/test_apps_ui.mjs: the row of apps at the bottom of a large card (js/deck.js, js/apps.js), the menu of 添加
// and opening an app (js/actions.js). The real modules, on as much of a page as they need.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';

// ---- the page: the desk is 1180 x 668, so an X card has the high row with room for eight apps and 添加
class Target {
  constructor() { this.handlers = []; }
  addEventListener(type, fn, options = {}) {
    const x = { type, fn, capture: options === true || !!options.capture };
    this.handlers.push(x);
    options.signal?.addEventListener('abort', () => { this.handlers = this.handlers.filter((q) => q !== x); });
  }
}
class Text { constructor(data) { this.data = data; } get textContent() { return this.data; } }
class Element extends Target {
  constructor(tag) {
    super();
    Object.assign(this, { tagName: tag.toUpperCase(), childNodes: [], parentNode: null, attrs: new Map(), dataset: {}, style: {}, hidden: false, inert: false });
    // out of node's sight: an assertion that fails writes out all it can reach, the whole page again and again until there is
    // no memory left. made keeps two elements different all the same
    this.made = Element.made = (Element.made || 0) + 1;
    for (const k of ['childNodes', 'parentNode', 'card', 'handlers']) Object.defineProperty(this, k, { value: this[k], writable: true });
    this.classList = {
      contains: (c) => this.className.split(' ').includes(c), add: (c) => this.classList.toggle(c, true), remove: (c) => this.classList.toggle(c, false),
      toggle: (c, on = !this.classList.contains(c)) => { const l = this.className.split(' ').filter((x) => x && x !== c); this.className = (on ? [...l, c] : l).join(' '); },
    };
  }
  scrollTo({ top }) { this.scrollTop = top; }
  get className() { return this.attrs.get('class') || ''; }
  set className(v) { this.attrs.set('class', v); }
  get children() { return this.childNodes.filter((n) => n instanceof Element); }
  get firstChild() { return this.childNodes[0] || null; }
  get lastChild() { return this.childNodes.at(-1) || null; }
  get nextSibling() { const l = this.parentNode?.childNodes || []; return l[l.indexOf(this) + 1] || null; }
  get parentElement() { return this.parentNode; }
  get isConnected() { return document.body.contains(this); }
  get textContent() { return this.childNodes.map((n) => n.textContent).join(''); }
  set textContent(t) { this.childNodes = t === '' ? [] : [new Text(String(t))]; }
  set innerHTML(t) { for (const [, c] of t.matchAll(/class="(\w+)"/g)) { const x = new Element('g'); x.className = c; this.append(x); } }
  hasAttribute(k) { return this.attrs.has(k); }
  getAttribute(k) { return this.attrs.get(k) ?? null; }
  setAttribute(k, v) { this.attrs.set(k, String(v)); }
  removeAttribute(k) { this.attrs.delete(k); }
  insertBefore(n, ref) {
    n.remove?.();
    n.parentNode = this;
    this.childNodes.splice(ref ? this.childNodes.indexOf(ref) : this.childNodes.length, 0, n);
  }
  append(...l) { for (const n of l) this.insertBefore(typeof n === 'string' ? new Text(n) : n, null); }
  before(n) { this.parentNode.insertBefore(n, this); }
  replaceWith(n) { this.parentNode.insertBefore(n, this); this.remove(); }
  replaceChildren(...l) { for (const n of this.children) n.remove(); this.childNodes = []; this.append(...l); }
  remove() { const p = this.parentNode; if (p) p.childNodes.splice(p.childNodes.indexOf(this), 1); this.parentNode = null; }
  contains(n) { for (; n; n = n.parentNode) if (n === this) return true; return false; }
  matches(q) {
    const [, tag, cls] = /^([a-z]*)((?:\.[\w-]+)*)$/.exec(q) || [];
    return cls != null && (!tag || this.tagName === tag.toUpperCase()) && cls.split('.').filter(Boolean).every((c) => this.classList.contains(c));
  }
  querySelectorAll(q) { return this.children.flatMap((c) => [...(c.matches(q) ? [c] : []), ...c.querySelectorAll(q)]); }
  querySelector(q) { return this.querySelectorAll(q)[0] || null; }
  focus() { document.activeElement = this; }
  getBoundingClientRect() { return { left: 700, top: 600, right: 780, bottom: 688, width: 80, height: 88 }; }
  get offsetWidth() { return this === desk ? 1180 : 256; }
  get offsetHeight() { return 300; }
  get clientHeight() { return this === desk ? 668 : 200; }
}
const win = new Target();
const doc = new Target();
const server = { apps: {}, sent: [], asked: [], answer: null, reading: false }; // answer(path, body, signal): instead of the usual one
let timers = [];
let frames = [];
Object.assign(globalThis, {
  window: globalThis, innerWidth: 1180, innerHeight: 760, addEventListener: win.addEventListener.bind(win), matchMedia: () => ({ matches: false }),
  getComputedStyle: () => ({ paddingLeft: '18px', paddingRight: '18px', paddingTop: '4px', paddingBottom: '18px', marginBottom: '0px' }),
  requestAnimationFrame: (fn) => frames.push(fn), setInterval: () => 0, IntersectionObserver: class { observe() {} unobserve() {} },
  document: Object.assign(doc, { createElement: (t) => new Element(t), createElementNS: (_, t) => new Element(t), activeElement: null, visibilityState: 'hidden',
    getElementById: (id) => (id === 'apkInput' ? apk : null), querySelector: (q) => document.body.querySelector(q) }),
  fetch: async (path, { method, body, signal }) => {
    const json = (x, status = 200) => ({ ok: status < 400, status, headers: { get: () => 'application/json' }, json: async () => x });
    const sent = body ? JSON.parse(body) : undefined;
    const i = Number(/instances\/(\d+)/.exec(path)?.[1] ?? -1);
    if (method === 'GET') {
      if (path === '/api/page-state') return json({ layout: null, seen: [], apps: {} });
      server.asked.push(path);
      if (path.includes('?fresh=1')) server.fresh?.(i);
      return server.apps[i] ? json({ apps: structuredClone(server.apps[i]), at: '', reading: server.reading }) : json({ error: { code: 'internal', message: 'x' } }, 500);
    }
    server.sent.push([method, path, sent]);
    if (server.answer) return json(await server.answer(path, sent, signal));
    if (path.endsWith('/launch')) return json({ instance: i, app: { package: sent.app, ok: true } });
    return json(method === 'POST' ? { id: 'j' + server.sent.length, index: i, kind: path.split('/').at(-1), state: 'running', created_at: '2026-01-01T00:00:00Z' } : {});
  },
});
globalThis.setTimeout = (fn, ms) => { const t = { fn, ms }; timers.push(t); return t; };
globalThis.clearTimeout = (t) => { timers = timers.filter((x) => x !== t); };
const pass = (ms) => { const due = timers.filter((t) => t.ms === ms); timers = timers.filter((t) => t.ms !== ms); due.forEach((t) => t.fn()); };
const settle = async () => { for (let k = 0; k < 12; k++) { await new Promise((r) => { setImmediate(r); }); const due = frames; frames = []; for (const fn of due) fn(); } };
const apk = new Element('input');
apk.click = () => { apk.clicked = true; };
const page = document.body = new Element('body');
const desk = new Element('main');
const grid = new Element('div');
const pickBtn = new Element('button');
page.append(pickBtn, desk);
desk.append(grid);

function fire(target, type, more = {}) {
  const e = { type, target, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...more };
  for (let n = target; n; n = n.parentNode) for (const fn of [n['on' + type], ...n.handlers.filter((q) => q.type === type).map((q) => q.fn)]) fn?.(e);
  return e;
}

const { S, subscribe } = await import('../internal/ui/web/js/store.js');
const { initUI } = await import('../internal/ui/web/js/ui.js');
const { initGrid, renderGrid, allCards } = await import('../internal/ui/web/js/cards.js');
const { adopt } = await import('../internal/ui/web/js/desk.js');
const { loadPageState } = await import('../internal/ui/web/js/pagestate.js');
const { initMulti, updateMulti } = await import('../internal/ui/web/js/multi.js');
const { collect, dropReceipt } = await import('../internal/ui/web/js/notices.js');
const { appIcon, appsChanged } = await import('../internal/ui/web/js/apps.js');
const { onJob, openApp } = await import('../internal/ui/web/js/actions.js');
initUI();
initGrid(grid);
initMulti(pickBtn, page, grid);
subscribe(() => renderGrid());
await loadPageState(() => {});

const HASH = 'a'.repeat(64);
const own = (name, more = {}) => ({ package: 'com.example.' + name, name: '示例' + name, system: false, icon: HASH, ...more });
const SETTINGS = { package: 'com.android.settings', name: '设置', system: true, icon: HASH };
const inst = (index, more = {}) => ({ index, name: 'mas_' + index, title: '实例 ' + index, status: 'offline', running: false, initialized: true, busy: '', config: { cpu: 6, memory_mb: 6144, fps: 60 }, ...more });
const on = (index, more = {}) => inst(index, { status: 'online', running: true, window: true, started_at_ms: 1, ...more });
const show = async (...instances) => { S.list = { root: 'X:\\ModAVD', instances }; renderGrid(); updateMulti(); await settle(); };
const card = (i) => allCards().find((c) => c.i === i);
const deck = (i) => card(i).deck;
const names = (i) => deck(i).children.map((b) => b.children[1].textContent);
const app = (i, name) => deck(i).children.find((b) => b.children[1].textContent === name);
const icon = (i, name) => app(i, name).children[0];
const off = (b) => b.getAttribute('aria-disabled') === 'true';
const told = () => collect({}).filter((x) => x.key.startsWith('told'));
const key = (k) => fire(document.activeElement, 'keydown', { key: k });
const openMenu = (i) => { fire(app(i, '添加'), 'click'); return page.querySelector('.menu'); };
const entry = (menu, text) => menu.querySelectorAll('button').find((b) => b.textContent === text);
const saved = async () => { server.sent.length = 0; pass(300); await settle(); return server.sent.find(([m]) => m === 'PUT')?.[2].apps; };

beforeEach(async () => {
  for (let x; (x = told()[0]); ) dropReceipt(Number(x.key.slice(4)));
  page.querySelector('.menu')?.remove();
  Object.assign(S, { jobs: new Map(), pending: {}, check: null, conn: 'open' });
  Object.assign(server, { apps: {}, sent: [], asked: [], answer: null, fresh: null, reading: false });
  document.activeElement = page;
  await show(inst(9)); // the others are gone, with what was chosen for them
  adopt({ mode: 'free', sizes: { 3: 'X' }, order: [] });
  timers = [];
  Object.assign(server, { sent: [], asked: [] });
});

test('before the user has chosen: the apps he installed, in the order of the list, then 添加', async () => {
  server.apps[3] = [own('甲'), own('乙'), SETTINGS];
  await show(on(3), on(0));
  assert.deepEqual([names(3), deck(3).hidden, deck(3).dataset.look], [['示例甲', '示例乙', '添加'], false, 'high']);
  assert.deepEqual([deck(0).hidden, server.asked], [true, ['/api/instances/3/apps']], 'a card without the row asks for nothing');
  assert.equal(app(3, '示例甲').getAttribute('title'), '示例甲');
  const [img] = icon(3, '示例甲').children;
  assert.equal(img.getAttribute('src'), '/api/app-icons/' + HASH);
  // the next updates neither ask again nor build anything anew
  const buttons = [...deck(3).children];
  await show(on(3), on(0));
  assert.deepEqual([deck(3).children, icon(3, '示例甲').children[0] === img, server.asked.length], [buttons, true, 1]);
  assert.deepEqual(server.sent, []);
});

test('what does not fit is left out; 添加 is always there', async () => {
  server.apps[3] = Array.from({ length: 20 }, (_, k) => own(String(k)));
  await show(on(3));
  assert.deepEqual([names(3).length, names(3).at(-1)], [9, '添加']);
  server.apps[3] = [];
  appsChanged(3);
  await settle();
  assert.deepEqual(names(3), ['添加']);
});

test('the menu: what is ticked is on the card, at once; the menu stays, and an app installed later does not come by itself', async () => {
  server.apps[3] = [own('甲'), own('乙'), SETTINGS];
  await show(on(3));
  const menu = openMenu(3);
  const ticks = () => menu.querySelectorAll('button').map((b) => b.getAttribute('aria-checked'));
  assert.equal(menu.children[0].textContent, '在卡片上显示');
  assert.deepEqual(menu.querySelectorAll('button').map((b) => b.textContent), ['示例甲', '示例乙', '设置', '安装 APK…']);
  assert.deepEqual(menu.children[1].children.map((x) => x.className), ['menu-item', 'menu-item', 'menu-sep', 'menu-item'], 'a line before the ones of the system');
  assert.deepEqual(ticks(), ['true', 'true', 'false', null]);
  assert.equal(entry(menu, '示例甲').getAttribute('role'), 'menuitemcheckbox');
  fire(entry(menu, '设置'), 'click');
  fire(entry(menu, '示例甲'), 'click');
  await settle();
  assert.deepEqual([ticks(), names(3), menu.isConnected], [['false', 'true', 'true', null], ['示例乙', '设置', '添加'], true]);
  assert.deepEqual(await saved(), { 3: ['com.example.乙', 'com.android.settings'] });
  server.apps[3] = [own('丙'), ...server.apps[3]];
  appsChanged(3);
  await settle();
  assert.deepEqual(names(3), ['示例乙', '设置', '添加']);
});

test('the menu has the guest asked again: what was installed inside comes into it while it is open, where the focus stays', async () => {
  server.apps[3] = [own('甲'), own('乙'), SETTINGS];
  await show(on(3));
  const menu = openMenu(3);
  key('ArrowDown');
  const picture = entry(menu, '示例乙').children[0].made;
  server.fresh = (i) => { server.fresh = null; server.apps[i] = [own('新'), own('乙'), SETTINGS]; }; // 甲 was uninstalled
  await settle();
  assert.deepEqual(server.asked, ['/api/instances/3/apps', '/api/instances/3/apps?fresh=1']);
  assert.deepEqual([menu.isConnected, menu.querySelectorAll('button').map((b) => b.textContent)], [true, ['示例新', '示例乙', '设置', '安装 APK…']]);
  assert.deepEqual([document.activeElement.textContent, entry(menu, '示例乙').children[0].made === picture, names(3)], ['示例乙', true, ['示例新', '示例乙', '添加']]);
  fire(entry(menu, '示例新'), 'click');
  key('ArrowDown');
  await settle();
  assert.deepEqual([names(3), document.activeElement.textContent], [['示例乙', '添加'], '设置'], 'its entries work like the first ones');
  // nothing new: nothing is built again
  const { made } = entry(menu, '设置');
  appsChanged(3);
  await settle();
  assert.equal(entry(menu, '设置').made, made);
  key('Escape');
  assert.equal(page.querySelector('.menu'), null);
});

test('the first list comes while the menu is open', async () => {
  server.apps[3] = [];
  await show(on(3));
  const menu = openMenu(3);
  server.apps[3] = [own('甲')];
  await settle();
  assert.deepEqual([menu.children[0].textContent, menu.querySelectorAll('button').map((b) => b.textContent)], ['在卡片上显示', ['示例甲', '安装 APK…']]);
});

test('ticked but without a place in the row: the menu says so, as the ticks change', async () => {
  server.apps[3] = [...Array.from({ length: 8 }, (_, k) => own(String(k))), SETTINGS];
  await show(on(3));
  const menu = openMenu(3);
  await settle();
  const out = () => menu.querySelectorAll('button').filter((b) => b.querySelector('.menu-hint')).map((b) => b.children[1].textContent);
  assert.deepEqual([out(), menu.children[0].textContent], [[], '在卡片上显示']);
  fire(entry(menu, '设置'), 'click');
  await settle();
  assert.deepEqual([out(), menu.children[0].textContent, names(3).includes('设置')], [['设置'], '在卡片上显示最多 8 个', false]);
  const b = menu.querySelectorAll('button').find((x) => x.children[1].textContent === '设置');
  assert.deepEqual([b.textContent, b.getAttribute('aria-checked'), b.getAttribute('title')], ['设置未显示', 'true', '设置\n位置已满。取消勾选其他应用，或将卡片调大后即可显示。']);
  assert.equal(menu.querySelector('.menu-list').getAttribute('aria-label'), '在卡片上显示 最多 8 个');
  fire(entry(menu, '示例0'), 'click');
  await settle();
  assert.deepEqual([out(), menu.children[0].textContent, names(3).at(-2)], [[], '在卡片上显示', '设置']);
});

test('nothing ticked is a choice too', async () => {
  server.apps[3] = [own('甲')];
  await show(on(3));
  fire(entry(openMenu(3), '示例甲'), 'click');
  await settle();
  assert.deepEqual([names(3), await saved()], [['添加'], { 3: [] }]);
  appsChanged(3);
  await settle();
  assert.deepEqual(names(3), ['添加']);
});

test('an app that is uninstalled is not shown, and is there again when it comes back', async () => {
  server.apps[3] = [own('甲'), own('乙')];
  await show(on(3));
  const menu = openMenu(3);
  fire(entry(menu, '示例乙'), 'click');
  fire(entry(menu, '示例乙'), 'click');
  await settle();
  assert.deepEqual(names(3), ['示例甲', '示例乙', '添加']);
  server.apps[3] = [own('乙')];
  appsChanged(3);
  await settle();
  assert.deepEqual(names(3), ['示例乙', '添加']);
  server.apps[3] = [own('甲'), own('乙')];
  appsChanged(3);
  await settle();
  assert.deepEqual(names(3), ['示例甲', '示例乙', '添加']);
});

test('an instance that is gone takes its choice along: a new one with its number starts over', async () => {
  server.apps[3] = [own('甲')];
  await show(on(3), on(0));
  fire(entry(openMenu(3), '示例甲'), 'click');
  await show(on(0));
  adopt({ mode: 'free', sizes: { 3: 'X' }, order: [] });
  await show(on(3), on(0));
  assert.deepEqual(names(3), ['示例甲', '添加']);
});

test('without a picture a letter: none there, or it cannot be loaded; a name that is the package counts by its last part', () => {
  const look = (x) => [x.className, x.textContent, x.children.length];
  assert.deepEqual(look(appIcon(own('甲', { icon: undefined }))), ['app-ic is-letter', '示', 0]);
  assert.deepEqual(look(appIcon({ package: 'com.example.game', name: 'com.example.game' })), ['app-ic is-letter', 'G', 0]);
  const x = appIcon(own('甲'));
  assert.deepEqual(look(x), ['app-ic', '', 1]);
  fire(x.children[0], 'error');
  assert.deepEqual(look(x), ['app-ic is-letter', '示', 0]);
});

test('a click on one: opened as the instance runs, with a window or without', async () => {
  server.apps[3] = [own('甲')];
  for (const window of [true, false]) {
    server.sent.length = 0;
    await show(on(3, { window }));
    fire(app(3, '示例甲'), 'click');
    renderGrid();
    assert.equal(app(3, '示例甲').getAttribute('aria-busy'), 'true');
    fire(app(3, '示例甲'), 'click');
    await settle();
    assert.deepEqual(server.sent, [['POST', '/api/instances/3/launch', { app: 'com.example.甲' }]], 'once, and it is not started again');
    assert.equal(told()[0].title, '已在「实例 3」中打开「示例甲」');
    assert.equal(app(3, '示例甲').getAttribute('aria-busy'), null);
  }
});

test('it cannot be opened: said with the reason; not when the instance was shut down meanwhile', async () => {
  server.apps[3] = [own('甲')];
  let code = 'timeout';
  server.answer = () => ({ app: { ok: false, package: 'com.example.甲', code, message: '已发出打开 com.example.甲/.Main 的请求', advice: '用 modavd shell 看 logcat' } });
  await show(on(3));
  fire(app(3, '示例甲'), 'click');
  await settle();
  const said = async () => { const [x] = told(); dropReceipt(Number(x.key.slice(4))); return [x.title, x.text, x.acts.map((a) => a.text)]; };
  assert.deepEqual(await said(), ['「实例 3」已开机，应用未能打开', '「示例甲」可能仍在启动，或正在等待授权、更新。请查看画面。', ['查看画面']]);
  for (const [next, text, acts] of [['app_not_installed', '此实例未安装「示例甲」。请安装后重试。', []], ['app_launch_failed', '「示例甲」启动失败。请查看画面中的提示，或重新安装此应用。', ['查看画面']],
    ['new_one', '「示例甲」启动失败。请查看画面中的提示，或重新安装此应用。', ['查看画面']]]) {
    code = next;
    fire(app(3, '示例甲'), 'click');
    await settle();
    assert.deepEqual((await said()).slice(1), [text, acts], next);
  }
  fire(app(3, '示例甲'), 'click');
  await show(inst(3));
  assert.deepEqual(told(), []);
});

test('another one is clicked while the first opens: only the last is waited for', async () => {
  server.apps[3] = [own('甲'), own('乙')];
  const waiting = [];
  server.answer = (path, { app: pkg }, signal) => new Promise((done, fail) => {
    signal.addEventListener('abort', () => fail(new DOMException('', 'AbortError')));
    waiting.push(() => done({ app: { ok: true, package: pkg } }));
  });
  await show(on(3));
  fire(app(3, '示例甲'), 'click');
  fire(app(3, '示例乙'), 'click');
  await settle();
  assert.deepEqual(['示例甲', '示例乙'].map((x) => app(3, x).getAttribute('aria-busy')), [null, 'true']);
  waiting[1]();
  await settle();
  assert.deepEqual(told().map((x) => x.title), ['已在「实例 3」中打开「示例乙」']);
});

test('the instance is off: it is started for the app', async () => {
  server.apps[3] = [own('甲')];
  await show(inst(3));
  fire(app(3, '示例甲'), 'click');
  assert.equal(told()[0].title, '正在开机，完成后将打开「示例甲」');
  await settle();
  assert.deepEqual(server.sent, [['POST', '/api/instances/3/start', { launch: 'com.example.甲' }]]);
  await show(inst(3, { status: 'starting', busy: 'starting' }));
  assert.ok(off(app(3, '示例甲')));
  dropReceipt(Number(told()[0].key.slice(4)));
  await show(on(3));
  onJob({ id: 'j1', kind: 'start', index: 3, state: 'done', created_at: '2026-01-01T00:00:00Z', result: { app: { ok: true, package: 'com.example.甲' }, warnings: [] }, warnings: [] });
  const [x] = told();
  assert.deepEqual([x.title, x.acts.map((a) => a.text)], ['「实例 3」已开机，正在打开「示例甲」', ['查看画面']]);
});

test('where a game has a session of its own (Linux), one that is off is started for that; what belongs to Android is only opened', async () => {
  const info = S.info;
  S.info = { ...info, game_sessions: true };
  server.apps[3] = [own('甲'), SETTINGS];
  await show(inst(3));
  await openApp(3, 'com.example.甲');
  await openApp(3, SETTINGS.package);
  S.info = info;
  assert.deepEqual(server.sent.filter(([, path]) => path.endsWith('/start')).map((x) => x[2]), [{ launch: 'com.example.甲', game: true }, { launch: 'com.android.settings' }]);
});

test('when nothing can be opened: greyed out with the reason, and a click sends nothing', async () => {
  server.apps[3] = [own('甲')];
  const task = (kind, more) => S.jobs.set(kind, { id: kind, kind, index: 3, state: 'running', created_at: '2026-01-01T00:00:00Z', ...more });
  const wait = '开机或关机完成后可用';
  for (const [what, x, job, why] of [
    ['starting', inst(3, { status: 'starting', busy: 'starting', running: true }), null, wait],
    ['the settings after the boot', on(3, { busy: 'starting' }), null, wait],
    ['shutting down', on(3, { busy: 'stopping' }), null, wait],
    ['about to shut down', on(3), () => task('stop', { progress: { step: 'grace' } }), wait],
    ['its disk is being cleaned up', inst(3), () => task('disk-compact'), /./],
    ['an app is being installed', on(3), () => task('install'), /./],
    ['the bridge has to be put back', inst(3, { bridge_recovery: true }), null, /./],
  ]) {
    S.jobs.clear();
    job?.();
    await show(x);
    server.sent.length = 0;
    const b = app(3, '示例甲');
    const tip = b.getAttribute('title').split('\n')[1] || '';
    assert.deepEqual([off(b), deck(3).hidden], [true, false], what);
    if (why === wait) assert.equal(tip, wait, what);
    else assert.match(tip, why, what);
    fire(b, 'click');
    await settle();
    assert.deepEqual(server.sent, [], what);
  }
  S.jobs.clear();
  await show(on(3));
  assert.equal(off(app(3, '示例甲')), false);
});

test('an instance that is not made yet has no row; the card keeps its height', async () => {
  server.apps[3] = [own('甲')];
  await show(on(3));
  const { height } = card(3).el.style;
  for (const status of ['creating', 'create_failed']) {
    await show(inst(3, { status }));
    assert.deepEqual([deck(3).hidden, card(3).el.style.height], [true, height]);
  }
});

test('the keyboard: Down opens the menu, the arrows go through it, Escape leads back to 添加', async () => {
  server.apps[3] = [own('甲'), SETTINGS];
  await show(on(3));
  app(3, '添加').focus();
  key('ArrowDown');
  const menu = page.querySelector('.menu');
  assert.deepEqual([document.activeElement.textContent, app(3, '添加').getAttribute('aria-expanded')], ['示例甲', 'true']);
  key('ArrowDown');
  assert.equal(document.activeElement.textContent, '设置');
  assert.equal(key('ArrowRight').defaultPrevented, false);
  fire(document.activeElement, 'click'); // what Space does to a button
  assert.deepEqual([document.activeElement.textContent, document.activeElement.getAttribute('aria-checked'), menu.isConnected], ['设置', 'true', true]);
  key('ArrowDown');
  key('ArrowDown');
  assert.equal(document.activeElement.textContent, '示例甲', 'and round');
  key('Escape');
  assert.deepEqual([page.querySelector('.menu'), document.activeElement], [null, app(3, '添加')]);
});

test('安装 APK… in the menu needs the instance to run', async () => {
  server.apps[3] = [];
  await show(inst(3));
  let b = entry(openMenu(3), '安装 APK…');
  assert.deepEqual([off(b), b.getAttribute('title')], [true, '开机后才能安装应用']);
  assert.equal(page.querySelector('.menu').querySelectorAll('button').length, 1, 'no title above nothing');
  fire(app(3, '添加'), 'click');
  await show(on(3));
  b = entry(openMenu(3), '安装 APK…');
  assert.equal(off(b), false);
  fire(b, 'click');
  assert.deepEqual([apk.clicked, apk.dataset.index], [true, '3']);
});

test('an app was installed: its name is waited for, and 打开 opens it', async () => {
  server.apps[3] = [own('甲')];
  await show(on(3));
  server.reading = true; // the guest is being read since the installation
  const done = (id) => { S.watch.add(id); onJob({ id, kind: 'install', index: 3, state: 'done', created_at: '2026-01-01T00:00:00Z', result: { package: 'com.example.乙', apk: 'b.apk' } }); };
  done('i1');
  await settle();
  assert.deepEqual(told(), [], 'the back end has not read the apps yet');
  server.apps[3].push(own('乙'));
  server.reading = false;
  appsChanged(3);
  await settle();
  const [x] = told();
  assert.deepEqual([x.title, x.acts.map((a) => a.text)], ['已将「示例乙」安装到「实例 3」', ['打开']]);
  x.acts[0].run();
  await settle();
  assert.deepEqual(server.sent.at(-1), ['POST', '/api/instances/3/launch', { app: 'com.example.乙' }]);
  // it never hears of it: the package will do
  server.reading = true;
  server.apps[3] = [own('甲')];
  appsChanged(3);
  await settle();
  for (let t; (t = told()[0]); ) dropReceipt(Number(t.key.slice(4)));
  done('i2');
  await settle();
  pass(5000);
  await settle();
  assert.equal(told()[0].title, '已将「com.example.乙」安装到「实例 3」');
});

test('an app with no entry on the desktop, or a list that cannot be read: said as soon as the reading is over', async () => {
  server.apps[3] = [own('甲')];
  await show(on(3));
  const done = (id) => { S.watch.add(id); onJob({ id, kind: 'install', index: 3, state: 'done', created_at: '2026-01-01T00:00:00Z', result: { package: 'com.example.ime', apk: 'ime.apk' } }); };
  const title = () => { const [x] = told(); if (x) dropReceipt(Number(x.key.slice(4))); return x?.title; };
  const said = '已将「com.example.ime」安装到「实例 3」';
  done('n1'); // read already, without it (a failed reading answers the same way)
  await settle();
  assert.equal(title(), said, 'without the five seconds');
  server.reading = true;
  done('n2');
  await settle();
  assert.equal(title(), undefined, 'the reading is still under way');
  server.reading = false;
  appsChanged(3); // the back end says that it ended, with nothing new
  await settle();
  assert.equal(title(), said);
  // a request from before the installation is on its way: its answer does not count, one more is made
  let answered;
  const real = fetch;
  globalThis.fetch = async (...a) => { const res = await real(...a); await new Promise((r) => { answered = r; }); return res; };
  appsChanged(3);
  await show(on(3));
  done('n3');
  server.reading = true; // what the next request is answered with
  globalThis.fetch = real;
  answered();
  await settle();
  assert.equal(title(), undefined);
  server.reading = false;
  appsChanged(3);
  await settle();
  assert.equal(title(), said);
});

test('the list is asked for again after a change, in the next boot, and half a minute after it could not be read', async () => {
  const asked = () => server.asked.length;
  await show(on(3));
  await show(on(3));
  assert.equal(asked(), 1, 'it could not be read');
  const now = Date.now;
  Date.now = () => now() + 31000;
  server.apps[3] = [own('甲')];
  await show(on(3));
  Date.now = now;
  assert.deepEqual([asked(), names(3)], [2, ['示例甲', '添加']]);
  await show(inst(3));
  assert.equal(asked(), 2);
  await show(on(3, { started_at_ms: 2 }));
  assert.equal(asked(), 3);
  appsChanged(3);
  await settle();
  assert.equal(asked(), 4);
  appsChanged(7);
  await settle();
  assert.equal(asked(), 4, 'another one');
});

test('多选: the row is part of the card that is picked', async () => {
  server.apps[3] = [own('甲')];
  await show(on(3));
  fire(pickBtn, 'click');
  assert.equal(deck(3).inert, true);
  fire(pickBtn, 'click');
  assert.equal(deck(3).inert, false);
});
