// Run: node --experimental-vm-modules --test scripts/test_create_batch_ui.mjs
// Drive the actual batch banner and its action through a small DOM and a JSON API boundary.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import vm from 'node:vm';

class Element {
  constructor(tag) {
    this.tag = tag;
    this.nodes = [];
    this.hidden = false;
    this.disabled = false;
    this.attrs = new Map();
    this.listeners = new Map();
  }
  get textContent() { return this.nodes.map(n => n instanceof Element ? n.textContent : String(n)).join(''); }
  set textContent(t) { this.nodes = [t]; }
  get firstChild() { return this.nodes[0]; }
  get nextSibling() { return this.parent?.nodes[this.parent.nodes.indexOf(this) + 1]; }
  setAttribute(k, v) { this.attrs.set(k, String(v)); }
  getAttribute(k) { return this.attrs.get(k); }
  hasAttribute(k) { return this.attrs.has(k); }
  removeAttribute(k) { this.attrs.delete(k); }
  append(...kids) { for (const k of kids) this.insertBefore(k); }
  prepend(...kids) { const at = this.nodes[0]; for (const k of kids) this.insertBefore(k, at); }
  remove() { if (this.parent) { this.parent.nodes.splice(this.parent.nodes.indexOf(this), 1); this.parent = null; } }
  insertBefore(n, before) {
    if (n instanceof Element) { n.remove(); n.parent = this; }
    const i = this.nodes.indexOf(before);
    this.nodes.splice(i < 0 ? this.nodes.length : i, 0, n);
  }
  addEventListener(event, fn) { this.listeners.set(event, fn); }
  click() { return this.listeners.get('click')?.(); }
  querySelectorAll() { return []; }
}
const noop = () => {};
const stubsFor = (get, post, errors, details) => ({
  'api.js': { api: { get, post } },
  'ui.js': { toast: noop, toastError: e => errors.push(e), copyText: noop },
  'panels.js': { openActivity: id => details.push(id), runCheck: noop },
});
async function harness({ get = () => Promise.reject(new Error('no fixture GET')),
  post = () => Promise.reject(new Error('no fixture POST')), withApp = false } = {}) {
  const errors = [];
  const details = [];
  const stubs = stubsFor(get, post, errors, details);
  const ids = new Map();
  let events;
  if (withApp) {
    const otherModules = {
      'cards.js': ['initGrid', 'renderGrid', 'summaryParts', 'setView'],
      'bootgate.js': ['setBootGateOpeners'],
      'classic-hint.js': ['maybeShowClassicHint'],
      'forms.js': ['openCreate', 'openSettings', 'openDelete', 'openDeleteMany'],
      'diagnostics.js': ['openComponentFetch'],
      'proxy.js': ['openProxy'],
      'viewer.js': ['openViewer', 'openLogs'],
      'update.js': ['loadUpdate', 'onUpdate', 'renderUpdatePill'],
      'settings-page.js': ['openManagerSettings'],
    };
    for (const [name, exports] of Object.entries(otherModules)) stubs[name] = Object.fromEntries(exports.map(key => [key, noop]));
    Object.assign(stubs['api.js'], { connectEvents: handlers => { events = handlers; return { reconnect: noop }; } });
    Object.assign(stubs['ui.js'], { initUI: noop, radioRow: (_el, pick) => pick });
    Object.assign(stubs['panels.js'], { openFeedback: noop, openComponents: noop, renderComponentsChip: noop, renderFeedbackChip: noop });
    Object.assign(stubs, { 'paint.js': { paint: noop }, 'land.js': { landscape: () => ({ el: new Element('svg'), light: noop }) } });
    stubs['theme.js'] = { normalTheme: () => 'system', syncTheme: noop };
  }
  const context = vm.createContext({
    URLSearchParams, location: { search: '?theme=system' }, window: {},
    requestAnimationFrame: noop, addEventListener: noop, setTimeout: noop, clearTimeout: noop,
    document: {
      body: new Element('body'), documentElement: { dataset: {} },
      querySelectorAll: () => [],
      createElement: tag => new Element(tag), createElementNS: (_ns, tag) => new Element(tag),
      getElementById(id) {
        if (!ids.has(id)) ids.set(id, new Element('div'));
        return ids.get(id);
      },
    },
  });
  const cache = new Map();
  async function load(spec) {
    const name = spec.replace(/^\.\//, '');
    const values = stubs[name];
    if (cache.has(name)) return cache.get(name);
    const path = new URL('../internal/ui/web/js/' + name, import.meta.url);
    const src = values ? '' : await readFile(path, 'utf8');
    if (cache.has(name)) return cache.get(name);
    const m = values ? new vm.SyntheticModule(Object.keys(values), function () {
      for (const [k, v] of Object.entries(values)) this.setExport(k, v);
    }, { context }) : new vm.SourceTextModule(src, { context });
    cache.set(name, m);
    await m.link(load);
    return m;
  }
  const view = await load('create-batches.js');
  await view.evaluate();
  if (withApp) await (await load('app.js')).evaluate();
  const parent = new Element('div');
  return { parent, errors, details, events, view: view.namespace, actions: cache.get('actions.js').namespace,
    state: cache.get('store.js').namespace.S, render: () => view.namespace.renderCreateBatches(parent),
    row: batch => parent.nodes.find(el => el.getAttribute('data-batch-id') === batch) };
}
const stamp = '2026-01-01T00:00:00Z';
const member = (id, batch, state, stage, more = {}) => ({ id, kind: 'create', index: +id.replace(/\D/g, ''),
  state, created_at: stamp, batch_id: batch, batch_stage: stage, ...more });
const envelope = (batch_id, jobs, cancel_requested = false) => ({ batch_id, jobs, cancel_requested });
function pending() {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { resolve, reject, promise };
}
const status = row => row.nodes[0].textContent;
const cancel = row => row.nodes[1];

test('cancel one batch with one request, retain completed work and count active vs. not started', async () => {
  const gate = pending();
  const posts = [];
  const h = await harness({ post: path => { posts.push(path); return gate.promise; } });
  const a1 = member('j1', 'b1', 'done', 'active');
  const a2 = member('j2', 'b1', 'running', 'active');
  const a3 = member('j3', 'b1', 'running', 'queued');
  const a4 = member('j4', 'b1', 'running', 'queued');
  const b1 = member('j5', 'b2', 'running', 'active');
  h.actions.onCreateBatch(envelope('b1', [a1, a2, a3, a4]));
  h.actions.onCreateBatch(envelope('b2', [b1]));
  h.render();
  const btn = cancel(h.row('b1'));
  assert.match(status(h.row('b1')), /已完成 1 台 · 正在新建 1 台 · 排队 2 台/);
  assert.equal(btn.textContent, '取消本批新建');
  const request = btn.click();
  void btn.click();
  h.render();
  assert.equal(btn.disabled, true);
  assert.equal(btn.getAttribute('aria-busy'), 'true');
  assert.match(status(h.row('b1')), /正在取消本批新建/);
  assert.equal(cancel(h.row('b2')).disabled, false);
  assert.deepEqual(posts, ['/api/create-batches/b1/cancel']);

  // The active cancellation is still cleaning up, while queued members will never start.
  const queuedCanceled = j => ({ ...j, state: 'canceled', batch_stage: 'not_started', batch_cancel_requested: true });
  gate.resolve(envelope('b1', [a1, a2, queuedCanceled(a3), queuedCanceled(a4)], true));
  await request;
  h.render();
  assert.match(status(h.row('b1')), /正在取消本批新建.*已完成 1 台 · 已取消 0 台 · 未开始 2 台/);
  assert.equal(btn.disabled, true);
  h.actions.onJob({ ...a2, state: 'canceled', batch_cancel_requested: true });
  h.actions.onJob(a3); // late enqueue snapshot
  h.actions.onCreateBatch(envelope('b1', [a1, a2, a3, a4])); // late GET
  h.render();
  assert.match(status(h.row('b1')), /本批新建已结束.*已完成 1 台 · 已取消 1 台 · 未开始 2 台/);
  assert.equal(btn.hidden, true);
  assert.equal(cancel(h.row('b2')).hidden, false);
  h.row('b1').nodes[2].click();
  assert.deepEqual(h.details, ['j2']);
});

test('reload gets the whole batch even when recent jobs contain only the active member', async () => {
  const gate = pending();
  const reads = [];
  const h = await harness({ get: path => { reads.push(path); return gate.promise; } });
  const older = member('j11', 'b3', 'done', 'active');
  const active = member('j12', 'b3', 'running', 'active', { batch_cancel_requested: true });
  const skipped = member('j13', 'b3', 'canceled', 'not_started', { batch_cancel_requested: true });
  h.actions.onJob(active);
  h.render();
  h.render();
  assert.match(status(h.row('b3')), /正在取消本批新建.*正在读取批次详情/);
  assert.deepEqual(reads, ['/api/create-batches/b3']);
  gate.resolve(envelope('b3', [older, active, skipped], true));
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.state.createBatches.get('b3').loaded, true);
  h.state.jobs.delete('j11'); // ordinary history can trim earlier members
  h.actions.onJob({ ...active, state: 'canceled' });
  h.render();
  assert.match(status(h.row('b3')), /已完成 1 台 · 已取消 1 台 · 未开始 1 台/);
  assert.equal(cancel(h.row('b3')).hidden, true);
});

