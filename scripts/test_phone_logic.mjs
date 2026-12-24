// node --test scripts/test_phone_logic.mjs: the parts of the phone page (internal/ui/phone/web/js) that need no browser.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { KIND, LIMIT, jsonOf, makeReader } from '../internal/ui/phone/web/js/stream.js';
import { SLOP, gestureOf, makeFinger } from '../internal/ui/phone/web/js/gesture.js';
import { arrange, toPage, toPicture } from '../internal/ui/phone/web/js/geometry.js';
import { digitsOf, secretOf, typedOver, verdict } from '../internal/ui/phone/web/js/pairing.js';
import { TIMES, makeLink, waitOf } from '../internal/ui/phone/web/js/link.js';
import { makeTyping } from '../internal/ui/phone/web/js/typing.js';
import { DEFAULT, arranged, autoSizes, orderOf, place, readLayout, writeLayout } from '../internal/ui/phone/web/js/layout.js';
import { CHOICES, LEVELS, makeAuto } from '../internal/ui/phone/web/js/quality.js';
import { leftText, progressOf } from '../internal/ui/phone/web/js/steps.js';
import { makeThumbs } from '../internal/ui/phone/web/js/thumbs.js';
import { Refused, call } from '../internal/ui/phone/web/js/net.js';
import { TEXTS, T } from '../internal/ui/phone/web/js/copy.js';

const near = (a, b, what) => assert.ok(Math.abs(a - b) < 0.01, `${what}: ${a}, not ${b}`);

// ---- the picture stream

const message = (kind, body) => {
  const bytes = typeof body === 'string' ? new TextEncoder().encode(body) : Uint8Array.from(body);
  const out = new Uint8Array(5 + bytes.length);
  new DataView(out.buffer).setUint32(0, bytes.length);
  out[4] = kind;
  out.set(bytes, 5);
  return out;
};
const joined = (...parts) => Uint8Array.from(parts.flatMap((p) => [...p]));

test('the stream: the same messages however the network cuts it', () => {
  const whole = joined(message(KIND.SIZE, '{"w":1280,"h":720}'), message(KIND.FRAME, [1, 2, 3, 4, 5, 6, 7]), message(KIND.ALIVE, []), message(KIND.FRAME, [9]), message(KIND.END, '{"why":"off"}'));
  for (let step = 1; step <= whole.length; step++) {
    const got = [];
    const reader = makeReader((kind, body) => got.push([kind, [...body]]));
    for (let at = 0; at < whole.length; at += step) reader.push(whole.slice(at, at + step));
    assert.deepEqual(got.map(([kind]) => kind), [KIND.SIZE, KIND.FRAME, KIND.ALIVE, KIND.FRAME, KIND.END], `in pieces of ${step}`);
    assert.deepEqual(got[1][1], [1, 2, 3, 4, 5, 6, 7]);
    assert.deepEqual(jsonOf(Uint8Array.from(got[0][1])), { w: 1280, h: 720 });
    assert.equal(reader.partial, false);
  }
});

test('the stream: a message that has begun is known, and its body is its own', () => {
  const got = [];
  const reader = makeReader((kind, body) => got.push(body));
  const bytes = message(KIND.FRAME, [1, 2, 3]);
  reader.push(bytes.slice(0, 2));
  assert.equal(reader.partial, true);
  reader.push(bytes.slice(2, 6));
  assert.equal(reader.partial, true);
  const last = bytes.slice(6);
  reader.push(last);
  last.fill(0);
  assert.equal(reader.partial, false);
  assert.deepEqual([...got[0]], [1, 2, 3]);
});

