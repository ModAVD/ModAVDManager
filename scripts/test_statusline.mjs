// node --test scripts/test_statusline.mjs: how the status line writes what notices.js collects (statusline.js): the one on the
// line, several together, what the opened panel lists and in which order, its buttons, the mouse and the keyboard.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';

// ---- as much of a page as the module needs
class Node {
  constructor(name) { Object.assign(this, { nodeName: name, childNodes: [], parentNode: null }); }
  get textContent() { return this.childNodes.map((n) => n.textContent).join(''); }
  set textContent(t) { this.childNodes = []; if (t !== '') this.append(new Text(String(t))); }
  append(...nodes) { for (const n of nodes) { const x = typeof n === 'string' ? new Text(n) : n; x.remove(); x.parentNode = this; this.childNodes.push(x); } }
  insertBefore(n, ref) { if (!ref) return this.append(n); n.remove(); n.parentNode = this; this.childNodes.splice(this.childNodes.indexOf(ref), 0, n); }
  remove() { const p = this.parentNode; if (p) p.childNodes.splice(p.childNodes.indexOf(this), 1); this.parentNode = null; }
  replaceWith(n) { const p = this.parentNode; n.remove(); p.childNodes[p.childNodes.indexOf(this)] = n; n.parentNode = p; this.parentNode = null; }
  contains(n) { for (; n; n = n.parentNode) if (n === this) return true; return false; }
}
class Text extends Node {
  constructor(data) { super('#text'); this.nodeType = 3; this.data = data; }
  get textContent() { return this.data; }
}
class Element extends Node {
  constructor(name) {
    super(name.toUpperCase());
    const self = this;
    Object.assign(this, { nodeType: 1, attrs: new Map(), handlers: new Map(), hidden: false, inert: false, offsetHeight: 100 });
    this.style = { vars: {}, cssText: '', setProperty(k, v) { this.vars[k] = v; } };
    const key = (k) => 'data-' + k.replace(/[A-Z]/g, (c) => '-' + c.toLowerCase());
    this.dataset = new Proxy({}, { get: (_, k) => self.attrs.get(key(k)), set: (_, k, v) => { self.attrs.set(key(k), String(v)); return true; } });
    this.classList = {
      contains: (c) => this.className.split(' ').includes(c), add: (c) => { if (!this.classList.contains(c)) this.className = `${this.className} ${c}`.trim(); },
      remove: (c) => { this.className = this.className.split(' ').filter((x) => x !== c).join(' '); }, toggle: (c, on) => this.classList[on ? 'add' : 'remove'](c),
    };
  }
  get tagName() { return this.nodeName; }
  get className() { return this.attrs.get('class') || ''; }
  set className(v) { this.attrs.set('class', v); }
  get attributes() { return [...this.attrs].map(([name, value]) => ({ name, value })); }
  get tabIndex() { return Number(this.attrs.get('tabindex') ?? 0); }
  set tabIndex(v) { this.attrs.set('tabindex', String(v)); }
  get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
  hasAttribute(k) { return this.attrs.has(k); }
  getAttribute(k) { return this.attrs.get(k) ?? null; }
  setAttribute(k, v) { this.attrs.set(k, String(v)); }
  removeAttribute(k) { this.attrs.delete(k); }
  addEventListener(type, fn) { this.handlers.set(type, [...(this.handlers.get(type) || []), fn]); }
  replaceChildren(...nodes) { for (const n of [...this.childNodes]) n.remove(); this.append(...nodes); }
  get offsetTop() { return [...page.querySelectorAll('li')].indexOf(this.closest('li')) * 42; }
  get clientWidth() { return 100; }
  get scrollWidth() { return this.textContent.length * 10; }
  getBoundingClientRect() { return { left: 0, top: 50, right: 200, bottom: 82, width: 200, height: 32 }; }
  focus() { document.activeElement = this; }
  matches(q) { return q.startsWith('.') ? this.classList.contains(q.slice(1)) : q === '[data-act]' ? this.attrs.has('data-act') : this.nodeName === q.toUpperCase(); }
  closest(q) { for (let n = this; n?.nodeType === 1; n = n.parentNode) if (n.matches(q)) return n; return null; }
  querySelectorAll(q) { return this.children.flatMap((c) => [...(c.matches(q) ? [c] : []), ...c.querySelectorAll(q)]); }
  querySelector(q) { return this.querySelectorAll(q)[0] || null; }
}
const fire = (el, type, more = {}) => { const e = { type, target: el, preventDefault() {}, ...more }; for (let n = el; n; n = n.parentNode) for (const fn of n.handlers?.get(type) || []) fn(e); };
let clock = 100000;
let timers = [];
const page = new Element('div');
Object.assign(globalThis, {
  document: { activeElement: null, querySelector: () => null, createElement: (n) => new Element(n), createElementNS: (_, n) => new Element(n), createTextNode: (t) => new Text(t), addEventListener: (type, fn) => page.addEventListener(type, fn) },
  requestAnimationFrame: () => 0, innerWidth: 1180, innerHeight: 760,
  setTimeout: (fn, ms) => { const t = { fn, at: clock + (ms || 0) }; timers.push(t); return t; }, clearTimeout: (t) => { timers = timers.filter((x) => x !== t); },
});
globalThis.performance.now = () => clock;
const pass = (ms) => { clock += ms; for (const t of timers.filter((x) => x.at <= clock)) { timers = timers.filter((x) => x !== t); t.fn(); } };

