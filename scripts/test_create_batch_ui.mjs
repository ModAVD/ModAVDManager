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
const REAL = new Set(['actions.js', 'store.js', 'notices.js', 'copy.js', 'i18n.js', 'dom.js', 'batch.js', 'edits.js', 'levels.js', 'carry.js']);
async function harness({ get = () => Promise.reject(new Error('no fixture GET')),
  post = () => Promise.reject(new Error('no fixture POST')),
  patch = () => Promise.reject(new Error('no fixture PATCH')), withApp = false } = {}) {
  const errors = [];
  const toasts = [];
  const stubs = {
    // the list of instances is always answered: the page renders nothing sensible without it
    'api.js': { api: { get: path => (path === '/api/instances' ? Promise.resolve({ root: 'X:\\ModAVD', instances: [] }) : get(path)), post, patch } },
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
    "export * as batch from './batch.js';", "export * as notices from './notices.js';", "export * as store from './store.js';", "export { viewState } from './cardlook.js';"].filter(Boolean).join('\n'), { context });
  await root.link(spec => make(spec.replace(/^\.\//, '')));
  await root.evaluate();
  const actions = root.namespace.actions;
  const state = root.namespace.store.S;
  state.list = { root: 'X:\\ModAVD', instances: [] };
  const does = { cancelBatch: actions.cancelCreateBatch, readBatch: id => actions.loadCreateBatch(id, true), cancelJob: noop, cancelCreate: noop };
  const items = () => root.namespace.notices.collect(does);
  return {
    errors, toasts, actions, state, batch: root.namespace.batch, card: root.namespace.viewState, get events() { return events; }, items,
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


// ModAVD/ModAVD#786: the full jobs snapshot retains active jobs, not all
// terminal history. No emulator is involved; app.js, store.js and the card's
// viewState use the real page callbacks with a controlled JSON boundary.
function lifecycleRow(id, kind, state, index = 3, extra = {}) {
  return { id, kind, state, index, created_at: stamp, ...extra };
}
async function lifecycleHarness({initial = true} = {}) {
  const reads = [];
  const h = await harness({withApp: true, get: p => {
    if (p !== '/api/jobs') return Promise.resolve({});
    const gate = pending(); reads.push(gate); return gate.promise;
  }});
  const take = () => { assert.ok(reads.length, 'jobs request expected'); return reads.shift(); };
  const finish = async jobs => { take().resolve({jobs: structuredClone(jobs)}); await turn(); };
  const reconnect = () => { h.events.lost(false); h.events.open(); };
  if (initial) await finish([]);
  return {h, reads, take, finish, reconnect};
}

test('a fresh reconnect snapshot can report a range retry without another stream event', async () => {
  const { h, reconnect, finish, take } = await lifecycleHarness();
  const download = done => lifecycleRow('j7', 'update', 'running', -1, { progress: { step: 'downloading', done, total: 73 } });
  const percent = () => h.item('jobj7').progress.percent;
  h.events.job(download(72));
  assert.equal(percent(), '98%');
  reconnect();
  await finish([download(1)]);
  assert.equal(percent(), '1%');

  reconnect();
  h.events.job(download(35));
  await finish([download(2)]);
  assert.equal(percent(), '47%', 'a newer event wins');
  reconnect();
  h.actions.onJob(download(60));
  await finish([download(3)]);
  assert.equal(percent(), '82%', 'a newer action response wins');

  reconnect();
  reconnect();
  await finish([download(2)]);
  assert.equal(percent(), '82%', 'a superseded read cannot roll progress back');
  await finish([download(5)]);
  assert.equal(percent(), '6%');

  reconnect();
  const old = take();
  reconnect();
  await finish([download(4)]);
  old.resolve({ jobs: [download(70)] });
  await turn();
  assert.equal(percent(), '5%', 'a late older snapshot cannot undo the retry');
});

test('an older jobs snapshot cannot restore download cancellation after a streamed handoff', async () => {
  const { h, finish, reconnect } = await lifecycleHarness();
  const download = lifecycleRow('j7', 'update', 'running', -1, { progress: { step: 'downloading', done: 17, total: 73 } });
  h.events.job(download);
  reconnect();
  h.events.job({ ...download, progress: { step: 'handoff' } });
  await finish([download]);
  assert.equal(h.state.jobs.get(download.id).progress.step, 'handoff');
});

test('reconnect clears expired start and stop rows but retains active and new rows', async () => {
  const {h, finish, reconnect} = await lifecycleHarness();
  const card = () => h.card({index: 3, status: 'offline'}).key;
  let stuck = 0;
  for (let n = 0; n < 64; n++) {
    const kind = n % 2 ? 'start' : 'stop';
    const old = lifecycleRow('expired'+n, kind, 'running');
    const active = lifecycleRow('active'+n, 'stop', 'running', 8);
    h.events.job(old);
    h.events.job(active);
    h.state.watch.add(old.id);
    assert.equal(card(), kind === 'start' ? 'starting' : 'stopping');
    reconnect();
    const fresh = lifecycleRow('fresh'+n, 'start', 'running', 9);
    h.events.job(fresh); // created after the read began
    await finish([active, ...Array.from({length:49}, (_,i) => lifecycleRow('done'+n+'-'+i,'stop','done',10))]);
    if (card() !== 'offline' || h.state.jobs.has(old.id) || h.state.watch.has(old.id)) {
      stuck++;
      // Each round starts with an independent remembered job, as a fresh page
      // would; do not let failures in earlier rounds affect the next count.
      h.state.jobs.delete(old.id);
      h.state.watch.delete(old.id);
    }
    assert.equal(h.state.jobs.get(active.id).state, 'running');
    assert.equal(h.state.jobs.get(fresh.id), fresh);
    h.events.job({...active, state:'done'});
    h.events.job({...fresh, state:'done'});
  }
  assert.equal(stuck, 0, stuck+'/64 stale lifecycle/card states');
});

test('reconnect removes expired lifecycle even when an older overlapping HTTP read applies first', async () => {
  const {h, finish, reconnect} = await lifecycleHarness();
  const old = lifecycleRow('stop-overlap','stop','running');
  h.events.job(old);
  h.state.watch.add(old.id);
  reconnect(); reconnect();
  await finish([{...old}]); // earlier read returned a new JS object for the same job
  await finish([]);
  assert.equal(h.state.jobs.has(old.id), false);
  assert.equal(h.state.watch.has(old.id), false);
  assert.equal(h.card({index:3,status:'offline'}).key,'offline');
});

test('first SSE read removes a lifecycle row discovered only by the earlier initial HTTP response', async () => {
  const {h, finish} = await lifecycleHarness({initial: false});
  const old = lifecycleRow('initial-old','stop','running');
  h.events.open();
  await finish([old]); // initial GET returned while the newer on-open GET was in flight
  await finish([]);    // authoritative newer GET no longer has this job
  assert.equal(h.state.jobs.has(old.id), false);
  assert.equal(h.card({index:3,status:'offline'}).key,'offline');
});

test('reconnect does not discard lifecycle updates, failed reads or old responses', async () => {
  const {h, take, finish, reconnect} = await lifecycleHarness();
  const old = lifecycleRow('stop-still','stop','running',3,{progress:{done:1,total:4,message:'before'}});
  h.events.job(old); h.state.watch.add(old.id);
  reconnect(); take().reject(new Error('transport')); await turn();
  assert.equal(h.state.jobs.get(old.id),old);
  reconnect(); take().resolve({jobs:null}); await turn();
  assert.equal(h.state.jobs.get(old.id),old);
  reconnect(); await finish([old]); // active still belongs to server
  assert.equal(h.state.watch.has(old.id),true);
  reconnect(); reconnect();
  const progress = {...old,progress:{...old.progress,message:'new stream event'}};
  h.events.job(progress);
  await finish([{...old}]); // old HTTP response must not replace the newer stream identity
  await finish([]);
  assert.equal(h.state.jobs.get(old.id),progress);
  assert.equal(h.state.watch.has(old.id),true);
  reconnect(); reconnect();
  const post = {...progress,progress:{...progress.progress,message:'new cancel-job action response'}};
  h.actions.onJob(post);
  await finish([{...progress}]);
  await finish([{...progress}]);
  assert.equal(h.state.jobs.get(old.id),post);
  reconnect(); const late=take();
  reconnect(); await finish([]);
  late.resolve({jobs:[old]}); await turn();
  assert.equal(h.state.jobs.has(old.id),false);
  assert.equal(h.state.watch.has(old.id),false);
});

test('a known terminal lifecycle snapshot still wins over a running event seen during its read', async () => {
  const {h, finish, reconnect} = await lifecycleHarness();
  const old = lifecycleRow('terminal-control','stop','running');
  h.events.job(old);
  h.state.watch.add(old.id);
  reconnect();
  h.events.job({...old,progress:{done:1,total:2}});
  await finish([{...old,state:'done'}]);
  assert.equal(h.state.jobs.get(old.id).state,'done');
  assert.equal(h.state.watch.has(old.id),false);
  // A late warning can be published against a completed stop by jobLogSink/addWarning.
  const done = h.state.jobs.get(old.id);
  reconnect();
  const warned = {...done,warnings:['late warning']};
  h.events.job(warned);
  await finish([{...done,warnings:[]}]);
  assert.equal(h.state.jobs.get(old.id),warned);
  assert.deepEqual(h.state.jobs.get(old.id).warnings,['late warning']);
});


// startJobWith returns the view captured at admission, before the goroutine
// runs. The actual actions.run() therefore must not resurrect an expired ID
// or replace a later lifecycle view merely because its POST arrived late.
async function pendingLifecycleAdmission(kind) {
  const reply = pending();
  const reads = [];
  const h = await harness({withApp:true,get:p=>{
    if(p !== '/api/jobs') return Promise.resolve({});
    const gate=pending(); reads.push(gate); return gate.promise;
  },post:p=>{
    assert.equal(p, '/api/instances/3/'+kind);
    return reply.promise;
  }});
  const finish = async jobs => { assert.ok(reads.length); reads.shift().resolve({jobs:structuredClone(jobs)}); await turn(); };
  const reconnect = () => { h.events.lost(false); h.events.open(); };
  const admit = () => kind==='start' ? h.actions.start(3) : h.actions.stop(3,false);
  await finish([]);
  return {h,reply,finish,reconnect,admit};
}
const retainedAfter = n => Array.from({length:50},(_,i)=>lifecycleRow('j'+(n+i),'stop','done',10));

test('late running admission after authoritative absence cannot restore an expired lifecycle', async () => {
  for (const kind of ['start','stop']) {
    const {h,reply,finish,reconnect,admit}=await pendingLifecycleAdmission(kind);
    const old=lifecycleRow('j1',kind,'running');
    const admission=admit();
    h.events.job(old);
    assert.equal(h.state.pending[3],kind);
    reconnect();
    await finish(retainedAfter(2));
    assert.equal(h.state.jobs.has(old.id),false);
    const told=h.toasts.length;
    reply.resolve({...old});
    assert.equal(await admission,undefined,kind+' expired result is not a new running action');
    await turn();
    assert.equal(h.state.jobs.has(old.id),false,kind+' delayed admission must not resurrect an expired row');
    assert.equal(h.state.watch.has(old.id),false);
    assert.equal(h.state.pending[3],undefined);
    assert.equal(h.toasts.length,told,kind+' unknown outcome never generates a success toast');
    assert.equal(h.card({index:3,status:'offline'}).key,'offline');
  }
});

test('known running admission while a complete GET is pending cannot block absence cleanup', async () => {
  for (const kind of ['start','stop']) {
    const {h,reply,finish,reconnect,admit}=await pendingLifecycleAdmission(kind);
    const old=lifecycleRow('j1',kind,'running');
    const admission=admit();
    h.events.job(old);
    reconnect();
    reply.resolve({...old});
    await admission; await turn();
    assert.equal(h.state.jobs.get(old.id),old,kind+' admission must retain observed job identity');
    assert.equal(h.state.watch.has(old.id),true);
    await finish(retainedAfter(2));
    assert.equal(h.state.jobs.has(old.id),false,kind+' old known ID was absent in latest complete snapshot');
    assert.equal(h.state.watch.has(old.id),false);
    assert.equal(h.card({index:3,status:'offline'}).key,'offline');
  }
});

test('genuinely new admission after a GET is issued is kept, and a known terminal event is not reopened', async () => {
  for (const kind of ['start','stop']) {
    const {h,reply,finish,reconnect,admit}=await pendingLifecycleAdmission(kind);
    reconnect();
    const fresh=lifecycleRow('j51',kind,'running');
    const admission=admit();
    reply.resolve(fresh);
    await admission;await turn();
    await finish(retainedAfter(1));
    assert.equal(h.state.jobs.get(fresh.id).state,'running');
    assert.equal(h.state.watch.has(fresh.id),true);

    const terminal=await pendingLifecycleAdmission(kind);
    const old=lifecycleRow('j1',kind,'running');
    const done={...old,state:'done'};
    const waiting=terminal.admit();
    terminal.h.events.job(done);
    terminal.reply.resolve({...old});
    await waiting;await turn();
    assert.equal(terminal.h.state.jobs.get(old.id),done);
    assert.equal(terminal.h.state.watch.has(old.id),false);
  }
});


test('late admission suppression does not affect a later active job on the same instance', async () => {
  for (const kind of ['start','stop']) {
    const {h,reply,finish,reconnect,admit}=await pendingLifecycleAdmission(kind);
    const old=lifecycleRow('j1',kind,'running');
    const admission=admit();
    h.events.job(old);
    reconnect(); await finish(retainedAfter(2));
    assert.equal(h.state.jobs.has(old.id),false);
    const nextKind=kind==='start'?'stop':'start';
    const fresh=lifecycleRow('j52',nextKind,'running',3,{created_at:'2026-01-01T00:01:00Z'});
    h.events.job(fresh);
    reconnect(); await finish([fresh,...retainedAfter(3).slice(0,49)]);
    reply.resolve({...old}); assert.equal(await admission,undefined); await turn();
    assert.equal(h.state.jobs.has(old.id),false);
    assert.equal(h.state.watch.has(old.id),false);
    assert.equal(h.state.jobs.get(fresh.id).state,'running');
    assert.equal(h.card({index:3,status:'offline'}).key,nextKind==='start'?'starting':'stopping');
  }
});

test('running admission does not replace a same ID already observed with a newer warning', async () => {
  for (const kind of ['start','stop']) {
    const {h,reply,admit}=await pendingLifecycleAdmission(kind);
    const old=lifecycleRow('j1',kind,'running',3,{warnings:[]});
    const admission=admit();
    h.events.job(old);
    const newer={...old,warnings:['new warning while running']};
    h.events.job(newer);
    reply.resolve({...old});
    assert.equal((await admission).state,'running');
    assert.equal(h.state.jobs.get(old.id),newer);
    assert.equal(h.state.watch.has(old.id),true);
    h.events.job({...newer,state:'done'});
    assert.equal(h.state.jobs.get(old.id).state,'done');
    assert.equal(h.state.watch.has(old.id),false);
  }
});


test('running cancel response cannot undo complete absence whether it arrives first or last', async () => {
  for (const responseFirst of [true,false]) {
    const reads=[], cancellation=pending();
    const h=await harness({withApp:true,get:p=>{
      if(p!=='/api/jobs')return Promise.resolve({});
      const gate=pending();reads.push(gate);return gate.promise;
    },post:p=>{
      assert.equal(p,'/api/jobs/j1/cancel');return cancellation.promise;
    }});
    const finish=async jobs=>{assert.ok(reads.length);reads.shift().resolve({jobs:structuredClone(jobs)});await turn();};
    await finish([]);
    const old=lifecycleRow('j1','stop','running',3,{progress:{step:'grace',done:0,total:100,message:'shutdown grace'}});
    const view=()=>h.card({index:3,status:'online',running:true});
    h.events.job(old);h.state.watch.add(old.id);
    assert.equal(view().held,true);
    const cancel=h.actions.cancelJob(old.id);
    h.events.lost(false);h.events.open();
    if(responseFirst){cancellation.resolve({...old});await cancel;await turn();}
    await finish(retainedAfter(2));
    if(!responseFirst){cancellation.resolve({...old});await cancel;await turn();}
    assert.equal(h.state.jobs.has(old.id),false);
    assert.equal(h.state.watch.has(old.id),false);
    assert.equal(view().key,'online');
    assert.equal(view().held,false);
  }
});

test('actual terminal cancel response is accepted despite absence and unknown new lifecycle stays', async () => {
  const reads=[], cancellation=pending();
  const h=await harness({withApp:true,get:p=>{
    if(p!=='/api/jobs')return Promise.resolve({});
    const gate=pending();reads.push(gate);return gate.promise;
  },post:p=>{
    assert.equal(p,'/api/jobs/j1/cancel');return cancellation.promise;
  }});
  const finish=async jobs=>{assert.ok(reads.length);reads.shift().resolve({jobs:structuredClone(jobs)});await turn();};
  await finish([]);
  const old=lifecycleRow('j1','stop','running',3,{progress:{step:'grace',done:0,total:100,message:'shutdown grace'}});
  h.events.job(old);h.state.watch.add(old.id);
  const cancel=h.actions.cancelJob(old.id);
  h.events.lost(false);h.events.open();
  await finish(retainedAfter(2));
  const fresh=lifecycleRow('j52','start','running',8);
  h.events.job(fresh);
  cancellation.resolve({...old,state:'canceled'});await cancel;await turn();
  assert.equal(h.state.jobs.get(old.id).state,'canceled');
  assert.equal(h.state.watch.has(old.id),false);
  assert.equal(h.state.jobs.get(fresh.id),fresh);
});


// Exercise the actual "save → Restart now → confirm" callback, without
// starting an emulator. Only the API, transport callbacks and rendering are fixtures.
async function restartHarness({headless = false} = {}) {
  const admission = pending(), reads = [], posts = [], patches = [];
  const h = await harness({
    withApp: true,
    get: path => {
      if (path !== '/api/jobs') return Promise.resolve({});
      const read = pending(); reads.push(read); return read.promise;
    },
    post: (path, body) => {
      posts.push([path, here(body)]);
      if (path === '/api/instances/3/stop') return admission.promise;
      if (path === '/api/instances/3/start') return Promise.resolve(lifecycleRow('j52', 'start', 'running'));
      throw new Error('unexpected POST ' + path);
    },
    patch: (path, body) => {
      patches.push([path, here(body)]);
      return Promise.resolve({applies_next_boot: true});
    },
  });
  const finish = async jobs => { assert.ok(reads.length); reads.shift().resolve({jobs}); await turn(); };
  const reconnect = () => { h.events.lost(false); h.events.open(); };
  await finish([]);
  h.events.instances({root:'X:\\ModAVD',instances:[{index:3,name:'mas_3',title:'fixture3',status:'online',running:true,window:!headless,config:{cpu:4}}]});
  h.batch.picks.numbers.add(3);
  h.batch.setAll('cpu', 2);
  assert.equal(await h.batch.saveAll(), true);
  assert.deepEqual(patches, [['/api/instances/3',{cpu:2}]]);
  const receipt = h.toasts.find(t => t.slot === 'batch');
  assert.equal(receipt.acts.length, 1);
  receipt.acts[0].run();
  h.item('ask').acts[0].run();
  await turn();
  assert.deepEqual(posts, [['/api/instances/3/stop',{force:false}]]);
  return {h, admission, reads, posts, reconnect, finish};
}
const unknownRestart = h => h.toasts.filter(t => t.tone === 'warn' &&
  t.title === '无法确认「fixture3」的关机结果' &&
  t.text === '未自动开机。请查看实例状态，已关机时手动开机。');

for (const admissionFirst of [true, false]) test('batch restart explains an expired shutdown result (' + (admissionFirst ? 'already waiting' : 'delayed admission') + ')', async () => {
  const {h, admission, posts, reconnect, finish} = await restartHarness();
  const old = lifecycleRow('j1','stop','running');
  h.events.job(old);
  if (admissionFirst) { admission.resolve({...old}); await turn(); }
  reconnect(); await finish(retainedAfter(2));
  if (!admissionFirst) { admission.resolve({...old}); await turn(); }
  assert.equal(h.state.jobs.has(old.id), false);
  assert.equal(h.state.watch.has(old.id), false);
  assert.equal(h.state.pending[3], undefined);
  assert.equal(posts.length, 1, 'unknown result must not start the instance');
  assert.equal(unknownRestart(h).length, 1, admissionFirst ? 'already waiting' : 'admission delayed');
  reconnect(); await finish(retainedAfter(2));
  assert.equal(unknownRestart(h).length, 1, 'a second reconnect must not repeat the warning');
  h.events.job({...old,state:'done',warnings:['late real warning']});
  await turn();
  assert.equal(posts.length, 1, 'a late completion cannot restart after reporting unknown');
  assert.deepEqual(h.state.jobs.get(old.id).warnings,['late real warning']);
});

test('batch restart waits if a read fails or the active job remains, then starts in its original mode only on done', async () => {
  for (const headless of [false,true]) {
    const {h, admission, posts, reads, reconnect, finish} = await restartHarness({headless});
    const old = lifecycleRow('j1','stop','running');
    admission.resolve(old); await turn();
    reconnect(); reads.shift().reject(new Error('read interrupted')); await turn();
    assert.equal(posts.length, 1);
    assert.equal(unknownRestart(h).length, 0);
    reconnect(); await finish([old]);
    assert.equal(posts.length, 1);
    assert.equal(unknownRestart(h).length, 0);
    await turn();
    h.events.job({...old,state:'done'}); await turn();
    assert.deepEqual(posts[1], ['/api/instances/3/start', headless ? {headless:true} : {}]);
    assert.equal(unknownRestart(h).length, 0);
  }
});

test('batch restart with an actual failed or canceled shutdown never guesses an expired result', async () => {
  for (const state of ['failed','canceled']) {
    const {h, admission, posts, reconnect, finish} = await restartHarness();
    const old = lifecycleRow('j1','stop','running');
    h.events.job(old);
    const terminal = {...old, state, error:{message:'actual failure'}};
    h.events.job(terminal); // the result can precede its admission response
    admission.resolve({...old}); await turn();
    reconnect(); await finish(retainedAfter(2));
    assert.equal(posts.length, 1);
    assert.equal(unknownRestart(h).length, 0);
    assert.equal(h.state.jobs.get(old.id).state, state, 'real terminal result is not replaced by unknown');
  }
});

test('latest archive export and import use their actual endpoints and pending/watch, and are not expired like a stop', async () => {
  const reads=[], posts=[], replies=[];
  const h=await harness({withApp:true,get:path=>{
    if(path!=='/api/jobs')return Promise.resolve({});
    const read=pending();reads.push(read);return read.promise;
  }, post:(path,body)=>{
    const reply=pending();
    posts.push([path,here(body)]);
    replies.push(reply);
    return reply.promise;
  }});
  const finish=async jobs=>{assert.ok(reads.length);reads.shift().resolve({jobs});await turn();};
  await finish([]);
  const exp=h.actions.archiveInstance(3,'X:\\fixture\\a.zip','',e=>{throw e});
  const imp=h.actions.archiveInstance(null,'X:\\fixture\\b.zip','fixture',e=>{throw e});
  assert.deepEqual(posts,[['/api/instances/3/export',{path:'X:\\fixture\\a.zip'}],['/api/instances/import',{path:'X:\\fixture\\b.zip',title:'fixture'}]]);
  assert.equal(h.state.pending[3],'export-instance');
  assert.equal(h.state.pending[-1],'import-instance');
  const exportJob={id:'j1',kind:'export-instance',state:'running',index:3,created_at:stamp};
  const importJob={id:'j2',kind:'import-instance',state:'running',index:-1,created_at:stamp};
  h.events.job(exportJob);h.events.job(importJob);
  h.events.lost(false);h.events.open();
  await finish([]);
  assert.equal(h.state.jobs.get(exportJob.id),exportJob);
  assert.equal(h.state.jobs.get(importJob.id),importJob);
  replies[0].resolve({...exportJob});replies[1].resolve({...importJob});
  assert.equal((await exp).id,'j1');
  assert.equal((await imp).id,'j2');
  assert.equal(h.state.pending[3],undefined);
  assert.equal(h.state.pending[-1],undefined);
  assert.equal(h.state.watch.has('j1'),true);
  assert.equal(h.state.watch.has('j2'),true);
  h.events.job({...exportJob,state:'done'});
  h.events.job({...importJob,state:'done'});
  assert.equal(h.state.watch.has('j1'),false);
  assert.equal(h.state.watch.has('j2'),false);
});
