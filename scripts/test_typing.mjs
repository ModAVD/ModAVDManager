// js/typing.js: what is typed on a page, as the steps the instance gets.
// node --test scripts/test_typing.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { makeOutbox } from '../internal/ui/phone/web/js/outbox.js';
import { makeTyping } from '../internal/ui/phone/web/js/typing.js';

const PAD = '\u200b'.repeat(8);
const settled = async () => { for (let i = 0; i < 3; i++) await new Promise((r) => setTimeout(r, 0)); };

// field: a field with a keyboard. text is what Android has got.
function field({ answer = async () => {} } = {}) {
  const f = { raw: '', text: '', asked: [], errors: [], waits: [], commits: 0, overs: 0, to: 0, box: makeOutbox({ later: (g) => g() }) };
  f.keys = makeTyping({
    value: () => f.raw, put: (v) => { f.raw = v; },
    box: f.box,
    sender: () => { const { to } = f; return { to, over: async () => { f.overs++; }, send: (ops) => {
      f.asked.push(structuredClone(ops));
      f.last = to;
      return answer(ops).then(() => {
        for (const { text, back, key, times } of ops) {
          if (text) f.text += text;
          else if (back) f.text = f.text.slice(0, Math.max(0, f.text.length - back));
          else if (key === 'backspace') f.text = [...f.text].slice(0, Math.max(0, [...f.text].length - times)).join('');
          else f.text += `<${key}${times > 1 ? times : ''}>`;
        }
      });
    } }; },
    failed: (e) => f.errors.push(e.message), lost: () => f.errors.push('lost'),
    commit: () => { f.commits++; }, wait: (g) => f.waits.push(g),
  });
  f.type = (s) => { f.raw += s; f.keys.input(); };
  f.back = (n = 1) => { f.raw = [...f.raw].slice(0, -n).join(''); f.keys.input(); };
  f.keys.begin();
  return f;
}

test('both pages have the same file', () => {
  const read = (p) => readFileSync(new URL(`../internal/ui/${p}/js/typing.js`, import.meta.url), 'utf8');
  assert.equal(read('web'), read('phone/web'));
});

test('letters go as they are typed; what is typed while a request is on its way goes together', async () => {
  const f = field();
  for (const c of 'hello') f.type(c);
  await settled();
  assert.deepEqual(f.asked, [[{ text: 'h' }], [{ text: 'ello' }]]);
  assert.equal(f.text, 'hello');
});

test('backspace: in what was typed, and beyond it, also when it is held', async () => {
  const f = field();
  f.type('ab');
  await settled();
  for (let i = 0; i < 12; i++) f.back();
  await settled();
  assert.deepEqual(f.asked.slice(1).flat().reduce((n, o) => n + o.times, 0), 12);
  assert.equal(f.raw, PAD, 'there is always something left to take away');
  f.raw = ''; // the keyboard takes a whole word: beyond what was typed that is one press
  f.keys.input();
  await settled();
  assert.deepEqual(f.asked.at(-1), [{ key: 'backspace', times: 1 }]);
});

test('an emoji is one backspace, a letter with its accent two', async () => {
  const f = field();
  f.type('👨‍👩‍👧');
  f.type('e\u0301');
  await settled();
  f.raw = PAD;
  f.keys.input();
  await settled();
  assert.deepEqual(f.asked.at(-1), [{ key: 'backspace', times: 3 }]);
});

test('the keyboard corrects a word: only what differs is taken back', async () => {
  const f = field();
  f.type('I saw teh');
  await settled();
  f.raw = PAD + 'I saw the ';
  f.keys.input();
  await settled();
  assert.deepEqual(f.asked.at(-1), [{ back: 2 }, { text: 'he ' }]);
  assert.equal(f.text, 'I saw the ');
});

test('an emoji that is replaced is taken back whole', async () => {
  const f = field();
  f.type('ok 👨‍👩‍👧');
  await settled();
  f.raw = PAD + 'ok 👍';
  f.keys.input();
  await settled();
  assert.deepEqual([f.asked.at(-1), f.text], [[{ back: 8 }, { text: '👍' }], 'ok 👍']);
});

test('a word that is composed goes when it is chosen', async () => {
  const f = field();
  f.type('a');
  f.keys.start();
  for (const s of ['n', 'ni', "ni'hao"]) { f.raw = PAD + 'a' + s; f.keys.input(); }
  assert.equal(f.keys.mine({ isComposing: true, keyCode: 229 }), false);
  f.keys.key('left');
  f.raw = PAD + 'a你好';
  f.keys.input();
  f.keys.end();
  f.keys.input(); // some browsers say it once more
  await settled();
  assert.equal(f.text, 'a你好');
  assert.equal(f.keys.mine({ isComposing: false, keyCode: 13 }), true);
});