test('the stream: an unknown kind is passed on whole, one that is too long is refused before anything is kept for it', () => {
  const kinds = [];
  const reader = makeReader((kind, body) => kinds.push([kind, body.length]));
  reader.push(joined(message(77, [1, 2]), message(KIND.ALIVE, [])));
  assert.deepEqual(kinds, [[77, 2], [KIND.ALIVE, 0]]);
  const head = new Uint8Array(5);
  new DataView(head.buffer).setUint32(0, LIMIT + 1);
  assert.throws(() => reader.push(head), /too long/);
  for (const body of ['', 'null', '7', '{', '"x"']) assert.deepEqual(jsonOf(new TextEncoder().encode(body)), {});
});

const NONE = { t: 0, r: 0, b: 0, l: 0 }; // no safe area

// ---- a finger

test('a finger: tap, long press, swipe', () => {
  const at = { x: 0.5, y: 0.25 };
  assert.deepEqual(gestureOf({ from: at, to: { x: 0.505, y: 0.25 }, moved: 4, ms: 80 }), { type: 'tap', x: 0.5, y: 0.25 });
  assert.deepEqual(gestureOf({ from: at, to: at, moved: 0, ms: 449 }).type, 'tap');
  assert.deepEqual(gestureOf({ from: at, to: { x: 0.505, y: 0.25 }, moved: 4, ms: 700 }), { type: 'swipe', x: 0.5, y: 0.25, to_x: 0.5, to_y: 0.25, ms: 700 }, 'it stays where it is');
  assert.equal(gestureOf({ from: at, to: at, moved: 0, ms: 460 }).ms, 600, 'long enough for Android');
  assert.deepEqual(gestureOf({ from: at, to: { x: 0.9, y: 0.25 }, moved: 200, ms: 180.6 }), { type: 'swipe', x: 0.5, y: 0.25, to_x: 0.9, to_y: 0.25, ms: 181 });
  assert.equal(gestureOf({ from: at, to: at, moved: SLOP, ms: 200 }).type, 'swipe', 'away and back');
});

test('a finger: what is sent is what the computer takes', () => {
  for (const ms of [0, 5, 100, 9000, 1e6]) {
    const g = gestureOf({ from: { x: 0, y: 1 }, to: { x: 1.4, y: -3 }, moved: 90, ms });
    assert.ok(Number.isInteger(g.ms) && g.ms >= 1 && g.ms <= 5000, String(g.ms));
    for (const v of [g.x, g.y, g.to_x, g.to_y]) assert.ok(v >= 0 && v <= 1);
  }
});

test('a finger: the page is laid out anew under it, and the swipe is still the one that was made', () => {
  for (const [W, H, ratio] of [[844, 390, 16 / 9], [390, 844, 9 / 16]]) {
    let g = arrange({ W, H: W > H ? 200 : 510, lying: W > H, insets: NONE, typing: true, ratio });
    const before = g;
    const finger = makeFinger(() => { const now = g; return (ev) => toPicture({ x: ev.clientX, y: ev.clientY }, now); });
    const at = (x, y, timeStamp) => ({ pointerId: 1, clientX: before.x + before.w * x, clientY: before.y + before.h * y, timeStamp });
    assert.equal(finger.down(at(0.8, 0.5, 0)), true);
    g = arrange({ W, H, lying: W > H, insets: NONE, ratio }); // the keyboard has gone
    assert.notEqual(g.w, before.w);
    finger.move(at(0.5, 0.5, 100));
    assert.deepEqual(finger.up(at(0.2, 0.5, 200)), { type: 'swipe', x: 0.8, y: 0.5, to_x: 0.2, to_y: 0.5, ms: 200 });
  }
});

test('a finger: beside the picture, a second one, and one that is taken over send nothing', () => {
  const finger = makeFinger(() => (ev) => ({ x: ev.clientX / 100, y: 0.5, inside: ev.clientX <= 100 }));
  const ev = (pointerId, clientX) => ({ pointerId, clientX, clientY: 0, timeStamp: 0 });
  assert.equal(finger.down(ev(1, 120)), false);
  assert.equal(finger.up(ev(1, 120)), null);
  finger.down(ev(1, 50)); finger.down(ev(2, 60));
  assert.deepEqual([finger.up(ev(2, 60)), finger.up(ev(1, 50))], [null, null]);
  finger.down(ev(3, 50)); finger.cancel(ev(3, 50));
  assert.equal(finger.up(ev(3, 50)), null);
  finger.down(ev(4, 50));
  assert.equal(finger.up(ev(4, 50)).type, 'tap', 'and the next one is a gesture again');
});

