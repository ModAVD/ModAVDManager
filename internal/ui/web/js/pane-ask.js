// What the pages that change the system of an instance share (pane-root.js, pane-ksu.js, pane-play.js, pane-gles.js,
// pane-bridge.js): one question at a time, and the button that asks it.

import { btn, attr } from './dom.js';
import { update } from './store.js';

// asker: which question is on the page. ask(name); clear(), nothing is asked any more; leave(back), the same after an
// answer: the focus goes to back, or stays in the panel when that is not there now
export function asker() {
  let now = '';
  return {
    is: (name) => now === name,
    any: () => !!now,
    ask(name) { now = name; update(); },
    clear() { now = ''; },
    leave(back) {
      now = '';
      update();
      requestAnimationFrame(() => {
        back?.focus({ preventScroll: true });
        if (!document.activeElement || document.activeElement === document.body) document.getElementById('pane')?.focus({ preventScroll: true });
      });
    },
  };
}

// wide: a button over the whole width. lock(button, off, why): it stays in sight and says why it does nothing
export function wide(kids, run, cls = 'btn-secondary') {
  const el = btn(`btn ${cls} is-wide`, kids, () => { if (el.getAttribute('aria-disabled') !== 'true') run(); });
  return el;
}
export function lock(el, off, why = '') {
  attr(el, 'aria-disabled', off ? 'true' : null);
  attr(el, 'title', (off && why) || null);
}