const { S } = await import('../internal/ui/web/js/store.js');
const { mountStatusLine } = await import('../internal/ui/web/js/statusline.js');
const { tell, shutTogether } = await import('../internal/ui/web/js/notices.js');

const asked = [];
const does = new Proxy({}, { get: (_, what) => (...args) => (what === 'gate' ? null : void asked.push([what, ...args.map((a) => a?.index ?? a)])) });
let seq = 0;
const inst = (index, title, more = {}) => ({ index, name: 'mas_' + index, title, status: 'offline', initialized: true, busy: '', config: {}, ...more });
const online = (index, title, more = {}) => inst(index, title, { status: 'online', running: true, window: true, ...more });
const starting = (index, title, done) => inst(index, title, { status: 'starting', boot_progress: done });
const failed = (index) => { const id = 'j' + ++seq; S.jobs.set(id, { id, index, kind: 'start', state: 'failed', created_at: new Date(Date.UTC(2026, 0, 1) + seq * 1000).toISOString(), error: { code: 'timeout' } }); };
let el, line, body, status;
let root = 0;
const show = (...instances) => { S.list = { root: 'X:\\' + root, instances, host_memory: { total_bytes: 32 * 2 ** 30, available_bytes: 20 * 2 ** 30 } }; status.update(); };
const words = (x) => x.childNodes.map((n) => n.textContent).filter(Boolean).join(' | ');
const face = () => words(line.children[0]);
const rows = () => body.querySelectorAll('li').map(words);
const button = (text, from = el) => from.querySelectorAll('button').find((b) => b.textContent === text);
const click = (b) => { clock += 1000; status.update(); fire(b, 'click'); };

beforeEach(() => {
  root++;
  Object.assign(S, { jobs: new Map(), createBatches: new Map(), pending: {}, check: null, conn: 'open', lostAt: 0 });
  asked.length = 0;
  const host = new Element('div');
  page.replaceChildren(host);
  status = mountStatusLine(host, { does, bounds: () => ({ left: 90, right: 700 }) });
  [el] = host.children;
  [, line, body] = el.children;
  clock += 60000;
});

