// Everything the user does to an instance goes out in the order he did it, one request after the other: a tap, a key, what
// he types. internal/ui/web/js and internal/ui/phone/web/js have the same file (scripts/test_outbox.mjs).

// What a run answers when it did not do it after all.
export const CANCELED = Symbol('canceled');

// makeOutbox: add(item) puts an item at the end, add(item, true) before all that wait. item: {kind, run() => promise, pause: ms from its start to the next one,
// join(next): takes over what a next one of the same kind says and answers true, when this one still waits}. add answers a
// promise of its run, that of the item it was joined to included. drop(is) forgets those that wait for which is(item) is
// true, with next only up to the first for which it is not.
//
// Text is meant for the field that was tapped before it. So an item with needs goes only when the one before it has gone: if
// that has leads and is canceled or fails, or cancel(is) takes it away, those with needs right behind it are forgotten too,
// and gone() of the first of them is called.
export function makeOutbox({ now = () => performance.now(), later = (f, ms) => setTimeout(f, ms) } = {}) {
  let queue = [];
  let busy = false;

  function pump() {
    if (busy || !queue.length) return;
    const item = queue.shift();
    const began = now();
    const rest = () => { busy = false; pump(); };
    const next = () => { const ms = (item.pause || 0) - (now() - began); if (ms > 0) later(rest, ms); else rest(); };
    busy = true;
    const lost = () => { if (item.leads) cancel(() => false, true); };
    Promise.resolve().then(item.run).then((v) => { if (v === CANCELED) lost(); item.ok(v); next(); }, (e) => { lost(); item.bad(e); next(); });
  }

  // now: the one that has just run is taken away as well
  function cancel(is, now = false) {
    let behind = now;
    let first = null;
    queue = queue.filter((q) => {
      if (is(q)) { behind = true; return false; }
      if (behind && q.needs) { first = first || q; return false; }
      behind = false;
      return true;
    });
    first?.gone?.();
  }

  return {
    add(item, first = false) {
      const last = first ? null : queue.at(-1);
      if (last && last.kind === item.kind && last.join?.(item)) return last.done;
      const mine = { ...item };
      mine.join = item.join && ((other) => item.join.call(mine, other));
      mine.run = () => item.run.call(mine);
      mine.done = new Promise((ok, bad) => Object.assign(mine, { ok, bad }));
      mine.done.catch(() => {}); // who adds it may not care
      if (first) queue.unshift(mine); else queue.push(mine);
      pump();
      return mine.done;
    },
    drop(is, next = false) {
      const end = next ? queue.findIndex((q) => !is(q)) : -1;
      queue = queue.filter((q, i) => !is(q) || (end >= 0 && i >= end));
    },
    cancel,
    count: (kind) => queue.filter((q) => q.kind === kind).length,
  };
}
