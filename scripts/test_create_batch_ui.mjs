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
  remove() { if (this.parent) { this.parent.nodes.splice(this.parent.nodes.indexOf(this), 1); this.parent = null; } }
  insertBefore(n, before) {
    if (n instanceof Element) { n.remove(); n.parent = this; }
    const i = this.nodes.indexOf(before);
    this.nodes.splice(i < 0 ? this.nodes.length : i, 0, n);
  }
  addEventListener(event, fn) { this.listeners.set(event, fn); }
  click() { return this.listeners.get('click')?.(); }
}
const noop = () => {};
const stubsFor = (get, post, errors, details) => ({
  'api.js': { api: { get, post } },
  'ui.js': { toast: noop, toastError: e => errors.push(e), copyText: noop },
  'panels.js': { openActivity: id => details.push(id), runCheck: noop },
});
async function harness({ get = () => Promise.reject(new Error('no fixture GET')),
  post = () => Promise.reject(new Error('no fixture POST')) } = {}) {
  const errors = [];
  const details = [];
  const stubs = stubsFor(get, post, errors, details);
  const context = vm.createContext({ requestAnimationFrame() {}, document: {
    createElement: tag => new Element(tag), createElementNS: (_ns, tag) => new Element(tag),
  } });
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
  const parent = new Element('div');
  return { parent, errors, details, view: view.namespace, actions: cache.get('actions.js').namespace,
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

test('a transient batch read failure never reports a partial snapshot as finished', async () => {
  const reads = [];
  const posts = [];
  const done = member('j31', 'reconnect', 'done', 'active');
  const active = member('j32', 'reconnect', 'running', 'active');
  const waiting = member('j33', 'reconnect', 'running', 'queued');
  const h = await harness({
    get: path => {
      reads.push(path);
      return reads.length === 1 ? Promise.reject(new Error('transient GET failure')) :
        Promise.resolve(envelope('reconnect', [done, active, waiting]));
    },
    post: path => posts.push(path),
  });
  h.actions.onJob(done);
  h.render();
  await new Promise(resolve => setImmediate(resolve));
  h.render();
  assert.match(status(h.row('reconnect')), /正在读取批次详情/);
  assert.doesNotMatch(status(h.row('reconnect')), /本批新建已结束/);
  assert.equal(h.row('reconnect').nodes[2].hidden, true);
  h.actions.refreshCreateBatchReads();
  h.render();
  await new Promise(resolve => setImmediate(resolve));
  h.render();
  assert.match(status(h.row('reconnect')), /正在依次新建 3 台实例.*已完成 1 台 · 正在新建 1 台 · 排队 1 台/);
  assert.deepEqual(reads, ['/api/create-batches/reconnect', '/api/create-batches/reconnect']);
  assert.deepEqual(posts, []);
});