test('nothing going on: how many run and the memory in use; opened, every instance with its button', () => {
  show();
  assert.equal(el.hidden, true, 'no instance, nothing to say: no line');
  show(online(1, '主号'), inst(2, '小号'));
  assert.equal(el.hidden, false);
  assert.equal(el.dataset.k, 'idle');
  assert.deepEqual([line.querySelector('b').textContent, line.querySelector('span').textContent], ['1 台正在运行', '内存已占用 12 / 32 GB']);
  assert.equal(line.querySelector('button').getAttribute('aria-expanded'), 'false');
  assert.deepEqual([body.childNodes.length, body.inert], [0, true]);
  click(line.querySelector('button'));
  assert.equal(line.querySelector('button').getAttribute('aria-expanded'), 'true');
  assert.deepEqual([rows(), body.inert], [['主号 | 关机', '小号 | 开机'], false]);
  assert.equal(button('开机').getAttribute('aria-label'), '「小号」，开机');
  click(button('开机'));
  click(button('关机'));
  assert.deepEqual(asked, [['power', 2, 'start'], ['power', 1, 'stop-soon']]);
  // 关机 has become 取消 under the pointer: the second click of a double click does not take it back
  S.jobs.set('s', { id: 's', index: 1, kind: 'stop', state: 'running', progress: { step: 'grace' } });
  status.update();
  assert.deepEqual(rows(), ['主号 | 取消', '小号 | 开机'], 'once, not in a list below the table as well');
  clock += 150;
  fire(button('取消'), 'click');
  assert.equal(asked.length, 2);
  click(button('取消'));
  assert.deepEqual(asked[2], ['power', 1, 'cancel-job']);
  S.jobs.delete('s');
  show(inst(1, '主号'), inst(2, '小号'));
  assert.equal(line.querySelector('b').textContent, '全部已关机');
});

test('the instance list distinguishes an unfinished deletion from a missing folder', () => {
  show(inst(1, '主号', { storage_unavailable: true, storage_removing: true }), inst(2, '小号', { storage_unavailable: true }));
  click(line.querySelector('button'));
  assert.deepEqual(rows(), ['主号 | 继续删除', '小号 | 移除登记']);
  click(button('继续删除'));
  assert.deepEqual(asked, [['power', 1, 'resume-delete']]);
});

test('instance import shows the current step even with no cards and no new percentage', () => {
  const job = { id: 'import', index: -1, kind: 'import-instance', state: 'running', progress: { step: 'archive', done: 84, total: 100 } };
  S.jobs.set(job.id, job);
  show();
  assert.equal(face(), '导入实例复制数据84%');
  job.progress = { step: 'archive_rebuild', done: 85, total: 100 };
  status.update();
  assert.equal(face(), '导入实例重建磁盘85%');
  click(line.querySelector('button'));
  click(button('取消', body));
  assert.deepEqual(asked, [['cancelJob', job.id]]);
});

test('one thing on the line, its button right there, the rest as a number', () => {
  show(inst(1, '主号'), starting(2, '小号', 420), online(3, '日常'));
  assert.match(face(), /^小号启动安卓系统42%$/);
  assert.equal(line.querySelectorAll('button').length, 1, 'what goes on by itself needs no button on the line');
  failed(1);
  status.update();
  assert.equal(el.dataset.k, 'bad');
  assert.equal(face(), '主号开机失败 | 导出日志 | 另有 1 项');
  click(button('导出日志'));
  assert.deepEqual(asked, [['log', 1]]);
  // something that can still be canceled borrows the line; what is wrong stays in sight, in red
  S.jobs.set('s', { id: 's', index: 3, kind: 'stop', state: 'running', progress: { step: 'grace' } });
  status.update();
  assert.equal(face(), '日常3 秒后关机 | 取消 | 另有 1 项待处理');
  assert.ok(line.querySelector('.stat-more').classList.contains('is-bad'));
  assert.equal(line.querySelectorAll('.drain').length, 1);
});

test('关机 of several at once is one countdown with one 取消; opened, which ones, each to be taken back alone', () => {
  show(online(1, '主号'), online(2, '小号'), online(3, '日常'));
  shutTogether([1, 2, 3]);
  for (const i of [1, 2, 3]) S.jobs.set('s' + i, { id: 's' + i, index: i, kind: 'stop', state: 'running', progress: { step: 'grace' } });
  status.update();
  assert.equal(face(), '3 台即将关机 | 取消');
  assert.equal(line.querySelectorAll('.drain').length, 1);
  click(button('取消', line));
  assert.deepEqual(asked.splice(0), [['cancelJob', 's1'], ['cancelJob', 's2'], ['cancelJob', 's3']]);
  click(line.querySelector('button'));
  assert.deepEqual(rows(), ['主号 | 3 秒后关机 | 取消', '小号 | 3 秒后关机 | 取消', '日常 | 3 秒后关机 | 取消']);
  click(button('取消', body.querySelectorAll('li')[1]));
  assert.deepEqual(asked.splice(0), [['cancelJob', 's2']]);
  S.jobs.delete('s2');
  status.update();
  assert.deepEqual([face(), rows()], ['2 台即将关机 | 取消', ['主号 | 3 秒后关机 | 取消', '日常 | 3 秒后关机 | 取消']]);
  // the last one left is written as one, where the group was
  S.jobs.delete('s1');
  status.update();
  assert.deepEqual([face(), rows()], ['日常3 秒后关机 | 取消', []]);
  click(button('取消', line));
  assert.deepEqual(asked, [['cancelJob', 's3']]);
});

