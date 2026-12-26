// The desk without any card: no instance yet, or the list cannot be read. The mountains over the whole of it, and the sun is
// the button.

import { T } from './copy.js';
import { h, icon, setText } from './dom.js';
import { landscape } from './land.js';

const lines = (e) => [e.message, e.advice].filter(Boolean).join('\n');

// initBlank(box, {none, failed, retry}): none and failed are the two of them in index.html
export function initBlank({ box, none, failed, retry }) {
  none.prepend(landscape(4).el); // the peak to the right, clear of the words
  const why = h('p');
  let busy = false;
  const again = h('button', { class: 'sun', type: 'button', title: T.act.retry, 'aria-label': T.act.retry, onclick: async () => {
    if (busy) return;
    busy = true;
    again.setAttribute('aria-busy', 'true');
    try { await retry(); } finally {
      busy = false;
      again.removeAttribute('aria-busy');
    }
  } }, icon('refresh'));
  failed.append(landscape(4).el, again, h('h2', { text: T.empty.bad }), why);

  // what: 'none', 'failed' or '' (there are cards); error: why the list could not be read
  return (what, error) => {
    none.hidden = what !== 'none';
    failed.hidden = what !== 'failed';
    box.hidden = !what;
    // the back end does not answer: that has a sentence of its own. Else it has said why
    if (what === 'failed') setText(why, !error || error.code === 'network' ? T.empty.badNote : lines(error) || T.empty.badNote);
  };
}