test('failed cancel can retry and late completion is never called canceled', async () => {
  let calls = 0;
  const a = member('j1', 'late', 'running', 'active');
  const b = member('j2', 'late', 'done', 'active');
  const h = await harness({ post: () => ++calls === 1 ? Promise.reject(new Error('暂时失败')) :
    Promise.resolve(envelope('late', [{ ...a, state: 'done' }, b], true)) });
  h.actions.onCreateBatch(envelope('late', [a, b]));
  h.render();
  const btn = cancel(h.row('late'));
  await btn.click();
  h.render();
  assert.equal(h.errors.length, 1);
  assert.equal(btn.disabled, false);
  await btn.click();
  h.render();
  assert.match(status(h.row('late')), /本批新建已结束.*已完成 2 台 · 已取消 0 台 · 未开始 0 台/);
  assert.equal(btn.hidden, true);
});

test('single creation stays unchanged and cancellation with failure is not mislabeled', async () => {
  const h = await harness({});
  h.actions.onJob({ id: 'single', kind: 'create', state: 'running', index: 1, created_at: stamp });
  h.render();
  assert.equal(h.parent.hidden, true);
  const queued = member('j1', 'combo', 'running', 'queued', { progress: { done: 0, step: 'queued' } });
  const failed = member('j2', 'combo', 'failed', 'active');
  const skipped = member('j3', 'combo', 'canceled', 'not_started');
  h.actions.onCreateBatch(envelope('combo', [queued, failed, skipped]));
  h.actions.onJob({ ...queued, batch_stage: 'active', progress: null });
  h.actions.onJob(queued);
  h.render();
  assert.match(status(h.row('combo')), /正在新建 1 台 · 排队 0 台 · 未开始 1 台 · 失败 1 台/);
  h.actions.onJob({ ...queued, batch_stage: 'active', state: 'done' });
  h.render();
  assert.match(status(h.row('combo')), /已完成 1 台 · 已取消 0 台 · 未开始 1 台 · 失败 1 台/);
});

