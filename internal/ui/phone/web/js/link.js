// One long connection (the events, or one instance's pictures) that is opened again whenever it breaks.
//
// state: idle, not wanted; join, connecting, for so short a time that nothing is said about it; ok; retry, broken and
// being opened again (slow: for so long that a button is offered); lost, broken for good as far as anyone can tell. It
// goes on trying while lost too, only the page says so.

export const TIMES = { quiet: 1500, slow: 5000, lost: 30000 };

// waitOf: how long to wait before the n-th try in a row, a little uneven so that several pages do not come at once
export const waitOf = (n, random = Math.random) => Math.min(10000, 500 * 2 ** n) * (0.8 + 0.4 * random());

const CLOCK = { set: (f, ms) => setTimeout(f, ms), clear: (id) => clearTimeout(id) };

// makeLink: open({up, down}) starts a connection and returns a function that ends it; up says it works, down that it
// broke (or never came), down(true) that the computer closed it and nothing is to be expected. changed() is called whenever
// state or slow is another one.
export function makeLink({ open, changed = () => {}, clock = CLOCK, random = Math.random }) {
  const link = { state: 'idle', slow: false, start, stop, now, fail: () => broke() };
  let close = null;
  let turn = 0; // answers of an earlier connection are not listened to
  let tries = 0;
  let again = null;
  let stages = [];

  const set = (state, slow = false) => {
    if (link.state === state && link.slow === slow) return;
    link.state = state;
    link.slow = slow;
    changed();
  };
  const calm = () => { for (const id of stages) clock.clear(id); stages = []; };
  const end = () => { turn++; clock.clear(again); again = null; const f = close; close = null; f?.(); };
  function count(from) {
    calm();
    if (from === 'join') stages.push(clock.set(() => set('retry'), TIMES.quiet));
    stages.push(clock.set(() => set('retry', true), TIMES.slow), clock.set(() => set('lost'), TIMES.lost));
  }
  function connect() {
    end();
    const mine = turn;
    const stop = open({
      up() { if (mine !== turn) return; tries = 0; calm(); set('ok'); },
      down(gone) { if (mine === turn) broke(gone === true); },
    });
    if (mine === turn) close = stop;
    else stop?.(); // it broke while it was being opened
  }
  function broke(gone = false) {
    if (link.state === 'idle') return;
    end();
    if (gone) { calm(); set('lost'); } else if (link.state === 'ok') { count('join'); set('join'); }
    again = clock.set(connect, waitOf(tries++, random));
  }
  function start() {
    if (link.state !== 'idle') return;
    tries = 0;
    count('join');
    set('join');
    connect();
  }
  // now: at once, without waiting for the next try. asked: the user pressed the button, so it shows that it is trying;
  // otherwise (the page is in front again) a connection that worked is replaced without a word.
  function now(asked = false) {
    if (link.state === 'idle') { start(); return; }
    tries = 0;
    if (asked) { count('retry'); set('retry'); } else if (link.state === 'ok') { count('join'); set('join'); }
    connect();
  }
  function stop() {
    end();
    calm();
    set('idle');
  }
  return link;
}
