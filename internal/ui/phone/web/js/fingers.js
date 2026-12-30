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
// fingers have been lifted, and the ones still on the glass count no more. What fails late, for a picture that is not the
// present one any more, leaves the present one alone.
export function makeFingers({ box, send, failed, later = (f, ms) => setTimeout(f, ms), never = (t) => clearTimeout(t) }) {
  const on = new Map(); // id -> {x, y}
  let tag;
  let beat = 0;
  let out = { held: 0 }; // what the instance was told last: {tag, held: how many fingers}

  function join(next) {
    if (!this.moved || !next.moved || this.of !== next.of || this.tag !== next.tag) return false;
    this.fingers = next.fingers;
    return true;
  }
  const item = (moved, at, fingers) => ({
    kind: 'touch', of: on, moved, tag: at, fingers, pause: PAUSE, join, 
    run() { out = { tag: at, held: this.fingers.length }; return send(this.fingers, at).catch((e) => broken(e, at, this.fingers.length)); },
  });
  function say(moved) {
    never(beat);
    if (on.size) beat = later(() => say(true), BEAT);
    box.add(item(moved, tag, Array.from(on, ([id, p]) => ({ id, ...p }))));
  }
  function broken(e, at, held) {
    const present = at === tag && on.size > 0;
    if (!held && !present) return; // lifting them was worth another try, but not for ever
    box.cancel((q) => q.kind === 'touch' && q.of === on && q.tag === at, true); // and the text for the place that was tapped
    if (at === tag) { never(beat); on.clear(); }
    box.add(item(false, at, []), true); // before a finger that is put down on another picture
    if (at === tag) failed(e);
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
    // the picture is another one: what has not been sent is not made up for, and what is down is lifted
    cancel() {
      never(beat);
      on.clear();
      box.cancel((q) => q.kind === 'touch' && q.of === on);
      if (out.held) box.add(item(false, out.tag, []), true);
    },
    has: (id) => on.has(id),
    get size() { return on.size; },
  };
}
