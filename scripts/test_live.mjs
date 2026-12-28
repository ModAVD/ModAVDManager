// node --test scripts/test_live.mjs: the live picture of a running instance (js/live.js): how often it asks, what it does when
// there is nothing new or nothing at all, and where a tap goes. The clock, the timers and the server are the test's.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';

let clock = 0;
let timers = [];
let requests = [];
let drawn = [];
let covered = false; // a dialog is open
let focused = true;
const urls = [];
const seen = new Map(); // document's listeners

class Element {
  constructor(tag) { Object.assign(this, { tagName: tag, hidden: false, width: 0, height: 0, gone: false, src: '' }); }
  setAttribute(k) { if (k === 'hidden') this.hidden = true; }
  getContext() { return { putImageData: (x) => drawn.push(['pixels', ...x.data]), setTransform: (...m) => drawn.push(['turned', ...m]), drawImage: () => drawn.push(['copied']) }; }
  getBoundingClientRect() { return { left: 100, top: 50, width: 320, height: 180 }; }
  remove() { this.gone = true; }
}
Object.assign(globalThis, {
  document: { visibilityState: 'visible', hasFocus: () => focused, createElement: (t) => new Element(t), querySelector: () => (covered ? {} : null),
    addEventListener: (type, fn) => seen.set(type, [...(seen.get(type) || []), fn]), removeEventListener: (type, fn) => seen.set(type, seen.get(type).filter((x) => x !== fn)) },
  setTimeout: (fn, ms) => { const t = { fn, ms }; timers.push(t); return t; },
  clearTimeout: (t) => { timers = timers.filter((x) => x !== t); },
  ImageData: class { constructor(data) { this.data = data; } },
  Image: class { naturalWidth = 720; naturalHeight = 1280; async decode() { if (this.src.endsWith('bad')) throw new Error('broken'); } },
  fetch: (path, { signal }) => new Promise((resolve, reject) => {
    requests.push({ path, signal, answer: resolve });
    signal.addEventListener('abort', () => reject(signal.reason), { once: true });
  }),
});
performance.now = () => clock;
AbortSignal.timeout = (ms) => { assert.equal(ms, 8000); return new AbortController().signal; };
URL.createObjectURL = (blob) => { urls.push('+' + blob); return 'blob:' + blob; };
URL.revokeObjectURL = (url) => urls.push('-' + url);

const { S } = await import('../internal/ui/web/js/store.js');
const { livePicture } = await import('../internal/ui/web/js/live.js');

const turns = async () => { for (let k = 0; k < 60; k++) await null; };
// what comes in for a frame, in pieces
const pieces = (...list) => new ReadableStream({ type: 'bytes', pull(c) {
  if (list.length) return c.enqueue(Uint8Array.from(list.shift()));
  c.close();
  c.byobRequest?.respond(0);
} });
// a 2 x 1 frame with one padded row, as the emulator's shared memory has it
const frame = (id, turn = 0, body = pieces([1, 2, 3, 0, 4], [5, 6, 0, 9, 9, 9, 9])) => ({ ok: true, status: 200, body,
  headers: new Headers({ 'Content-Length': '12', 'X-Shot-Frame': id, 'X-Shot-Layout': 'current', 'X-Shot-Width': '2', 'X-Shot-Height': '1', 'X-Shot-Stride': '12', 'X-Shot-Rotation': String(turn) }) });
const same = { ok: true, status: 204, headers: new Headers() };
const refused = (status) => ({ ok: false, status, headers: new Headers(), json: async () => ({ error: { code: 'x', message: '取不到画面', advice: '检查组件' } }) });
// the one timer runs out; it is answered took ms later
const next = async (answer, took = 2) => {
  assert.equal(timers.length, 1);
  const [{ fn, ms }] = timers;
  timers = [];
  clock += ms;
  fn();
  assert.equal(timers.length, 0, 'no second request while one is on its way');
  if (!answer) return requests.at(-1);
  clock += took;
  requests.at(-1).answer(answer);
  await turns();
  return requests.at(-1);
};
const near = (a, b) => assert.ok(Math.abs(a - b) < 1e-6, `${a} is not ${b}`);