// ---- where things are

const sound = (g, what) => {
  assert.ok(g.w > 0 && g.h > 0, what);
  assert.ok(g.x >= -0.01 && g.y >= -0.01 && g.x + g.w <= g.W + 0.01 && g.y + g.h <= g.H + 0.01, `${what}: the picture is inside`);
};

test('upright: the picture over the whole width with the buttons below, an upright one as high as they let it be', () => {
  const g = arrange({ W: 390, H: 844, insets: { ...NONE, t: 47, b: 34 } });
  assert.deepEqual([g.mode, g.land, g.x, g.y, g.w], ['port', false, 0, 99, 390]);
  near(g.h, 390 * 9 / 16, 'height');
  const tall = arrange({ W: 390, H: 844, insets: NONE, ratio: 9 / 16 });
  assert.equal(tall.tall, true);
  near(tall.w / tall.h, 9 / 16, 'its shape');
  assert.ok(tall.H - tall.y - tall.h >= 107);
});

test('lying: the buttons in the black bars; a picture a little smaller for them; no room, a grip; a tablet, below', () => {
  const g = arrange({ W: 844, H: 390, insets: NONE });
  assert.equal(g.mode, 'side');
  near(g.x, (844 - 390 * 16 / 9) / 2, 'left bar');
  const less = arrange({ W: 800, H: 390, insets: NONE });
  assert.equal(less.mode, 'side');
  assert.ok(less.x >= 59.9 && less.y > 0);
  assert.equal(arrange({ W: 700, H: 394, insets: NONE }).mode, 'grip');
  assert.equal(arrange({ W: 1024, H: 768, insets: NONE }).mode, 'under');
  assert.equal(arrange({ W: 844, H: 200, insets: NONE, typing: true }).mode, 'keys');
  assert.equal(arrange({ W: 390, H: 330, lying: false, insets: NONE, typing: true }).mode, 'port', 'the keyboard makes the page wide, not the phone');
  for (const [W, H] of [[360, 640], [390, 844], [412, 915], [844, 390], [768, 1024], [1024, 768], [320, 480], [640, 360], [932, 430]]) {
    for (const ratio of [16 / 9, 9 / 16]) for (const turned of [false, true]) for (const typing of [false, true]) sound(arrange({ W, H, insets: NONE, ratio, turned, typing }), `${W}×${H} ${ratio.toFixed(2)} ${turned} ${typing}`);
  }
});

test('the buttons stay away from the camera', () => {
  const at = (insets, notch) => arrange({ W: 844, H: 390, insets, notch }).flip;
  assert.equal(at({ ...NONE, l: 40 }), false);
  assert.equal(at({ ...NONE, r: 40 }), true);
  assert.equal(at({ ...NONE, l: 47, r: 47 }, 'r'), true, 'an iPhone says the same of both sides');
  assert.equal(at(NONE), false);
  assert.equal(arrange({ W: 390, H: 844, insets: { ...NONE, t: 47 }, turned: true }).flip, false);
});