test('the countdown on the line goes from where it is, also when it gets there later', () => {
  const now = Date.now;
  try {
    let at = now();
    Date.now = () => at;
    show(online(1, '主号'), online(2, '小号'));
    const stop = (id, index) => S.jobs.set(id, { id, index, kind: 'stop', state: 'running', progress: { step: 'grace' } });
    const delay = () => line.querySelector('.drain').querySelector('u').style.animationDelay;
    stop('a', 1);
    status.update();
    assert.match(face(), /^主号3 秒后关机/);
    assert.equal(delay(), '0ms');
    const first = line.querySelector('.drain');
    at += 2000;
    stop('b', 2);
    status.update();
    assert.match(face(), /^主号/);
    assert.equal(line.querySelector('.drain'), first);
    assert.equal(delay(), '0ms', 'it goes on by itself');
    at += 1000;
    S.jobs.get('a').progress = { step: 'save' };
    status.update();
    assert.match(face(), /^小号3 秒后关机/);
    assert.notEqual(line.querySelector('.drain'), first);
    assert.equal(delay(), '-1000ms');
  } finally { Date.now = now; }
});

test('what the line has no room for is written out below it, and only that', () => {
  show(inst(1, '一个长到标题栏里放不下的实例名字'));
  failed(1);
  click(line.querySelector('button'));
  assert.match(body.querySelector('p').textContent, /^一个长到标题栏里放不下的实例名字\n安卓系统未能/);
  const now = Date.now, at = now() - 60000; // told a minute ago: gone when this test is over
  Date.now = () => at;
  try {
    tell({ tone: 'err', title: '操作失败', word: '实例正在运行', text: '请先关机' });
    click(line.querySelector('button'));
    click(line.querySelector('button'));
    assert.match(face(), /^操作失败实例正在运行/);
    assert.equal(body.querySelector('p').textContent, '请先关机');
    tell({ tone: 'err', title: '操作失败', word: '一句长到标题栏里放不下的报错', text: '' });
    click(line.querySelector('button'));
    click(line.querySelector('button'));
    assert.equal(body.querySelector('p').textContent, '一句长到标题栏里放不下的报错');
  } finally { Date.now = now; }
});

// a batch as actions.js keeps it: the instance being made is in the list and reads creating, the queued ones are not yet
const batch = (id, more = {}) => S.createBatches.set(id, { id, loaded: true, live: true, reported: false, cancelRequested: false, cancelPending: false, reading: false, readFailed: false, jobs: new Map(), ...more });
const making = (job, index, batchID) => S.jobs.set(job, { id: job, index, kind: 'create', state: 'running', batch_id: batchID, created_at: '2026-01-01T00:00:00Z' });
const creating = (index, title) => inst(index, title, { status: 'creating' });
const off = (b) => b.getAttribute('aria-disabled') === 'true';

