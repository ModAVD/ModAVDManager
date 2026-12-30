// The picture of a running instance as it moves, and a tap on it. What is around it, and when it is on, is up to the page
// that shows it (zoom.js).
//
// Where the server reads the emulator's shared memory (live_screenshots) raw frames are drawn on a canvas, up to the selected foreground rate (15 by default);
// elsewhere it is a PNG every half second. While another window is being used the picture is only looked at, and it can stay
// open for hours: it comes less often then.

import { t } from './i18n.js';
import { h } from './dom.js';
import { api } from './api.js';
import { S } from './store.js';
import { displayTap, paintFrame } from './display.js';

const FPS = 15;
const SLOP = 10; // a move of this many CSS pixels is a swipe, as on the phone
const HOLD = 450; // ms, as on the phone
const FPS_ASIDE = 5; // the window is not the one being used
const TIMEOUT_MS = 8000;

// readFrame reads the pixels of a frame into room, the buffer of the frame before it when that was as large, and answers
// the buffer they are in now (reading moves it to another ArrayBuffer). arrayBuffer() would collect the pieces and copy them
// into a new one: for the 8 MB of a 1080p frame that was half of what it cost the page to get it.
async function readFrame(res, room) {
  const size = Number(res.headers.get('Content-Length'));
  if (room?.byteLength !== size) room = new ArrayBuffer(size);
  const reader = res.body.getReader({ mode: 'byob' });
  let at = 0;
  for (;;) {
    // what is read last is that there is no more: the connection can be used again then
    const { done, value } = await reader.read(at < size ? new Uint8Array(room, at) : new Uint8Array(1));
    if (at < size && value) room = value.buffer;
    if (done) break;
    at += value.length;
  }
  if (at !== size) throw new Error(t('画面的像素数据不完整'));
  return room;
}