test('a finger on the glass is found on the picture: upright, lying, turned, and beside it', () => {
  for (const [W, H, turned] of [[390, 844, false], [844, 390, false], [390, 844, true], [768, 1024, true]]) {
    const g = arrange({ W, H, insets: NONE, turned });
    for (const [x, y] of [[0, 0], [1, 1], [0.25, 0.75], [1, 0]]) {
      const inPage = { x: g.x + g.w * x, y: g.y + g.h * y };
      // the page is turned clockwise about its corner and moved W to the right: rotate(90deg) translateX(W)
      const glass = turned ? { x: W - inPage.y, y: inPage.x } : inPage;
      assert.ok(glass.x >= -0.01 && glass.x <= W + 0.01 && glass.y >= -0.01 && glass.y <= H + 0.01);
      const p = toPicture(toPage(glass, turned, W), g);
      near(p.x, x, 'x');
      near(p.y, y, 'y');
    }
  }
  const g = arrange({ W: 844, H: 390, insets: NONE });
  assert.deepEqual(toPicture({ x: 10, y: 195 }, g), { x: 0, y: 0.5, inside: false }, 'the black bar');
  assert.equal(toPicture({ x: 834, y: 195 }, g).inside, false);
});

// ---- pairing

test('pairing: the string of the QR code, and what is typed', () => {
  assert.equal(secretOf('#p=Zm9v_YmFy-YmF6'), 'Zm9v_YmFy-YmF6');
  for (const hash of ['', '#', '#p=', '#p=short', '#q=Zm9vYmFyYmF6', '#p=Zm9vYmFy<b>', undefined]) assert.equal(secretOf(hash), '', String(hash));
  assert.equal(digitsOf('482 716'), '482716');
  assert.equal(digitsOf('４８２-７１６'), '482716');
  assert.equal(typedOver('48', '482x', false), '482');
  assert.equal(typedOver('48271', '4827169', false), '482716');
  assert.equal(typedOver('111111', '1111115', true), '5', 'after a wrong code the next digit begins a new one');
  assert.equal(typedOver('111111', '11111', true), '', 'and deleting clears it');
  assert.equal(typedOver('111111', '482716', true), '482716', 'or another one is pasted');
});

test('pairing: what each answer of the computer says', () => {
  const said = (status, code, data, how) => verdict(new Refused(status, code, data), how);
  assert.deepEqual(said(403, 'pair_wrong', { left: 3 }), { say: 'wrong', n: 3 });
  assert.deepEqual(said(403, 'pair_wrong', {}), { say: 'over', again: true }, 'that was the last try');
  assert.deepEqual(said(403, 'pair_over', {}, { left: 1 }), { say: 'over', again: true });
  assert.deepEqual(said(403, 'pair_over', {}, { left: 0 }), { say: 'expired', again: true });
  assert.deepEqual(said(403, 'pair_closed'), { say: 'closed', again: true });
  assert.deepEqual(said(403, 'closed'), { say: 'closed', again: true });
  assert.deepEqual(said(403, 'pair_closed', {}, { asked: true }), { say: 'expired', again: true }, 'the computer had shown one, and has forgotten it');
  assert.deepEqual(said(403, 'pair_wrong', { left: 2 }, { asked: true }), { say: 'wrong', n: 2 });
  assert.deepEqual(said(403, 'refused'), { say: 'refused', top: true });
  assert.deepEqual(said(403, 'pair_full'), { say: 'full' });
  assert.deepEqual(said(429, 'slow_down'), { say: 'often' });
  assert.deepEqual(said(0, 'offline'), { offline: true });
  assert.deepEqual(said(403, 'pair_over', {}, { scanned: true }), { say: 'stale', top: true, again: true });
  assert.deepEqual(said(0, 'offline', {}, { scanned: true }), { offline: true }, 'the string is kept for the next try');
  for (const code of ['pair_wrong', 'pair_over', 'pair_closed', 'refused', 'pair_full', 'slow_down', 'bad_request', 'internal']) {
    for (const scanned of [false, true]) assert.ok(TEXTS.zh.pair[said(403, code, {}, { scanned }).say], code);
  }
});