test('a batch being created is one thing with one 取消 on the line; opened, each of it can be canceled alone', () => {
  batch('b1');
  [1, 2, 3].forEach((i) => making('c' + i, i, 'b1'));
  show(creating(1, '主号'));
  assert.match(face(), /^3 台正在新建\d*%? \| 取消$/);
  const all = button('取消', line);
  assert.equal(all.getAttribute('title'), '已完成的实例会保留，排队的实例不会开建');
  click(all);
  assert.deepEqual(asked.splice(0), [['cancelBatch', 'b1']], 'one request, not one for each');
  click(line.querySelector('button'));
  assert.equal(rows().length, 3);
  assert.match(rows()[0], /^主号 \| .*取消$/);
  assert.match(rows()[1], /^emu-2 \| 等待新建.*取消$/);
  assert.equal(body.querySelector('.stat-detail'), null, 'the button is not there a second time');
  assert.match(words(body.querySelector('.stat-foot')), /^3 台正在新建 \|/);
  click(button('取消', body.querySelectorAll('li')[2]));
  assert.deepEqual(asked.splice(0), [['cancelJob', 'c3']]);

  // being canceled: said on the button, which takes no click; so too with only the one being made left
  S.createBatches.get('b1').cancelPending = true;
  status.update();
  const stopping = button('正在取消', line);
  assert.equal(off(stopping), true);
  click(stopping);
  assert.deepEqual([asked, rows().filter((r) => r.endsWith('取消'))], [[], []]);
  Object.assign(S.createBatches.get('b1'), { cancelPending: false, cancelRequested: true });
  S.jobs.delete('c2');
  S.jobs.delete('c3');
  status.update();
  assert.match(face(), /^1 台正在新建\d*%? \| 正在取消$/);
});

test('two batches are two things, a creation of its own is as ever; with one left a batch is that one', () => {
  batch('b1');
  batch('b2');
  making('a1', 1, 'b1');
  making('a2', 2, 'b1');
  making('b3', 3, 'b2');
  making('b4', 4, 'b2');
  making('s', 5);
  show(inst(9, '旧'));
  click(line.querySelector('button'));
  const heads = () => rows().filter((r) => /正在新建|^emu-5/.test(r)).map((r) => r.replace(/\d+%/, ''));
  assert.match(face(), /^2 台正在新建.* \| 取消 \| 另有 2 项$/);
  click(button('取消', line));
  assert.deepEqual(asked.splice(0), [['cancelBatch', 'b1']]);
  assert.equal(heads().filter((r) => r.startsWith('2 台正在新建')).length, 1, 'the other one, with its own 取消');
  click(button('取消', body.querySelectorAll('li').find((li) => li.querySelector('b').textContent === '2 台正在新建')));
  assert.deepEqual(asked.splice(0), [['cancelBatch', 'b2']]);

  // one of each batch done: no group and no 取消 of a batch is left
  S.jobs.delete('a2');
  S.jobs.delete('b4');
  S.jobs.delete('s');
  status.update();
  assert.match(face(), /正在新建|emu-[13]/);
  assert.deepEqual(rows().filter((r) => r.startsWith('2 台正在新建')), []);
  click(body.querySelectorAll('li').find((li) => li.querySelector('b').textContent === 'emu-1').querySelector('button'));
  assert.deepEqual(asked.splice(0), [['cancelJob', 'a1']]);
});

test('a batch that begins while the table is open: the queued ones, which the table does not have, are below it', () => {
  show(inst(1, '主号'));
  click(line.querySelector('button'));
  batch('b1');
  making('c2', 2, 'b1');
  making('c3', 3, 'b1');
  status.update();
  assert.deepEqual(body.querySelectorAll('ul')[1].querySelectorAll('li').map((li) => li.querySelector('b').textContent), ['2 台正在新建', 'emu-2', 'emu-3']);
});

test('a batch that could not be read says so, with the read to ask for again', () => {
  batch('b1', { loaded: false, readFailed: true });
  show(inst(1, '主号'));
  assert.equal(face(), '无法读取批次详情 | 重试');
  click(button('重试', line));
  assert.deepEqual(asked, [['readBatch', 'b1']]);
});

test('not 全部已关机 while one of them is starting', () => {
  show(starting(1, '主号', 420), inst(2, '小号'));
  click(line.querySelector('button'));
  assert.deepEqual(words(body.querySelector('.stat-foot')), '1 台正在开机 | 内存已占用 12 / 32 GB');
  show(online(1, '主号'), starting(2, '小号', 420));
  assert.deepEqual(words(body.querySelector('.stat-foot')), '1 台正在运行 | 内存已占用 12 / 32 GB');
});

