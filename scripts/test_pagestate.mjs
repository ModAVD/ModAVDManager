// node --test scripts/test_pagestate.mjs: what the page remembers (js/pagestate.js): read once, saved a moment after a change, and
// nobody is bothered when that does not work.
import assert from 'node:assert/strict';
import { test } from 'node:test';

const SAVED = { layout: { mode: 'free', base: 300, sizes: { 0: 'L' }, order: [1, 0] }, seen: ['job:a'] };
const settle = async () => { for (let i = 0; i < 12; i++) await null; };
let copies = 0;

// a page of its own with a back end that answers when it is told to
async function page() {
  const p = { sent: [], timers: [], listeners: {}, taken: [] };
  Object.assign(globalThis, {
    fetch: (path, init) => new Promise((resolve, reject) => {
      const answer = (body, status = 200) => resolve({ ok: status < 400, status, headers: { get: () => 'application/json' }, json: async () => body });
      if (init.method === 'GET') Object.assign(p, { path, answer, fail: reject });
      else {
        p.sent.push([path, JSON.parse(init.body), !!init.keepalive]);
        answer(p.refuse ? { error: { code: 'internal', message: 'x' } } : {}, p.refuse ? 500 : 200);
      }
    }),
    requestAnimationFrame: (fn) => fn(0),
    addEventListener: (type, fn) => { p.listeners[type] = fn; },
    setTimeout: (fn, ms) => { const t = { fn, ms }; p.timers.push(t); return t; },
    clearTimeout: (t) => { p.timers = p.timers.filter((x) => x !== t); },
  });
  // every timer of this length is up
  p.pass = async (ms) => { const due = p.timers.filter((t) => t.ms === ms); p.timers = p.timers.filter((t) => t.ms !== ms); due.forEach((t) => t.fn()); await settle(); };
  // api.js is shared; the module itself is a new one each time
  Object.assign(p, await import(`../internal/ui/web/js/pagestate.js?${++copies}`));
  p.load = () => { p.ready = false; p.promise = p.loadPageState((x) => p.taken.push(x)).then(() => { p.ready = true; }); };
  p.bodies = () => p.sent.map(([, body]) => body);
  return p;
}

test('the first card waits for the answer; until then nothing counts as unseen', async () => {
  const p = await page();
  assert.equal(p.isSeen('job:a'), false, 'a page that never asks knows everything there is');
  p.load();
  assert.equal(p.path, '/api/page-state');
  assert.deepEqual([p.ready, p.isSeen('anything')], [false, true]);
  p.answer(SAVED);
  await p.promise;
  assert.deepEqual([p.taken, p.isSeen('job:a'), p.isSeen('job:b')], [[SAVED.layout], true, false]);
});

test('an answer that takes longer than a second: the page goes on, and still takes it when it comes', async () => {
  const p = await page();
  p.load();
  await p.pass(1000);
  assert.deepEqual([p.ready, p.taken, p.isSeen('job:a')], [true, [], false]);
  p.see(['job:b']);
  await p.pass(300);
  assert.deepEqual(p.sent, [['/api/page-state', { see: ['job:b'] }, false]], 'only what is new: nothing of before is written over');
  p.answer(SAVED);
  await settle();
  assert.deepEqual([p.taken, p.isSeen('job:a'), p.isSeen('job:b')], [[SAVED.layout], true, true]);
});

test('what the user has changed meanwhile is not undone by a late answer', async () => {
  const p = await page();
  p.load();
  await p.pass(1000);
  const mine = { mode: 'list', base: 285, sizes: {}, order: [] };
  p.saveLayout(mine);
  await p.pass(300);
  p.answer(SAVED);
  await settle();
  assert.deepEqual([p.taken, p.sent], [[], [['/api/page-state', { layout: mine }, false]]]);
});

test('several changes are one save, and only what has changed is sent', async () => {
  const p = await page();
  p.load();
  p.answer(SAVED);
  await p.promise;
  for (const mode of ['auto', 'free', 'list']) p.saveLayout({ ...SAVED.layout, mode });
  assert.equal(p.timers.filter((t) => t.ms === 300).length, 1);
  await p.pass(300);
  p.see(['job:c', 'job:d']);
  p.unsee(['job:d', 'job:a', 'never']);
  await p.pass(300);
  assert.deepEqual(p.bodies(), [{ layout: { ...SAVED.layout, mode: 'list' } }, { see: ['job:c'], unsee: ['job:d', 'job:a'] }]);
  assert.deepEqual(['job:a', 'job:c', 'job:d'].map(p.isSeen), [false, true, false]);
  p.unsee(['job:a']);
  await p.pass(300);
  assert.equal(p.sent.length, 2, 'nothing has changed');
});

test('an instance that is gone takes along what was seen of it', async () => {
  const p = await page();
  p.load();
  p.answer({ ...SAVED, seen: ['3:create:x', '3:room', '4:room', 'job:3', 'drive'] });
  await p.promise;
  p.forgetOthers([0, 4]);
  await p.pass(300);
  assert.deepEqual(p.bodies(), [{ unsee: ['3:create:x', '3:room'] }]);
  assert.deepEqual(['3:room', '4:room', 'job:3', 'drive'].map(p.isSeen), [false, true, true, true]);
});

