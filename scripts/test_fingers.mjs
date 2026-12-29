// js/fingers.js: what the instance is told of the fingers on its picture.
// node --test scripts/test_fingers.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { makeFingers } from '../internal/ui/phone/web/js/fingers.js';

function glass() {
  const g = { said: [], errors: [], time: 0, timers: [], asked: [] };
  g.on = makeFingers({
    send: (fingers, tag) => { g.said.push([tag, ...fingers.map((f) => `${f.id}@${f.x},${f.y}`)].join(' ')); return new Promise((res, rej) => g.asked.push({ res, rej })); },
    failed: (e) => g.errors.push(e.message), now: () => g.time,
    later: (f, ms) => { const t = { f, at: g.time + ms }; g.timers.push(t); return t; }, never: (t) => { g.timers = g.timers.filter((x) => x !== t); },
  });
  g.pass = async (ms) => {
    const end = g.time + ms;
    for (;;) {
      await new Promise((r) => { setTimeout(r, 0); });
      const t = g.timers.filter((x) => x.at <= end).sort((a, b) => a.at - b.at)[0];
      if (!t) break;
      g.time = t.at;
      g.timers = g.timers.filter((x) => x !== t);
      t.f();
    }
    g.time = end;
  };
  g.answer = async (error) => { const a = g.asked.shift(); if (error) a.rej(new Error(error)); else a.res(); await g.pass(10); };
  g.take = () => g.said.splice(0);
  return g;
}

test('both pages have the same file', () => {
  const read = (p) => readFileSync(new URL(`../internal/ui/${p}/js/fingers.js`, import.meta.url), 'utf8');
  assert.equal(read('web'), read('phone/web'));
});

test('moves go together while a request is on its way; coming and going never do', async () => {
  const g = glass();
  g.on.down(1, 0, 0, 'L');
  g.on.move(1, 0.1, 0);
  g.on.move(1, 0.2, 0);
  g.on.up(1);
  g.on.down(1, 0.5, 0.5, 'L');
  g.on.up(1);
  assert.deepEqual(g.take(), ['L 1@0,0'], 'one at a time');
  for (let i = 0; i < 5; i++) await g.answer();
  assert.deepEqual(g.take(), ['L 1@0.2,0', 'L', 'L 1@0.5,0.5', 'L']);
  assert.equal(g.asked.length, 0);
});

test('two fingers', async () => {
  const g = glass();
  g.on.down(3, 0, 0, 'L');
  await g.answer();
  g.on.down(4, 1, 1, 'L');
  await g.answer();
  g.on.move(3, 0.25, 0);
  g.on.move(4, 0.75, 1);
  g.on.up(3);
  for (let i = 0; i < 3; i++) await g.answer();
  assert.deepEqual(g.take(), ['L 3@0,0', 'L 3@0,0 4@1,1', 'L 3@0.25,0 4@1,1', 'L 3@0.25,0 4@0.75,1', 'L 4@0.75,1']);
  assert.equal(g.on.down(5, 0, 0, 'turned'), false, 'the picture is another one now');
  for (let id = 10; id < 14; id++) assert.equal(g.on.down(id, 0, 0, 'L'), true);
  assert.equal(g.on.down(14, 0, 0, 'L'), false, 'five at the most');
});

test('a finger that is held still is said again; one that is lifted is not', async () => {
  const g = glass();
  g.on.down(1, 0, 0, 'L');
  await g.answer();
  await g.pass(600);
  assert.deepEqual(g.take(), ['L 1@0,0', 'L 1@0,0']);
  await g.answer();
  g.on.up(1);
  await g.answer();
  await g.pass(5000);
  assert.deepEqual(g.take(), ['L']);
});

test('what fails lifts all of them, says so once, and the finger on the glass counts no more', async () => {
  const g = glass();
  g.on.down(1, 0, 0, 'L');
  g.on.move(1, 0.5, 0);
  await g.answer('stale');
  assert.deepEqual([g.take(), g.errors], [['L 1@0,0', 'L'], ['stale']]);
  g.on.move(1, 0.6, 0);
  g.on.up(1);
  await g.answer('gone');
  await g.pass(2000);
  assert.deepEqual([g.take(), g.errors.length, g.asked.length], [[], 1, 0]);
  assert.equal(g.on.down(2, 0, 0, 'M'), true);
  assert.deepEqual(g.take(), ['M 2@0,0']);
});

test('a key waits until the finger before it has been sent', async () => {
  const g = glass();
  const order = [];
  await g.on.sent();
  g.on.down(1, 0, 0, 'L');
  g.on.up(1);
  g.on.sent().then(() => order.push('key'));
  await g.answer();
  assert.deepEqual(order, []);
  await g.answer();
  assert.deepEqual(order, ['key']);
  g.on.cancel();
  assert.deepEqual(g.take().length, 2);
});
