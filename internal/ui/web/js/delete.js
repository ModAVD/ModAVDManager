// 删除 where there is no panel to ask in: the button of a card, and the status line. The settings page asks in its own place
// (pane-settings.js) with the same words.

import { T } from './copy.js';
import { h, icon, attr, setText } from './dom.js';
import * as A from './actions.js';
import { instance, subscribe } from './store.js';
import { openDialog } from './ui.js';
import { label } from './format.js';
import { canForgetStorage } from './cardlook.js';
import { removal } from './inst-rows.js';
import { errorBox, submit } from './forms.js';
import { ASK_MS } from './pane-parts.js';

export function openDelete(i) {
  const inst = instance(i);
  if (!inst || inst.storage_unavailable) return;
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
      const now = instance(i);
      if (!now || now.storage_unavailable) return ctl.close();
      const x = removal(now);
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
    if (!now || now.storage_unavailable) return void ctl.close();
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

// This can only unregister an unavailable instance. Never turn it into a delete if the drive returns.
export function openForgetStorage(i) {
  const inst = instance(i);
  if (!inst || !canForgetStorage(inst)) return;
  const name = label(inst);
  const why = inst.storage_root_moved ? T.storage.original : T.storage.check;
  const ok = h('button', { class: 'btn btn-danger', type: 'submit', text: T.storage.forget });
  const box = errorBox();
  const since = performance.now();
  const ctl = openDialog({
    title: T.storage.forget, sub: name, cls: 'dlg-delete', form: true, focus: '.dlg-foot .btn-ghost', alert: true, desc: 'd-text',
    lead: h('span', { class: 'dlg-lead tone-err' }, icon('minus')),
    body: h('div', { class: 'dlg-body' }, h('p', { class: 'danger-text', id: 'd-text' }, why, h('br'), T.storage.ask(name)), box),
    actions: { ok },
    onSubmit() {
      if (!eligible()) return ctl.close();
      if (performance.now() - since < ASK_MS) return;
      return submit(ctl, ok, T.storage.forgetting, box, async () => {
        await A.forgetStorage(i);
        return { icon: 'minus', title: T.storage.forgotten(name) };
      }, sync);
    },
  });
  function eligible() {
    const now = instance(i);
    return now && canForgetStorage(now) && !!now.storage_root_moved === !!inst.storage_root_moved && label(now) === name;
  }
  function sync() {
    if (!ctl.busy && !eligible()) ctl.close();
  }
  ctl.onClose.push(subscribe(sync));
  sync();
}