let changes = 0;
const open = () => livePicture(3, () => changes++);
beforeEach(() => {
  [clock, timers, requests, drawn, covered, changes, urls.length] = [0, [], [], [], false, 0, 0];
  focused = true;
  document.visibilityState = 'visible';
  seen.clear();
  S.info = {};
});

test('fifteen frames a second, counted from when each was due; a frame that is still the same is not sent again', async () => {
  const live = open();
  assert.deepEqual([live.el.tagName, live.el.hidden, timers.length], ['canvas', true, 0], 'off until it is told to run');
  live.run(true);
  live.run(true);
  assert.equal((await next(frame('f1'), 10)).path, '/api/instances/3/screenshot?format=rgba&after=');
  assert.deepEqual([live.state.drawn, live.el.hidden, changes], [true, false, 1]);
  near(timers[0].ms, 1000 / 15 - 10);
  timers[0].ms += 12; // the system rounds it up
  assert.match((await next(same)).path, /&after=f1$/);
  near(timers[0].ms, 2000 / 15 - clock);
  assert.deepEqual([drawn.length, changes], [1, 1]);
  await next(frame('f2'), 500);
  near(timers[0].ms, 0); // it took longer than a frame: the next one at once, and no burst after it
  await next(same, 1);
  near(timers[0].ms, 1000 / 15 - 1);
});

test('while another window is being used the picture comes five times a second, and at the full rate again after that', async () => {
  const live = open();
  live.run(true);
  focused = false;
  await next(frame('f1'), 10);
  near(timers[0].ms, 1000 / 5 - 10);
  focused = true;
  await next(same, 1);
  near(timers[0].ms, 1000 / 15 - 1);
});

test('a screen that is turned: the frame is, and the size is that of the screen', async () => {
  const live = open();
  live.run(true);
  await next(frame('f1', 90));
  assert.deepEqual([live.state.width, live.state.height], [1, 2]);
  assert.deepEqual(drawn, [['pixels', 1, 2, 3, 255, 4, 5, 6, 255], ['turned', 0, -1, 1, 0, 0, 2], ['copied']]);
  await next(frame('f2'));
  assert.deepEqual([live.state.width, live.state.height, changes], [2, 1, 2], 'whoever shows it hears of that');
});

test('one that is missing is not worth a word, two in a row are; it asks less and less often until it is told to try again', async () => {
  const live = open();
  live.run(true);
  await next(frame('f1'));
  await next(refused(500), 0);
  assert.deepEqual([live.state.drawn, live.state.fails, live.el.hidden, timers[0].ms], [true, 1, false, 1000]);
  await next(refused(500), 0);
  assert.deepEqual([live.state.drawn, live.state.fails, live.el.hidden, timers[0].ms, live.state.error.advice], [false, 2, true, 2000, '检查组件']);
  assert.match(requests.at(-1).path, /&after=$/, 'the picture that comes next is a whole one');
  for (let k = 0; k < 4; k++) await next(refused(500), 0);
  assert.equal(timers[0].ms, 10000);
  live.retry();
  assert.deepEqual([live.state.fails, timers.length, timers[0].ms], [0, 1, 0]);
  await next(frame('f9'));
  assert.deepEqual([live.state.drawn, live.state.fails, live.state.error], [true, 0, null]);
  // pixels that do not fit their size count as a failure too
  await next(frame('f10', 0, pieces([7, 7, 7])));
  assert.equal(live.state.fails, 1);
  drawn = [];
  await next(frame('f11'));
  assert.deepEqual([live.state.fails, drawn], [0, [['pixels', 1, 2, 3, 255, 4, 5, 6, 255]]], 'nothing of the broken one is left');
});

