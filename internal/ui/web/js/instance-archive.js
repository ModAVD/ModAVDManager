import { archiveInstance } from './actions.js';
import { h, btn, showError } from './dom.js';
import { quoted } from './format.js';
import { t } from './i18n.js';
import { instanceArchiveOffered, instance } from './store.js';
import { openDialog } from './ui.js';

export function openInstanceArchive(i = null) {
  if (!instanceArchiveOffered()) return;
  const exporting = i != null;
  const inst = exporting ? instance(i) : null;
  if (exporting && (!inst || inst.engine !== 'next' || inst.status !== 'offline' || inst.busy)) return;

  const path = h('input', { class: 'input', type: 'text', id: 'archive-path', autocomplete: 'off', spellcheck: 'false', required: true });
  const title = !exporting && h('input', { class: 'input', type: 'text', id: 'archive-title', autocomplete: 'off' });
  const error = h('div', { class: 'form-error', hidden: true, role: 'alert' });
  const submit = btn('btn btn-primary', exporting ? t('导出实例') : t('导入实例'), null, { type: 'submit' });
  const choose = window.modavdChooseInstanceArchive;
  const pick = choose && btn('btn btn-secondary', exporting ? t('另存为…') : t('选择备份文件…'), async () => {
    pick.disabled = true;
    error.hidden = true;
    try {
      const selection = await choose(exporting ? 'save' : 'open');
      if (ctl.closed) return;
      if (selection?.failed) showError(error, { message: t('无法打开文件选择器，可以直接粘贴本机路径。') });
      else if (selection?.path) path.value = selection.path;
    } finally {
      pick.disabled = false;
    }
  });

  const ctl = openDialog({
    title: exporting ? t('导出{who}', { who: quoted(inst, i) }) : t('导入实例'),
    sub: exporting ? t('备份含游戏和客体数据，可能包含登录状态，请勿公开分享。')
      : t('只导入可信的备份。会用空闲编号新建实例，不覆盖已有实例。'),
    body: h('div', { class: 'dlg-body' },
      h('div', { class: 'fields' },
        h('label', { for: 'archive-path', text: t('本机 .modavd 路径') }),
        h('div', { class: 'upd-inline' }, path, pick),
        title && h('label', { for: 'archive-title', text: t('新实例名称（选填）') }), title),
      h('p', { class: 'small', text: exporting ? t('选择新文件名，已有文件不会被覆盖。')
        : t('需要相同的原版系统镜像；导入完成后，新实例保持关机。') }),
      error),
    form: true,
    actions: { ok: submit },
    async onSubmit() {
      if (ctl.busy || pick?.disabled) return;
      // Explorer's Copy as path wraps the name in double quotes.
      const file = path.value.trim().replace(/^"([^"]*)"$/, '$1');
      if (!file.toLowerCase().endsWith('.modavd')) {
        showError(error, { message: t('请选择本机 .modavd 文件的完整路径') });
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