test('several instances starting are one thing with their common progress', () => {
  show(starting(1, '主号', 200), starting(2, '小号', 600), online(3, '日常'));
  assert.equal(face(), '2 台正在开机40%');
  click(line.querySelector('button'));
  assert.deepEqual(rows(), ['主号 | 启动安卓系统 | 20% | 取消', '小号 | 启动安卓系统 | 60% | 取消']);
  click(button('取消', body.querySelectorAll('li')[1]));
  assert.deepEqual(asked, [['stop', 2]]);
});

test('several shutting down have no percentage; one still waiting counts among those being created', () => {
  const going = (index, title) => online(index, title, { busy: 'stopping' });
  show(going(1, '主号'), going(2, '小号'));
  assert.equal(face(), '2 台正在关机');
  assert.equal(el.children[0].textContent, '2 台正在关机', 'said once, not every step of one of them');
  assert.equal(line.querySelectorAll('.roam').length, 1);
  show(inst(1, '新的', { status: 'creating', creation: 'creating', creation_progress: 40 }));
  S.jobs.set('c', { id: 'c', index: 2, kind: 'create', state: 'running', progress: { step: 'queued' } });
  status.update();
  assert.equal(face(), '2 台正在新建20%');
});

test('opened: the reason and the other buttons, then the rest; the order stays while it is open', () => {
  show(inst(1, '主号'), inst(2, '小号'), starting(3, '日常', 420));
  failed(1);
  click(line.querySelector('button'));
  assert.equal(body.querySelector('section').querySelector('p').textContent, '安卓系统未能在规定时间内启动。请重新开机；如果仍然失败，可以导出日志并反馈问题。');
  assert.deepEqual(body.querySelector('.stat-acts').querySelectorAll('button').map((b) => b.textContent), ['重新开机', '查看详情', '知道了']);
  assert.deepEqual(rows(), ['日常 | 启动安卓系统 | 42% | 取消']);
  failed(2); // newer, and would be first
  status.update();
  assert.match(face(), /^主号/);
  assert.deepEqual(rows().map((r) => r.split(' | ')[0]), ['日常', '小号']);
  click(line.querySelector('button')); // closed and opened again: in order
  click(line.querySelector('button'));
  assert.match(face(), /^小号/);
  assert.deepEqual(rows().map((r) => r.split(' | ')[0]), ['主号', '日常']);
  click(button('知道了'));
  status.update();
  assert.match(face(), /^主号/);
});

test('the pointer opens and closes it after a moment, a click keeps it open, Escape and a click elsewhere close it', () => {
  show(online(1, '主号'));
  const isOpen = () => el.classList.contains('is-open');
  fire(el, 'pointerenter', { pointerType: 'mouse' });
  assert.equal(isOpen(), false);
  pass(120);
  assert.equal(isOpen(), true);
  fire(el, 'pointerleave', { pointerType: 'mouse' });
  pass(100);
  fire(el, 'pointerenter', { pointerType: 'mouse' }); // back in time
  pass(300);
  assert.equal(isOpen(), true);
  fire(el, 'pointerleave', { pointerType: 'mouse' });
  pass(300);
  assert.equal(isOpen(), false);

  fire(el, 'pointerenter', { pointerType: 'mouse' });
  pass(120);
  click(line.querySelector('button')); // open already: it stays
  fire(el, 'pointerleave', { pointerType: 'mouse' });
  pass(1000);
  assert.equal(isOpen(), true);
  body.querySelector('button').focus();
  fire(body, 'keydown', { key: 'Escape', defaultPrevented: true });
  pass(10);
  assert.equal(isOpen(), true, 'something else has closed with it');
  fire(body, 'keydown', { key: 'Escape' });
  pass(10);
  assert.equal(isOpen(), false);
  assert.equal(document.activeElement, line.querySelector('button'), 'the focus goes back to the line');

  click(line.querySelector('button'));
  fire(page, 'pointerdown');
  pass(10);
  assert.equal(isOpen(), false);

  click(line.querySelector('button'));
  fire(line.querySelector('button'), 'click', { detail: 2 }); // a double click opens it, not open and closed
  assert.equal(isOpen(), true);
  fire(body, 'focusout', { relatedTarget: null });
  fire(body, 'focusout', { relatedTarget: line });
  pass(10);
  assert.equal(isOpen(), true);
  fire(body, 'focusout', { relatedTarget: page }); // the Tab key went on to the cards
  pass(10);
  assert.equal(isOpen(), false);
  assert.deepEqual([body.inert, rows().length], [true, 1], 'what was there goes with the panel');
});

