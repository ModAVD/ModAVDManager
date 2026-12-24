// The picture of a running instance as it moves, and a tap on it. What is around it, and when it is on, is up to the page
// that shows it (zoom.js).
//
// Where the server reads the emulator's shared memory (live_screenshots) raw frames are drawn on a canvas, 15 a second;
// elsewhere it is a PNG every half second. While another window is being used the picture is only looked at, and it can stay
// open for hours: it comes less often then.

import { t } from './i18n.js';
import { h } from './dom.js';
import { api } from './api.js';
import { S } from './store.js';
import { displayTap, paintFrame } from './display.js';

const FPS = 15;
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

// livePicture(i, changed): {el, state, run(on), retry(), press(e), tap(e, waiting), close()}. changed() is called when state is another one:
// {drawn: a picture of now is in el, fails: how often in a row it could not be read, error: why, width, height: the
// screen's, in its own pixels}. Turned off, el is hidden and keeps the last picture.
export function livePicture(i, changed) {
  const raw = S.info?.live_screenshots !== false;
  const el = raw ? h('canvas', { class: 'live', hidden: true, 'aria-hidden': 'true' }) : h('img', { class: 'live', hidden: true, alt: '', draggable: 'false' });
  const unrotated = raw && h('canvas');
  const state = { drawn: false, fails: 0, error: null, width: 0, height: 0 };
  let on = false;
  let timer = 0;
  let pending = null;
  let frame = ''; // what the server called the last one: it answers 204 while it is still that
  let layout = ''; // belongs to the picture already painted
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
        layout = res.headers.get('X-Shot-Layout') || '';
      }
      signal.throwIfAborted();
      const now = performance.now();
      // a poll that ran past its slot starts the next one now instead of catching up in a burst
      due = Math.max((due || t0) + 1000 / (document.hasFocus() ? FPS : FPS_ASIDE), now);
      wait = raw ? due - now : (document.hasFocus() ? 500 : 2000) - (now - t0);
      set({ drawn: true, fails: 0, error: null, width: size[0], height: size[1] });
    } catch (e) {
      if (mine.signal.aborted) return; // turned off, or the window is hidden
      frame = '';
      layout = '';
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
    retry() {
      if (!on) return;
      stop();
      set({ fails: 0, error: null });
      schedule(0);
    },
    // where in the screen's own pixels a click was, as POST input takes it; null beside the picture. The size is that of
    // the frame: the configuration may describe the next boot already.
    press(e) {
      pressed = null;
      if (!raw || !state.drawn || e.button !== 0) return;
      const box = el.getBoundingClientRect();
      if (displayTap(box, state.width, state.height, e.clientX, e.clientY)) pressed = { layout, box };
    },
    tap(e, waiting) {
      const down = pressed;
      pressed = null;
      if (!state.drawn || (raw && (!down || down.layout !== layout))) return null;
      const box = el.getBoundingClientRect();
      if (raw && ['left', 'top', 'width', 'height'].some((key) => box[key] !== down.box[key])) return null;
      const tap = displayTap(box, state.width, state.height, e.clientX, e.clientY);
      if (tap && raw && !layout) {
        waiting?.();
        return null;
      }
      return tap && raw ? { ...tap, layout } : tap;
    },
    close() {
      this.run(false);
      el.remove();
      if (url) URL.revokeObjectURL(url);
    },
  };
}
