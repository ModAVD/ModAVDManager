// node --test scripts/test_phone_ui.mjs: the phone page as a whole (internal/ui/phone/web/js/app.js) in an Android browser,
// on the page, the computer and the clock of phone_stub.mjs.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import { $, LIST, home, kind, no, open, pass, pc, press, resize, say, settled, start, view, win, words } from './phone_stub.mjs';

const T = await start();
const shown = () => $('.m-cells + p') || $('.m-ask').lastChild;
async function type(code) { const i = $('.m-cells input'); i.value = code; i.fire('input'); await settled(); }
beforeEach(home);
async function removed() { pc.paired = false; say('bye', { why: 'removed' }); await settled(); assert.equal(view(), 'pair'); pc.asked = []; }

test('removed and put back on the computer: the phone finds out by itself, and asks for nothing', async () => {
  await removed();
  assert.equal($('.m-gone').textContent, T.pair.gone);
  await pass(5000);
  assert.equal(view(), 'pair');
  pc.paired = true;
  await pass(8000);
  assert.equal(view(), 'home');
  assert.equal(pc.count('/r/hello'), 0);
  assert.equal(pc.events.length, 1);
});

test('removed for good: it looks a few times and then not any more', async () => {
  await removed();
  await pass(120000);
  assert.deepEqual([view(), pc.count('/r/state'), pc.count('/r/hello')], ['pair', 3, 0]);
});

test('put back later: found when the page comes to the front, when the network is back, and when the field is touched', async () => {
  for (const wake of [() => document.hear({ type: 'visibilitychange' }), () => win.hear({ type: 'online' }), () => win.hear({ type: 'pageshow', persisted: true }), () => $('.m-cells input').focus()]) {
    await removed();
    await pass(30000);
    pc.paired = true;
    wake();
    await pass(100);
    assert.equal(view(), 'home', String(wake));
    assert.equal(pc.count('/r/hello'), 0);
  }
  await removed();
  $('.m-cells input').focus();
  await pass(100);
  assert.deepEqual([view(), pc.count('/r/hello')], ['pair', 1], 'not put back: now it asks');
  $('.m-cells input').blur();
});

test('a code that is out of time is called that, also when the computer has forgotten it', async () => {
  await removed();
  $('.m-cells input').focus();
  await pass(100);
  pc.answer.pair = no(403, 'pair_closed');
  await type('482716');
  await pass(100);
  assert.equal(shown().textContent, T.pair.expired);
  assert.equal(pc.count('/r/hello'), 2, 'and there is a new one');
  // the computer takes no request now, so there is no new code to be read
  pc.answer.hello = no(429, 'slow_down');
  await type('4827161');
  await type('482716');
  await pass(100);
  assert.equal(shown().textContent, T.pair.closed);
  $('.m-cells input').blur();
});

test('the computer cannot read the picture: it says that, and not that the network is at fault', async () => {
  pc.answer.screen = no(500, 'internal');
  press('[data-a="show"]');
  await pass(4000);
  assert.deepEqual([kind(), ...words()], ['blind', T.link.blind, T.link.blindNote, T.act.relink]);
  await pass(40000);
  assert.equal(kind(), 'blind');
  assert.equal($('.m-link').textContent, T.link.ok);
  press('[data-a="relink"]');
  assert.equal(kind(), 'retry', 'the button does something');
  await pass(5000);
  assert.equal(kind(), 'blind');
  delete pc.answer.screen;
  await pass(12000);
  assert.equal(kind(), '', 'and it comes back by itself');
});

test('the picture stops in the middle; the line breaks; phone access is turned off: three different things', async () => {
  await open();
  pc.answer.screen = no(500, 'internal');
  pc.streams[0].end('lost');
  await pass(3000);
  assert.equal(kind(), 'blind');
  delete pc.answer.screen;
  await pass(12000);
  assert.equal(kind(), '');
  say('bye', { why: 'off' });
  await settled();
  assert.deepEqual([kind(), words()[0]], ['lost', T.link.lost]);
});

