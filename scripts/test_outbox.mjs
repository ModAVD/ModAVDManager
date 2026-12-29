// js/outbox.js: what is sent to an instance keeps its order.
// node --test scripts/test_outbox.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { makeOutbox, CANCELED } from '../internal/ui/phone/web/js/outbox.js';

const settled = () => new Promise((r) => setTimeout(r, 0));
function lane() {
  const l = { time: 0, timers: [], ran: [], open: [] };
  l.box = makeOutbox({ now: () => l.time, later: (f, ms) => l.timers.push([f, ms]) });
  l.add = (kind, name, more = {}) => l.box.add({ kind, name, run() { l.ran.push(this.name); return new Promise((ok, bad) => l.open.push({ ok, bad })); }, ...more });
  l.answer = async (error) => { await settled(); const a = l.open.shift(); if (error) a.bad(new Error(error)); else a.ok(); await settled(); };
  return l;
}

test('both pages have the same file', () => {
  const read = (p) => readFileSync(new URL(`../internal/ui/${p}/js/outbox.js`, import.meta.url), 'utf8');
  assert.equal(read('web'), read('phone/web'));
});

test('one after the other, whatever kind, also after one that fails', async () => {
  const l = lane();
  const got = [];
  l.add('a', 1).then(() => got.push(1));
  l.add('b', 2).catch((e) => got.push(e.message));
  l.add('a', 3).then(() => got.push(3));
  await l.answer();
  assert.deepEqual(l.ran, [1, 2]);
  await l.answer('two');
  await l.answer();
  assert.deepEqual([l.ran, got], [[1, 2, 3], [1, 'two', 3]]);
});

test('only neighbours that wait are joined', async () => {
  const l = lane();
  const join = { join(next) { this.name += next.name; return true; } };
  for (const x of ['a', 'b', 'c']) l.add('t', x, join);
  l.add('key', '-');
  for (const x of ['d', 'e']) l.add('t', x, join);
  for (let i = 0; i < 4; i++) await l.answer();
  assert.deepEqual(l.ran, ['a', 'bc', '-', 'de']);
});

test('first: before all that wait, and joined to nothing', async () => {
  const l = lane();
  const join = { join(next) { this.name += next.name; return true; } };
  for (const x of ['a', 'b']) l.add('t', x, join);
  l.box.add({ kind: 't', run: async () => { l.ran.push('!'); } }, true);
  await l.answer();
  await l.answer();
  assert.deepEqual(l.ran, ['a', '!', 'b']);
});

test('a pause is from start to start', async () => {
  const l = lane();
  l.add('t', 1, { pause: 60 });
  l.add('t', 2);
  l.time = 20;
  await l.answer();
  assert.deepEqual([l.ran, l.timers[0][1]], [[1], 40]);
  l.timers[0][0]();
  await settled();
  assert.deepEqual(l.ran, [1, 2]);
});

test('text goes only when the tap before it has gone', async () => {
  for (const how of ['canceled', 'failed', 'taken away', 'gone']) {
    const l = lane();
    const text = { needs: true, gone: () => l.ran.push('lost') };
    l.add('t', 'before', text);
    l.box.add({ kind: 'do', leads: true, async run() { l.ran.push('tap'); if (how === 'failed') throw new Error('no'); return how === 'canceled' ? CANCELED : {}; } });
    l.add('t', 'behind', text);
    l.add('over', 'over');
    if (how === 'taken away') l.box.cancel((q) => q.kind === 'do');
    for (let i = 0; i < 3; i++) { await settled(); l.open.shift()?.ok(); }
    await settled();
    assert.deepEqual(l.ran, { canceled: ['before', 'tap', 'lost', 'over'], failed: ['before', 'tap', 'lost', 'over'], 'taken away': ['lost', 'before', 'over'], gone: ['before', 'tap', 'behind', 'over'] }[how], how);
  }
});

test('drop: all of a kind, or only those before the next other one', async () => {
  for (const [next, want] of [[false, [0, '-']], [true, [0, '-', 3]]]) {
    const l = lane();
    l.add('t', 0);
    l.add('t', 1);
    l.add('t', 2);
    l.add('key', '-');
    l.add('t', 3);
    assert.equal(l.box.count('t'), 3);
    l.box.drop((q) => q.kind === 't', next);
    for (let i = 0; i < want.length; i++) await l.answer();
    assert.deepEqual(l.ran, want);
  }
});