test('the pixels of a frame are written over those of the one before; another size has a buffer of its own', async (t) => {
  let made = [];
  const Real = ArrayBuffer;
  t.after(() => { globalThis.ArrayBuffer = Real; });
  globalThis.ArrayBuffer = class extends Real { constructor(n) { super(n); made.push(n); } };
  const live = open();
  live.run(true);
  await next(frame('f1'));
  await next(frame('f2', 0, pieces([8, 8, 8, 0], [7, 7, 7, 0, 0, 0, 0, 0])));
  await next(same);
  await next(frame('f3', 0, pieces([1, 1, 1, 0, 2, 2, 2, 0, 0, 0], [0, 0])));
  assert.deepEqual(drawn, [['pixels', 1, 2, 3, 255, 4, 5, 6, 255], ['pixels', 8, 8, 8, 255, 7, 7, 7, 255], ['pixels', 1, 1, 1, 255, 2, 2, 2, 255]]);
  assert.deepEqual(made.filter((n) => n === 12), [12], 'one buffer for three frames');
  const small = frame('f4', 0, pieces([5, 5, 5, 0]));
  for (const [k, v] of [['Content-Length', '4'], ['X-Shot-Width', '1'], ['X-Shot-Stride', '4']]) small.headers.set(k, v);
  await next(small);
  assert.deepEqual([drawn.at(-1), live.state.width], [['pixels', 5, 5, 5, 255], 1]);
  assert.ok(made.includes(4));
});

test('409, it has just gone down: no failure, and no old picture', async () => {
  const live = open();
  live.run(true);
  await next(frame('f1'));
  await next(refused(409));
  assert.deepEqual([live.state.drawn, live.state.fails, timers[0].ms], [false, 0, 500]);
});

test('nothing is asked for while the window is hidden, a dialog covers it, or it is turned off', async () => {
  const live = open();
  live.run(true);
  await next(frame('f1'));
  const { signal } = await next();
  document.visibilityState = 'hidden';
  seen.get('visibilitychange').forEach((f) => f());
  await turns();
  assert.deepEqual([signal.aborted, timers.length, live.state.fails, live.state.drawn], [true, 0, 0, true]);
  document.visibilityState = 'visible';
  seen.get('visibilitychange').forEach((f) => f());
  covered = true;
  const n = requests.length;
  timers.splice(0).forEach((x) => x.fn());
  assert.deepEqual([requests.length, timers[0].ms], [n, 250]);
  covered = false;
  const asked = await next();
  live.run(false);
  asked.answer(frame('late'));
  await turns();
  assert.deepEqual([asked.signal.aborted, timers.length, drawn.length, live.el.hidden, seen.get('visibilitychange').length], [true, 0, 1, true, 0]);
  assert.equal(live.state.width, 2, 'the shape of the screen is still known');
  live.retry();
  assert.equal(timers.length, 0);
});

test('a tap: the pixel of the screen it was on, whatever size the picture has; beside it there is none', async () => {
  const live = open();
  const at = (clientX, clientY) => {
    live.press({ button: 0, clientX, clientY });
    return live.release({ clientX, clientY });
  };
  assert.equal(at(260, 140), null, 'no picture yet');
  live.run(true);
  await next(frame('f1'));
  Object.assign(live.state, { width: 1920, height: 1080 });
  assert.deepEqual(at(260, 140), { type: 'tap', x: 960, y: 540, layout: 'current' });
  assert.deepEqual(at(420, 230), { type: 'tap', x: 1919, y: 1079, layout: 'current' });
  Object.assign(live.state, { width: 720, height: 1280 }); // 101 wide in the middle of 320
  assert.deepEqual(at(260, 140), { type: 'tap', x: 360, y: 640, layout: 'current' });
  assert.equal(at(150, 140), null);
});

test('an unknown orientation can show a placeholder, but cannot send a click', async () => {
  const live = open();
  live.run(true);
  const unknown = frame('pending');
  unknown.headers.delete('X-Shot-Layout');
  await next(unknown);
  assert.ok(live.state.drawn);
  let notices = 0;
  const waiting = () => notices++;
  live.press({ button: 0, clientX: 5, clientY: 4 });
  assert.equal(live.release({ clientX: 5, clientY: 4 }, waiting), null);
  assert.equal(notices, 0);
  live.press({ button: 0, clientX: 260, clientY: 140 });
  assert.equal(live.release({ clientX: 260, clientY: 140 }, waiting), null);
  assert.equal(notices, 1);
  await next(frame('observed'));
  live.press({ button: 0, clientX: 260, clientY: 140 });
  assert.equal(live.release({ clientX: 260, clientY: 140 }).layout, 'current');
});

test('a turn or a resize between pointerdown and release cancels the gesture', async () => {
  const live = open();
  live.run(true);
  await next(frame('first'));
  const point = { button: 0, clientX: 260, clientY: 140 };
  live.press(point);
  const other = frame('second', 180);
  other.headers.set('X-Shot-Layout', 'after-turn');
  await next(other);
  assert.equal(live.release(point), null);
  live.press(point);
  const box = live.el.getBoundingClientRect();
  live.el.getBoundingClientRect = () => ({ ...box, left: box.left + 5 });
  assert.equal(live.release(point), null);
});