// livePicture(i, changed): {el, state, run(on), setFPS(n), retry(), inputGuard(), spot(e, edge), press(e), move(e), release(e, waiting), cancel(e), close()}. changed() is called when state is another one:
// {drawn: a picture of now is in el, fails: how often in a row it could not be read, error: why, width, height: the
// screen's, in its own pixels}. Turned off, el is hidden and keeps the last picture.
export function livePicture(i, changed) {
  const raw = S.info?.live_screenshots !== false;
  const el = raw ? h('canvas', { class: 'live', hidden: true, 'aria-hidden': 'true' }) : h('img', { class: 'live', hidden: true, alt: '', draggable: 'false' });
  const unrotated = raw && h('canvas');
  const state = { drawn: false, fails: 0, error: null, width: 0, height: 0 };
  let on = false;
  let fps = FPS;
  let timer = 0;
  let pending = null;
  let frame = ''; // what the server called the last one: it answers 204 while it is still that
  let layout = ''; // belongs to the picture already painted
  let inputEpoch = 0; // a queued input belongs to this uninterrupted screen layout
  let pressed = null;
  // When the current poll was meant to start. Pacing from it rather than from when the frame finished keeps the rate even
  // when the system rounds each timer up to its tick.
  let due = 0;
  let url = '';
  let room = null; // the pixels of the last frame, to be written over by the next

  const set = (next) => {
    const same = Object.keys(next).every((k) => state[k] === next[k]);
    Object.assign(state, next);
    if (same) return;
    if (on) el.hidden = !state.drawn;
    changed();
  };
  const schedule = (ms) => {
    clearTimeout(timer);
    if (on && !pending && document.visibilityState === 'visible') timer = setTimeout(poll, Math.max(0, ms));
  };

  async function show(res, signal) {
    if (raw) {
      const from = room;
      room = null; // reading takes it away; a frame that breaks off does not bring it back
      const data = await readFrame(res, from);
      signal.throwIfAborted();
      paintFrame(el, unrotated, res.headers, data);
      room = data;
      return [el.width, el.height];
    }
    const next = URL.createObjectURL(await res.blob());
    try {
      const picture = new Image();
      picture.src = next;
      await picture.decode(); // before the swap: it never shows a blank or a broken one
      signal.throwIfAborted();
      el.src = next;
      if (url) URL.revokeObjectURL(url);
      url = next;
      return [picture.naturalWidth, picture.naturalHeight];
    } catch (e) {
      URL.revokeObjectURL(next);
      throw e;
    }
  }

  async function poll() {
    if (!on || document.visibilityState !== 'visible') return;
    if (document.querySelector('dialog[open]')) { // it is covered
      due = 0;
      schedule(250);
      return;
    }
    const t0 = performance.now();
    const mine = pending = new AbortController();
    const signal = AbortSignal.any([mine.signal, AbortSignal.timeout(TIMEOUT_MS)]);
    let wait = 0;
    try {
      const res = await api.get(`/api/instances/${i}/screenshot${raw ? `?format=rgba&after=${encodeURIComponent(frame)}` : ''}`, { raw: true, signal });
      let size = [state.width, state.height];
      if (res.status !== 204) {
        size = await show(res, signal);
        frame = res.headers.get('X-Shot-Frame') || '';
        const nextLayout = res.headers.get('X-Shot-Layout') || '';
        if (layout !== nextLayout || size[0] !== state.width || size[1] !== state.height) inputEpoch++;
        layout = nextLayout;
      }
      signal.throwIfAborted();
      const now = performance.now();
      // a poll that ran past its slot starts the next one now instead of catching up in a burst
      due = Math.max((due || t0) + 1000 / (document.hasFocus() ? fps : FPS_ASIDE), now);
      wait = raw ? due - now : (document.hasFocus() ? 500 : 2000) - (now - t0);
      set({ drawn: true, fails: 0, error: null, width: size[0], height: size[1] });
    } catch (e) {
      if (mine.signal.aborted) return; // turned off, or the window is hidden
      frame = '';
      layout = '';
      inputEpoch++;
      pressed = null;
      due = 0;
      if (e.status === 409) { // it has just gone down: the list will say so
        wait = 500;
        set({ drawn: false, fails: 0, error: null });
      } else {
        const fails = state.fails + 1;
        wait = Math.min(10000, 500 * 2 ** fails) - (performance.now() - t0);
        set({ drawn: state.drawn && fails < 2, fails, error: e }); // one that is missing is not worth a word
      }
    } finally {
      if (pending === mine) {
        pending = null;
        schedule(wait);
      }
    }
  }

  const stop = () => {
    inputEpoch++;
    frame = layout = '';
    pressed = null;
    clearTimeout(timer);
    pending?.abort();
    pending = null;
    due = 0;
    room = null;
  };
  const onVisibility = () => {
    if (document.visibilityState === 'visible') schedule(0);
    else stop();
  };

  return {
    el,
    state,
    run(want) {
      if (want === on) return;
      on = want;
      Object.assign(state, { drawn: false, fails: 0, error: null });
      frame = '';
      el.hidden = true;
      if (on) {
        document.addEventListener('visibilitychange', onVisibility);
        schedule(0);
      } else {
        document.removeEventListener('visibilitychange', onVisibility);
        stop();
      }
    },
    setFPS(next) {
      if (!raw || fps === next) return;
      fps = next;
      if (document.hasFocus()) { due = 0; schedule(0); }
    },
    retry() {
      if (!on) return;
      stop();
      set({ fails: 0, error: null });
      schedule(0);
    },
    // spot is the place of a pointer on the picture, 0-1, and the layout it belongs to; null beside it, or while Android is
    // turning. edge: a place beside it is the nearest one on it.
    spot(e, edge) {
      if (!state.drawn || !layout) return null;
      const { width, height } = state;
      const p = displayTap(el.getBoundingClientRect(), width, height, e.clientX, e.clientY, edge);
      return p && { x: p.x / (width - 1), y: p.y / (height - 1), layout };
    },
    inputGuard() {
      const epoch = inputEpoch;
      return () => epoch === inputEpoch && on && state.drawn && document.visibilityState === 'visible';
    },
    // Keep both ends in the pixels of the picture the user touched, not the next-boot configuration.
    press(e) {
      if (e.button !== 0 || e.isPrimary === false) return false;
      pressed = null;
      if (!state.drawn) return false;
      const box = el.getBoundingClientRect();
      const { width, height } = state;
      const from = displayTap(box, width, height, e.clientX, e.clientY);
      if (!from) return false;
      pressed = { id: e.pointerId, layout, box, width, height, from, x: e.clientX, y: e.clientY, at: e.timeStamp, moved: 0 };
      return true;
    },
    move(e) {
      if (pressed && pressed.id === e.pointerId) pressed.moved = Math.max(pressed.moved, Math.hypot(e.clientX - pressed.x, e.clientY - pressed.y));
    },
    release(e, waiting) {
      const down = pressed;
      if (!down || down.id !== e.pointerId) return null;
      pressed = null;
      if (!state.drawn || (raw && down.layout !== layout) || state.width !== down.width || state.height !== down.height) return null;
      const box = el.getBoundingClientRect();
      if (['left', 'top', 'width', 'height'].some((key) => box[key] !== down.box[key])) return null;
      const swipe = Math.max(down.moved, Math.hypot(e.clientX - down.x, e.clientY - down.y)) >= SLOP;
      const to = displayTap(box, down.width, down.height, e.clientX, e.clientY, swipe);
      if (!to) return null;
      if (raw && !layout) { waiting?.(); return null; }
      const ms = e.timeStamp - down.at;
      // As on the phone, Android receives a long press as a swipe that stays at its starting point.
      const point = swipe
        ? { ...down.from, type: 'swipe', to_x: to.x, to_y: to.y, ms: Math.round(Math.max(60, Math.min(3000, ms))) }
        : ms >= HOLD
          ? { ...down.from, type: 'swipe', to_x: down.from.x, to_y: down.from.y, ms: Math.round(Math.max(600, Math.min(3000, ms))) }
          : to;
      return raw ? { ...point, layout } : point;
    },
    cancel(e) { if (pressed?.id === e.pointerId) pressed = null; },
    close() {
      this.run(false);
      el.remove();
      if (url) URL.revokeObjectURL(url);
    },
  };
}
