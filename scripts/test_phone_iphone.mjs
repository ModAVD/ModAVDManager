// node --test scripts/test_phone_iphone.mjs: the phone page on an iPhone: no full screen, so the page turns itself, and a
// keyboard that comes only when a field in sight gets the focus inside the tap itself.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import { $, home, open, pass, press, resize, root, sheet, start, turn } from './phone_stub.mjs';

await start({ userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X)', standalone: false });

const mode = () => $('.m-rotor').dataset.mode;
const typing = () => $('.m-rotor').hasAttribute('data-typing');
const focused = () => document.activeElement === $('.m-type input');

// Safari: the field is in sight (css/phone.css shows .m-type in these two only), nothing around it is inert, and it is asked
// for while the tap is being dealt with
let tapping = false;
sheet.canFocus = (el) => {
  if (el !== $('.m-type input')) return true;
  for (let n = el; n; n = n.parentNode) if (n.inert || n.hidden) return false;
  return tapping && ['port', 'keys'].includes(mode());
};
const tap = (q) => { tapping = true; try { press(q); } finally { tapping = false; } };

const FULL = { grip: { width: 390, height: 760, page: 760 }, side: { width: 390, height: 844, page: 844 }, under: { width: 768, height: 1024, page: 1024 } };
const KEY = { grip: '.m-fly [data-a="keyboard"]', side: '.m-lb [data-a="keyboard"]', under: '.m-lb [data-a="keyboard"]' };

const GUIDE = 'modavd.phone.guide'; // kept when it has been told about the Home Screen
beforeEach(async () => { localStorage.setItem(GUIDE, '1'); await home(); });
async function full(name) {
  resize(FULL[name]);
  await open();
  tap('.m-tools [data-a="full"]');
  assert.equal(mode(), name);
}

for (const name of Object.keys(FULL)) {
  test(`full screen, ${name}: the keyboard is with the other buttons, and after it the page is as it was`, async () => {
    await full(name);
    if (name === 'grip') tap('.m-hand');
    tap(KEY[name]);
    assert.deepEqual([focused(), typing(), mode()], [true, true, 'port']);
    await pass(250);
    resize({ height: sheet.height - 390 }); // less high than wide: the phone has not been turned for that
    await pass(1000);
    assert.deepEqual([focused(), typing(), mode()], [true, true, 'port']);
    tap('.m-dn'); // the field loses the focus at once, the keyboard is still there for a moment
    await pass(200);
    assert.deepEqual([typing(), mode() !== 'port'], [false, true]);
    resize(FULL[name]);
    await pass(1000);
    assert.deepEqual([typing(), mode(), $('.m-fly').hasAttribute('data-on')], [false, name, false]);
  });
}

test('the size that is told late, about the keyboard before, does not put the new one away', async () => {
  await full('side');
  tap(KEY.side);
  resize({ height: 440 });
  await pass(500);
  tap('.m-dn');
  await pass(100);
  tap(KEY.side);
  resize({ height: 844 }); // the first one has gone
  await pass(1000);
  assert.deepEqual([focused(), typing()], [true, true]);
  resize({ height: 440 });
  await pass(1000);
  assert.deepEqual([focused(), typing()], [true, true]);
});

test('the browser gives no focus: the field is there to be tapped, and the page can still be left', async () => {
  await full('side');
  press(KEY.side); // not inside a tap
  assert.deepEqual([focused(), typing(), mode()], [false, true, 'port']);
  tapping = true;
  $('.m-type input').focus();
  tapping = false;
  assert.equal(focused(), true);
  tap('.m-dn');
  await pass(200);
  press(KEY.side);
  tap('.m-dn');
  await pass(200);
  assert.deepEqual([typing(), mode()], [false, 'side']);
});

test('the phone is turned while the keyboard is up: afterwards the picture is not turned as well', async () => {
  await full('side');
  tap(KEY.side);
  resize({ height: 440 });
  resize({ width: 844, height: 180, page: 390 });
  assert.equal(focused(), true, 'and it stays up');
  tap('.m-dn');
  await pass(200);
  resize({ height: 390 });
  await pass(500);
  assert.equal(mode(), 'side');
  assert.equal(root.querySelector('.m-rotor').style.transform, '');
});

test('the phone is laid on its side: how to get full screen is told once, and not while typing', async () => {
  localStorage.removeItem(GUIDE);
  const told = () => !root.querySelector('.m-guide').hidden;
  await turn(true);
  await turn(false);
  await open();
  assert.equal(told(), false);
  tapping = true; $('.m-type input').focus(); tapping = false;
  await turn(true);
  assert.deepEqual([typing(), told()], [true, false]);
  tap('.m-dn');
  await pass(200);
  await turn(false);
  await turn(true);
  assert.equal(told(), true);
  root.querySelector('.m-guide [data-a="got"]').fire('click');
  assert.deepEqual([told(), mode()], [false, 'side']);
  await turn(false);
  await turn(true);
  assert.equal(told(), false);
});