test('where there is no shared memory: PNGs, twice a second, each released when the next is there', async () => {
  S.info = { live_screenshots: false };
  const png = (name) => ({ ok: true, status: 200, headers: new Headers(), blob: async () => name });
  const live = open();
  live.run(true);
  assert.equal(live.el.tagName, 'img');
  assert.equal((await next(png('a'))).path, '/api/instances/3/screenshot');
  assert.deepEqual([live.el.src, live.state.width, live.state.height, timers[0].ms], ['blob:a', 720, 1280, 498]);
  await next(png('b'));
  await next(png('bad'));
  assert.deepEqual([live.el.src, live.state.fails], ['blob:b', 1], 'a broken one never shows');
  live.close();
  assert.deepEqual(urls, ['+a', '+b', '-blob:a', '+bad', '-blob:bad', '-blob:b']);
  assert.equal(live.el.gone, true);
});


test('a swipe uses the contained portrait picture, clamps its end to the edge and follows only its pointer', async () => {
  const live = open(); live.run(true); await next(frame('portrait'));
  Object.assign(live.state, { width: 720, height: 1280 });
  const point = (x, y, timeStamp = 0, pointerId = 1) => ({ button: 0, isPrimary: true, pointerId, clientX: x, clientY: y, timeStamp });
  assert.equal(live.press(point(100, 140)), false, 'cannot start in the letterbox');
  assert.equal(live.press(point(260, 95, 100)), true);
  live.move(point(260, 180, 180, 2));
  assert.equal(live.release(point(260, 180, 200, 2)), null, 'another pointer cannot finish this gesture');
  live.move(point(260, 180, 200));
  assert.deepEqual(live.release(point(260, 260, 300)), { type: 'swipe', x: 360, y: 320, to_x: 360, to_y: 1279, ms: 200, layout: 'current' });
  assert.equal(live.release(point(260, 260, 301)), null, 'one gesture sends once');
  live.press(point(260, 140, 300));
  live.move(point(310, 200, 350));
  live.cancel(point(310, 200, 351));
  assert.equal(live.release(point(310, 200, 400)), null);
  live.press(point(260, 140, 500));
  live.move(point(260, 180, 550));
  const turned = frame('turn', 180); turned.headers.set('X-Shot-Layout', 'new-layout');
  await next(turned);
  assert.equal(live.release(point(260, 190, 600)), null, 'no stale-layout swipe');
});

test('the PNG preview can also swipe without a raw layout token', async () => {
  S.info = { live_screenshots: false };
  const live = open(); live.run(true);
  await next({ ok: true, status: 200, headers: new Headers(), blob: async () => 'preview' });
  const start = { button: 0, pointerId: 1, clientX: 260, clientY: 95, timeStamp: 100 };
  const end = { ...start, clientY: 185, timeStamp: 200 };
  assert.equal(live.press(start), true);
  assert.deepEqual(live.release(end), { type: 'swipe', x: 360, y: 320, to_x: 360, to_y: 959, ms: 100 });
  live.press(start);
  assert.deepEqual(live.release({ ...start, timeStamp: 150 }), { type: 'tap', x: 360, y: 320 });
  live.close();
});


test('the foreground preview target can change without starting another request or invalidating its picture', async () => {
  const live = open(); live.run(true);
  await next(frame('first'), 1);
  const guard = live.inputGuard();
  const pending = await next();
  live.setFPS(60);
  assert.equal(timers.length, 0, 'keep one request in flight');
  pending.answer(frame('second')); await turns();
  near(timers[0].ms, 1000 / 60);
  assert.equal(guard(), true, 'a rate change leaves the displayed layout valid');
  live.setFPS(30);
  assert.equal(timers.length, 1); assert.equal(timers[0].ms, 0, 'a new foreground target takes effect now');
  await next(frame('third'), 1);
  near(timers[0].ms, 1000 / 30 - 1);
  focused = false;
  live.setFPS(60);
  await next(frame('fourth'), 1);
  near(timers[0].ms, 1000 / 5 - 1);
  focused = true;
  await next(frame('fifth'), 1);
  near(timers[0].ms, 1000 / 60 - 1);
});
test('the PNG preview still uses its original rate despite a preview FPS selection', async () => {
  S.info={live_screenshots:false};
  const live=open(); live.run(true);live.setFPS(60);
  const png={ok:true,status:200,headers:new Headers(),blob:async()=>'preview'};
  await next(png,2);near(timers[0].ms,498);
  focused=false;live.setFPS(30);await next(png,2);near(timers[0].ms,1998);
});