test('a request says who refused it: the computer with a code, or nobody', async () => {
  const real = globalThis.fetch;
  try {
    globalThis.fetch = async () => new Response('{"error":{"code":"pair_wrong","left":4}}', { status: 403 });
    await assert.rejects(call('POST', '/r/pair', { body: {} }), (e) => e.status === 403 && e.code === 'pair_wrong' && e.data.left === 4);
    globalThis.fetch = async () => new Response('<html>', { status: 502 });
    await assert.rejects(call('GET', '/r/state'), (e) => e.status === 502 && e.code === 'http');
    globalThis.fetch = async () => { throw new TypeError('Failed to fetch'); };
    await assert.rejects(call('GET', '/r/state'), (e) => e.status === 0 && e.code === 'offline');
    globalThis.fetch = (path, { signal }) => new Promise((res, rej) => signal.addEventListener('abort', () => rej(signal.reason)));
    await assert.rejects(call('GET', '/r/state', { timeout: 20 }), (e) => e.code === 'offline');
  } finally { globalThis.fetch = real; }
});

// ---- a connection that breaks

function hands() { // a clock moved by hand
  let now = 0;
  let id = 0;
  const due = new Map();
  return {
    clock: { set(f, ms) { due.set(++id, [now + ms, f]); return id; }, clear(i) { due.delete(i); } },
    go(ms) {
      const end = now + ms;
      for (;;) {
        const next = [...due].filter(([, [at]]) => at <= end).sort((a, b) => a[1][0] - b[1][0])[0];
        if (!next) break;
        due.delete(next[0]);
        now = next[1][0];
        next[1][1]();
      }
      now = end;
    },
    get waiting() { return due.size; },
  };
}
function line() {
  const h = hands();
  const calls = [];
  const states = [];
  const link = makeLink({
    clock: h.clock, random: () => 0.5,
    open(on) { const c = { ...on, closed: false }; calls.push(c); return () => { c.closed = true; }; },
    changed() { states.push(link.state + (link.slow ? '+' : '')); },
  });
  return { h, calls, states, link };
}

test('the wait before the next try doubles up to ten seconds', () => {
  assert.deepEqual([0, 1, 2, 3, 4, 5, 9].map((n) => waitOf(n, () => 0.5)), [500, 1000, 2000, 4000, 8000, 10000, 10000]);
  assert.ok(waitOf(0, () => 0) === 400 && Math.abs(waitOf(0, () => 1) - 600) < 1e-6);
});

test('a break: nothing is said for a moment, then reconnecting, then the button, then that nobody is there; it goes on trying', () => {
  const { h, calls, states, link } = line();
  link.start();
  calls[0].up();
  assert.equal(link.state, 'ok');
  calls[0].down();
  assert.equal(calls[0].closed, true);
  assert.equal(link.state, 'join');
  const failing = () => { const c = calls.at(-1); if (!c.closed) c.down(); };
  h.go(500);
  assert.equal(calls.length, 2, 'the first try comes soon');
  for (let t = 500; t < 40000; t += 100) { failing(); h.go(100); }
  assert.deepEqual(states, ['join', 'ok', 'join', 'retry', 'retry+', 'lost']);
  assert.ok(calls.length >= 7 && calls.length <= 10, `${calls.length} tries in 40 s`);
  h.go(10000);
  calls.at(-1).up();
  assert.equal(link.state, 'ok');
  assert.equal(link.slow, false);
});

test('a short break is not shown', () => {
  const { h, calls, states, link } = line();
  link.start();
  calls[0].up();
  calls[0].down();
  h.go(600);
  calls[1].up();
  h.go(TIMES.lost * 2);
  assert.deepEqual(states, ['join', 'ok', 'join', 'ok']);
  assert.equal(link.state, 'ok');
});

test('in front again: a new connection at once; what the old one still says is not heard', () => {
  const { h, calls, link } = line();
  link.start();
  calls[0].up();
  link.now();
  assert.equal(calls.length, 2);
  assert.equal(calls[0].closed, true);
  calls[0].down();
  h.go(100);
  assert.equal(calls.length, 2);
  calls[1].down();
  h.go(500);
  calls[2].down();
  link.now(true);
  assert.equal(link.state, 'retry', 'asked for by the button, so it shows');
  calls.at(-1).up();
  assert.equal(link.state, 'ok');
});