test('another phone looks: one that can control takes its place, one that can only view asks again', async () => {
  await open();
  pc.answer.screen = no(409, 'taken');
  pc.streams[0].end('taken');
  await settled();
  assert.deepEqual([kind(), ...words()], ['taken', T.link.taken, T.act.take]);
  delete pc.answer.screen;
  pc.asked = [];
  press('.m-state [data-a="take"]');
  await pass(100);
  assert.deepEqual([kind(), pc.asked.filter((x) => x.includes('/screen')).every((x) => x.endsWith('&take=1'))], ['', true]);

  pc.control = false;
  say('state', { ...LIST, device: { name: 'Pixel', control: false } });
  pc.answer.screen = no(409, 'taken');
  pc.streams.at(-1).end('taken');
  await settled();
  assert.deepEqual([kind(), ...words()], ['taken', T.link.taken, T.act.relink]);
  pc.asked = [];
  press('.m-state [data-a="take"]');
  await pass(100);
  assert.equal(kind(), 'taken', 'it is still there');
  delete pc.answer.screen;
  press('.m-state [data-a="take"]');
  await pass(100);
  assert.equal(kind(), '');
  assert.ok(pc.asked.filter((x) => x.includes('/screen')).length === 2 && !pc.asked.some((x) => x.includes('take=1')), 'and nobody is put out');
});

test('opened too often: it waits a moment and says nothing; too many phones is another thing', async () => {
  await open();
  for (let i = 0; i < 3; i++) { // more than once, for two breaks of the line would make the picture worse
    pc.answer.screen = no(409, 'taken');
    pc.streams.at(-1).end('taken');
    await settled();
    pc.asked = [];
    pc.answer.screen = () => { delete pc.answer.screen; return no(429, 'slow_down'); };
    press('.m-state [data-a="take"]');
    for (let t = 0; t < 2000; t += 100) { await pass(100); assert.equal(kind(), ''); }
    const opened = pc.asked.filter((x) => x.includes('/screen'));
    assert.equal(opened.length, 2);
    assert.ok(opened.every((x) => x.includes('edge=1280') && x.endsWith('&take=1')), 'the same as was asked for');
  }
  pc.answer.screen = no(429, 'too_many');
  pc.streams.at(-1).end('lost');
  await pass(1000);
  assert.deepEqual([kind(), ...words()], ['full', T.link.full, T.link.fullNote, T.act.relink]);
});

test('the keyboard is up and a finger comes: it goes when the finger is lifted, not before', async () => {
  await open();
  const input = $('.m-type input');
  input.focus();
  const finger = (kindOf, x) => $('.m-stage').fire(kindOf, { pointerId: 1, button: 0, buttons: 1, clientX: x, clientY: 160, timeStamp: x });
  finger('pointerdown', 100);
  await pass(200);
  assert.ok(document.activeElement === input);
  assert.ok($('.m-rotor').hasAttribute('data-typing'));
  finger('pointermove', 300);
  finger('pointerup', 300);
  await pass(200);
  assert.equal($('.m-rotor').hasAttribute('data-typing'), false);
  assert.equal(pc.count('/r/instances/0/input'), 1);
});

test('only the displayed layout accepts a touch, even on a half turn and delayed decode', async () => {
  await open();
  const screen = pc.streams.at(-1);
  const point = (type) => $('.m-stage').fire(type, { pointerId: 7, button: 0, buttons: 1, clientX: 100, clientY: 160, timeStamp: 10 });
  const tap = async () => { point('pointerdown'); point('pointerup'); await settled(); };
  await tap();
  assert.equal(pc.inputs[0].layout, 'test-screen');
  point('pointerdown');
  screen.size('turned');
  await settled();
  point('pointerup');
  await tap();
  assert.equal(pc.inputs.length, 1, 'neither an old drag nor a tap before the JPEG can leave');

  const decode = globalThis.createImageBitmap;
  const waiting = [];
  globalThis.createImageBitmap = () => new Promise((resolve) => waiting.push(resolve));
  try {
    screen.frame();
    await settled();
    screen.size('back');
    screen.frame();
    await settled();
    waiting.shift()({ width: 1280, height: 720 });
    await settled();
    await tap();
    assert.equal(pc.inputs.length, 1, 'a late decode did not restore an obsolete mapping');
    waiting.shift()({ width: 1280, height: 720 });
    await settled();
    await tap();
    assert.deepEqual(pc.inputs.map((input) => input.layout), ['test-screen', 'back']);
  } finally {
    globalThis.createImageBitmap = decode;
  }
  screen.size(''); // the watcher is still waiting for Android
  screen.frame();
  await settled();
  await tap();
  assert.equal(chip(), T.control.waitingRotation);
  assert.equal(pc.inputs.length, 2);
  screen.size(undefined); // connected to an old manager: view only
  screen.frame();
  await settled();
  await tap();
  assert.equal(chip(), T.control.oldScreen);
  assert.equal(pc.inputs.length, 2);
});

