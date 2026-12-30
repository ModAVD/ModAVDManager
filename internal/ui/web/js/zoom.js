// 查看画面: one instance is made large where the cards are, and the others become small pictures beside it that change places
// with it. It is the same card in another size (F, the others T): where they lie comes from grid.js (focusLayout), what is
// on them from cards.js. Here is what only the large one has (its live picture and the row of icons), and the way in and
// out. It is not saved: how the user has his cards stays as it was, with the place the desk was scrolled to.

import { T } from './copy.js';
import { h, icon, btn, attr } from './dom.js';
import { S, instance, update } from './store.js';
import { canShowWindow } from './enginecaps.js';
import { livePicture } from './live.js';
import { previewFPS, previewFPSChoices, choosePreviewFPS } from './pagestate.js';
import { toast } from './ui.js';
import { makeOutbox, CANCELED } from './outbox.js';
import { makeTyping } from './typing.js';
import { makeFingers } from './fingers.js';
import * as A from './actions.js';

// The cards are moving to other places: for this long a click is the second one of a double click, meant for what was there.
const QUIET_MS = 400;
const SAY_MS = 5000; // the same reason why nothing can be typed is not said again before
const KEYS = { ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down', Home: 'line_start', End: 'line_end', Delete: 'delete' };

let host = null;
let at = null; // the number of the large one
let on = null; // what its card has besides: {c, live, keys, needs (the icons that need a picture), win, listeners}
let first = null; // the one that was made large first
let top = 0; // where the desk was scrolled to then
let quiet = 0;
let aim = false; // the focus goes to the large one as soon as it is there

export const zoomed = () => at;

// initZoom({grid, card(i), cards(), render(), changed(c)}): render lays the cards out again; changed, the picture of the
// large one came, went or turned.
export function initZoom(h0) {
  host = h0;
  const { grid } = host;
  for (const type of ['mousedown', 'click']) { // the first would take the focus away
    grid.addEventListener(type, (e) => {
      if (!e.detail || performance.now() >= quiet) return; // a key has no second click
      e.stopPropagation();
      e.preventDefault();
    }, true);
  }
  // all of a small picture is one button; its picture has the click itself
  grid.addEventListener('click', (e) => {
    const c = at != null && e.target.closest('.card')?.card;
    if (c && c.i !== at && !c.screen.contains(e.target)) zoomIn(c.i);
  });
  // the last one Escape means something to: a menu, the status line, the panel and a dialog have taken it by then
  addEventListener('keydown', (e) => {
    if (e.key !== 'Escape' || at == null || e.defaultPrevented || document.querySelector('dialog[open]')) return;
    e.preventDefault();
    zoomOut();
  });
}

// zoomIn(i) makes instance i the large one, also while another one is.
export function zoomIn(i) {
  if (!host || !instance(i)) return;
  if (at == null) {
    const box = host.grid.parentElement;
    [first, top] = [i, box.scrollTop];
    glide(() => {
      at = i;
      host.render();
      box.scrollTop = 0;
    });
  } else if (at !== i) {
    at = i;
    host.render();
  }
  quiet = performance.now() + QUIET_MS;
  update(); // 多选 ends (multi.js)
  aim = !on; // the cards are not on the page yet
  if (on) on.c.screen.focus({ preventScroll: true });
}

// zoomOut puts the cards back; false when none is large. focus: on the button it was opened with, by default; scroll: to
// where the desk was, and to the card if it is another one than then and is not seen there.
export function zoomOut({ focus = true, scroll = true } = {}) {
  if (at == null) return false;
  const i = at;
  glide(() => {
    at = null;
    host.render();
    const box = host.grid.parentElement;
    box.scrollTop = scroll ? top : 0;
    const tile = scroll && i !== first && host.card(i)?.tile;
    if (!tile) return;
    const view = box.clientHeight - 22; // without the padding
    if (tile.y < box.scrollTop) box.scrollTop = tile.y;
    else if (tile.y + tile.h > box.scrollTop + view) box.scrollTop = tile.y + tile.h - view;
  });
  quiet = performance.now() + QUIET_MS;
  update();
  if (focus) host.card(i)?.show.focus({ preventScroll: true });
  return true;
}

// The desk is scrolled and the cards get other places at once: they still move from where they are seen to where they go.
function glide(change) {
  const { grid } = host;
  const from = host.cards().map(({ el }) => [el, el.getBoundingClientRect()]);
  grid.classList.add('is-still');
  change();
  const origin = grid.getBoundingClientRect();
  const to = from.filter(([el]) => el.isConnected).map(([el, r]) => {
    const { left, top: y, width, height } = el.style;
    Object.assign(el.style, { left: r.left - origin.left + 'px', top: r.top - origin.top + 'px', width: r.width + 'px', height: r.height + 'px' });
    return [el, { left, top: y, width, height }];
  });
  void grid.offsetWidth; // they are there before they start to move
  grid.classList.remove('is-still');
  to.forEach(([el, place]) => Object.assign(el.style, place));
}

// The width of the picture to its height: of the one that is seen, else what the next boot will have. An app can turn the
// screen while it runs.
export function ratioOf(inst, c) {
  const { width, height } = on && on.c === c ? on.live.state : {};
  if (width) return width / height;
  if (c?.url && c.img.naturalWidth) return c.img.naturalWidth / c.img.naturalHeight;
  const cfg = inst.config || {};
  if (cfg.width > 0 && cfg.height > 0) return cfg.width / cfg.height;
  return cfg.orientation === 'portrait' ? 9 / 16 : 16 / 9;
}

// Each instance has one for good: what was typed before the picture was put away arrives before anything that is done after it
// has been opened again.
const boxes = new Map();
function boxOf(i) {
  if (!boxes.has(i)) boxes.set(i, makeOutbox());
  return boxes.get(i);
}

// ---- what only the large card has. dress is called with every card before it is drawn, so whatever made another one the
// large one, or none, the parts are where they belong.
export function dress(c) {
  if (on && (on.c === c) !== (c.i === at)) undress();
  if (c.i !== at || on) return;
  dropStill(c);
  const live = livePicture(c.i, () => host.changed(c));
  const key = (name, text, run) => {
    const b = btn('key', icon(name), () => { if (b.getAttribute('aria-disabled') !== 'true') run(b); }, { title: text, 'aria-label': text });
    return b;
  };
  // As on the phone, nothing overtakes what was done before it: a swipe that is still being sent, or typing for another field.
  const box = boxOf(c.i);
  const send = (body) => {
    const current = live.inputGuard();
    // A.input answers nothing when it has failed, and has said why
    const run = async () => (on?.live === live && c.acts.screen === 'tap' && current() && (await A.input(c.i, body))) || CANCELED;
    box.add({ kind: 'do', of: live, leads: true, run });
  };
  // The new engine takes the fingers while they move, several at a time; for the others a gesture is sent when it is over.
  const lively = () => S.info?.live_touch && instance(c.i)?.engine === 'next';
  const fingers = makeFingers({
    box,
    send: (on, layout) => A.type(c.i, { type: 'touch', layout, fingers: on }),
    failed: (e) => toast({ tone: 'info', title: e.status >= 400 && e.message ? e.message : T.stage.unsent }),
  });
  const typing = typingAt(c, live, box);
  const press = (name, text) => key(name, text, () => { typing.reset(); send({ type: 'key', key: name }); });
  // while it runs a second click asks for nothing new
  const once = (run) => async (b) => {
    if (b.getAttribute('aria-busy')) return;
    attr(b, 'aria-busy', 'true');
    try { await run(c.i); } finally { attr(b, 'aria-busy', null); }
  };
  const needs = [press('back', T.act.back), press('home', T.stage.home), press('recents', T.stage.recents),
    // without a touch screen Windows brings no screen keyboard, and the real one works after a tap on the picture
    navigator.maxTouchPoints > 0 && key('keyboard', T.stage.keyboard, () => typing.open(true)), key('camera', T.stage.shot, once(A.saveShot))].filter(Boolean);
  const win = key('window', T.act.win, once(A.showWindow));
  const rate = S.info?.live_screenshots === false ? null : h('select', { class: 'choice preview-rate', title: T.stage.previewFPSNote,
    'aria-label': T.stage.previewFPS, onchange: () => choosePreviewFPS(Number(rate.value)) },
    previewFPSChoices.map((n) => h('option', { value: String(n), text: T.stage.fpsCap(n) })));
  if (rate) rate.value = String(previewFPS());
  const keys = h('div', { class: 'card-keys' }, needs, win, rate);
  c.screen.insertBefore(live.el, c.sun);
  c.screen.append(typing.el);
  const listeners = {
    mousedown(e) { if (typing.active()) e.preventDefault(); }, // it keeps the focus
    pointerdown(e) {
      if (c.acts.screen !== 'tap' || performance.now() < quiet) return;
      if (lively()) {
        if (e.button !== 0 || !live.state.drawn) return;
        c.previewPress = true;
        const at = live.spot(e);
        if (!at) { if (!live.spot(e, true)) toast({ tone: 'info', title: T.stage.waitingRotation }); return; }
        if (!fingers.down(e.pointerId, at.x, at.y, at.layout)) return;
        c.screen.setPointerCapture(e.pointerId);
        ripple(c.screen, e);
        return;
      }
      if (!live.press(e)) return;
      c.previewPress = true; // its click must not become a card action if the screen state changes during the gesture
      c.screen.setPointerCapture(e.pointerId);
    },
    pointermove(e) {
      if (!fingers.has(e.pointerId)) { live.move(e); return; }
      const at = c.acts.screen === 'tap' && live.spot(e, true);
      if (at) fingers.move(e.pointerId, at.x, at.y);
      else fingers.cancel();
    },
    pointerup(e) {
      if (fingers.has(e.pointerId)) {
        fingers.up(e.pointerId);
        if (!fingers.size) typing.open(false);
        return;
      }
      const point = live.release(e, () => toast({ tone: 'info', title: T.stage.waitingRotation }));
      if (!point || c.acts.screen !== 'tap') return;
      if (point.type === 'tap') ripple(c.screen, e);
      send(point);
      typing.open(false);
    },
    pointercancel(e) { fingers.up(e.pointerId); live.cancel(e); },
    lostpointercapture(e) { fingers.up(e.pointerId); live.cancel(e); },
  };
  for (const [type, fn] of Object.entries(listeners)) c.screen.addEventListener(type, fn);
  // minimized: what has not been sent is not made up for, as when the picture is put away
  const hidden = () => { if (document.visibilityState !== 'visible') fingers.cancel(); };
  document.addEventListener('visibilitychange', hidden);
  c.foot.insertBefore(keys, c.power.parentNode);
  c.live = live;
  on = { c, live, keys, needs, win, rate, listeners, typing, fingers, hidden };
}

// typingAt is the field behind the large picture that takes the keyboard: el, open(shown), active(), reset(), close(). After a tap on
// the picture the keys go to Android; shown, the screen keyboard of Windows comes as well (a tablet has no other). A tap
// alone does not bring it: it would cover the game.
function typingAt(c, live, box) {
  const el = h('textarea', { class: 'typing', tabindex: '-1', rows: '1', inputmode: 'none', autocomplete: 'off', autocapitalize: 'off', autocorrect: 'off', spellcheck: 'false', 'aria-label': T.stage.typing });
  let said = '';
  let saidAt = 0;
  const failed = (e) => {
    const reason = e.details?.reason;
    const title = reason === 'no_field' ? T.stage.noField : e.status >= 400 && e.message ? e.message : T.stage.unsent;
    if (title === said && performance.now() - saidAt < SAY_MS) return;
    [said, saidAt] = [title, performance.now()];
    toast({ tone: 'info', title });
  };
  const keyboard = makeTyping({
    value: () => el.value,
    put(text) { if (el.value !== text) el.value = text; },
    commit() { el.blur(); el.focus({ preventScroll: true }); },
    box,
    sender: () => ({
      to: c.i,
      send: (ops) => A.type(c.i, { type: 'typing', ops }),
      over: () => A.type(c.i, { type: 'typing_end' }), // a window can have the instance's IME again
    }),
    failed,
    lost: () => failed(new Error('canceled')),
  });
  let begun = false;
  let leaving = 0;
  const rested = () => { if (begun) { begun = false; keyboard.done(); } };
  const on = {
    // the letters of a word that is composed are nowhere else to be seen
    compositionstart() { el.classList.add('is-composing'); keyboard.start(); },
    compositionend() { el.classList.remove('is-composing'); keyboard.end(); },
    input: keyboard.input,
    focus() { clearTimeout(leaving); if (!begun) { begun = true; keyboard.begin(); } },
    // a moment later: finishing a word takes the focus away and gives it back
    blur() { leaving = setTimeout(rested, 60); },
    keydown(e) {
      const mine = keyboard.mine(e);
      if (mine && (e.key === 'Escape' || e.key === 'Tab')) return; // the page's: back to the cards, and on to the buttons
      e.stopPropagation(); // the card is a button for Enter and the space bar
      if (!mine || e.ctrlKey || e.altKey || e.metaKey) return;
      if (e.key === 'Enter') keyboard.submit();
      else if (KEYS[e.key]) keyboard.key(KEYS[e.key]);
      else return;
      e.preventDefault();
    },
    click(e) { e.stopPropagation(); }, // the browser clicks it for some keyboards
  };
  for (const [type, fn] of Object.entries(on)) el.addEventListener(type, fn);
  return {
    el,
    open(shown) {
      if (c.acts.screen !== 'tap' || !live.state.drawn) return;
      const active = document.activeElement === el;
      if (active && !shown) { keyboard.reset(); return; } // the cursor in Android may be somewhere else now
      const mode = shown ? 'text' : 'none';
      const same = el.inputMode === mode;
      if (active) el.blur(); // the screen keyboard comes with the focus only
      if (active && same) return; // the button once more puts it away
      el.inputMode = mode;
      el.focus({ preventScroll: true });
    },
    active: () => document.activeElement === el,
    reset() { if (begun) keyboard.reset(); },
    close() { clearTimeout(leaving); rested(); el.remove(); },
  };
}

// undress: the last picture stays until the card has one of its own again (dropStill)
export function undress() {
  if (!on) return;
  const { c, live, keys, listeners, typing, fingers, hidden } = on;
  const { drawn } = live.state;
  for (const [type, fn] of Object.entries(listeners)) c.screen.removeEventListener(type, fn);
  document.removeEventListener('visibilitychange', hidden);
  live.run(false);
  typing.close();
  boxOf(c.i).cancel((q) => q.of === live); // what was done on this picture and has not been sent is not made up for
  fingers.cancel();
  keys.remove();
  on = c.live = null;
  c.next = 0;
  c.still = live;
  if (drawn) live.el.hidden = false;
  else dropStill(c);
}

export function dropStill(c) {
  c.still?.close();
  c.still = null;
}

// refresh, after the large card was drawn: showing, there is a picture to be had
export function refresh(inst, showing) {
  const { c, live, keys, needs, win, rate, fingers } = on;
  if (!showing) fingers.cancel();
  if (rate) {
    if (rate.value !== String(previewFPS())) rate.value = String(previewFPS());
    live.setFPS(previewFPS());
  }
  live.run(showing);
  if (aim) c.screen.focus({ preventScroll: true });
  aim = false;
  if (!showing && keys.contains(document.activeElement)) c.screen.focus({ preventScroll: true });
  keys.hidden = !showing;
  for (const b of needs) attr(b, 'aria-disabled', live.state.drawn ? null : 'true');
  // An instance of the old engine that runs in the background cannot get a window without a restart (emu SetWindowVisible).
  win.hidden = !canShowWindow(inst) || (inst.window === false && inst.engine !== 'next');
}

// feedback for a tap on its picture
function ripple(screen, e) {
  const box = screen.getBoundingClientRect();
  const ripple = h('span', { class: 'ripple', 'aria-hidden': 'true' });
  ripple.style.left = e.clientX - box.left + 'px';
  ripple.style.top = e.clientY - box.top + 'px';
  screen.append(ripple);
  setTimeout(() => ripple.remove(), 600);
}