test('a transient detail read can be retried in a healthy window without inventing a result', async () => {
  let reads = 0;
  const secondRead = pending();
  const posts = [];
  const done = member('j31', 'reconnect', 'done', 'active');
  const failed = member('j32', 'reconnect', 'failed', 'active');
  const h = await harness({ withApp: true,
    get: path => {
      if (path === '/api/jobs') return Promise.resolve({ jobs: [] });
      if (path !== '/api/create-batches/reconnect') return Promise.resolve({});
      return ++reads === 1 ? Promise.reject(Object.assign(new Error('transient GET failure'), { status: 503 })) :
        secondRead.promise;
    },
    post: path => posts.push(path),
  });
  h.events.open();
  h.events.job(done); // only one finished member reached the window
  h.render(); // starts the detail read, which fails asynchronously
  await new Promise(resolve => setImmediate(resolve));
  h.events.instances({ instances: [] }); // connection remains healthy
  h.render();
  assert.equal(h.state.conn, 'open');
  assert.match(status(h.row('reconnect')), /无法读取批次详情/);
  assert.doesNotMatch(status(h.row('reconnect')), /本批新建已结束|已完成/);
  assert.equal(h.row('reconnect').nodes[2].hidden, true);
  assert.equal(reads, 1);
  const retry = h.row('reconnect').nodes[3];
  assert.equal(retry.hidden, false);
  const retrying = retry.click();
  h.render();
  assert.equal(retry.disabled, true);
  assert.match(status(h.row('reconnect')), /正在读取批次详情/);
  await retry.click();
  assert.equal(reads, 2);
  secondRead.resolve(envelope('reconnect', [done, failed]));
  await retrying;
  h.render();
  assert.match(status(h.row('reconnect')), /本批新建已结束.*已完成 1 台.*失败 1 台/);
  assert.equal(retry.hidden, true);
  assert.equal(reads, 2);
  assert.deepEqual(posts, []);
});

