// Run: node --experimental-vm-modules --test scripts/test_create_batch_ui.mjs
// What the page knows of a batch of new instances: the real actions.js, notices.js and app.js with a JSON API boundary.
// How the status line writes it: test_statusline.mjs.
import assert from 'node:assert/strict';
import { readFile, readdir } from 'node:fs/promises';
import { test } from 'node:test';
import vm from 'node:vm';

class Element {
  constructor(tag) {
    this.tag = tag;
    this.nodes = [];
    this.hidden = false;
    this.attrs = new Map();
    this.classList = { add: () => {}, remove: () => {}, toggle: () => {}, contains: () => false };
  }
  get textContent() { return this.nodes.map(n => n instanceof Element ? n.textContent : String(n)).join(''); }
  set textContent(t) { this.nodes = [t]; }
  setAttribute(k, v) { this.attrs.set(k, String(v)); }
  getAttribute(k) { return this.attrs.get(k); }
  hasAttribute(k) { return this.attrs.has(k); }
  removeAttribute(k) { this.attrs.delete(k); }
  append(...kids) { this.nodes.push(...kids); }
  prepend(...kids) { this.nodes.unshift(...kids); }
  replaceChildren(...kids) { this.nodes = kids; }
  addEventListener() {}
  querySelectorAll() { return []; }
}
const noop = () => {};
// what a harness with app.js has as it is
const REAL = new Set(['actions.js', 'store.js', 'notices.js', 'copy.js', 'i18n.js', 'dom.js']);
async function harness({ get = () => Promise.reject(new Error('no fixture GET')),
  post = () => Promise.reject(new Error('no fixture POST')), withApp = false } = {}) {
  const errors = [];
  const toasts = [];
  const stubs = {
    // the list of instances is always answered: the page renders nothing sensible without it
    'api.js': { api: { get: path => (path === '/api/instances' ? Promise.resolve({ root: 'X:\\ModAVD', instances: [] }) : get(path)), post } },
    'ui.js': { toast: r => toasts.push(r), toastError: e => errors.push(e), copyText: noop, inDialog: () => false },
    'panels.js': { openActivity: noop, runCheck: noop },
    'viewer.js': { openViewer: noop },
    'bootgate.js': { bootGate: noop, bootGateFetch: noop, bootGateHint: noop, setBootGateOpeners: noop },
  };
  let events;
  if (withApp) {
    // app.js stands on the whole page. What it imports is nothing here, except what batches need: every name that anything
    // imports from such a module is there and answers later with nothing.
    const js = new URL('../internal/ui/web/js/', import.meta.url);
    const names = new Map();
    const wanted = new Set();
    for (const file of await readdir(js)) {
      if (!file.endsWith('.js')) continue;
      for (const [, list, from] of (await readFile(new URL(file, js), 'utf8')).matchAll(/import \{([^}]*)\} from '\.\/([\w-]+\.js)'/g)) {
        if (file === 'app.js' && !REAL.has(from)) wanted.add(from);
        if (!names.has(from)) names.set(from, new Set());
        for (const name of list.split(',')) if (name.trim()) names.get(from).add(name.trim().split(' as ')[0]);
      }
    }
    for (const name of wanted) stubs[name] = { ...Object.fromEntries([...names.get(name)].map(key => [key, async () => {}])), ...stubs[name] };
    Object.assign(stubs['api.js'], { connectEvents: handlers => { events = handlers; return { reconnect: noop }; } });
    Object.assign(stubs['ui.js'], { initUI: noop, radioRow: (_el, pick) => pick });
    Object.assign(stubs['panels.js'], { openFeedback: noop, openComponents: noop, renderComponentsChip: noop });
    Object.assign(stubs['viewer.js'], { openLogs: noop });
    Object.assign(stubs, { 'paint.js': { paint: noop }, 'land.js': { landscape: () => ({ el: new Element('svg'), light: noop }) } });
    stubs['theme.js'] = { normalTheme: () => 'system', syncTheme: async () => null };
    stubs['statusline.js'] = { mountStatusLine: () => ({ update: noop }) };
    stubs['blank.js'] = { initBlank: () => noop };
  }
  const ids = new Map();
  const frames = [];
  const byId = id => {
    if (!ids.has(id)) ids.set(id, new Element('div'));
    return ids.get(id);
  };
  const context = vm.createContext({
    URLSearchParams, location: { search: '?theme=system' }, window: {}, localStorage: { getItem: () => null, setItem: noop },
    requestAnimationFrame: f => frames.push(f), addEventListener: noop, setTimeout: noop, clearTimeout: noop, setInterval: noop,
    document: {
      body: new Element('body'), documentElement: Object.assign(new Element('html'), { dataset: {} }),
      querySelector: () => new Element('div'), querySelectorAll: () => [],
      createElement: tag => new Element(tag), createElementNS: (_ns, tag) => new Element(tag), getElementById: byId,
    },
  });
  const cache = new Map();
  // every module is made first and the graph is linked once, from the entry
  const make = (name) => {
    if (cache.has(name)) return cache.get(name);
    const values = stubs[name];
    const made = values ? Promise.resolve(new vm.SyntheticModule(Object.keys(values), function () {
      for (const [k, v] of Object.entries(values)) this.setExport(k, v);
    }, { context })) : readFile(new URL('../internal/ui/web/js/' + name, import.meta.url), 'utf8')
      .then(src => new vm.SourceTextModule(src, { context }));
    cache.set(name, made);
    return made;
  };
  const root = new vm.SourceTextModule([withApp && "import './app.js';", "export * as actions from './actions.js';",
    "export * as notices from './notices.js';", "export * as store from './store.js';"].filter(Boolean).join('\n'), { context });
  await root.link(spec => make(spec.replace(/^\.\//, '')));
  await root.evaluate();
  const actions = root.namespace.actions;
  const state = root.namespace.store.S;
  state.list = { root: 'X:\\ModAVD', instances: [] };
  const does = { cancelBatch: actions.cancelCreateBatch, readBatch: id => actions.loadCreateBatch(id, true), cancelJob: noop, cancelCreate: noop };
  const items = () => root.namespace.notices.collect(does);
  return {
    errors, toasts, actions, state, get events() { return events; }, items,
    item: key => items().find(x => x.key === key),
    // what a render does: the page itself (app.js) where it is loaded, else the one call of it that reads
    render: () => { if (withApp) for (const f of frames.splice(0)) f(); else actions.readCreateBatches(); },
    told: () => toasts.map(r => [r.tone, r.title, r.word || '']),
  };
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
const turn = () => new Promise(resolve => setImmediate(resolve));
// (what the page makes is of the page's realm: copied, so that it compares)
const here = x => JSON.parse(JSON.stringify(x ?? null));
const shown = x => x && here([x.title, x.acts.map(a => [a.text, !!a.off]), (x.members || []).length]);

test('cancel one batch with one request, retain completed work and count active vs. not started', async () => {
  const gate = pending();
  const posts = [];
  const h = await harness({ post: path => { posts.push(path); return gate.promise; } });
  const a1 = member('j1', 'b1', 'done', 'active');
  const a2 = member('j2', 'b1', 'running', 'active');
  const a3 = member('j3', 'b1', 'running', 'queued');
  const a4 = member('j4', 'b1', 'running', 'queued');
  h.actions.onCreateBatch(envelope('b1', [a1, a2, a3, a4]));
  h.actions.onCreateBatch(envelope('b2', [member('j5', 'b2', 'running', 'active'), member('j6', 'b2', 'running', 'queued')]));
  assert.deepEqual(shown(h.item('batchb1')), ['3 台正在新建', [['取消', false]], 3]);
  h.item('batchb1').acts[0].run();
  h.item('batchb1').acts[0].run(); // nothing more to press
  assert.deepEqual(shown(h.item('batchb1')), ['3 台正在新建', [['正在取消', true]], 3]);
  assert.deepEqual(here(h.item('batchb1').members.map(x => x.acts)), [[], [], []]);
  assert.deepEqual(shown(h.item('batchb2')), ['2 台正在新建', [['取消', false]], 2]);
  assert.deepEqual(posts, ['/api/create-batches/b1/cancel']);

  // The active cancellation is still cleaning up, while queued members will never start.
  const queuedCanceled = j => ({ ...j, state: 'canceled', batch_stage: 'not_started', batch_cancel_requested: true });
  gate.resolve(envelope('b1', [a1, a2, queuedCanceled(a3), queuedCanceled(a4)], true));
  await turn();
  assert.deepEqual(shown(h.item('batchb1')), ['1 台正在新建', [['正在取消', true]], 1], 'still said with one left');
  assert.deepEqual(h.told(), [], 'not over yet');
  h.actions.onJob({ ...a2, state: 'canceled', batch_cancel_requested: true });
  h.actions.onJob(a3); // late enqueue snapshot
  h.actions.onCreateBatch(envelope('b1', [a1, a2, a3, a4])); // late GET
  assert.equal(h.item('batchb1'), undefined);
  assert.deepEqual(h.told(), [['info', '本批新建已结束', '已完成 1 台，已取消 1 台，未开始 2 台']]);
  assert.deepEqual(shown(h.item('batchb2')), ['2 台正在新建', [['取消', false]], 2]);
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
  assert.deepEqual(shown(h.item('batchb3')), ['1 台正在新建', [['正在取消', true]], 1]);
  assert.deepEqual(reads, ['/api/create-batches/b3']);
  gate.resolve(envelope('b3', [older, active, skipped], true));
  await turn();
  assert.equal(h.state.createBatches.get('b3').loaded, true);
  h.state.jobs.delete('j11'); // ordinary history can trim earlier members
  h.actions.onJob({ ...active, state: 'canceled' });
  assert.deepEqual(h.told(), [['info', '本批新建已结束', '已完成 1 台，已取消 1 台，未开始 1 台']]);
});

test('failed cancel can retry and late completion is never called canceled', async () => {
  let calls = 0;
  const a = member('j1', 'late', 'running', 'active');
  const b = member('j2', 'late', 'running', 'queued');
  const h = await harness({ post: () => ++calls === 1 ? Promise.reject(new Error('暂时失败')) :
    Promise.resolve(envelope('late', [{ ...a, state: 'done' }, { ...b, state: 'done', batch_stage: 'active' }], true)) });
  h.actions.onCreateBatch(envelope('late', [a, b]));
  h.item('batchlate').acts[0].run();
  await turn();
  assert.equal(h.errors.length, 1);
  assert.deepEqual(shown(h.item('batchlate')), ['2 台正在新建', [['取消', false]], 2]);
  h.item('batchlate').acts[0].run();
  await turn();
  assert.deepEqual(h.told(), [['ok', '2 台均已新建', '']]);
});

test('single creation stays unchanged and cancellation with failure is not mislabeled', async () => {
  const h = await harness({});
  h.state.watch.add('single');
  h.actions.onJob({ id: 'single', kind: 'create', state: 'running', index: 9, created_at: stamp });
  assert.deepEqual(here(h.items().map(x => [x.title, x.word, !!x.members])), [['emu-9', '等待新建', false]]);
  h.actions.onJob({ id: 'single', kind: 'create', state: 'done', index: 9, created_at: stamp });
  assert.deepEqual(h.told().map(x => x[1]), ['「emu-9」已新建'], 'the receipt of a single creation, as before');
  h.toasts.length = 0;

  const queued = member('j1', 'combo', 'running', 'queued', { progress: { done: 0, step: 'queued' } });
  const failed = member('j2', 'combo', 'failed', 'active', { error: { message: '磁盘空间不足' } });
  const skipped = member('j3', 'combo', 'canceled', 'not_started');
  h.actions.onCreateBatch(envelope('combo', [queued, failed, skipped]));
  h.actions.onJob({ ...queued, batch_stage: 'active', progress: null });
  h.actions.onJob(queued);
  assert.deepEqual(here(h.items().filter(x => x.k === 'busy').map(x => [x.key, !!x.members])), [['jobj1', false]], 'one left: as any creation');
  assert.equal(h.items().filter(x => x.k === 'bad').length, 1, 'why it failed is where failures are');
  h.actions.onJob({ ...queued, batch_stage: 'active', state: 'done' });
  assert.deepEqual(h.told(), [['warn', '本批新建已结束', '已完成 1 台，未开始 1 台，失败 1 台']]);
  assert.equal(h.items().filter(x => x.k === 'bad').length, 1, 'and only there');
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
  await turn();
  h.events.instances({ instances: [] }); // connection remains healthy
  h.render();
  assert.equal(h.state.conn, 'open');
  const unread = () => h.item('unreadreconnect');
  assert.deepEqual(here([unread().title, unread().acts.map(a => a.text)]), ['无法读取批次详情', ['重试']]);
  assert.deepEqual(h.told(), []);
  assert.equal(reads, 1);
  unread().acts[0].run();
  assert.deepEqual(here([unread().title, unread().acts]), ['正在读取批次详情', []]);
  await h.actions.loadCreateBatch('reconnect', true); // one read at a time
  assert.equal(reads, 2);
  secondRead.resolve(envelope('reconnect', [done, failed]));
  await turn();
  h.render();
  assert.equal(unread(), undefined);
  assert.deepEqual(h.told(), [['warn', '本批新建已结束', '已完成 1 台，失败 1 台']]);
  assert.equal(reads, 2);
  assert.deepEqual(posts, []);
});

test('a batch absent from server history is removed from the status line and local activity after its 404', async () => {
  let detailReads = 0;
  const posts = [];
  const expired = member('j41', 'expired', 'running', 'active');
  const queued = member('j45', 'expired', 'running', 'queued');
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
  h.actions.onCreateBatch(envelope('expired', [earlier, expired, queued]));
  h.actions.onCreateBatch(envelope('other', [other]));
  assert.ok(h.item('batchexpired')); // still looked active before reconnect
  h.events.lost(false);
  h.events.open(); // recent jobs contain newer history, and detail now returns 404
  await turn();
  h.render();
  assert.equal(detailReads, 1);
  assert.equal(h.item('batchexpired'), undefined);
  assert.equal(h.state.createBatches.has('expired'), false);
  assert.equal(h.state.createBatches.has('other'), true);
  assert.equal(h.state.jobs.has(expired.id), false);
  assert.equal(h.state.jobs.has(earlier.id), false);
  assert.equal(h.state.jobs.has(other.id), true);
  assert.equal(h.state.jobs.has(unrelated.id), true);
  assert.deepEqual(h.told(), [], 'no result is made up');
  assert.deepEqual(posts, []);
});

test('first SSE open catches batches created after the initial snapshot without overwriting newer events', async () => {
  const snapshot = pending();
  let lists = 0;
  const reads = [];
  const older = member('j1', 'missing', 'running', 'queued');
  const other = member('j2', 'dispatched', 'running', 'active', { progress: { done: 3, step: 'boot' } });
  const fresh = { ...other, warnings: ['new stream warning'] };
  const h = await harness({ withApp: true, get: (p) => {
    if (p === '/api/jobs') return ++lists === 1 ? Promise.resolve({ jobs: [] }) : snapshot.promise;
    if (p.startsWith('/api/create-batches/')) reads.push(p.split('/').at(-1));
    if (p === '/api/create-batches/missing') return Promise.resolve(envelope('missing', [older]));
    if (p === '/api/create-batches/dispatched') return Promise.resolve(envelope('dispatched', [fresh]));
    return Promise.resolve({});
  }});
  await turn();
  assert.equal(lists, 1);
  assert.equal(h.state.createBatches.size, 0);
  // Another tab created both batches between the initial read and the stream subscription.
  h.events.open();
  assert.equal(lists, 2);
  h.events.job(fresh);
  snapshot.resolve({ jobs: [older, other] });
  await turn();
  assert.deepEqual(h.state.jobs.get(other.id).warnings, fresh.warnings);
  h.render();
  assert.ok(reads.includes('missing'), 'recover the entire batch that received no live event');
});

test('a batch that had ended before the page was opened is not told again', async () => {
  const reads = [];
  const old = [member('j1', 'old', 'done', 'active'), member('j2', 'old', 'failed', 'active')];
  const h = await harness({ withApp: true, get: p => {
    if (p === '/api/jobs') return Promise.resolve({ jobs: old });
    if (p.startsWith('/api/create-batches/')) reads.push(p);
    return Promise.resolve({});
  }});
  h.events.open();
  await turn();
  h.render();
  await turn();
  assert.deepEqual([reads, h.told()], [[], []]);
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
  await turn();
  initial.resolve({ jobs: [old] });
  await turn();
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
  await turn();
  assert.deepEqual(h.state.jobs.get(old.id).warnings, fresh.warnings);
  assert.equal(h.state.createBatches.get('details').jobs.size, 2);
});
