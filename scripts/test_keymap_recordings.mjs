import assert from 'node:assert/strict';
import test from 'node:test';
import { click, fire, settle, T } from './pane_stub.mjs';

const { editTimeline, addRecordings, openRecordings } = await import('../internal/ui/web/js/keymap-recordings.js');
const { isWheel, keyEar, macroTrigger, usesWheelAim } = await import('../internal/ui/web/js/keymap-bindings.js');

const events = [
  { op: 'touchDown', slot: 0, atMs: 20, point: [0, 0] },
  { op: 'touchDown', slot: 1, atMs: 30, point: [1, 0] },
  { op: 'touchMove', slot: 0, atMs: 35, point: [0, 1] },
  { op: 'touchUp', slot: 1, atMs: 40, point: [1, 0] },
  { op: 'touchUp', slot: 0, atMs: 50, point: [0, 1] },
  { op: 'systemKey', key: 'HOME', atMs: 80 },
];

test('editing a multi-touch timeline preserves complete independent gestures', () => {
  assert.deepEqual(editTimeline(events, 0, 'remove'), [events[1], events[3], events[5]]);
  assert.deepEqual(editTimeline(events, 4, 'remove'), [events[1], events[3], events[5]]);
  assert.equal(editTimeline(events, 2, 'remove').length, 5);
  assert.throws(() => editTimeline(events, 1, 'before'));
  assert.throws(() => editTimeline(events, 3, 'after'));
  assert.equal(editTimeline(events, 5, 'before')[0].atMs, 0);
  assert.equal(editTimeline(events, 4, 'after').length, 5);
  assert.deepEqual(editTimeline(events, 2, 'point', [.2, .4])[2].point, [.2, .4]);
  assert.deepEqual(events[2].point, [0, 1]);
  assert.deepEqual(editTimeline(events, 1, 'delay', 0).map(e => e.atMs), [20, 20, 25, 30, 40, 70]);
  assert.throws(() => editTimeline(events, 0, 'delay', 3600000));
  assert.equal(editTimeline(events, 0, 'append', events)[6].atMs, 100);
  assert.equal(events[0].atMs, 20);
});

test('recording import allocates fresh names and identifiers without replacing existing recordings', () => {
  const source = [{ id: 'a', name: 'Demo', events }];
  const list = addRecordings(source, source);
  assert.equal(list[1].name, 'Demo 2');
  assert.notEqual(list[1].id, 'a');
  assert.equal(source.length, 1);
  assert.throws(() => addRecordings(Array(128).fill(source[0]), source));
});

test('wheel capture only consumes vertical input while listening and supports modifiers', () => {
  const el = { focus() {} };
  const keys = [];
  const ear = keyEar(el, { on() {}, done: k => keys.push(k) });
  const event = { deltaY: -1, preventDefault() {}, stopPropagation() {}, getModifierState: k => k === 'Shift' };
  el.onwheel(event);
  ear.toggle();
  el.onwheel({ ...event, deltaY: 0 });
  el.onwheel(event);
  el.onwheel(event);
  assert.deepEqual(keys, [{ code: 'MouseWheelUp', modifiers: ['Shift'] }]);
  assert.ok(isWheel('MouseWheelDown'));
  assert.ok(usesWheelAim({ bindings: [{ action: { type: 'aim' } }] }));
  assert.ok(usesWheelAim({ bindings: [{ trigger: { code: 'MouseWheelUp' } }] }));
  for (const mode of ['holdLoop', 'pressRelease']) assert.equal(macroTrigger({ mode }, 'MouseWheelDown', []), null);
  assert.equal(macroTrigger({ mode: 'once' }, 'MouseWheelDown', []).device, 'mouse');
});