test('a stationary hold in the live preview uses the phone threshold and duration at the original point', async () => {
  const live = open(); live.run(true); await next(frame('held'));
  Object.assign(live.state, { width: 720, height: 1280 });
  const point = (x, y, timeStamp, pointerId = 1) => ({ button: 0, isPrimary: true, pointerId, clientX: x, clientY: y, timeStamp });
  const press = () => live.press(point(260, 140, 100));
  const at = { x: 360, y: 640 };
  assert.equal(press(), true);
  assert.deepEqual(live.release(point(260, 140, 549)), { type: 'tap', ...at, layout: 'current' });
  for (const [ms, expected] of [[450, 600], [599, 600], [700, 700], [9999, 3000]]) {
    assert.equal(press(), true);
    live.move(point(264, 141, 110));
    assert.deepEqual(live.release(point(264, 141, 100 + ms)), { type: 'swipe', ...at, to_x: at.x, to_y: at.y, ms: expected, layout: 'current' });
    assert.equal(live.release(point(264, 141, 101 + ms)), null, 'one gesture sends once');
  }
  assert.equal(press(), true);
  live.move(point(280, 140, 300));
  live.move(point(260, 140, 500));
  assert.deepEqual(live.release(point(260, 140, 550)), { type: 'swipe', ...at, to_x: at.x, to_y: at.y, ms: 450, layout: 'current' }, 'a moved swipe that returns does not become a long press');
  live.close();
});

test('a stationary hold also works with PNG and keeps the usual short tap and moved swipe', async () => {
  S.info = { live_screenshots: false };
  const live = open(); live.run(true);
  await next({ ok: true, status: 200, headers: new Headers(), blob: async () => 'held' });
  const start = { button: 0, isPrimary: true, pointerId: 1, clientX: 260, clientY: 95, timeStamp: 100 };
  assert.equal(live.press(start), true);
  assert.deepEqual(live.release({ ...start, timeStamp: 549 }), { type: 'tap', x: 360, y: 320 });
  assert.equal(live.press(start), true);
  assert.deepEqual(live.release({ ...start, timeStamp: 550 }), { type: 'swipe', x: 360, y: 320, to_x: 360, to_y: 320, ms: 600 });
  assert.equal(live.press(start), true);
  assert.deepEqual(live.release({ ...start, clientY: 185, timeStamp: 800 }), { type: 'swipe', x: 360, y: 320, to_x: 360, to_y: 959, ms: 700 });
  live.close();
});

test('a pending hold keeps the pointer, layout, cancel, and visibility guards', async () => {
  const live = open(); live.run(true); await next(frame('held'));
  const begin = { button: 0, isPrimary: true, pointerId: 1, clientX: 260, clientY: 140, timeStamp: 100 };
  const end = { ...begin, timeStamp: 800 };
  assert.equal(live.press(begin), true);
  assert.equal(live.release({ ...end, pointerId: 2 }), null);
  assert.equal(live.release(end)?.type, 'swipe', 'the original pointer can finish');
  assert.equal(live.press(begin), true); live.cancel(begin);
  assert.equal(live.release(end), null);
  assert.equal(live.press(begin), true);
  const moved = frame('turned', 180); moved.headers.set('X-Shot-Layout', 'different');
  await next(moved);
  assert.equal(live.release(end), null);
  assert.equal(live.press(begin), true);
  const box = live.el.getBoundingClientRect();
  live.el.getBoundingClientRect = () => ({ ...box, left: box.left + 5 });
  assert.equal(live.release(end), null);
  assert.equal(live.press(begin), true);
  document.visibilityState = 'hidden';
  seen.get('visibilitychange').forEach((f) => f());
  assert.equal(live.release(end), null);
  live.close();
});
