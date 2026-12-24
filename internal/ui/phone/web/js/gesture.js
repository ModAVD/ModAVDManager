// What a finger did on the picture, sent once when it is lifted.

export const SLOP = 10; // px on the phone's glass: less than this is no movement
const HOLD = 450; // ms: longer without movement is a long press

const clamp = (v, a, b) => Math.max(a, Math.min(b, v));
const at = (v) => Math.round(clamp(v, 0, 1) * 1e4) / 1e4;

// gestureOf: from and to are places on the picture (0–1); moved is the longest way from the start in px, ms the time
// between down and up. The answer is the body of POST …/input. A long press is a swipe that stays where it is: that is
// what `input swipe` makes of it. A finger that went away and came back is a swipe too, not a tap.
export function gestureOf({ from, to, moved, ms }) {
  const start = { x: at(from.x), y: at(from.y) };
  if (moved >= SLOP) return { type: 'swipe', ...start, to_x: at(to.x), to_y: at(to.y), ms: Math.round(clamp(ms, 60, 3000)) };
  if (ms >= HOLD) return { type: 'swipe', ...start, to_x: start.x, to_y: start.y, ms: Math.round(clamp(ms, 600, 3000)) };
  return { type: 'tap', ...start };
}

// makeFinger follows the first finger on the picture; a second one makes it no gesture at all. frame() answers how a place
// on the glass is found on the picture, as things lie at that moment: the function (event) => {x, y, inside}. It is asked
// once, when the finger comes down, so a page that is laid out anew under the finger does not bend the swipe.
export function makeFinger(frame) {
  let f = null;
  const mine = (ev) => f?.id === ev.pointerId;
  return {
    // down: false when it is beside the picture
    down(ev) {
      const place = frame();
      const from = place(ev);
      if (!from.inside) return false;
      if (f) f.spoilt = true;
      else f = { id: ev.pointerId, place, from, x: ev.clientX, y: ev.clientY, moved: 0, at: ev.timeStamp, spoilt: false };
      return true;
    },
    move(ev) { if (mine(ev)) f.moved = Math.max(f.moved, Math.hypot(ev.clientX - f.x, ev.clientY - f.y)); },
    // up: what it did, or null
    up(ev) {
      if (!mine(ev)) return null;
      const { place, from, moved, at: since, spoilt } = f;
      f = null;
      return spoilt ? null : gestureOf({ from, to: place(ev), moved, ms: ev.timeStamp - since });
    },
    cancel(ev) { if (mine(ev)) f = null; },
    reset() { f = null; },
  };
}
