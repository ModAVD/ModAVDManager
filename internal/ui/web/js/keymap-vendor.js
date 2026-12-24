import { api } from './api.js';
import { h, btn, showError } from './dom.js';
import { enumComma, t } from './i18n.js';
import { openDialog } from './ui.js';
import { T } from './copy.js';
import { inspectBindings } from './keymap-bindings.js';

// Keep reports independent of file names, input text, key codes, coordinates
// and the identifiers used to authorize an import.
export function conversionReport(result, decisions) {
  const counts = { direct: 0, pending: 0, rewrite: 0, preview: 0 };
  const rows = result.rows.map((row, i) => {
    const decision = decisions[i];
    counts[decision]++;
    return { row: row.row, decision, reason: row.reason,
      description: row.supported ? undefined : rowDecision(row, true),
      diagnostics: row.diagnostics?.map(({ line, code }) => ({ line, code, description: macroDiagnostic(code) })),
      references: row.references?.map(ref => ref.row).filter(n => Number.isInteger(n) && n > 0) };
  });
  return { format: 'modavd-keymap-report', version: 1, source: result.source, family: result.family,
    sourceVersion: result.sourceVersion, counts, rows };
}

// start: what the page 从其他模拟器导入 has chosen: {vendor, install, index, scheme, upload: {name, data}, qwerty}
export function openVendorKeymapImport(path, revision, onImport, download, next = false, start = null) {
  const vendor = h('select', { class: 'input' },
    h('option', { value: 'ldplayer', text: t('雷电') }),
    h('option', { value: 'mumu', text: t('MuMu（仅预览）') }));
  const macroOption = h('option', { value: 'macro', text: t('粘贴雷电宏（仅预览）') });
  const mode = h('select', { class: 'input' },
    h('option', { value: 'file', text: t('方案文件') }),
    h('option', { value: 'installed', text: t('本机模拟器') }), next && macroOption);
  const macro = h('textarea', { class: 'input keymap-macro', rows: 6, spellcheck: 'false', hidden: true,
    'aria-label': t('雷电宏文本'), placeholder: t('粘贴雷电宏文本，保留原始行号') });
  const macroReport = h('div', { class: 'vendor-keymap-report', hidden: true });
  const file = h('input', { type: 'file', hidden: true, accept: '.json,.cfg,.kmp' });
  const fileName = h('span', { role: 'status' });
  const fileField = h('div', { class: 'keymap-actions' }, file,
    btn('btn btn-secondary', t('选择方案文件…'), () => file.click()), fileName);
  let upload = null;
  file.addEventListener('change', () => { upload = null; fileName.textContent = file.files[0]?.name || ''; });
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
  const qwerty = h('input', { type: 'checkbox' });
  const keyboardLayout = h('label', null, qwerty, ' ', t('源和目标的字母、数字使用美式 QWERTY 键位'));
  const rotation = h('select', { class: 'input', required: true });
  const display = h('div', { class: 'keymap-view' }, h('label', null, t('参考宽度'), width),
    h('label', null, t('参考高度'), height), h('label', null, t('参考旋转角度'), rotation));
  const error = h('div', { role: 'alert', class: 'form-error', hidden: true });
  const status = h('p', { role: 'status', class: 'dlg-sub' });
  const consent = h('input', { type: 'checkbox' });
  const consentText = h('span');
  const partial = h('label', { hidden: true }, consent, ' ', consentText);
  const onlyMacros = h('input', { type: 'checkbox' });
  const macroScope = h('label', { hidden: true }, onlyMacros, ' ', t('仅另存选中的连续点按宏，不带按键绑定'));
  onlyMacros.addEventListener('change', updateSelection);
  const selected = new Set();
  const filter = h('select', { class: 'input', 'aria-label': t('筛选预览') },
    ...[['all', t('全部操作')], ['macro', t('只看宏')], ['pending', t('待处理')],
      ['rewrite', t('可改写')], ['preview', t('仅预览')]].map(([value, text]) => h('option', { value, text })));
  const search = h('input', { class: 'input', type: 'search', placeholder: t('搜索按键'), 'aria-label': t('搜索按键') });
  const filtered = h('span', { class: 'dlg-sub', role: 'status' });
  const positions = btn('btn btn-secondary', t('查看可转换点位…'), () => inspectBindings(reviewed.result.candidate.profiles[0]));
  const exportReport = btn('btn btn-secondary', t('导出报告'), () => run(async () => {
    if (!reviewed) return;
    const blob = new Blob([JSON.stringify(reviewed.report, null, 2) + '\n'], { type: 'application/json' });
    await download(blob, 'keymap-report.json');
  }));
  const filters = h('div', { class: 'keymap-filters', hidden: true }, filter, search, positions, exportReport, filtered);
  filter.addEventListener('change', filterRows);
  search.addEventListener('input', filterRows);
  const rows = h('tbody');
  const report = h('div', { class: 'vendor-keymap-report', hidden: true },
    h('table', null,
      h('thead', null, h('tr', null, ...[t('操作编号'), t('原操作'), t('按键'), t('转换结果'), t('详情')].map(text => h('th', { scope: 'col', text })))),
      rows));
  const sourceDisplay = h('p', { class: 'dlg-sub' });
  let reviewed;

  const showPreviewNow = () => run(async () => {
    invalidate();
    if (mode.value === 'macro') {
      const result = await api.post('/api/keymap/ldplayer-macro-preview', new Blob([macro.value]));
      showMacro(result.rows[0]);
      return;
    }
    const fromInstall = mode.value === 'installed';
    const selectedFile = fromInstall ? null : upload?.data || file.files[0];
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
    showPreview({ source, params, result });
  });
  const preview = btn('btn btn-secondary', t('预览转换'), showPreviewNow);

  function showMacro(row) {
    macro.scrollTop = 0;
    const basis = row.macroBasis;
    if (basis) sourceDisplay.textContent = t('宏基准 {width} × {height}', basis);
    const lines = macro.value.split('\n');
    const issues = (row.diagnostics || []).map(({ line, code }) => {
      const issue = macroDiagnostic(code);
      if (!issue || !lines[line - 1]) return null;
      return btn('btn btn-ghost', t('宏第 {line} 行 · {issue}', { line, issue }), () => {
        const start = lines.slice(0, line - 1).join('\n').length + (line > 1 ? 1 : 0);
        macro.focus();
        macro.setSelectionRange(start, start + lines[line - 1].length);
      });
    }).filter(Boolean);
    macroReport.replaceChildren(...issues);
    if (row.macroTimeline?.length) {
      const timeline = macroTimeline(row.macroTimeline);
      timeline.open = true;
      macroReport.append(timeline);
    }
    macroReport.hidden = false;
    macroReport.scrollTop = 0;
    status.textContent = t('独立宏文本仅供检查。要核对引用和转换条件，请选择完整的雷电方案。');
  }

  function showPreview(review) {
    reviewed = review;
    const { result } = review;
    if (result.viewport) sourceDisplay.textContent = t('源画面 {width} × {height}，旋转 {rotation}°', result.viewport);
    const decisions = [];
    let direct = 0;
    // The candidate contains one binding per supported row, in source order.
    const bindings = result.candidate?.profiles[0].bindings;
    rows.replaceChildren(...result.rows.map(row => {
      const rewrite = result.draftHash && row.rewrite && rewriteOption(row, chooseRewrite, next);
      const kind = row.supported ? 'direct' : rewrite ? 'rewrite'
        : ['keyboard_layout_required', 'runtime_capability_required', 'trigger_conflict'].includes(row.reason) ? 'pending' : 'preview';
      const detail = row.supported ? targetAction(bindings?.[direct++]?.action) : rowDecision(row, next);
      decisions.push(kind);
      const tr = previewRow(row, result.viewport, rewrite, detail, kind, next && locateRow);
      tr.dataset.kind = kind;
      return tr;
    }));
    reviewed.report = conversionReport(result, decisions);
    if (sourceDisplay.textContent) sourceDisplay.textContent += ' · ';
    sourceDisplay.textContent += t('可转换 {direct} 项，待处理 {pending} 项，可改写 {rewrite} 项，仅预览 {preview} 项', reviewed.report.counts);
    report.hidden = false;
    report.scrollTop = 0;
    positions.hidden = !bindings?.length;
    filter.hidden = search.hidden = result.rows.length <= 1;
    filters.hidden = false;
    filter.value = 'all';
    search.value = '';
    filtered.textContent = '';
    updateSelection();
  }

  function locateRow(n) {
    const target = rows.childNodes[n - 1];
    if (!target) return;
    if (target.hidden) {
      filter.value = 'all';
      search.value = '';
      filterRows();
    }
    target.tabIndex = -1;
    target.focus({ preventScroll: true });
    target.scrollIntoView({ block: 'center' });
  }

  function filterRows() {
    if (!reviewed) return;
    const query = search.value.trim().toLowerCase();
    let visible = 0;
    reviewed.result.rows.forEach((row, index) => {
      const tr = rows.childNodes[index];
      const matches = filter.value === 'macro' ? ['ClassKeyboardMacros', 'Macro'].includes(row.kind)
        : filter.value === 'all' || filter.value === tr.dataset.kind;
      const keys = [row.key, row.secondKey, ...(row.keys || [])].filter(Boolean);
      tr.hidden = !matches || (!!query && !keys.some(code => keyName(code).toLowerCase().includes(query)));
      if (!tr.hidden) visible++;
    });
    report.scrollTop = 0;
    filtered.textContent = !query && filter.value === 'all' ? ''
      : t('显示 {count} 项，导入范围不变', { count: visible });
  }

  const apply = btn('btn btn-primary', t('导入方案'), () => run(async () => {
    if (!reviewed || (!partial.hidden && !consent.checked)) return;
    const params = new URLSearchParams(reviewed.params);
    if (consent.checked) params.set('allowPartial', '1');
    if (selected.size) {
      status.textContent = '';
      params.set('draftHash', reviewed.result.draftHash);
      if (onlyMacros.checked) params.set('macros', '1');
      for (const n of selected) params.append('rewrite', n);
      const res = await api.post(path + '/vendor-draft?' + params, reviewed.source, { raw: true });
      await download(res, onlyMacros.checked ? 'ldplayer-modified.modavd-macro.json' : 'ldplayer-modified.modavd-keymap.json');
      status.textContent = onlyMacros.checked ? t('已请求下载。保存后可在「宏」页面中从文件导入。') : t('已请求下载。保存后可在「按键映射」页面中从文件导入。');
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
    fileField, installedFields, next && macro, display, keyboardLayout, sourceDisplay, next && macroReport, next && filters,
    report, partial, next && macroScope);
  const ctl = openDialog({ title: T.vendor.detail, cls: 'dlg-vendor-keymap', beforeClose: () => !ctl.busy,
    body: h('div', { class: 'dlg-body' }, fields, status, error),
    actions: { left: preview, ok: apply } });
  let closeAfterImport = false;

  for (const input of [vendor, mode, file, install, instance, scheme, width, height, rotation, qwerty, macro]) {
    input.addEventListener('input', invalidate);
    input.addEventListener('change', invalidate);
  }
  for (const source of [vendor, mode, file, install, instance, scheme]) {
    source.addEventListener('change', () => { qwerty.checked = false; });
  }
  for (const source of [vendor, mode]) {
    source.addEventListener('change', showFields);
  }
  function showFields() {
    macroOption.hidden = vendor.value !== 'ldplayer';
    if (macroOption.hidden && mode.value === 'macro') mode.value = 'file';
    macro.hidden = mode.value !== 'macro';
    preview.textContent = macro.hidden ? t('预览转换') : t('检查宏');
    fileField.hidden = !macro.hidden || mode.value === 'installed';
    installedFields.hidden = mode.value !== 'installed';
    keyboardLayout.hidden = !macro.hidden || vendor.value !== 'ldplayer';
    updateApply();
    if (!installedFields.hidden) return loadInstalls();
  }
  install.addEventListener('change', () => {
    setOptions(instance, t('选择实例'));
    setOptions(scheme, t('选择方案'));
    if (install.value) return run(async () => {
      setInstances(await list({ sourceInstall: install.value }));
    });
  });
  instance.addEventListener('change', () => {
    setOptions(scheme, t('选择方案'));
    if (instance.value) return run(async () => {
      setSchemes(await list({ sourceInstall: install.value, sourceIndex: instance.value }));
    });
  });
  consent.addEventListener('change', updateApply);
  vendor.addEventListener('change', updateVendorFields);
  updateVendorFields();
  invalidate();
  if (start) void begin();

  async function begin() {
    vendor.value = start.vendor;
    if (start.install) mode.value = 'installed';
    updateVendorFields();
    await showFields();
    qwerty.checked = !!start.qwerty;
    if (start.upload) {
      upload = start.upload;
      fileName.textContent = upload.name;
    }
    if (start.install) {
      install.value = start.install;
      await run(async () => { setInstances(await list({ sourceInstall: install.value })); });
      instance.value = String(start.index);
      await run(async () => { setSchemes(await list({ sourceInstall: install.value, sourceIndex: instance.value })); });
      if (start.scheme) scheme.value = start.scheme;
    }
    if (vendor.value === 'ldplayer' && (upload || scheme.value) && !ctl.closed) await showPreviewNow();
  }
  function setInstances(result) {
    setOptions(instance, t('选择实例'), result.map(row => [row.index, row.name ? `${row.index} · ${row.name}` : row.index]));
    if (!result.length) noSources();
  }
  function setSchemes(result) {
    setOptions(scheme, t('选择方案'), result.map(row => [row.id, row.name]));
    if (!result.length) noSources();
  }

  function updateVendorFields() {
    const ldplayer = vendor.value === 'ldplayer';
    display.hidden = ldplayer;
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
    macroScope.hidden = true;
    onlyMacros.checked = false;
    consent.checked = false;
    sourceDisplay.textContent = '';
    status.textContent = '';
    error.hidden = true;
    report.hidden = partial.hidden = filters.hidden = macroReport.hidden = true;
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
    macroScope.hidden = !next || !result.macroDraft || !selected.size ||
      result.rows.some(row => selected.has(row.row) && row.rewrite?.type !== 'sequence');
    if (macroScope.hidden) onlyMacros.checked = false;
    const omitted = result.rows.filter(row => (onlyMacros.checked || !row.supported) && !selected.has(row.row)).length;
    if (selected.size) {
      partial.hidden = omitted === 0;
      consentText.textContent = t('确认省略其余 {count} 项操作', { count: omitted });
      status.textContent = onlyMacros.checked ? t('另存 {count} 个宏，执行中忽略重按。不会修改实例。', { count: selected.size })
        : t('另存可转换的操作和 {count} 项改写，不修改实例。', { count: selected.size });
    } else {
      partial.hidden = !result.candidate || !result.partial;
      consentText.textContent = t('仅导入可转换的操作，省略 {count} 项', { count: omitted });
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
    apply.textContent = onlyMacros.checked ? t('另存改写宏') : selected.size ? t('另存改写方案') : t('导入方案');
    apply.hidden = mode.value === 'macro' || (!result?.candidate && !selected.size && (!!result || vendor.value === 'mumu'));
    apply.disabled = ctl.busy || (!result?.candidate && !selected.size) || (!partial.hidden && !consent.checked);
  }

  async function run(action) {
    if (ctl.busy) return;
    ctl.busy = fields.disabled = preview.disabled = apply.disabled = true;
    error.hidden = true;
    try {
      await action();
    } catch (e) {
      if (e.status === 409) invalidate();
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
  } else if (action.type === 'guestKey' && action.key === 'ESCAPE' && action.mode === 'pulse' && next) {
    text = t('将短按 Esc 改为短按 Android 返回，可能退出当前页面。');
  } else if (action.type === 'guestKey' && action.key === 'ESCAPE' && action.mode === 'hold') {
    text = next ? t('将按住 Esc 改为按住 Android 返回。失焦或短按返回时会松开。')
      : t('改写为按住客体 Esc。长按可能重复，失焦或短按客体 Esc 时会松开。');
  } else return null;
  const check = h('input', { type: 'checkbox' });
  check.addEventListener('change', () => choose(row.row, check.checked));
  return h('div', null, h('label', null, check, ' ', text));
}

function targetAction(action) {
  const point = action?.point || action?.center;
  if (action?.type === 'guestKey' && action.key === 'ESCAPE') return t('短按客体 Esc');
  if (!point) return '';
  const xy = { x: Math.round(point[0] * 10000) / 100, y: Math.round(point[1] * 10000) / 100 };
  if (action.type === 'hold') return t('按住（{x}%, {y}%）', xy);
  if (action.type === 'ldPlayerJoystick') return t('方向盘中心（{x}%, {y}%）', xy);
  return '';
}

function previewRow(row, viewport, rewrite, detail, disposition, locate) {
  const kind = controlName(row.kind);
  const point = row.sourcePoint;
  const hasPoint = Array.isArray(point) && point.length === 2 && point.every(Number.isInteger)
    && point[0] >= 0 && point[0] < viewport?.width && point[1] >= 0 && point[1] < viewport?.height;
  const references = (row.references || []).map(({ key, row: target }) => {
    if (!Number.isInteger(target) || target <= 0) return keyName(key);
    const text = t('{key}（第 {row} 项）', { key: keyName(key), row: target });
    return locate ? btn('keymap-reference', text, () => locate(target)) : text;
  });
  const features = [...new Set((row.features || [])
    .filter(feature => feature !== 'key_reference' || references.length === 0)
    .map(featureName).filter(label => label && label !== kind))];
  const keys = [...new Set([row.key, row.secondKey, ...(row.keys || [])].filter(Boolean))];
  const result = { direct: t('可转换'), pending: t('待处理'), rewrite: t('可改写'), preview: t('仅预览') };
  return h('tr', null,
    h('th', { scope: 'row', text: row.row }),
    h('td', null, kind,
      features.length > 0 && h('div', { text: features.join(enumComma()) }),
      references.length > 0 && h('div', null, t('引用 {keys}', { keys: '' }),
        references.map((ref, i) => [i ? enumComma() : '', ref]))),
    h('td', { text: keys.map(keyName).join(enumComma()) }),
    h('td', { text: result[disposition] }),
    h('td', null, detail,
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

export function controlName(kind) {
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

export function keyName(code) {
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

export function macroDiagnostic(code) {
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
    case 'cyclic_reference': return t('宏引用形成循环或指向循环中的宏');
    case 'unsupported_target': return t('当前无法保留引用目标的操作或时序');
    case 'unmapped_contact_slots': return t('无法保留编号触点的共享和释放规则');
    case 'unmapped_cursor_input': return t('操作依赖当前光标位置，无法转换为固定点');
    default: return '';
  }
}

export function rowDecision(row, next) {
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
    case 'incompatible_key_output': return t('雷电发送 Esc，新引擎会执行 Android 返回。');
    case 'incompatible_key_cancel': return t('雷电在失焦后仍保持 Escape 按下');
    case 'incompatible_retrigger': return t('运行时重按行为不兼容');
    default: return row.kind === 'ClassKeyboardDisc' ? t('此雷电方向盘模式不受支持') : t('操作类型不受支持');
  }
}