test('turned off on the computer: said at once. Stopped: no try and no clock is left', () => {
  const { h, calls, link } = line();
  link.start();
  calls[0].up();
  calls[0].down(true);
  assert.equal(link.state, 'lost');
  h.go(600);
  assert.equal(calls.length, 2, 'it may be turned on again');
  link.stop();
  assert.equal(h.waiting, 0);
  h.go(60000);
  assert.deepEqual([calls.length, link.state], [2, 'idle']);
  link.fail();
  assert.equal(link.state, 'idle');
});

// ---- typing

function field({ answer = async () => {} } = {}) {
  const f = { text: '', sent: [], waits: [], commits: 0 };
  f.keys = makeTyping({
    value: () => f.text, put: (v) => { f.text = v; },
    send: (text) => { f.sent.push(text); return answer(text); },
    commit: () => { f.commits++; },
    wait: (g) => f.waits.push(g),
  });
  return f;
}
const settled = () => new Promise((r) => setTimeout(r, 0));

test('typing: nothing is sent while a word is composed; the button finishes it first', async () => {
  const f = field();
  f.keys.start();
  f.text = 'ni hao';
  assert.equal(f.keys.enter({ isComposing: true, keyCode: 229 }), false, 'the keyboard\'s own Enter');
  f.keys.submit();
  assert.deepEqual([f.sent, f.commits], [[], 1]);
  f.text = '你好';
  f.keys.end();
  assert.deepEqual(f.sent, ['你好']);
  for (const g of f.waits) g();
  await settled();
  assert.deepEqual([f.sent, f.text], [['你好'], '']);
  assert.equal(f.keys.enter({ isComposing: false, keyCode: 13 }), true);
});

test('typing: a keyboard that never says the word is finished', () => {
  const f = field();
  f.keys.start();
  f.text = 'hello';
  f.keys.submit();
  assert.deepEqual(f.sent, []);
  f.waits[0]();
  assert.deepEqual(f.sent, ['hello']);
});

test('typing: the text goes when the instance has it, stays when it has not, and what was typed since is kept', async () => {
  let done;
  const f = field({ answer: () => new Promise((res, rej) => { done = { res, rej }; }) });
  f.keys.submit();
  assert.deepEqual(f.sent, [], 'an empty field');
  f.text = 'one';
  f.keys.submit();
  f.keys.submit();
  assert.deepEqual([f.sent, f.text], [['one'], 'one'], 'not twice');
  f.text = 'one tw';
  f.keys.start();
  done.res();
  await settled();
  assert.equal(f.text, 'one tw', 'a word that is composed is not touched');
  f.text = 'one two';
  f.keys.end();
  assert.equal(f.text, ' two');
  f.keys.submit();
  done.rej(new Error('no_field'));
  await settled();
  assert.equal(f.text, ' two');
  f.keys.submit();
  assert.deepEqual(f.sent, ['one', ' two', ' two']);
});

test('typing: a second text that is sent while the first is on its way goes after it, unless that one fails', async () => {
  const calls = [];
  const f = field({ answer: () => new Promise((res, rej) => calls.push({ res, rej })) });
  f.text = 'one';
  f.keys.submit();
  f.text = 'one two';
  f.keys.submit();
  assert.deepEqual(f.sent, ['one']);
  calls[0].res();
  await settled();
  assert.deepEqual([f.sent, f.text], [['one', ' two'], ' two']);
  f.keys.submit(); // the same text once more: nothing is left of it when it has arrived
  calls[1].res();
  await settled();
  assert.deepEqual([f.sent, f.text], [['one', ' two'], '']);
  f.text = 'three';
  f.keys.submit();
  f.text = 'three four';
  f.keys.submit();
  calls[2].rej(new Error('no_field'));
  await settled();
  assert.deepEqual([f.sent.length, f.text], [3, 'three four'], 'it says why, and nothing is sent by itself');
  f.keys.submit();
  assert.deepEqual(f.sent.at(-1), 'three four');
});