test('an instance that takes the fingers as they move gets them so; a screen that turns lifts them', async () => {
  await open();
  say('state', { ...LIST, instances: [{ ...LIST.instances[0], touch: true }, LIST.instances[1]] });
  await settled();
  const point = (type, id, x) => $('.m-stage').fire(type, { pointerId: id, button: 0, buttons: 1, clientX: x, clientY: 160, timeStamp: x });
  const said = () => pc.inputs.map((b) => [b.type, b.layout, ...b.fingers.map((f) => f.id)].join(' '));
  point('pointerdown', 1, 100);
  await pass(20);
  point('pointermove', 1, 200);
  await pass(20);
  point('pointerdown', 2, 300);
  await pass(20);
  assert.deepEqual(said(), ['touch test-screen 1', 'touch test-screen 1', 'touch test-screen 1 2']);
  assert.ok(pc.inputs[1].fingers[0].x > pc.inputs[0].fingers[0].x);
  pc.streams.at(-1).size('turned');
  await settled();
  await pass(20);
  point('pointermove', 1, 250);
  point('pointerup', 1, 250);
  await pass(20);
  assert.deepEqual(said().slice(3), ['touch test-screen']);
});
test('another instance is shown while a touch is on its way: that one fails late, and the finger on the new picture stays', async () => {
  await open();
  say('state', { ...LIST, instances: LIST.instances.map((x) => ({ ...LIST.instances[0], index: x.index, title: x.title, touch: true })) });
  await settled();
  const point = (type, id, x) => $('.m-stage').fire(type, { pointerId: id, button: 0, buttons: 1, clientX: x, clientY: 160, timeStamp: x });
  const calls = [];
  pc.hold = (path) => new Promise((ok, bad) => { calls.push({ to: /instances\/(\d+)/.exec(path)[1], ok, bad }); });
  point('pointerdown', 1, 100);
  await pass(20);
  const other = LIST.instances[1].index;
  press(`[data-a="go:${other}"]`);
  await settled();
  pc.streams.at(-1).size('other-screen');
  pc.streams.at(-1).frame();
  await settled();
  point('pointerdown', 2, 200);
  await pass(20);
  calls.shift().bad(new Error('late'));
  for (let i = 0; i < 6; i++) { await pass(20); calls.shift()?.ok(); }
  const last = pc.inputs.filter((b) => b.layout === 'other-screen');
  assert.deepEqual(last.map((b) => b.fingers.map((f) => f.id)), [[2]]);
  pc.hold = null;
  point('pointermove', 2, 250);
  await pass(20);
  assert.deepEqual(pc.inputs.at(-1).fingers.map((f) => f.id), [2], 'it still moves');
  point('pointerup', 2, 250);
  await pass(20);
  assert.deepEqual(pc.inputs.at(-1).fingers, []);
});
// ---- the keyboard

const mode = () => $('.m-rotor').dataset.mode;
const typing = () => $('.m-rotor').hasAttribute('data-typing');
const chip = () => $('.m-stage .m-chip').textContent;
const running = (more) => say('state', { ...LIST, instances: [{ ...LIST.instances[0], ...more }, LIST.instances[1]] });

test('an instance that takes no text: the keyboard is grey, and says why instead of coming up', async () => {
  for (const [code, text] of [['ime_window', T.control.window], ['ime_unavailable', T.control.ime]]) {
    await open();
    running({ no_text: code });
    await settled();
    for (const b of $('.m-rotor').querySelectorAll('button[data-a="keyboard"]')) assert.deepEqual([b.getAttribute('aria-disabled'), b.disabled], ['true', false]);
    assert.equal($('.m-type input').disabled, true);
    for (const q of ['.m-lb [data-a="keyboard"]', '.m-type']) {
      await pass(6000);
      press(q);
      assert.deepEqual([chip(), typing(), $('.m-stage .m-chip').hasAttribute('data-on')], [text, false, true], q);
    }
    running({});
    await settled();
    assert.equal($('.m-type input').disabled, false);
    assert.equal($('.m-lb [data-a="keyboard"]').getAttribute('aria-disabled'), null);
    await home();
  }
});

test('a window is opened on the computer while the user types: the keyboard goes, and it says why', async () => {
  await open();
  press('.m-lb [data-a="keyboard"]');
  assert.equal(typing(), true);
  const input = $('.m-type input');
  running({ no_text: 'ime_window' });
  await pass(200);
  assert.deepEqual([typing(), input.value, input.disabled, chip()], [false, '', true, T.control.window]);
});

