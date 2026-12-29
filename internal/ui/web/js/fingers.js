// The fingers on a picture go to the instance as they move, several at a time. internal/ui/web/js and
// internal/ui/phone/web/js have the same file (scripts/test_fingers.mjs).
//
// Every request says which fingers are on the picture at that moment. What moves while one is on its way is said with the
// next; that a finger came or went is never left out, so a short tap is still a tap.

const BEAT = 500; // ms: a finger that is held still is said again, or the server lifts it
const PAUSE = 8; // ms between two requests: a phone may send 130 a second
const MOST = 5;

// makeFingers: send(fingers, tag) sends [{id, x, y}] (0-1) and returns a promise; tag is what down() was given: the
// layout of the picture. failed(error): the fingers have been lifted, and the ones still on the glass count no more.
export function makeFingers({ send, failed, now = () => performance.now(), later = (f, ms) => setTimeout(f, ms), never = (t) => clearTimeout(t) }) {
  const on = new Map(); // id -> {x, y}
  let tag;
  let queue = [];
  let busy = false;
  let beat = 0;
  let free = []; // who waits until everything has been sent

  const say = (moved) => {
    const state = { moved, tag, fingers: Array.from(on, ([id, p]) => ({ id, ...p })) };
    if (moved && queue.at(-1)?.moved) queue[queue.length - 1] = state;
    else queue.push(state);
    pump();
  };
  function pump() {
    if (busy) return;
    never(beat);
    if (!queue.length) {
      if (on.size) beat = later(() => say(true), BEAT);
      for (const f of free.splice(0)) f();
      return;
    }
    const { fingers, tag: at } = queue.shift();
    const began = now();
    busy = true;
    send(fingers, at).then(() => {
      later(() => { busy = false; pump(); }, Math.max(0, PAUSE - (now() - began)));
    }, (e) => {
      const held = fingers.length > 0 || on.size > 0;
      queue = [];
      on.clear();
      busy = false;
      if (held) { say(false); failed(e); } else pump(); // lifting them is worth another try, but not for ever
    });
  }

  return {
    // false: it is not taken
    down(id, x, y, layout) {
      if (on.size >= MOST || (on.size && layout !== tag)) return false;
      tag = layout;
      on.set(id, { x, y });
      say(false);
      return true;
    },
    move(id, x, y) {
      const p = on.get(id);
      if (!p || (p.x === x && p.y === y)) return;
      on.set(id, { x, y });
      say(true);
    },
    up(id) { if (on.delete(id)) say(false); },
    // all of them, without a place to lift them at
    cancel() { if (on.size) { on.clear(); say(false); } },
    has: (id) => on.has(id),
    get size() { return on.size; },
    // when everything so far has been sent: a key must not overtake a finger
    sent: () => (busy || queue.length ? new Promise((r) => { free.push(r); }) : Promise.resolve()),
  };
}
