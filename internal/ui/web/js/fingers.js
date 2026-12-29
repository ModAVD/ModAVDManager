// The fingers on a picture go to the instance as they move, several at a time. internal/ui/web/js and
// internal/ui/phone/web/js have the same file (scripts/test_fingers.mjs).
//
// Every request says which fingers are on the picture at that moment. What moves while one is on its way is said with the
// next; that a finger came or went is never left out, so a short tap is still a tap.

const BEAT = 500; // ms: a finger that is held still is said again, or the server lifts it
const PAUSE = 8; // ms from one request to the next: a phone may send 130 a second
const MOST = 5;

// makeFingers: box (outbox.js) keeps them in their order with everything else that is done. send(fingers, tag) sends
// [{id, x, y}] (0-1) and returns a promise; tag is what down() was given: the picture they are on. failed(error): the
// fingers have been lifted, and the ones still on the glass count no more.
export function makeFingers({ box, send, failed, later = (f, ms) => setTimeout(f, ms), never = (t) => clearTimeout(t) }) {
  const on = new Map(); // id -> {x, y}
  let tag;
  let beat = 0;

  function join(next) {
    if (!this.moved || !next.moved || this.tag !== next.tag) return false;
    this.fingers = next.fingers;
    return true;
  }
  function say(moved) {
    never(beat);
    if (on.size) beat = later(() => say(true), BEAT);
    const fingers = Array.from(on, ([id, p]) => ({ id, ...p }));
    box.add({ kind: 'touch', moved, tag, fingers, pause: PAUSE, join, run() { return send(this.fingers, this.tag).catch((e) => broken(e, this.fingers.length)); } });
  }
  function broken(e, held) {
    if (!held && !on.size) return; // lifting them was worth another try, but not for ever
    box.drop('touch');
    on.clear();
    say(false);
    failed(e);
  }

  return {
    // false: it is not taken
    down(id, x, y, picture) {
      if (on.size >= MOST || (on.size && picture !== tag)) return false;
      tag = picture;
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
  };
}
