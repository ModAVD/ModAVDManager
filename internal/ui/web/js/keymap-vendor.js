import { api } from './api.js';
import { h, btn, showError } from './dom.js';
import { enumComma, t } from './i18n.js';
import { openDialog } from './ui.js';

export function openVendorKeymapImport(path, revision, onImport, download, next = false) {
  const vendor = h('select', { class: 'input' },
    h('option', { value: 'ldplayer', text: t('雷电') }),
    h('option', { value: 'mumu', text: t('MuMu（仅预览）') }));
  const mode = h('select', { class: 'input' },
    h('option', { value: 'file', text: t('方案文件') }),
    h('option', { value: 'installed', text: t('本机模拟器') }));
  const file = h('input', { type: 'file', hidden: true, accept: '.json,.cfg,.kmp' });
  const fileName = h('span', { role: 'status' });
  const fileField = h('div', { class: 'keymap-actions' }, file,
    btn('btn btn-secondary', t('选择方案文件…'), () => file.click()), fileName);
  file.addEventListener('change', () => { fileName.textContent = file.files[0]?.name || ''; });
  const install = h('select', { class: 'input' });
  const instance = h('select', { class: 'input' });
  const scheme = h('select', { class: 'input' });
  const installedFields = h('div', { hidden: true },
    h('div', { class: 'keymap-view' },
      h('label', null, t('安装目录'), install),
      h('label', null, t('源实例'), instance),
      h('label', null, t('方案'), scheme)));
  const dimension = () => h('input', { class: 'input', type: 'number', min: 1, max: 16384, required: true });
  const width = dimension();
  const height = dimension();
  const widthField = h('label', null, t('参考宽度'), width);
  const heightField = h('label', null, t('参考高度'), height);
  const qwerty = h('input', { type: 'checkbox' });
  const keyboardLayout = h('label', null, qwerty, ' ', t('源和目标的字母、数字使用美式 QWERTY 键位'));
  const rotation = h('select', { class: 'input', required: true });
  const error = h('div', { role: 'alert', class: 'form-error', hidden: true });
  const status = h('p', { role: 'status', class: 'dlg-sub' });
  const consent = h('input', { type: 'checkbox' });
  const consentText = h('span');
  const partial = h('label', { hidden: true }, consent, ' ', consentText);
  const selected = new Set();
  const rows = h('tbody');
  const report = h('div', { class: 'vendor-keymap-report', hidden: true },
    h('table', null,
      h('thead', null, h('tr', null, ...[t('操作编号'), t('原操作'), t('按键'), t('转换结果')].map(text => h('th', { scope: 'col', text })))),
      rows));
  const sourceDisplay = h('p', { class: 'dlg-sub' });
  let reviewed;

  const preview = btn('btn btn-secondary', t('预览转换'), () => run(async () => {
    invalidate();
    const fromInstall = mode.value === 'installed';
    const selectedFile = fromInstall ? null : file.files[0];
    const sourceHasSize = vendor.value === 'ldplayer';
    if (fromInstall ? !scheme.value : !selectedFile) throw new Error(t('请选择源方案。'));
    if (!sourceHasSize && (!rotation.value || !width.validity.valid || !height.validity.valid)) {
      throw new Error(t('填写原方案使用的画面尺寸和方向。'));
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
    const result = await api.post(path + '/vendor-preview?' + params, source);
    reviewed = { source, params, result };
    if (result.viewport) sourceDisplay.textContent = t('源画面 {width} × {height}，旋转 {rotation}°', result.viewport);
    rows.replaceChildren(...result.rows.map(row => previewRow(row, result.viewport,
      result.draftHash && row.rewrite && rewriteOption(row, chooseRewrite, next), next)));
    report.hidden = false;
    updateSelection();
  }));
  const apply = btn('btn btn-primary', t('导入方案'), () => run(async () => {
    if (!reviewed || (!partial.hidden && !consent.checked)) return;
    const params = new URLSearchParams(reviewed.params);
    if (consent.checked) params.set('allowPartial', '1');
    if (selected.size) {
      status.textContent = '';
      params.set('draftHash', reviewed.result.draftHash);
      for (const n of selected) params.append('rewrite', n);
      const res = await api.post(path + '/vendor-draft?' + params, reviewed.source, { raw: true });
      await download(res, 'ldplayer-modified.modavd-keymap.json');
      status.textContent = t('已请求下载。保存后可通过「导入方案」另行导入。');
      return;
    }
    if (!reviewed.result.candidate) return;
    params.set('revision', revision);
    if (reviewed.result.candidateHash) params.set('candidateHash', reviewed.result.candidateHash);
    if (reviewed.result.sourceHash) params.set('sourceHash', reviewed.result.sourceHash);
    const doc = await api.post(path + '/import?' + params, reviewed.source);
    onImport(doc);
    closeAfterImport = true;
  }));
  const fields = h('fieldset', { class: 'keymap-profiles' },
    h('div', { class: 'keymap-view' }, h('label', null, t('厂商方案来源'), vendor), h('label', null, t('读取方式'), mode)),
    fileField, installedFields,
    h('div', { class: 'keymap-view' }, widthField, heightField, h('label', null, t('参考旋转角度'), rotation)),
    keyboardLayout, sourceDisplay, report, partial);
  const ctl = openDialog({ title: t('导入厂商方案'), cls: 'dlg-vendor-keymap', beforeClose: () => !ctl.busy,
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
  vendor.addEventListener('change', updateVendorFields);
  updateVendorFields();
  invalidate();

  function updateVendorFields() {
    const ldplayer = vendor.value === 'ldplayer';
    widthField.hidden = heightField.hidden = ldplayer;
    keyboardLayout.hidden = !ldplayer;
    updateApply();
    const angles = ldplayer ? [0] : [0, 90, 180, 270];
    const options = angles.map(deg => h('option', { value: deg, text: deg + '°' }));
    if (!ldplayer) options.unshift(h('option', { value: '', text: t('选择方向') }));
    rotation.replaceChildren(...options);
    rotation.value = ldplayer ? '0' : '';
  }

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
    selected.clear();
    consent.checked = false;
    sourceDisplay.textContent = '';
    status.textContent = '';
    error.hidden = true;
    report.hidden = partial.hidden = true;
    updateApply();
  }

  function chooseRewrite(n, checked) {
    if (checked) selected.add(n);
    else selected.delete(n);
    error.hidden = true;
    updateSelection();
  }

  function updateSelection() {
    const { result } = reviewed;
    consent.checked = false;
    if (selected.size) {
      partial.hidden = !result.rows.some(row => !row.supported && !selected.has(row.row));
      consentText.textContent = t('省略其余无法转换的操作');
      status.textContent = t('另存可转换的操作和 {count} 项改写，不修改实例。', { count: selected.size });
    } else {
      partial.hidden = !result.candidate || !result.partial;
      consentText.textContent = t('仅导入可转换的操作');
      if (result.draftHash) status.textContent = t('勾选改写项后只能另存为文件，不会写入实例。');
      else if (result.candidate) status.textContent = t('导入会创建副本，当前启用的方案保持不变。');
      else if (vendor.value === 'ldplayer' && !qwerty.checked &&
               result.rows.some(row => row.reason === 'incompatible_retrigger' && row.key !== 'Space')) {
        status.textContent = t('如果源和目标都使用美式 QWERTY 键位，请确认布局并重新预览，查看能否改写。');
      } else status.textContent = vendor.value === 'mumu' ? t('此 MuMu 方案仅可预览。') : t('没有可导入的操作。');
    }
    updateApply();
  }

  function updateApply() {
    const result = reviewed?.result;
    apply.textContent = selected.size ? t('另存改写方案') : t('导入方案');
    apply.hidden = vendor.value === 'mumu' && !result?.candidate;
    apply.disabled = ctl.busy || (!result?.candidate && !selected.size) || (!partial.hidden && !consent.checked);
  }

  async function run(action) {
    if (ctl.busy) return;
    ctl.busy = fields.disabled = preview.disabled = apply.disabled = true;
    error.hidden = true;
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

function rewriteOption(row, choose, next) {
  const action = row.rewrite;
  let text;
  if (action.type === 'sequence' && action.steps?.length === 3) {
    const [first, wait, last] = action.steps;
    if (first?.type !== 'tap' || wait?.type !== 'wait' || last?.type !== 'tap') return null;
    text = t('改写为连续点按（点按 {first} 毫秒，等待 {wait} 毫秒，再点按 {last} 毫秒）。执行中重按会被忽略，失焦会停止。', {
      first: first.durationMs, wait: wait.durationMs, last: last.durationMs,
    });
  } else if (action.type === 'guestKey' && action.key === 'ESCAPE' && action.mode === 'hold') {
    text = next ? t('改写为按住 Android 返回。失焦或短按返回时会松开。')
      : t('改写为按住客体 Esc。长按可能重复，失焦或短按客体 Esc 时会松开。');
  } else return null;
  const check = h('input', { type: 'checkbox' });
  check.addEventListener('change', () => choose(row.row, check.checked));
  return h('div', null, h('label', null, check, ' ', text));
}

function previewRow(row, viewport, rewrite, next) {
  const kind = controlName(row.kind);
  const point = row.sourcePoint;
  const hasPoint = Array.isArray(point) && point.length === 2 && point.every(Number.isInteger)
    && point[0] >= 0 && point[0] < viewport?.width && point[1] >= 0 && point[1] < viewport?.height;
  const references = (row.references || []).map(({ key, row: target }) => Number.isInteger(target) && target > 0
    ? t('{key}（第 {row} 项）', { key: keyName(key), row: target })
    : keyName(key));
  const features = [...new Set((row.features || [])
    .filter(feature => feature !== 'key_reference' || references.length === 0)
    .map(featureName).filter(label => label && label !== kind))];
  const keys = [...new Set([row.key, row.secondKey, ...(row.keys || [])].filter(Boolean))];
  return h('tr', null,
    h('th', { scope: 'row', text: row.row }),
    h('td', null, kind,
      features.length > 0 && h('div', { text: features.join(enumComma()) }),
      references.length > 0 && h('div', { text: t('引用 {keys}', { keys: references.join(enumComma()) }) })),
    h('td', { text: keys.map(keyName).join(enumComma()) }),
    h('td', null, rowDecision(row, next),
      row.macroBasis && h('div', { text: t('宏基准 {width} × {height}', row.macroBasis) }),
      hasPoint && h('div', { text: t('源画面落点（{x}, {y}）', { x: point[0], y: point[1] }) }),
      row.macroTimeline?.length > 0 && macroTimeline(row.macroTimeline),
      ...(row.diagnostics || []).map(({ line, code }) => {
        const issue = macroDiagnostic(code);
        return issue && h('div', { text: t('宏第 {line} 行 · {issue}', { line, issue }) });
      }), rewrite));
}

function coordinate(value) {
  return Array.isArray(value) && value.length === 2 && value.every(n => Number.isSafeInteger(n) && n >= 0);
}

function macroTimeline(steps) {
  const details = h('details', null, h('summary', { text: t('宏步骤与累计等待') }));
  let phase;
  for (const step of steps) {
    if (step.phase !== phase) {
      phase = step.phase;
      details.append(h('strong', { text: phase === 'up' ? t('松开阶段') : t('按下阶段') }));
    }
    let action = step.op;
    if (step.key) {
      const key = keyName(step.key);
      action += ' ' + (Number.isInteger(step.targetRow) && step.targetRow > 0
        ? t('{key}（第 {row} 项）', { key, row: step.targetRow }) : key);
    }
    if (step.op === 'press-N') action = 'press-' + step.slot;
    if (step.op === 'wait') action = t('等待 {ms} 毫秒', { ms: step.waitMs });
    if (coordinate(step.from)) {
      action += ' (' + step.from.join(', ') + ')';
      if (coordinate(step.to)) action += ' → (' + step.to.join(', ') + ')';
    }
    if (step.touchTimeMs) action = t('{action}，时间参数 {ms} 毫秒', { action, ms: step.touchTimeMs });
    details.append(h('div', { text: t('第 {line} 行 · {ms} 毫秒 · {action}', {
      line: step.line, ms: step.offsetMs, action,
    }) }));
  }
  return details;
}

function controlName(kind) {
  switch (kind) {
    case 'ClassKeyboardPoint': return t('固定点');
    case 'ClassKeyboardCurve': return t('普通按键');
    case 'ClassKeyboardDisc': return t('方向盘');
    case 'ClassKeyboardDirection': return t('方向键');
    case 'ClassMouseDrag': return t('鼠标拖动');
    case 'ClassMouseDisc': return t('鼠标方向盘');
    case 'ClassKeyboardMacros':
    case 'Macro': return t('宏');
    case 'Click': return t('点击');
    case 'Joystick': return t('摇杆');
    case 'Aim': return t('瞄准');
    case 'Combo': return t('组合键');
    case 'Repeat': return t('连击');
    case 'Swipe': return t('滑动');
    default: return t('未知操作');
  }
}

function featureName(feature) {
  switch (feature) {
    case 'fixed_point': return t('固定点');
    case 'tap_sequence': return t('连续点按');
    case 'key_reference': return t('按键引用');
    case 'key_release': return t('松键步骤');
    case 'multi_touch': return t('多指触控');
    case 'mouse_input': return t('鼠标输入');
    default: return '';
  }
}

function keyName(code) {
  switch (code) {
    case 'Space': return t('空格');
    case 'BracketLeft': return '[';
    case 'BracketRight': return ']';
    case 'MouseLeft': return t('鼠标左键');
    case 'MouseRight': return t('鼠标右键');
    case 'MouseMiddle': return t('鼠标中键');
    case 'MouseBack': return t('鼠标后退键');
    case 'MouseForward': return t('鼠标前进键');
    default: return code.replace(/^(Key|Digit)/, '');
  }
}

function macroDiagnostic(code) {
  switch (code) {
    case 'unknown_instruction': return t('指令未获支持');
    case 'invalid_arguments': return t('指令参数无效');
    case 'unknown_key': return t('无法识别键名');
    case 'invalid_duration': return t('时长超出允许范围');
    case 'unmapped_touch_time': return t('touch 的第三个参数不能直接用作原生点按的触点持续时长');
    case 'unmapped_tap_retrigger': return t('尚未验证能同时保留短触点和密集重按的原生点按设置');
    case 'missing_size': return t('使用坐标前需要声明 size');
    case 'invalid_size': return t('size 的宽高无效');
    case 'duplicate_size': return t('重复的 size 声明');
    case 'misplaced_size': return t('size 必须放在宏的开头');
    case 'misplaced_ondown': return t('ondown 必须位于按下段开头');
    case 'duplicate_onup': return t('重复的 onup 指令');
    case 'unknown_viewport': return t('无法确定源画面尺寸');
    case 'unverified_size': return t('尺寸不同时的坐标换算尚未验证');
    case 'unverified_aspect_ratio': return t('纵横比不同时的坐标换算尚未验证');
    case 'invalid_geometry': return t('坐标超出宏的基准画面');
    case 'too_many_instructions': return t('宏的指令过多');
    case 'incompatible_shared_touch': return t('在雷电中，别名键与目标键共用一个触点，松开任一键就会抬起该触点');
    case 'missing_target': return t('未找到引用的按键');
    case 'ambiguous_target': return t('引用的按键对应多个操作');
    case 'self_reference': return t('宏引用了自身');
    case 'unsupported_target': return t('当前无法保留引用目标的操作或时序');
    case 'unmapped_contact_slots': return t('无法保留编号触点的共享和释放规则');
    case 'unmapped_cursor_input': return t('操作依赖当前光标位置，无法转换为固定点');
    default: return '';
  }
}

function rowDecision(row, next) {
  if (row.supported) return t('可转换');
  switch (row.reason) {
    case 'unsupported_trigger': return t('按键格式不受支持');
    case 'unsupported_options': return t('附加设置不受支持');
    case 'trigger_conflict': return t('与其他厂商操作共用同一按键');
    case 'invalid_geometry': return row.kind === 'ClassKeyboardDisc'
      ? t('摇杆中心或半径无效，整个摇杆必须在画面内')
      : t('点击位置必须在源画面内');
    case 'keyboard_layout_required': return t('需确认美式 QWERTY 键盘布局');
    case 'unverified_behavior': return t('该操作的行为尚未验证');
    case 'incompatible_shared_touch':
      return row.diagnostics?.some(d => d.code === row.reason) ? '' : macroDiagnostic(row.reason);
    case 'runtime_capability_required': return next ? t('当前实例未确认支持 Android 返回') : t('当前实例未确认支持客体 Escape');
    case 'incompatible_key_cancel': return t('雷电在失焦后仍保持 Escape 按下');
    case 'incompatible_retrigger': return t('运行时重按行为不兼容');
    default: return row.kind === 'ClassKeyboardDisc' ? t('此雷电方向盘模式不受支持') : t('操作类型不受支持');
  }
}
