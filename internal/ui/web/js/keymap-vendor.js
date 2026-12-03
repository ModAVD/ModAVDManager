import { api } from './api.js';
import { h, btn, showError } from './dom.js';
import { t } from './i18n.js';
import { openDialog } from './ui.js';

export function openVendorKeymapImport(path, revision, onImport) {
  const vendor = h('select', { class: 'input' },
    h('option', { value: 'mumu', text: 'MuMu' }),
    h('option', { value: 'ldplayer', text: t('雷电') }));
  const mode = h('select', { class: 'input' },
    h('option', { value: 'file', text: t('方案文件') }),
    h('option', { value: 'installed', text: t('本机模拟器') }));
  const file = h('input', { type: 'file', class: 'input', accept: '.json,.cfg,.kmp' });
  const fileField = h('label', null, t('方案文件'), file);
  const install = h('select', { class: 'input' });
  const instance = h('select', { class: 'input' });
  const scheme = h('select', { class: 'input' });
  const shared = h('p', { class: 'dlg-sub' });
  const installedFields = h('div', { hidden: true },
    h('div', { class: 'keymap-view' },
      h('label', null, t('安装目录'), install),
      h('label', null, t('源实例'), instance),
      h('label', null, t('方案'), scheme)), shared);
  const dimension = () => h('input', { class: 'input', type: 'number', min: 1, max: 16384, required: true });
  const width = dimension();
  const height = dimension();
  const widthField = h('label', null, t('参考宽度'), width);
  const heightField = h('label', null, t('参考高度'), height);
  const referenceNote = h('p', { class: 'dlg-sub' });
  const qwerty = h('input', { type: 'checkbox' });
  const keyboardLayout = h('label', null, qwerty, ' ', t('源和目标的字母、数字使用美式 QWERTY 键位'));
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
  const sourceDisplay = h('p', { class: 'dlg-sub' });
  let reviewed;

  const preview = btn('btn', t('预览转换'), () => run(async () => {
    invalidate();
    const fromInstall = mode.value === 'installed';
    const selectedFile = fromInstall ? null : file.files[0];
    const sourceHasSize = vendor.value === 'ldplayer';
    if ((!fromInstall && !selectedFile) || (fromInstall && !scheme.value) || !rotation.value ||
        (!sourceHasSize && (!width.validity.valid || !height.validity.valid))) {
      throw new Error(t('请选择源方案并填写参考画面。'));
    }
    let source;
    const params = new URLSearchParams({ vendor: vendor.value, rotation: rotation.value });
    if (fromInstall) {
      params.set('sourceInstall', install.value);
      params.set('sourceIndex', instance.value);
      params.set('sourceFile', scheme.value);
    } else {
      if (selectedFile.size > 8 * 1024 * 1024) throw new Error(t('方案文件超过 8 MiB'));
      source = new Blob([await selectedFile.arrayBuffer()]);
    }
    if (!sourceHasSize) {
      params.set('width', width.value);
      params.set('height', height.value);
    } else if (qwerty.checked) {
      params.set('keyboardLayout', 'us-qwerty');
    }
    const result = await api.post('/api/keymap/vendor-preview?' + params, source);
    reviewed = { source, params, result };
    const family = result.source === 'mumu' ? 'MuMu JSON' : 'LDPlayer KMP';
    summary.textContent = t('格式 {family}，来源版本未知', { family });
    if (result.viewport) sourceDisplay.textContent = t('源画面 {width} × {height}，旋转 {rotation}°', result.viewport);
    rows.replaceChildren(...result.rows.map(row => h('tr', null, ...[
      row.row, row.kind === 'unknown' ? t('未知操作') : row.kind,
      [...new Set([row.key, row.secondKey, ...(row.keys || [])].filter(Boolean))].join(', '), rowDecision(row),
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
    if (reviewed.result.sourceHash) params.set('sourceHash', reviewed.result.sourceHash);
    const doc = await api.post(path + '/import?' + params, reviewed.source);
    onImport(doc);
    closeAfterImport = true;
  }));
  const fields = h('fieldset', { class: 'keymap-profiles' },
    h('div', { class: 'keymap-view' }, h('label', null, t('厂商方案来源'), vendor), h('label', null, t('读取方式'), mode)),
    fileField, installedFields,
    h('div', { class: 'keymap-view' }, widthField, heightField, h('label', null, t('参考旋转角度'), rotation)),
    referenceNote, keyboardLayout, summary, sourceDisplay, report, partial,
    h('p', { class: 'dlg-sub', text: t('导入采用工作位置和 ModAVD 的提示样式。包名用于分类。') }));
  const ctl = openDialog({ title: t('导入厂商方案'), beforeClose: () => !ctl.busy,
    body: h('div', { class: 'dlg-body' }, fields, status, error),
    actions: { left: preview, ok: apply } });
  let closeAfterImport = false;

  for (const input of [vendor, mode, file, install, instance, scheme, width, height, rotation, qwerty]) {
    input.addEventListener('input', invalidate);
    input.addEventListener('change', invalidate);
  }
  for (const source of [vendor, mode, file, install, instance, scheme]) {
    source.addEventListener('change', () => { qwerty.checked = false; });
  }
  for (const source of [vendor, mode]) {
    source.addEventListener('change', () => {
      fileField.hidden = mode.value === 'installed';
      installedFields.hidden = !fileField.hidden;
      if (!installedFields.hidden) return loadInstalls();
    });
  }
  install.addEventListener('change', () => {
    setOptions(instance, t('选择实例'));
    setOptions(scheme, t('选择方案'));
    if (install.value) return run(async () => {
      const result = await list({ sourceInstall: install.value });
      setOptions(instance, t('选择实例'), result.map(row => [row.index, row.name ? `${row.index} · ${row.name}` : row.index]));
      if (!result.length) noSources();
    });
  });
  instance.addEventListener('change', () => {
    setOptions(scheme, t('选择方案'));
    if (instance.value) return run(async () => {
      const result = await list({ sourceInstall: install.value, sourceIndex: instance.value });
      setOptions(scheme, t('选择方案'), result.map(row => [row.id, row.name]));
      if (!result.length) noSources();
    });
  });
  consent.addEventListener('change', updateApply);
  invalidate();

  function setOptions(select, placeholder, choices = []) {
    select.replaceChildren(h('option', { value: '', text: placeholder }),
      ...choices.map(([value, text]) => h('option', { value, text })));
    select.value = '';
    select.disabled = !choices.length;
  }

  function loadInstalls() {
    setOptions(install, t('选择安装'));
    setOptions(instance, t('选择实例'));
    setOptions(scheme, t('选择方案'));
    return run(async () => {
      const result = await list();
      setOptions(install, t('选择安装'), result.map(row => [row.id, row.path]));
      if (!result.length) noSources();
    });
  }

  function list(selection = {}) {
    return api.get('/api/keymap/vendor-sources?' + new URLSearchParams({ vendor: vendor.value, ...selection }));
  }

  function noSources() {
    status.textContent = t('没有找到可选项。可以切换到方案文件手动导入。');
  }

  function invalidate() {
    reviewed = undefined;
    consent.checked = false;
    summary.textContent = sourceDisplay.textContent = '';
    widthField.hidden = heightField.hidden = vendor.value === 'ldplayer';
    keyboardLayout.hidden = !widthField.hidden;
    referenceNote.textContent = widthField.hidden ? t('从雷电方案读取画面尺寸，请选择源画面方向。')
      : t('填写原方案使用的画面尺寸和方向。');
    shared.textContent = vendor.value === 'ldplayer' ? t('方案在同一安装的实例间共享。列表按源实例记录的应用筛选。')
      : t('列表显示该安装共享的方案，与源实例安装的应用无关。');
    status.textContent = '';
    error.hidden = true;
    report.hidden = partial.hidden = true;
    updateApply();
  }

  function updateApply() {
    apply.disabled = !reviewed?.result.candidate || (!!reviewed.result.partial && !consent.checked);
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
  if (row.supported) {
    return row.kind === 'ClassKeyboardDisc' ? t('可转换，需使用支持雷电方向盘的模拟器。') : t('可转换');
  }
  switch (row.reason) {
    case 'unsupported_trigger': return t('按键格式不受支持');
    case 'unsupported_options': return t('附加设置不受支持');
    case 'trigger_conflict': return t('与其他厂商操作共用同一按键');
    case 'invalid_geometry': return t('摇杆中心或半径无效，整个摇杆必须在画面内');
    case 'keyboard_layout_required': return t('需确认美式 QWERTY 键盘布局');
    case 'unverified_behavior': return t('该操作的行为尚未验证');
    default: return row.kind === 'ClassKeyboardDisc' ? t('此雷电方向盘模式不受支持') : t('操作类型不受支持');
  }
}