test('a keyboard that composes the word before the cursor: what it takes away goes at once', async () => {
  const f = field();
  f.type('hello');
  await settled();
  f.keys.start();
  f.raw = PAD + 'hel';
  f.keys.input();
  await settled();
  assert.equal(f.text, 'hel');
  f.raw = PAD + 'help';
  f.keys.input();
  await settled();
  assert.equal(f.text, 'hel');
  f.keys.end();
  await settled();
  assert.equal(f.text, 'help');
});

test('Enter: after the text, and after the word it finishes', async () => {
  const f = field();
  f.type('one');
  f.keys.submit();
  await settled();
  assert.deepEqual([f.text, f.raw], ['one<enter>', PAD]);
  f.keys.start();
  f.raw = PAD + 'er';
  f.keys.submit();
  assert.equal(f.commits, 1);
  f.raw = PAD + '二';
  f.keys.end();
  for (const g of f.waits) g();
  await settled();
  assert.equal(f.text, 'one<enter>二<enter>');
  f.keys.start(); // it never says that the word is finished
  f.raw = PAD + 'three';
  f.keys.submit();
  f.waits.at(-1)();
  await settled();
  assert.equal(f.text, 'one<enter>二<enter>three<enter>');
});

test('a new line that is typed is Enter; pasted lines stay text', async () => {
  const f = field();
  f.type('\n');
  await settled();
  assert.deepEqual(f.asked.at(-1), [{ key: 'enter', times: 1 }]);
  f.type('a\r\nb\x1b');
  await settled();
  assert.deepEqual([f.asked.at(-1), f.raw], [[{ text: 'a\nb' }], PAD]);
});

test('a long text goes in pieces the server takes, in their order', async () => {
  const f = field();
  const text = '字'.repeat(4500);
  f.type(text);
  for (let i = 0; i < 6; i++) await settled();
  assert.equal(f.text, text);
  for (const ops of f.asked) assert.ok(ops.reduce((n, o) => n + [...o.text].length, 0) <= 2000);
  assert.ok(f.raw.length < 200, 'the field does not grow');
});

test('keys: after what was typed before them, and nothing is corrected across them', async () => {
  const f = field();
  f.type('ab');
  f.keys.key('left');
  f.keys.key('left');
  f.back();
  await settled();
  await settled();
  assert.deepEqual(f.asked.flat(), [{ text: 'ab' }, { key: 'left', times: 2 }, { key: 'backspace', times: 1 }]);
});

test('a tap waits for what was typed before it, and what is typed for another instance goes there', async () => {
  const calls = [];
  const f = field({ answer: () => new Promise((r) => calls.push(r)) });
  const order = [];
  f.type('a');
  f.type('b');
  f.box.add({ kind: 'do', run: async () => { order.push(['tap', f.text]); } });
  f.type('c');
  f.keys.done();
  f.to = 1;
  f.keys.begin();
  f.type('d');
  const to = [];
  for (let i = 0; i < 4; i++) { await settled(); to.push([f.last, f.asked.at(-1)[0].text]); calls.shift()?.(); }
  await settled();
  assert.deepEqual([order, to], [[['tap', 'ab']], [[0, 'a'], [0, 'b'], [0, 'c'], [1, 'd']]]);
  assert.equal(f.overs, 1, 'the first one is told that it is over');
});

test('what fails is not sent again, nor what waited behind it', async () => {
  let fail = true;
  const f = field({ answer: async () => { if (fail) throw new Error('no_field'); } });
  f.type('a');
  f.type('b');
  await settled();
  await settled();
  assert.deepEqual([f.asked.length, f.errors, f.raw], [1, ['no_field'], PAD]);
  fail = false;
  f.type('c');
  await settled();
  assert.equal(f.text, 'c');
});

test('the end: the last word goes first, and it is said once', async () => {
  const f = field();
  f.keys.done();
  await settled();
  assert.deepEqual([f.overs, f.raw], [0, ''], 'nothing was typed');
  f.keys.begin();
  f.keys.start();
  f.raw = PAD + 'last';
  f.keys.done();
  assert.equal(f.overs, 0);
  await settled();
  assert.deepEqual([f.text, f.overs], ['last', 1]);
  f.keys.done();
  await settled();
  assert.equal(f.overs, 1);
});