test('a button that has just become another one takes no click', () => {
  show(inst(1, '主号'), inst(2, '小号'));
  failed(1);
  clock += 1000;
  status.update();
  const b = button('导出日志');
  failed(2); // the button under the pointer is now that of another instance
  status.update();
  assert.equal(button('导出日志'), b, 'the same element');
  clock += 200;
  fire(b, 'click');
  assert.deepEqual(asked, []);
  clock += 300;
  fire(b, 'click');
  assert.deepEqual(asked, [['log', 2]]);
});

test('a row that goes brings the next one under the pointer: that one takes no click either', () => {
  show(inst(1, '主号'), inst(2, '小号'), inst(3, '日常'), inst(4, '备用'));
  for (const i of [1, 2, 3, 4]) failed(i);
  for (const j of S.jobs.values()) j.error.code = 'insufficient_memory';
  click(line.querySelector('button'));
  assert.deepEqual(rows().map((r) => r.split(' | ')[0]), ['日常', '小号', '主号']);
  const [a, b] = body.querySelectorAll('li').map((li) => li.querySelector('button'));
  b.focus();
  click(a); // 重新开机, and its row goes
  S.jobs.set('again', { id: 'again', index: 3, kind: 'start', state: 'done', created_at: '2026-06-01T00:00:00Z' });
  status.update();
  assert.deepEqual(rows().map((r) => r.split(' | ')[0]), ['小号', '主号']);
  assert.equal(body.querySelector('li').querySelector('button'), b, 'the row itself is still the same one');
  assert.equal(document.activeElement, b);
  clock += 200;
  fire(b, 'click');
  assert.deepEqual(asked, [['start', 3]]);
  clock += 300;
  fire(b, 'click');
  assert.deepEqual(asked, [['start', 3], ['start', 2]]);
  // the one with the focus goes: the line has it, not the button of another instance
  S.jobs.set('more', { id: 'more', index: 2, kind: 'start', state: 'done', created_at: '2026-06-01T00:00:00Z' });
  status.update();
  assert.equal(document.activeElement, line.querySelector('button'));
});

test('拒绝 and 断开连接 clicked twice are one answer, not one more about the next phone', () => {
  const phones = (...ids) => ids.map((id, using) => ({ id, name: id, using }));
  const later = new Date(Date.now() + 60000).toISOString();
  for (const pinned of [false, true]) { // from the line as it is, and from what is opened below it
    S.phone = { request: { id: 'r1', code: '482716', expires_at: later }, devices: phones('a', 'b') };
    asked.length = 0;
    show(online(0, '主号'), online(1, '小号'));
    failed(0); // comes to the line when the request is gone, with a button of its own
    S.jobs.get('j' + seq).error.code = 'insufficient_memory';
    S.list.instances[0].status = 'offline';
    status.update();
    if (pinned) click(line.querySelector('button'));
    const where = pinned ? body : line;
    const deny = button('拒绝');
    click(deny);
    assert.deepEqual(asked, [['refusePhone', 'r1']]);
    S.phone = { devices: phones('a', 'b') };
    status.update();
    clock += 200;
    assert.ok(button('重新开机', line), 'there is another button now');
    fire(button('重新开机', line), 'click');
    assert.equal(asked.length, 1, 'nothing else was started');
    if (!pinned) continue;
    clock += 1000;
    click(button('断开连接', where));
    assert.deepEqual(asked.at(-1), ['cutPhone', 'a']);
    S.phone = { devices: phones('a', 'b').slice(1) };
    status.update();
    clock += 200;
    fire(button('断开连接', where), 'click');
    assert.equal(asked.length, 2);
  }
  S.phone = null;
});