test('typing: each letter, backspace and Enter goes at once; put away, the computer gets the keyboard back', async () => {
  await open();
  press('.m-lb [data-a="keyboard"]');
  const input = $('.m-type input');
  const steps = () => pc.inputs.map((b) => b.ops || b.type);
  const change = async (text) => { input.value = text; input.fire('input', {}); await pass(200); };
  const empty = input.value;
  assert.match(empty, /^\u200b+$/, 'there is something for a backspace to take away');
  await change(empty + 'h');
  await change(empty + 'hi');
  await change(empty + 'h');
  await change(empty);
  await change(empty.slice(1));
  assert.equal(input.value, empty);
  input.fire('keydown', { key: 'Enter', keyCode: 13 });
  await pass(200);
  const back = [{ key: 'backspace', times: 1 }];
  assert.deepEqual(steps(), [[{ text: 'h' }], [{ text: 'i' }], back, back, back, [{ key: 'enter', times: 1 }]]);
  press('.m-dn');
  await pass(200);
  assert.deepEqual([steps().at(-1), input.value], ['typing_end', '']);
});
test('Android\'s back puts the keyboard away and leaves the focus: the page comes back to what it was', async () => {
  await open();
  press('.m-tools [data-a="turn"]');
  assert.equal(mode(), 'side');
  press('.m-lb [data-a="keyboard"]');
  resize({ height: 510 });
  assert.deepEqual([mode(), typing()], ['port', true]);
  resize({ height: 844 });
  await pass(1000);
  assert.deepEqual([mode(), typing()], ['side', false]);
});

test('the phone is held sideways: the keyboard is one tap away, and the buttons are back after it', async () => {
  resize({ width: 844, height: 390, page: 390 });
  await open();
  assert.equal(mode(), 'side');
  press('.m-lb [data-a="keyboard"]');
  resize({ height: 200 });
  assert.equal(mode(), 'keys');
  press('.m-dn');
  await pass(200);
  resize({ height: 390 });
  await pass(1000);
  assert.deepEqual([mode(), typing()], ['side', false]);
});

// ---- through the remote access module
const far = { number: '47', ticket: 'only-for-this-phone', wait_s: 120 };
const outside = () => [...$('.m-check').childNodes].filter((x) => !x.hidden).map((x) => x.textContent);
async function scan(secret) { location.hash = '#p=' + secret; win.hear({ type: 'hashchange' }); location.hash = ''; await settled(); }

test('from another network: only the QR code gets in, and the page says so at once', async () => {
  await removed();
  pc.answer.hello = no(403, 'scan');
  $('.m-cells input').focus();
  await pass(100);
  assert.deepEqual([$('.m-check').hidden, $('.m-cells').parentNode?.hidden, outside()], [false, true, [T.pair.scan, T.pair.where]]);
  pc.answer.pair = no(403, 'pair_over');
  await scan('an-old-secret');
  await pass(100);
  assert.deepEqual(outside(), [T.pair.old]);
});

test('scanned from another network: the number to compare until the computer has decided', async () => {
  for (const [end, want] of [[no(403, 'refused'), T.pair.denied], [no(403, 'pair_over'), T.pair.late], [no(403, 'pair_full'), T.pair.full]]) {
    await removed();
    pc.answer.pair = [202, { confirm: far }];
    await scan('a-new-secret-1');
    assert.deepEqual(outside(), ['47', T.pair.check, T.pair.checkNote]);
    await pass(5000);
    assert.deepEqual([outside()[0], pc.count('/r/pair')], ['47', 4]);
    pc.answer.pair = end;
    await pass(2000);
    assert.deepEqual([outside(), pc.count('/r/hello')], [[want], 0]);
    const n = pc.count('/r/pair');
    await pass(10000);
    assert.equal(pc.count('/r/pair'), n, 'it asks no more');
    pc.paired = true;
    win.hear({ type: 'online' });
    await pass(100);
  }
});

test('allowed on the computer: it is in, can only view, and is told that this stays so', async () => {
  await removed();
  pc.answer.pair = [202, { confirm: far }];
  await scan('a-new-secret-2');
  await pass(2000);
  pc.answer.pair = [200, { device: { name: 'Pixel', control: false, via: 'public' } }];
  pc.paired = true;
  pc.answer.state = [200, { ...LIST, device: { name: 'Pixel', control: false, via: 'public' } }];
  await pass(3000);
  assert.equal(view(), 'home');
  await open();
  assert.ok($('.m-ro').textContent.includes(T.control.viewOnlyFar));
});