test('a batch absent from server history is removed from the banner and local activity after its 404', async () => {
  let detailReads = 0;
  const posts = [];
  const expired = member('j41', 'expired', 'running', 'active');
  const earlier = member('j42', 'expired', 'done', 'active');
  const other = member('j43', 'other', 'done', 'active');
  const unrelated = { id: 'j44', kind: 'create', state: 'done', index: 1, created_at: stamp };
  const h = await harness({ withApp: true,
    get: path => {
      if (path === '/api/jobs') return Promise.resolve({ jobs: [unrelated, other] });
      if (path === '/api/create-batches/expired') {
        detailReads++;
        return Promise.reject(Object.assign(new Error('not in recent server history'), { status: 404 }));
      }
      return Promise.resolve({});
    },
    post: path => posts.push(path),
  });
  h.actions.onCreateBatch(envelope('expired', [earlier, expired]));
  h.actions.onCreateBatch(envelope('other', [other]));
  h.render();
  assert.equal(cancel(h.row('expired')).hidden, false); // still looked active before reconnect
  h.events.lost(false);
  h.events.open(); // recent jobs contain newer history, and detail now returns 404
  await new Promise(resolve => setImmediate(resolve));
  h.render();
  assert.equal(detailReads, 1);
  assert.equal(h.row('expired'), undefined);
  assert.ok(h.row('other'));
  assert.equal(h.state.createBatches.has('expired'), false);
  assert.equal(h.state.jobs.has(expired.id), false);
  assert.equal(h.state.jobs.has(earlier.id), false);
  assert.equal(h.state.jobs.has(other.id), true);
  assert.equal(h.state.jobs.has(unrelated.id), true);
  assert.deepEqual(posts, []);
});

test('first SSE open catches batches created after the initial snapshot without overwriting newer events', async () => {
  const snapshot = pending();
  let lists = 0;
  const older = member('j1', 'missing', 'running', 'queued');
  const other = member('j2', 'dispatched', 'running', 'active', { progress: { done: 3, step: 'boot' } });
  const fresh = { ...other, warnings: ['new stream warning'] };
  const h = await harness({ withApp: true, get: (p) => {
    if (p === '/api/jobs') return ++lists === 1 ? Promise.resolve({ jobs: [] }) : snapshot.promise;
    if (p === '/api/create-batches/missing') return Promise.resolve(envelope('missing', [older]));
    if (p === '/api/create-batches/dispatched') return Promise.resolve(envelope('dispatched', [fresh]));
    return Promise.resolve({});
  }});
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(lists, 1);
  assert.equal(h.state.createBatches.size, 0);
  // Another tab created both batches between the initial read and the stream subscription.
  h.events.open();
  assert.equal(lists, 2);
  h.events.job(fresh);
  snapshot.resolve({ jobs: [older, other] });
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(h.state.jobs.get(other.id).warnings, fresh.warnings);
  h.render();
  assert.ok(h.row('missing'), 'recover the entire batch that received no live event');
});

test('a late initial jobs reply cannot overwrite the first-stream snapshot', async () => {
  const initial = pending();
  let lists = 0;
  const old = member('j1', 'overlap', 'running', 'active');
  const fresh = { ...old, warnings: ['first-stream snapshot'] };
  const h = await harness({ withApp: true, get: p => {
    if (p === '/api/jobs') return ++lists === 1 ? initial.promise : Promise.resolve({ jobs: [fresh] });
    return Promise.resolve({});
  }});
  h.events.open();
  await new Promise(resolve => setImmediate(resolve));
  initial.resolve({ jobs: [old] });
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(h.state.jobs.get(old.id).warnings, fresh.warnings);
});

test('a detail response does not overwrite events received while waiting for it', async () => {
  const detail = pending();
  const h = await harness({ get: () => detail.promise });
  const old = member('j1', 'details', 'running', 'active', { progress: { done: 4, step: 'boot' } });
  const fresh = { ...old, warnings: ['live warning'] };
  const missing = member('j2', 'details', 'running', 'queued');
  h.actions.onJob(old);
  h.render(); // begin request
  h.actions.onJob(fresh);
  detail.resolve(envelope('details', [old, missing]));
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(h.state.jobs.get(old.id).warnings, fresh.warnings);
  assert.equal(h.state.createBatches.get('details').jobs.size, 2);
});