test('the keyboard in the table: the focus stays with its instance, a key held down is one press', () => {
  show(online(1, '主号'), inst(2, '小号'));
  click(line.querySelector('button'));
  const b = button('关机');
  b.focus();
  click(b);
  assert.deepEqual(asked, [['power', 1, 'stop-soon']]);
  S.pending[1] = 'grace'; // sent, not answered: nothing to cancel yet
  status.update();
  assert.equal(document.activeElement, b);
  assert.equal(b.getAttribute('aria-disabled'), 'true');
  click(b);
  assert.equal(asked.length, 1);
  S.pending = {};
  S.jobs.set('s', { id: 's', index: 1, kind: 'stop', state: 'running', progress: { step: 'grace' } });
  status.update();
  assert.deepEqual([document.activeElement, b.textContent, b.getAttribute('aria-disabled'), b.getAttribute('aria-label')], [b, '取消', null, '「主号」，3 秒后关机，取消']);
  S.jobs.get('s').progress = { step: 'save' };
  status.update();
  assert.deepEqual([document.activeElement, b.textContent], [b, '正在关机']);
  let stopped = 0;
  fire(b, 'keydown', { key: 'Enter', repeat: true, preventDefault: () => stopped++ });
  fire(b, 'keydown', { key: 'Enter', repeat: false, preventDefault: () => stopped++ });
  assert.equal(stopped, 1);
});

test('in the table a shutdown counts down as on the card', () => {
  const now = Date.now;
  try {
    let at = now();
    Date.now = () => at;
    show(online(1, '主号'), inst(2, '小号'));
    click(line.querySelector('button'));
    S.jobs.set('s', { id: 's', index: 1, kind: 'stop', state: 'running', progress: { step: 'grace' } });
    status.update();
    const fill = body.querySelector('.drain').querySelector('u');
    assert.deepEqual([fill.style.animationDelay, fill.style.width], ['0ms', undefined]);
  } finally { Date.now = now; }
});

test('the table says what is being done to them, not that they are all off', () => {
  show(inst(1, '主号'), inst(2, '小号'));
  click(line.querySelector('button'));
  assert.match(face(), /^全部已关机/);
  show(starting(1, '主号', 420), inst(2, '小号'));
  assert.match(face(), /^1 台正在开机/);
});

test('something goes wrong while the table is open: the line, the list and the screen reader have it', () => {
  show(online(1, '主号'), inst(2, '小号'));
  click(line.querySelector('button'));
  assert.equal(line.querySelectorAll('button').length, 1);
  failed(2);
  status.update();
  assert.match(face(), /^1 台正在运行.* \| 另有 1 项待处理$/);
  assert.deepEqual(rows(), ['主号 | 关机', '小号 | 重新开机', '小号 | 开机失败 | 导出日志']);
  assert.equal(el.children[0].textContent, '小号，开机失败');
});

test('a short break of the connection does not make old failures new', () => {
  show(inst(1, '主号'));
  failed(1);
  status.update();
  line.classList.remove('is-new');
  S.conn = 'lost';
  S.lostAt = Date.now();
  status.update();
  assert.match(face(), /^正在重新连接/);
  assert.equal(line.classList.contains('is-new'), false);
  S.conn = 'open';
  S.lostAt = 0;
  status.update();
  assert.match(face(), /^主号/);
  assert.equal(line.classList.contains('is-new'), false);
});

test('it says aloud what is on the line, and marks only what goes wrong while the page is open', () => {
  const say = el.children[0];
  show(starting(1, '主号', 420), inst(2, '小号'));
  assert.equal(say.getAttribute('role'), 'status');
  assert.equal(say.textContent, '主号，启动安卓系统');
  assert.equal(line.classList.contains('is-new'), false);
  failed(2);
  status.update();
  assert.equal(say.textContent, '小号，开机失败');
  assert.equal(line.classList.contains('is-new'), true);
  fire(line, 'animationend');
  assert.equal(line.classList.contains('is-new'), false);
  status.update();
  assert.equal(line.classList.contains('is-new'), false, 'once');
});

test('a receipt gives the line back when its time is up', () => {
  const now = Date.now;
  try {
    let at = now();
    Date.now = () => at;
    show(starting(1, '主号', 420));
    tell({ title: '已复制' });
    status.update();
    assert.deepEqual([el.dataset.k, face()], ['done', '已复制 | 另有 1 项']);
    at += 3300;
    status.update();
    assert.match(face(), /^主号/);
  } finally { Date.now = now; }
});