test('the apps on a card: none chosen yet is not an empty choice; saved as a whole, and an instance that is gone leaves nothing', async () => {
  const p = await page();
  p.load();
  p.answer({ ...SAVED, apps: { 0: ['com.a'], 3: [] } });
  await p.promise;
  assert.deepEqual([0, 3, 4].map(p.chosenApps), [['com.a'], [], null]);
  p.chooseApps(4, ['com.b', 'com.a']);
  await p.pass(300);
  assert.deepEqual(p.bodies(), [{ apps: { 0: ['com.a'], 3: [], 4: ['com.b', 'com.a'] } }]);
  p.forgetOthers([0, 3]);
  await p.pass(300);
  assert.deepEqual([p.chosenApps(4), p.sent.length], [null, 1], 'the back end forgets it by itself');
  p.chooseApps(0, Array.from({ length: 205 }, (_, i) => 'com.x' + i));
  await p.pass(300);
  assert.deepEqual([p.bodies()[1].apps[0].length, p.bodies()[1].apps[0].at(-1)], [200, 'com.x204']);
});

test('apps chosen before the answer wait for it: what was chosen for the others is not written over', async () => {
  const p = await page();
  p.load();
  await p.pass(1000);
  p.chooseApps(4, ['com.b']);
  await p.pass(300);
  assert.deepEqual([p.sent, p.chosenApps(4)], [[], ['com.b']]);
  p.answer({ ...SAVED, apps: { 0: ['com.a'], 4: ['com.old'] } });
  await settle();
  await p.pass(300);
  assert.deepEqual(p.bodies(), [{ apps: { 0: ['com.a'], 4: ['com.b'] } }]);
  // a save that failed goes along with the next change
  p.refuse = true;
  p.chooseApps(4, []);
  await p.pass(300);
  p.refuse = false;
  p.see(['drive']);
  await p.pass(300);
  assert.deepEqual(p.bodies().at(-1), { see: ['drive'], apps: { 0: ['com.a'], 4: [] } });
});

test('the page is closed before the save: it goes along at once and once', async () => {
  const p = await page();
  p.load();
  p.answer(SAVED);
  await p.promise;
  p.listeners.pagehide();
  assert.deepEqual(p.sent, [], 'nothing has changed');
  p.saveLayout(SAVED.layout);
  p.see(['job:d']);
  p.listeners.pagehide();
  assert.deepEqual(p.sent, [['/api/page-state', { layout: SAVED.layout, see: ['job:d'] }, true]]);
  await p.pass(300);
  assert.equal(p.sent.length, 1);
});

test('the server cannot read or save it: nothing is said, the page goes on, and it goes along with the next change', async () => {
  const p = await page();
  p.load();
  p.fail(new Error('gone'));
  await p.promise;
  assert.deepEqual([p.taken, p.isSeen('job:a')], [[], false]);
  p.refuse = true;
  p.see(['job:a', 'job:x']);
  p.saveLayout(SAVED.layout);
  await p.pass(300);
  assert.equal(p.sent.length, 1);
  assert.equal(p.isSeen('job:a'), true);
  p.refuse = false;
  p.unsee(['job:x']);
  p.see(['job:b']);
  await p.pass(300);
  assert.deepEqual(p.bodies().at(-1), { layout: SAVED.layout, see: ['job:a', 'job:b'], unsee: ['job:x'] });
});

test('at most 200 keys of 300 characters: the oldest go, and one that is seen again is new', async () => {
  const p = await page();
  p.load();
  p.answer({ ...SAVED, seen: Array.from({ length: 200 }, (_, i) => 'k' + i) });
  await p.promise;
  const long = '3:create:' + '错'.repeat(400);
  p.see(['k0', long]);
  assert.deepEqual([p.isSeen('k0'), p.isSeen('k1'), p.isSeen('k2'), p.isSeen(long)], [true, false, true, true]);
  await p.pass(300);
  const { see } = p.sent[0][1];
  assert.deepEqual([see.length, see[0], [...see[1]].length], [2, 'k0', 300]);
});

test('a host with its own cards asks nothing and saves nothing', async () => {
  const p = await page();
  p.saveLayout(SAVED.layout);
  p.see(['x']);
  p.unsee(['x']);
  p.see(['x']);
  assert.deepEqual([p.timers, p.sent, p.isSeen('x')], [[], [], true]);
});


test('preview FPS is a separate remembered setting with default 15', async () => {
  const p=await page();assert.equal(p.previewFPS(),15);p.load();
  p.answer({...SAVED,preview_fps:60});await p.promise;
  assert.equal(p.previewFPS(),60);
  p.choosePreviewFPS(30);await p.pass(300);
  assert.deepEqual(p.bodies(),[{preview_fps:30}]);
  p.see(['drive']);await p.pass(300);
  assert.deepEqual(p.bodies().at(-1),{see:['drive']});
  p.choosePreviewFPS(15);p.listeners.pagehide();
  assert.deepEqual(p.sent.at(-1),['/api/page-state',{preview_fps:15},true]);
});
test('the saved preview rate arriving late cannot undo an explicit selection', async () => {
  const p=await page();p.load();await p.pass(1000);
  p.choosePreviewFPS(30);await p.pass(300);
  p.answer({...SAVED,preview_fps:60});await settle();
  assert.equal(p.previewFPS(),30);assert.deepEqual(p.bodies(),[{preview_fps:30}]);
  p.refuse=true;p.choosePreviewFPS(15);await p.pass(300);
  p.refuse=false;p.choosePreviewFPS(60);await p.pass(300);
  assert.deepEqual(p.bodies().at(-1),{preview_fps:60});
});
