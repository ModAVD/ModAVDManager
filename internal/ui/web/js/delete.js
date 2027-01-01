// 删除 where there is no panel to ask in: the button of a card, and the status line. The settings page asks in its own place
// (pane-settings.js) with the same words.

import { T } from './copy.js';
import { h, icon, attr, setText } from './dom.js';
import * as A from './actions.js';
import { instance, subscribe } from './store.js';
import { openDialog } from './ui.js';
import { label } from './format.js';
import { storageAction } from './cardlook.js';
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

// Bind the confirmation to the action that was clicked. Never turn unregister into delete or vice versa.
export function openStorageAction(i, act) {
  const inst = instance(i);
  if (!inst?.storage_unavailable) return;
  const power = storageAction(inst);
  if (power.off || power.act !== act) return;
  const resume = act === 'resume-delete';
  const localId = inst.local_removal_id;
  const pendingId = inst.delete_pending_id;
  if (pendingId !== undefined && (!resume || localId !== undefined || typeof pendingId !== 'string' || !pendingId)) return;
  if (localId !== undefined && (!resume || typeof localId !== 'string' || !localId)) return;
  const name = label(inst);
  const ask = resume ? T.storage.resumeAsk(name) : T.storage.ask(name);
  const ok = h('button', { class: 'btn btn-danger', type: 'submit', text: power.text });
  const box = errorBox();
  const since = performance.now();
  const ctl = openDialog({
    title: power.text, sub: name, cls: 'dlg-delete', form: true, focus: '.dlg-foot .btn-ghost', alert: true, desc: 'd-text',
    lead: h('span', { class: 'dlg-lead tone-err' }, icon(power.icon)),
    body: h('div', { class: 'dlg-body' }, h('p', { class: 'danger-text', id: 'd-text' }, power.why, h('br'), ask), box),
    actions: { ok },
    onSubmit() {
      if (!eligible()) return ctl.close();
      if (performance.now() - since < ASK_MS) return;
      return submit(ctl, ok, resume ? T.multi.deleting : T.storage.forgetting, box, async () => {
        if (resume) await A.resumeStorageDelete(i, localId, pendingId);
        else await A.forgetStorage(i);
        return { icon: power.icon, title: resume ? T.done.deleted(name) : T.storage.forgotten(name) };
      }, sync);
    },
  });
  function eligible() {
    const now = instance(i);
    if (!now?.storage_unavailable || !!now.storage_root_moved !== !!inst.storage_root_moved || label(now) !== name) return false;
    if (now.local_removal_id !== localId || now.delete_pending_id !== pendingId) return false;
    const current = storageAction(now);
    return !current.off && current.act === act;
  }
  function sync() {
    if (!ctl.busy && !eligible()) ctl.close();
  }
  ctl.onClose.push(subscribe(sync));
  sync();
}