// ---- the cards

const cards = (...states) => states.map((state, i) => ({ index: i, state, title: 'x' }));
const overlaps = (tiles) => tiles.some((a, i) => tiles.some((b, j) => j > i && a.x < b.x + b.w - 0.01 && b.x < a.x + a.w - 0.01 && a.y < b.y + b.h - 0.01 && b.y < a.y + a.h - 0.01));

test('the cards: any mixture of sizes, no overlap, nothing outside', () => {
  let seed = 3;
  const random = () => { seed = (seed * 16807) % 2147483647; return seed / 2147483647; };
  for (const W of [292, 332, 362, 384, 740, 816]) {
    for (let k = 0; k < 80; k++) {
      const list = cards(...Array(1 + Math.floor(random() * 9)).fill('on'));
      const sizes = Object.fromEntries(list.map((c) => [c.index, 'SML'[Math.floor(random() * 3)]]));
      const { tiles, total } = place(list, sizes, W, () => 1 + Math.floor(random() * 2) * 0);
      assert.equal(tiles.length, list.length);
      assert.equal(overlaps(tiles), false, `${W} ${JSON.stringify(sizes)}`);
      for (const t of tiles) assert.ok(t.x >= 0 && t.x + t.w <= W + 0.01 && t.y >= 0 && t.y + t.h <= total + 0.01);
    }
  }
  assert.deepEqual(place([], {}, 360).total, 0);
});

test('the cards by themselves: running ones first and large, and all on one page when asked', () => {
  const list = cards('off', 'on', 'boot', 'fail', 'on');
  assert.deepEqual(orderOf(list), [1, 4, 2, 0, 3]);
  const sizes = autoSizes(list, 362, () => 1);
  assert.deepEqual([sizes[1], sizes[4]], ['L', 'L']);
  const fit = autoSizes(list, 362, () => 1, 700);
  assert.ok(place(list, fit, 362).total <= 700);
  assert.equal(Object.keys(autoSizes(cards(...Array(9).fill('on')), 362, () => 1, 100)).length, 9, 'no room at all');
});

test('the layout is kept in the browser, and whatever is found there is survived', () => {
  const data = new Map();
  const store = { getItem: (k) => data.get(k) ?? null, setItem: (k, v) => data.set(k, v) };
  assert.deepEqual(readLayout(store), DEFAULT);
  writeLayout(store, { mode: 'free', order: [2, 0], sizes: { 2: 'L', 0: 'S' } });
  assert.deepEqual(readLayout(store), { mode: 'free', order: [2, 0], sizes: { 2: 'L', 0: 'S' } });
  writeLayout(store, { mode: 'fit', order: [1], sizes: { 1: 'L' } });
  assert.deepEqual(readLayout(store), { mode: 'fit', order: null, sizes: {} });
  const key = [...data.keys()][0];
  for (const bad of ['', '{', 'null', '[]', '7', '{"mode":"x"}']) { data.set(key, bad); assert.equal(readLayout(store).mode, 'auto', bad); }
  data.set(key, '{"mode":"free","order":[1,1,"x",-2,null,0],"sizes":{"1":"XL","0":"S","a":"L"}}');
  assert.deepEqual(readLayout(store), { mode: 'free', order: [1, 0], sizes: { 0: 'S' } });
  const closed = { getItem() { throw new Error('no'); }, setItem() { throw new Error('no'); } };
  assert.deepEqual(readLayout(closed), DEFAULT);
  writeLayout(closed, DEFAULT);
  assert.deepEqual(arranged(cards('on', 'on', 'on', 'on'), [3, 1, 8]).map((c) => c.index), [3, 1, 0, 2], 'a new one goes to the end');
});

