import { api } from './api.js';
import { h, btn, showError } from './dom.js';
import { t } from './i18n.js';
import { instance } from './store.js';
import { quoted } from './format.js';
import { openDialog, toastError } from './ui.js';

export async function openKeymap(i) {
  const path = '/api/instances/' + i + '/keymap';
  let doc;
  try { doc = await api.get(path); } catch (e) { toastError(e); return; }
  const list = h('select', { class: 'input', 'aria-label': t('方案') });
  const enabled = h('input', { type: 'checkbox' });
  const error = h('div', { class: 'form-error', role: 'alert', hidden: true });
  const status = h('p', { class: 'dlg-sub', role: 'status' });
  const file = h('input', { type: 'file', accept: '.modavd-keymap.json,.json', hidden: true });
  const importBtn = btn('btn', t('导入方案'), () => file.click());
  const exportBtn = btn('btn', t('导出所选方案'), () => run(async () => {
    const res = await api.get(path + '/export?profile=' + encodeURIComponent(list.value), { raw: true });
    const url = URL.createObjectURL(await res.blob());
    const a = h('a', { href: url, download: 'profile.modavd-keymap.json' });
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 10000);
  }));
  const save = btn('btn btn-primary', t('保存'), () => run(async () => {
    doc = await api.put(path + '?revision=' + doc.revision,
      { ...doc, activeProfileId: list.value, enabled: enabled.checked });
    render(t('已保存。实际生效状态可在模拟器窗口查看。'));
  }));
  const reload = btn('btn', t('重新加载'), () => run(async () => {
    doc = await api.get(path);
    render('');
  }));
  const controls = h('fieldset', { class: 'keymap-profiles', 'aria-label': t('方案') }, list,
    h('label', null, enabled, ' ', t('启用所选方案')), file,
    h('div', { class: 'keymap-actions' }, importBtn, exportBtn, reload, save));
  openDialog({ title: t('按键映射'), sub: quoted(instance(i), i),
    body: h('div', { class: 'dlg-body' }, controls, status, error,
      h('p', { class: 'dlg-sub', text: t('在带窗口实例的标题栏打开按键映射，可在游戏画面上编辑。') })) });

  async function run(action) {
    if (controls.disabled) return;
    controls.disabled = true;
    error.hidden = true;
    status.textContent = '';
    try { await action(); } catch (e) { showError(error, e); }
    finally { controls.disabled = false; }
  }
  function render(message) {
    list.replaceChildren(h('option', { value: '', text: t('未选择方案') }),
      ...doc.profiles.map(p => h('option', { value: p.id, text: p.name })));
    list.value = doc.activeProfileId;
    enabled.checked = doc.enabled;
    updateButtons();
    status.textContent = message;
  }
  function updateButtons() {
    exportBtn.disabled = !list.value;
    enabled.disabled = !list.value;
    if (!list.value) enabled.checked = false;
    save.disabled = doc.activeProfileId === list.value && doc.enabled === enabled.checked;
    importBtn.disabled = !save.disabled;
  }
  file.onchange = () => {
    const source = file.files[0];
    file.value = '';
    if (source) run(async () => {
      if (source.size > 8 * 1024 * 1024) throw new Error(t('方案文件超过 8 MiB'));
      doc = await api.post(path + '/import?revision=' + doc.revision, source);
      render(t('已导入方案副本。'));
    });
  };
  list.onchange = enabled.onchange = updateButtons;
  render('');
}