test('field commits keep click targets and copy the latest draft to the chosen instance', async t => {
  const { api } = await import('../internal/ui/web/js/api.js');
  const viewport = { width: 1280, height: 720, rotation: 0, displayId: 0 };
  const playback = { speed: 1, loopMode: 'count', loopCount: 1, loopIntervalMs: 50 };
  const recordings = ['a', 'b', 'c'].map(id => ({ id, name: id, viewport, playback, events }));
  t.mock.method(api, 'get', async () => ({ revision: 3, recordings }));
  const put = t.mock.method(api, 'put', async () => ({}));
  await openRecordings(0, [[1, 'One'], [2, 'Two']]);
  const dialog = document.body.querySelector('dialog');
  t.after(() => dialog.remove());
  const field = label => dialog.querySelectorAll('select').find(el => el.getAttribute('aria-label') === label);
  for (const [label, value] of [[T.recordings.target, '2'], [T.recordings.source, 'c']]) {
    field(label).value = value;
    field(label).onchange();
  }
  // Pointer down precedes the change event. Keep the original targets for
  // the click and the next Tab, just as the browser does.
  const copy = dialog.querySelectorAll('button').find(el => el.textContent === T.recordings.copyTo);
  const exp = dialog.querySelectorAll('button').find(el => el.textContent === T.keymap.exp);
  const number = label => dialog.querySelectorAll('input').find(el => el.getAttribute('aria-label') === label);
  const name = dialog.querySelector('.macro-heading').querySelector('input');
  const delay = number(T.recordings.delay), x = number('X'), y = number('Y');
  const speed = number(T.recordings.speed), gap = number(T.recordings.gap);
  const edit = (el, value) => {
    el.focus();
    el.value = value;
    el.valueAsNumber = Number(value);
    el.reportValidity = () => true;
    fire(el, 'input');
    fire(copy, 'pointerdown');
    fire(el, 'change');
    el.onchange();
    for (const target of [el, copy, exp, delay, x, y, speed, gap]) assert.ok(target.isConnected);
  };
  edit(name, 'Edited');
  edit(speed, 2);
  edit(gap, 200);
  edit(x, 0.34);
  edit(y, 0.52);
  edit(delay, 50);
  assert.equal(field(T.recordings.target).value, '2');
  assert.equal(field(T.recordings.source).value, 'c');
  assert.equal(field(T.recordings.title).children[0].textContent, 'Edited');
  assert.equal(dialog.querySelectorAll('tr')[2].children[1].textContent, '60');
  await click(copy);
  assert.equal(put.mock.calls.length, 1);
  const [url, body] = put.mock.calls[0].arguments;
  assert.equal(url, '/api/instances/2/keymap/recordings?revision=3');
  const copied = body.recordings.at(-1);
  assert.equal(copied.name, 'Edited');
  assert.equal(copied.events[1].atMs, 60);
  assert.deepEqual(copied.events[0].point, [.34, .52]);
  assert.deepEqual(copied.playback, { ...playback, speed: 2, loopIntervalMs: 200 });
  assert.equal(recordings[0].name, 'a');
  assert.equal(events[1].atMs, 30);
  const mode = field(T.recordings.mode);
  mode.value = 'duration';
  mode.onchange();
  assert.equal(dialog.querySelector('[role="status"]').textContent, T.recordings.changed);
});

for (const field of ['name', 'delay']) {
  test('Escape asks before discarding the focused recording ' + field, async t => {
    const { api } = await import('../internal/ui/web/js/api.js');
    const rec = { id: 'a', name: 'Demo', events, viewport: { width: 1280, height: 720 },
      playback: { speed: 1, loopMode: 'count', loopCount: 1, loopIntervalMs: 50 } };
    t.mock.method(api, 'get', async () => ({ revision: 1, recordings: [rec] }));
    const put = t.mock.method(api, 'put', async () => ({}));
    await openRecordings(0, []);
    const dialog = document.body.querySelector('dialog');
    const input = field === 'name' ? dialog.querySelector('.macro-heading').querySelector('input')
      : dialog.querySelectorAll('input').find(el => el.getAttribute('aria-label') === T.recordings.delay);
    const escape = async () => { fire(input, 'keydown', { key: 'Escape' }); await settle(); };
    input.focus();
    input.reportValidity = () => input.value !== '';
    input.value = '';
    input.valueAsNumber = NaN;
    fire(input, 'input');
    await escape();
    assert.ok(dialog.open);
    assert.equal(input.value, '');
    input.value = field === 'name' ? 'Renamed' : '100';
    input.valueAsNumber = Number(input.value);
    fire(input, 'input');
    await escape();
    const prompt = document.body.querySelectorAll('dialog').find(d => d.open && d !== dialog);
    assert.ok(prompt?.textContent.includes(T.recordings.confirmDiscard));
    await click(prompt.querySelector('.btn-ghost'));
    assert.ok(dialog.open);
    assert.equal(input.value, field === 'name' ? 'Renamed' : '100');
    input.value = field === 'name' ? rec.name : String(events[0].atMs);
    input.valueAsNumber = Number(input.value);
    fire(input, 'input');
    await escape();
    assert.ok(!dialog.open);
    assert.equal(put.mock.calls.length, 0);
  });
}
