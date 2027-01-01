import { archiveInstance } from './actions.js';
import { h, btn, showError } from './dom.js';
import { quoted } from './format.js';
import { T } from './copy.js';
import { isSharedDisk } from './enginecaps.js';
import { instanceArchiveOffered, instance } from './store.js';
import { openDialog } from './ui.js';

export function openInstanceArchive(i = null) {
  if (!instanceArchiveOffered()) return;
  const exporting = i != null;
  const inst = exporting ? instance(i) : null;
  if (exporting && (!inst || inst.engine !== 'next' || inst.status !== 'offline' || inst.busy || isSharedDisk(inst.data_space))) return;

  const path = h('input', { class: 'input', type: 'text', id: 'archive-path', autocomplete: 'off', spellcheck: 'false', required: true });
  const title = !exporting && h('input', { class: 'input', type: 'text', id: 'archive-title', autocomplete: 'off' });
  const error = h('div', { class: 'form-error', hidden: true, role: 'alert' });
  const submit = btn('btn btn-primary', exporting ? T.job['export-instance'] : T.job['import-instance'], null, { type: 'submit' });
  const choose = window.modavdChooseInstanceArchive;
  const pick = choose && btn('btn btn-secondary', exporting ? T.archive.saveAs : T.archive.pick, async () => {
    pick.disabled = true;
    error.hidden = true;
    try {
      const selection = await choose(exporting ? 'save' : 'open');
      if (ctl.closed) return;
      if (selection?.failed) showError(error, { message: T.archive.pickFailed });
      else if (selection?.path) path.value = selection.path;
    } finally {
      pick.disabled = false;
    }
  });

  const ctl = openDialog({
    title: exporting ? T.archive.exportTitle(quoted(inst, i)) : T.job['import-instance'],
    sub: exporting ? T.archive.exportNote : T.archive.importNote,
    body: h('div', { class: 'dlg-body' },
      h('div', { class: 'fields' },
        h('label', { for: 'archive-path', text: T.archive.file }),
        h('div', { class: 'upd-inline' }, path, pick),
        title && h('label', { for: 'archive-title', text: T.archive.name }), title),
      h('p', { class: 'small', text: exporting ? T.archive.saveNote : T.archive.restoreNote }),
      error),
    form: true,
    actions: { ok: submit },
    async onSubmit() {
      if (ctl.busy || pick?.disabled) return;
      if (exporting && isSharedDisk(instance(i)?.data_space)) {
        showError(error, { message: T.disk.detach(i) });
        return;
      }
      // Explorer's Copy as path wraps the name in double quotes.
      const file = path.value.trim().replace(/^"([^"]*)"$/, '$1');
      if (!file.toLowerCase().endsWith('.modavd')) {
        showError(error, { message: T.archive.badFile });
        path.focus();
        return;
      }
      error.hidden = true;
      ctl.busy = submit.disabled = true;
      if (pick) pick.disabled = true;
      const job = await archiveInstance(i, file, title ? title.value.trim() : '', (e) => showError(error, e));
      ctl.busy = submit.disabled = false;
      if (pick) pick.disabled = false;
      if (job) ctl.close();
    },
  });
}
