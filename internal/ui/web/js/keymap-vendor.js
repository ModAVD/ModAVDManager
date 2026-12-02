import { api } from './api.js';
import { h, btn, showError } from './dom.js';
import { t } from './i18n.js';
import { openDialog } from './ui.js';

export function openVendorKeymapImport(path, revision, onImport) {
  const vendor = h('select', { class: 'input' },
    h('option', { value: 'mumu', text: 'MuMu' }),
    h('option', { value: 'ldplayer', text: t('雷电') }));
  const file = h('input', { type: 'file', class: 'input', accept: '.json,.cfg,.kmp' });
  const dimension = () => h('input', { class: 'input', type: 'number', min: 1, max: 16384, required: true });
  const width = dimension();
  const height = dimension();
  const rotation = h('select', { class: 'input', required: true },
    h('option', { value: '', text: t('选择方向') }),
    ...[0, 90, 180, 270].map(deg => h('option', { value: deg, text: deg + '°' })));
  const error = h('div', { role: 'alert', class: 'form-error', hidden: true });
  const status = h('p', { role: 'status', class: 'dlg-sub' });
  const consent = h('input', { type: 'checkbox' });
  const partial = h('label', { hidden: true }, consent, ' ', t('仅导入可转换的操作'));
  const rows = h('tbody');
  const report = h('div', { class: 'vendor-keymap-report', hidden: true },
    h('table', null,
      h('thead', null, h('tr', null, ...[t('操作编号'), t('原操作'), t('按键'), t('转换结果')].map(text => h('th', { scope: 'col', text })))),
      rows));
  const summary = h('p', { class: 'dlg-sub', role: 'status' });
  let reviewed;

  const preview = btn('btn', t('预览转换'), () => run(async () => {
    invalidate();
    const selectedFile = file.files[0];
    if (!selectedFile || !width.validity.valid || !height.validity.valid || !rotation.value) {
      throw new Error(t('请选择方案文件并填写源画面宽高与方向。'));
    }
    if (selectedFile.size > 8 * 1024 * 1024) throw new Error(t('方案文件超过 8 MiB'));
    const source = new Blob([await selectedFile.arrayBuffer()]);
    const params = new URLSearchParams({ vendor: vendor.value, width: width.value, height: height.value, rotation: rotation.value });
    const result = await api.post('/api/keymap/vendor-preview?' + params, source);
    reviewed = { source, params, result };
    const family = result.source === 'mumu' ? 'MuMu JSON' : 'LDPlayer KMP';
    summary.textContent = t('格式 {family}，来源版本未知', { family });
    rows.replaceChildren(...result.rows.map(row => h('tr', null, ...[
      row.row, row.kind === 'unknown' ? t('未知操作') : row.kind, row.key || '', rowDecision(row),
    ].map(text => h('td', { text })))));
    partial.hidden = !result.candidate || !result.partial;
    report.hidden = false;
    if (!result.candidate) status.textContent = t('没有可导入的操作。');
    updateApply();
  }));
  const apply = btn('btn btn-primary', t('导入方案'), () => run(async () => {
    if (!reviewed?.result.candidate || (reviewed.result.partial && !consent.checked)) return;
    const params = new URLSearchParams(reviewed.params);
    params.set('revision', revision);
    if (consent.checked) params.set('allowPartial', '1');
    const doc = await api.post(path + '/import?' + params, reviewed.source);
    onImport(doc);
    closeAfterImport = true;
  }));
  const fields = h('fieldset', { class: 'keymap-profiles' },
    h('div', { class: 'keymap-view' }, h('label', null, t('厂商方案来源'), vendor)),
    h('label', null, t('方案文件'), file),
    h('div', { class: 'keymap-view' },
      h('label', null, t('参考宽度'), width), h('label', null, t('参考高度'), height), h('label', null, t('参考旋转角度'), rotation)),
    h('p', { class: 'dlg-sub', text: t('填写原方案使用的画面尺寸和方向。') }),
    summary, report, partial,
    h('p', { class: 'dlg-sub', text: t('导入采用工作位置和 ModAVD 的提示样式。包名用于分类。') }));
  const ctl = openDialog({ title: t('导入厂商方案'), beforeClose: () => !ctl.busy,
    body: h('div', { class: 'dlg-body' }, fields, status, error),
    actions: { left: preview, ok: apply } });
  let closeAfterImport = false;

  for (const input of [vendor, file, width, height, rotation]) {
    input.addEventListener('input', invalidate);
    input.addEventListener('change', invalidate);
  }
  consent.addEventListener('change', updateApply);
  updateApply();

  function invalidate() {
    reviewed = undefined;
    consent.checked = false;
    summary.textContent = '';
    status.textContent = '';
    error.hidden = true;
    report.hidden = partial.hidden = true;
    updateApply();
  }

  function updateApply() {
    apply.disabled = !reviewed?.result.candidate || (reviewed.result.partial && !consent.checked);
  }

  async function run(action) {
    if (ctl.busy) return;
    ctl.busy = fields.disabled = preview.disabled = apply.disabled = true;
    error.hidden = true;
    status.textContent = '';
    try {
      await action();
    } catch (e) {
      showError(error, e);
    } finally {
      ctl.busy = fields.disabled = preview.disabled = false;
      updateApply();
      if (closeAfterImport) ctl.close();
    }
  }
}

function rowDecision(row) {
  if (row.supported) return t('可转换');
  switch (row.reason) {
    case 'unsupported_trigger': return t('按键格式不受支持');
    case 'unsupported_options': return t('附加设置不受支持');
    case 'trigger_conflict': return t('与其他厂商操作共用同一按键');
    case 'unverified_behavior': return t('该操作的行为尚未验证');
    default: return t('操作类型不受支持');
  }
}