// ---- the quality

test('自动 goes down when the line is always busy or breaks twice, and not for one slow picture', () => {
  const run = (auto, seconds, waiting) => { let went = false; for (let t = 0; t < seconds * 1000; t += 50) went = auto.chunk(t, waiting(t)) || went; return went; };
  const busy = makeAuto();
  assert.equal(run(busy, 10, () => true), true);
  assert.equal(busy.level, 'low');
  assert.equal(run(busy, 30, () => true), false, 'there is nothing below');
  assert.equal(run(makeAuto(), 60, (t) => t % 100 === 0), false, 'half of the time');
  assert.equal(run(makeAuto(), 30, (t) => t < 4500), false, 'one bad moment');
  const breaks = makeAuto();
  assert.deepEqual([breaks.broke(0), breaks.broke(40000), breaks.broke(50000)], [false, false, true]);
  assert.equal(breaks.level, 'low');
});

test('what a quality asks for is within the computer\'s limits', () => {
  assert.deepEqual(CHOICES.filter((c) => c !== 'auto'), Object.keys(LEVELS));
  for (const { edge, fps, q } of Object.values(LEVELS)) assert.ok(edge <= 1600 && fps <= 20 && q <= 85);
  assert.deepEqual(Object.keys(TEXTS.zh.quality).filter((k) => k !== 'title'), CHOICES);
});

// ---- progress and pictures

test('the progress of starting, creating and shutting down', () => {
  const p = progressOf({ state: 'boot', progress: { step: 'boot2', share: 0.42, left_s: 24 } });
  assert.deepEqual([p.text, p.percent, p.left, p.moving], [T.step.boot2, '42%', leftText(24), '']);
  near(p.fills[0], 1, 'the first step');
  near(p.fills[1], (0.42 - 0.1) / 0.51, 'the second');
  assert.equal(p.fills[2], 0);
  const unknown = progressOf({ state: 'create' });
  assert.deepEqual([unknown.text, unknown.percent, unknown.left, unknown.moving], [T.step.new1, '', '', 'roam']);
  assert.equal(progressOf({ state: 'boot', progress: null }).moving, 'roam');
  assert.deepEqual([progressOf({ state: 'grace', progress: { left_s: 2 } }).gone, progressOf({ state: 'grace' }).gone], [1, 0]);
  assert.equal(progressOf({ state: 'stop', progress: {} }).moving, 'roam');
  for (const state of ['on', 'off', 'fail', 'half', 'blocked', 'something new']) assert.equal(progressOf({ state }), null);
  assert.equal(leftText(0.2), T.time.sec(1));
  assert.equal(leftText(130), T.time.min(3));
});

test('the pictures of the cards: two at a time, the longest waiting first, none twice, none when none are wanted', async () => {
  let now = 0;
  let list = [];
  const asked = [];
  const open = [];
  const thumbs = makeThumbs({
    now: () => now, wanted: () => list, failed: () => {},
    fetchOne: (index) => { asked.push(index); return new Promise((res, rej) => open.push({ res, rej })); },
  });
  thumbs.tick();
  assert.deepEqual(asked, []);
  const drawn = [];
  list = [0, 1, 2].map((index) => ({ index, edge: 480, every: 2000, draw: () => drawn.push(index) }));
  thumbs.tick();
  thumbs.tick();
  assert.deepEqual(asked, [0, 1]);
  open[0].res({});
  open[1].rej(new Error('offline'));
  await settled();
  now = 100;
  thumbs.tick();
  assert.deepEqual([asked, drawn], [[0, 1, 2], [0]]);
  open[2].res({});
  await settled();
  now = 2050;
  thumbs.tick();
  assert.deepEqual(asked, [0, 1, 2, 0, 1], 'the third was asked for later');
});
