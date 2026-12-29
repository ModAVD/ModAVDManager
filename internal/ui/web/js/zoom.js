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
import * as A from './actions.js';

// The cards are moving to other places: for this long a click is the second one of a double click, meant for what was there.
const QUIET_MS = 400;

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
  // As on the phone, a tap or key must not overtake a swipe that is still being sent to Android.
  let inputs = Promise.resolve();
  const send = (body) => {
    const current = live.inputGuard();
    inputs = inputs.then(() => {
      if (on?.live === live && c.acts.screen === 'tap' && current()) return A.input(c.i, body);
    }).catch(() => {});
  };
  const press = (name, text) => key(name, text, () => send({ type: 'key', key: name }));
  // while it runs a second click asks for nothing new
  const once = (run) => async (b) => {
    if (b.getAttribute('aria-busy')) return;
    attr(b, 'aria-busy', 'true');
    try { await run(c.i); } finally { attr(b, 'aria-busy', null); }
  };
  const needs = [press('back', T.act.back), press('home', T.stage.home), press('recents', T.stage.recents), key('camera', T.stage.shot, once(A.saveShot))];
  const win = key('window', T.act.win, once(A.showWindow));
  const rate = S.info?.live_screenshots === false ? null : h('select', { class: 'choice preview-rate', title: T.stage.previewFPSNote,
    'aria-label': T.stage.previewFPS, onchange: () => choosePreviewFPS(Number(rate.value)) },
    previewFPSChoices.map((n) => h('option', { value: String(n), text: T.stage.fpsCap(n) })));
  if (rate) rate.value = String(previewFPS());
  const keys = h('div', { class: 'card-keys' }, needs, win, rate);
  c.screen.insertBefore(live.el, c.sun);
  const listeners = {
    pointerdown(e) {
      if (c.acts.screen !== 'tap' || performance.now() < quiet || !live.press(e)) return;
      c.previewPress = true; // its click must not become a card action if the screen state changes during the gesture
      c.screen.setPointerCapture(e.pointerId);
    },
    pointermove: live.move,
    pointerup(e) {
      const point = live.release(e, () => toast({ tone: 'info', title: T.stage.waitingRotation }));
      if (!point || c.acts.screen !== 'tap') return;
      if (point.type === 'tap') ripple(c.screen, e);
      send(point);
    },
    pointercancel: live.cancel,
    lostpointercapture: live.cancel,
  };
  for (const [type, fn] of Object.entries(listeners)) c.screen.addEventListener(type, fn);
  c.foot.insertBefore(keys, c.power.parentNode);
  c.live = live;
  on = { c, live, keys, needs, win, rate, listeners };
}

// undress: the last picture stays until the card has one of its own again (dropStill)
export function undress() {
  if (!on) return;
  const { c, live, keys, listeners } = on;
  const { drawn } = live.state;
  for (const [type, fn] of Object.entries(listeners)) c.screen.removeEventListener(type, fn);
  live.run(false);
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
  const { c, live, keys, needs, win, rate } = on;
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

// feedback for a tap on its picture; a swipe is sent once when the pointer is lifted.
function ripple(screen, e) {
  const box = screen.getBoundingClientRect();
  const ripple = h('span', { class: 'ripple', 'aria-hidden': 'true' });
  ripple.style.left = e.clientX - box.left + 'px';
  ripple.style.top = e.clientY - box.top + 'px';
  screen.append(ripple);
  setTimeout(() => ripple.remove(), 600);
}
