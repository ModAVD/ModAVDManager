// node --test scripts/test_phone_full.mjs: full screen on an Android phone, asked for and by itself when the phone is laid on
// its side, together with the keyboard.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import { $, full, home, inside, open, pass, press, resize, start, turn, view } from './phone_stub.mjs';

document.fullscreenEnabled = true;
const T = await start();
beforeEach(home);

const mode = () => $('.m-rotor').dataset.mode;
const typing = () => $('.m-rotor').hasAttribute('data-typing');
const on = () => !!full.el;
const tap = async (q) => { inside(() => press(q)); await pass(100); };
const lift = async () => {
  const at = { pointerId: 1, button: 0, buttons: 1, clientX: 400, clientY: 160, timeStamp: 0 };
  $('.m-stage').fire('pointerdown', at);
  inside(() => $('.m-stage').fire('pointerup', at));
  await pass(200);
};

test('the phone is laid on its side: full screen; stood up again: as before', async () => {
  await open();
  assert.equal(on(), false);
  await turn(true);
  assert.deepEqual([on(), mode(), $('[data-a="full"]').textContent], [true, 'side', T.act.fullOff]);
  await turn(false);
  assert.deepEqual([on(), mode(), $('[data-a="full"]').textContent], [false, 'port', T.act.full]);
});

test('an instance is opened while the phone lies: full screen at once, and not on the list', async () => {
  await turn(true);
  assert.equal(full.asked, 0);
  await tap('[data-a="show"]');
  assert.equal(on(), true);
  await tap('.m-lb [data-a="exit"]');
  assert.deepEqual([view(), on()], ['home', false]);
  await tap('[data-a="show"]');
  assert.equal(on(), true, 'leaving the instance is not leaving full screen');
});

test('it was not possible at once: the next finger that is lifted brings it', async () => {
  await turn(true);
  await open(); // not inside a tap
  assert.deepEqual([full.asked, on()], [1, false]);
  await lift();
  assert.equal(on(), true);
  await lift();
  assert.equal(full.asked, 2, 'and then nothing is asked any more');
});

test('the user leaves it while the phone lies: not again before the phone has stood upright', async () => {
  for (const leave of [() => tap('[data-a="full"]'), async () => { await document.exitFullscreen(); await pass(100); }]) {
    await open();
    await turn(true);
    assert.equal(on(), true);
    await leave();
    assert.equal(on(), false);
    await lift();
    await tap('.m-lb [data-a="exit"]');
    await tap('[data-a="show"]');
    assert.equal(on(), false);
    await turn(false);
    await turn(true);
    assert.equal(on(), true);
    await turn(false);
    await home();
  }
});

test('full screen that was asked for stays when the phone is stood up', async () => {
  screen.orientation.lock = async () => {};
  await open();
  await tap('.m-tools [data-a="full"]');
  assert.equal(on(), true);
  await turn(true);
  await turn(false);
  assert.equal(on(), true);
  await tap('[data-a="full"]');
  assert.equal(on(), false);
});

test('the keyboard: nothing changes while it is up, and full screen is there again after it', async () => {
  await open();
  await turn(true);
  await tap('.m-lb [data-a="keyboard"]');
  resize({ height: 170 });
  assert.deepEqual([on(), mode(), typing()], [true, 'keys', true]);
  await tap('.m-dn');
  resize({ height: 390 });
  await pass(1000);
  assert.deepEqual([on(), mode(), typing()], [true, 'side', false]);

  await tap('.m-lb [data-a="keyboard"]');
  await turn(false);
  assert.deepEqual([on(), typing()], [true, true], 'stood up while typing: it waits');
  await tap('.m-dn');
  await pass(200);
  assert.deepEqual([on(), mode(), typing()], [false, 'port', false]);

  $('.m-type input').focus();
  await turn(true);
  assert.deepEqual([on(), typing()], [false, true], 'laid down while typing: neither');
  await tap('.m-dn');
  await lift();
  assert.deepEqual([on(), mode()], [true, 'side']);
});

test('a tablet and a computer lie all the time: only when asked', async () => {
  const { width, height } = screen;
  const was = matchMedia;
  try {
    Object.assign(screen, { width: 1280, height: 800 });
    await turn(true);
    await tap('[data-a="show"]');
    await lift();
    assert.equal(full.asked, 0);
    Object.assign(screen, { width, height });
    globalThis.matchMedia = () => ({ matches: false });
    await lift();
    assert.equal(full.asked, 0);
  } finally { Object.assign(screen, { width, height }); globalThis.matchMedia = was; }
});
