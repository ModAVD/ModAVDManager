// 删除 where there is no panel to ask in: the button of a card, and the status line. The settings page asks in its own place
// (pane-settings.js) with the same words.

import { T } from './copy.js';
import { h, icon, attr, setText } from './dom.js';
import * as A from './actions.js';
import { instance, subscribe } from './store.js';
import { openDialog } from './ui.js';
import { label } from './format.js';
import { removal } from './inst-rows.js';
import { errorBox, submit } from './forms.js';
import { ASK_MS } from './pane-parts.js';

export function openDelete(i) {
  const inst = instance(i);
  if (!inst) return;
  const text = h('p', { class: 'danger-text', id: 'd-text' });
  const word = h('span');
  const ok = h('button', { class: 'btn btn-danger', type: 'submit' }, word);
  const box = errorBox();
  let since = 0; // the dialog has just come, or 关机 has turned into 删除 under the pointer: a click right then is not meant for that
  const ctl = openDialog({
    title: T.act.del, sub: label(inst), cls: 'dlg-delete', form: true, focus: '.dlg-foot .btn-ghost', alert: true, desc: 'd-text',
    lead: h('span', { class: 'dlg-lead tone-err' }, icon('trash')),
    body: h('div', { class: 'dlg-body' }, text, box),
    actions: { ok },
    onSubmit() {
      const x = removal(instance(i));
      if (x.disabled || x.yes !== word.textContent || performance.now() - since < ASK_MS) return undefined;
      if (!x.ok) return x.run();
      const name = label(instance(i));
      return submit(ctl, ok, T.multi.deleting, box, async () => {
        await A.remove(i);
        return { icon: 'trash', title: T.done.deleted(name) };
      }, sync);
    },
  });
  function sync() {
    const now = instance(i);
    if (ctl.busy) return;
    if (!now) return void ctl.close();
    const x = removal(now);
    setText(text, x.text);
    if (word.textContent !== x.yes) since = performance.now();
    setText(word, x.yes);
    attr(ok, 'class', 'btn ' + (x.ok ? 'btn-danger' : 'btn-primary'));
    attr(ok, 'aria-disabled', x.disabled ? 'true' : null);
  }
  ctl.onClose.push(subscribe(sync));
  sync();
}
