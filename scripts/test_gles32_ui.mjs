// Run: node --experimental-vm-modules --test scripts/test_gles32_ui.mjs
// 报告 GLES 3.2（实验）in the manager's page (ModAVD/ModAVD#131): the jobs of the page and what is said when
// they have ended (receipts.js); the page itself: test_pane_system.mjs. Runs the page's own modules, stubbing only their browser / HTTP neighbours.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import vm from 'node:vm';
import { zoomStub } from './zoom_stub.mjs';

const base = new URL('../internal/ui/web/js/', import.meta.url);
// every look at it is a second later, so no click counts as the second one of a double click (cards.js SETTLE_MS)
const slowClock = () => { let at = 0; return { now: () => (at += 1000) }; };

const noop = () => {};
// values made inside the page's realm compared by their content
const plain = x => JSON.parse(JSON.stringify(x));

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
