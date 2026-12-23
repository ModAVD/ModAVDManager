// New instance, settings drawer, delete confirmation.

import { t, tNode, gap, semi, cap, enumComma } from './i18n.js';
import { h, icon, btn, ibtn, showError, attr, setText } from './dom.js';
import { api } from './api.js';
import { S, update, subscribe, instance, lastJob } from './store.js';
import { can, engineCapsOf } from './enginecaps.js';
import { openDialog, toast } from './ui.js';
import { quoted, label, ownTitle, defaultName, uptime, fmtBytes, gpuModeText, rendererNote } from './format.js';
import * as A from './actions.js';

const MEM = [3072, 4096, 5120, 6144, 8192];
const CPU = [2, 4, 6];
const FPS = [60, 30, 15];
const RESOLUTION_DPI = new Map([[1080, 280], [720, 240]]);
const DPI = [160, 240, 280, 320, 400, 480];
const ORIENTATION = [['landscape', t('横屏')], ['portrait', t('竖屏')]];
// ModAVD/ModAVD#373: when boots get a sound card; 'window' leaves it out of headless boots (AUTO-MAS, scripts)
const SOUND = [['always', t('一直开启')], ['window', t('只在带窗口时开启')], ['off', t('不开启')]];
const INDEXES = [0, 1, 2, 3, 4, 6, 7, 8, 9];
const MIN12 = t('约 1⁠–⁠2 分钟');
const CREATE_TIME = t('一般要几分钟');
const settingsOpen = new Map();

// the form parts the other dialogs (proxy.js) use too
export const hint = (text, id) => h('p', { class: 'f-hint', text, id });
export const cell = (...kids) => h('div', { class: 'f-ctl' }, kids);
export const inputRow = (text, el, ...more) => [h('label', { class: 'f-label', for: (el.id ? el : el.querySelector('input')).id, text }), cell(el, ...more)];

function selectField(id, name, text, options, current) {
  const el = h('select', { class: 'select', id, name },
    options.map(([value, text]) => h('option', { value: String(value), text })));
  el.value = String(current);
  return { el, field: h('label', null, h('span', { text }), el) };
}

function selectRow(id, text, help, fields) {
  return h('div', { class: 'select-row' },
    h('span', { class: 'f-label', id, text }),
    h('div', { class: 'select-controls', role: 'group', 'aria-labelledby': id, ...(help && { 'aria-describedby': typeof help === 'string' ? id + '-h' : help.id }) },
      h('div', { class: 'select-grid' }, fields.map(({ field }) => field)),
      typeof help === 'string' ? hint(help, id + '-h') : help));
}

// Next accepts exact values. A server without ranges still gets the old
// preset controls, so an older back end cannot silently snap a custom value.
function customResources(caps) {
  return caps && ['cpu', 'memory_mb', 'fps'].every(name =>
    Number.isInteger(caps['min_' + name]) && Number.isInteger(caps['max_' + name]));
}

function nextPerformanceFields(prefix, caps, config = {}) {
  const controls = [
    number('memory_mb', t('内存（MB）'), caps.memory_choices, n => n % 1024 ? n + ' MB' : n / 1024 + ' GB'),
    number('cpu', t('CPU 核数'), caps.cpu_choices, n => n === 1 ? t('1 核') : t('{n} 核', { n })),
    refreshRate(),
  ];
  const repairFPS = config.fps_invalid === true;
  const warning = repairFPS && h('p', { class: 'f-err', id: prefix + '-fps-repair', role: 'status',
    text: t('保存的帧率无效。请选一个合法值并保存；也可以直接保存推荐值。') });
  if (warning) attr(controls.find(({ el }) => el.name === 'fps').el, 'aria-describedby', warning.id);
  return {
    row: selectRow(prefix + '-performance', t('性能'), warning, controls),
    values: () => Object.fromEntries(controls.map(({ el }) => [el.name, Number(el.value)])),
    changes: () => Object.fromEntries(controls.filter(({ el, current }) =>
      Number(el.value) !== current || (repairFPS && el.name === 'fps')).map(({ el }) => [el.name, Number(el.value)])),
    lockables: controls.map(({ el }) => el),
    validate(box) {
      for (const { el, current, choices, min, max, text } of controls) {
        const value = Number(el.value);
        if (choices) {
          if (choices.includes(value) || (config.fps === current && value === current && !repairFPS)) continue;
          showError(box, { message: t('请选择列表中的刷新率。') });
          el.focus();
          return false;
        }
        if (el.value.trim() && Number.isInteger(value) && value >= min && value <= max) continue;
        showError(box, { message: t('{field} 要填 {min}–{max} 之间的整数', { field: text, min, max }) });
        el.focus();
        return false;
      }
      return true;
    },
  };

  function refreshRate() {
    const choices = caps.fps_choices?.length ? caps.fps_choices : FPS;
    const current = config.fps ?? caps.default_fps ?? 60;
    const options = choices.map(n => h('option', { value: String(n), text: n + ' Hz' }));
    // Keep existing off-menu rates visible, never offer them as a new choice.
    if (!choices.includes(current)) options.push(h('option', { value: String(current), disabled: true,
      text: t('当前：{n} Hz', { n: current }) }));
    const el = h('select', { class: 'select', id: prefix + '-fps', name: 'fps' }, options);
    el.value = String(current);
    return { el, current, choices, field: h('label', null, h('span', { text: t('帧率（Hz）') }), el) };
  }

  function number(name, text, suggestions = [], label) {
    const id = prefix + '-' + name;
    const min = caps['min_' + name], max = caps['max_' + name];
    const current = config[name] ?? caps['default_' + name];
    const list = h('datalist', { id: id + '-choices' }, suggestions.filter(n => n >= min && n <= max)
      .map(n => h('option', { value: String(n), label: label(n) })));
    const el = h('input', { class: 'input', id, name, type: 'number', step: 1, inputmode: 'numeric',
      min, max, required: true, value: String(current), list: list.id, title: min + '–' + max });
    return { el, current, min, max, text, field: h('label', null, h('span', { text }), el, list) };
  }
}

function performanceFields(prefix, { memory_mb = 6144, cpu = 6, fps = 60 } = {}, memoryChoices = MEM) {
  const memLabel = (n) => n % 1024 ? n + ' MB' : n / 1024 + ' GB';
  const memory = select('memory_mb', t('内存'), memoryChoices, memory_mb, memLabel);
  const controls = [
    memory,
    select('cpu', 'CPU', CPU, cpu, n => n === 1 ? t('1 核') : t('{n} 核', { n })),
    select('fps', t('帧率'), FPS, fps, n => n + ' Hz'),
  ];
  return {
    row: selectRow(prefix + '-performance', t('性能'), null, controls),
    values: () => Object.fromEntries(controls.map(({ el }) => [el.name, Number(el.value)])),
    changes: () => Object.fromEntries(controls.filter(({ el, current }) => Number(el.value) !== current)
      .map(({ el }) => [el.name, Number(el.value)])),
    lockables: controls.map(({ el }) => el),
    // setMemory swaps the memory steps (the create form's engine choice): the
    // value stays when the engine has it, else the engine's default.
    setMemory(choices, fallback = 6144) {
      if (!choices.length) return;
      const cur = Number(memory.el.value);
      memory.el.replaceChildren(...choices.map(value => h('option', { value: String(value), text: memLabel(value) })));
      memory.el.value = String(choices.includes(cur) ? cur : choices.includes(fallback) ? fallback : choices[0]);
    },
  };

  function select(name, text, presets, current, label) {
    const choices = presets.includes(current) ? presets : [...presets, current];
    const options = choices.map(value => [value, value === 0 ? '—' : label(value)]);
    return { ...selectField(prefix + '-' + name, name, text, options, current), current };
  }
}

function displayFields(prefix, { resolution = 1080, dpi_setting, orientation } = {}) {
  const initial = { resolution, dpi: dpi_setting || RESOLUTION_DPI.get(resolution), orientation: orientation || 'landscape' };
  const resolutionSelect = select('resolution', t('分辨率'), Array.from(RESOLUTION_DPI.keys(), (value) => [value, value + 'p']));
  const dpiSelect = select('dpi', 'DPI', DPI.map((dpi) => [dpi, String(dpi)]));
  const orientationSelect = select('orientation', t('方向'), ORIENTATION);
  resolutionSelect.el.addEventListener('change', () => {
    dpiSelect.el.value = String(RESOLUTION_DPI.get(Number(resolutionSelect.el.value)));
  });
  const values = () => ({ resolution: Number(resolutionSelect.el.value), dpi: Number(dpiSelect.el.value), orientation: orientationSelect.el.value });
  // the title-bar rotate button exists only with a window: not offered on create or while running headless
  const plainHelp = t('下次开机生效。换分辨率时 DPI 会改成对应的默认值。自动化工具里的分辨率也要跟着改。');
  const rotateHelp = t('下次开机生效。要立即转屏，请点模拟器标题栏的旋转按钮。换分辨率时 DPI 会改成对应的默认值，自动化工具的分辨率也要跟着改。');
  const helpEl = hint(prefix === 's' ? rotateHelp : plainHelp, prefix + '-display-h');
  return {
    row: selectRow(prefix + '-display', t('显示'), helpEl, [resolutionSelect, dpiSelect, orientationSelect]),
    values,
    lockables: [resolutionSelect.el, dpiSelect.el, orientationSelect.el],
    headless(on) {
      if (prefix !== 's') return;
      const text = on ? plainHelp : rotateHelp;
      if (helpEl.textContent !== text) helpEl.textContent = text;
    },
    syncOrientation(saved) {
      if (saved === initial.orientation) return false;
      if (orientationSelect.el.value === initial.orientation) orientationSelect.el.value = saved;
      initial.orientation = saved;
      return true;
    },
    changes() {
      const current = values();
      const out = {};
      const resolutionChanged = current.resolution !== initial.resolution;
      if (resolutionChanged) out.resolution = current.resolution;
      if (resolutionChanged || current.dpi !== initial.dpi) out.dpi = current.dpi;
      if (current.orientation !== initial.orientation) out.orientation = current.orientation;
      return out;
    },
  };

  function select(name, text, options) {
    return selectField(prefix + '-' + name, name, text, options, initial[name]);
  }
}

// Data disk (ModAVD#153): 自动扩盘 (the default: 256 GB from the start, the host only pays for what is written) or a
// size the user sets; the size box shows only for the latter. minGB: the smallest size (16, or the current size in
// the settings: it can only grow). value(quiet) is {auto: true}, {auto: false, gb}, or null after showing the error
// (quiet: no error shown).
const DISK_AUTO_GB = 256;
const DISK_MAX_GB = 512;
function diskField(prefix, mode, gb, minGB, fixed = false) {
  const id = prefix + '-disk';
  const labelId = id + '-l';
  const startAuto = mode !== 'manual';
  const num = h('input', { class: 'input', id, type: 'number', min: String(minGB), max: String(DISK_MAX_GB), step: '1',
    value: String(startAuto ? Math.max(minGB, 64) : gb), inputmode: 'numeric', 'aria-describedby': id + '-h', 'aria-label': t('数据盘大小') });
  const size = h('span', { class: 'with-suffix' }, num, h('span', { class: 'suffix', text: 'GB' }));
  const hintEl = hint('', id + '-h');
  const err = h('p', { class: 'f-err', id: id + '-e', role: 'alert', hidden: true });
  const radios = [['auto', t('自动扩盘')], ['manual', t('指定大小')]].map(([v]) =>
    h('input', { type: 'radio', name: prefix + '-diskmode', value: v, checked: (v === 'auto') === startAuto }));
  const seg = h('div', { class: 'seg', role: 'radiogroup', 'aria-labelledby': labelId },
    radios.map((r, k) => h('label', null, r, h('span', { text: k === 0 ? t('自动扩盘') : t('指定大小') }))));
  let fixedMode = fixed;
  const isAuto = () => radios[0].checked;
  const clear = () => {
    if (err.hidden) return;
    err.hidden = true;
    hintEl.hidden = false;
    attr(num, 'aria-invalid', null);
    attr(num, 'aria-describedby', id + '-h');
  };
  const sync = () => {
    seg.hidden = fixedMode;
    size.hidden = !fixedMode && isAuto();
    hintEl.textContent = fixedMode ? t('{min}–{max} GB；建好后不能改大小', { min: minGB, max: DISK_MAX_GB })
      : isAuto() ? t('一开始就是 {gb} GB，按实际写入占电脑硬盘，不用管大小', { gb: DISK_AUTO_GB })
        : t('{min}–{max} GB，以后只能改大；快满时会提醒', { min: minGB, max: DISK_MAX_GB });
    clear();
  };
  seg.addEventListener('change', sync);
  num.addEventListener('input', clear);
  sync();
  const value = (quiet) => {
    if (!fixedMode && isAuto()) return { auto: true };
    const n = Number(num.value);
    if (num.value.trim() && Number.isInteger(n) && n >= minGB && n <= DISK_MAX_GB) return { auto: false, gb: n };
    if (quiet) return null;
    err.replaceChildren(icon('alert'), h('span', { text: t('要填 {min}–{max} 之间的整数（单位 GB）', { min: minGB, max: DISK_MAX_GB }) }));
    err.hidden = false;
    hintEl.hidden = true;
    attr(num, 'aria-invalid', true);
    attr(num, 'aria-describedby', id + '-e');
    num.focus();
    return null;
  };
  return { rows: [h('span', { class: 'f-label', id: labelId, text: t('数据盘') }), cell(seg, size, hintEl, err)], value,
    lockables: [num, ...radios],
    // setFixed: the engine has one fixed data disk (no 自动扩盘): the mode choice goes, the size stays.
    setFixed(on) { fixedMode = on; sync(); } };
}

export const errorBox = () => h('div', { class: 'form-error', role: 'alert', hidden: true });

export function setBusy(b, busy, text) {
  if (!b.idle) b.idle = [...b.childNodes];
  attr(b, 'aria-busy', busy || null);
  attr(b, 'aria-disabled', busy || null);
  b.replaceChildren(...(busy ? [h('span', { class: 'spin' }), h('span', { text })] : b.idle));
}

// Runs one submit: busy button, the API call, then close + toast, or the error inside the dialog.
export async function submit(ctl, b, text, box, work, onFail) {
  if (ctl.busy || b.getAttribute('aria-disabled') === 'true') return;
  ctl.busy = true;
  box.hidden = true;
  setBusy(b, true, text);
  try {
    const msg = await work();
    update();
    ctl.busy = false;
    ctl.close();
    toast(msg);
  } catch (e) {
    ctl.busy = false;
    setBusy(b, false);
    if (onFail) onFail();
    showError(box, e);
  }
}

// ---- create
// opts.fetch(engine): opens the components dialog for one engine ({engine: 'next'}), wired by app.js to
// diagnostics.js openComponentFetch (forms.js cannot import it: the two are on opposite sides of a cycle).
export function openCreate(opts = {}) {
  if (!S.list) return;
  const openFetch = typeof opts?.fetch === 'function' ? opts.fetch : null;
  const used = new Set(S.list.instances.map((x) => x.index));
  const free = INDEXES.filter((i) => !used.has(i));
  if (!free.length) {
    toast({ tone: 'info', title: t('已经有 9 台实例了'), text: t('最多 9 台（编号 0–9，5 除外）。删掉不用的实例再新建。') });
    return;
  }
  const title = h('input', { class: 'input', id: 'c-title', maxlength: '40', autocomplete: 'off', placeholder: t('明日方舟 · 主号') });
  // the number is always picked by the server; the dialog no longer offers a choice. It picks the first free one
  // after the highest instance (avd.FreeIndex), a gap only when none is left there; 5 is not in INDEXES, and free is
  // ascending, so free[0] is right only when nothing is free after the highest.
  const highest = Math.max(-1, ...INDEXES.filter((i) => used.has(i)));
  const nextIndex = free.find((i) => i > highest) ?? free[0];
  const titleHint = hint(t('不填就显示「{name}」，以后可以随时改', { name: defaultName(nextIndex) }));
  // 数量 (ModAVD#240): several are made one after another on the numbers FreeIndex picks (after the highest,
  // then the gaps), the name numbered
  const countHintText = t('1–{n} 台；几台时按编号一台建好再建下一台，名称后面加序号', { n: free.length });
  const count = h('input', { class: 'input', id: 'c-count', type: 'number', min: '1', max: String(free.length), step: '1', value: '1', inputmode: 'numeric', 'aria-describedby': 'c-count-h' });
  const countHint = hint(countHintText, 'c-count-h');
  count.addEventListener('input', () => { attr(count, 'aria-invalid', null); countHint.textContent = countHintText; });
  // There is one creation engine. The component check handles missing Next files.
  const next = S.list.engines?.find((e) => e.kind === 'next');
  const disk = diskField('c', 'auto', 64, 16);
  const presets = performanceFields('c');
  let performance = presets, custom = null;
  const performanceSlot = h('div', { class: 'performance-slot' }, performance.row);
  const display = displayFields('c');
  // Everything the user can edit. A component check locks it all (the engine choice too): its answer must land on
  // the form it was asked about, not on one that changed while it was on its way.
  const lockables = [title, count, ...display.lockables, ...disk.lockables].filter(Boolean);
  const lockForm = (on) => { for (const el of [...lockables, ...performance.lockables]) el.disabled = on; };
  // The new engine's components before a create: its own report (GET /api/components?engine=next), the API 37
  // image from the download, the engine itself only from the package. Hidden until something is missing.
  const engineNoteText = h('span');
  const engineDownloadText = h('span');
  const engineDownload = h('button', { class: 'btn btn-secondary btn-sm', type: 'button', hidden: true },
    icon('download'), engineDownloadText);
  const engineNote = h('div', { class: 'form-error', role: 'alert', hidden: true }, engineNoteText, engineDownload);
  let engineChecking = false;
  // The choice taken when 新建 was pressed. The check, the download it offers and the create after the download
  // read only this snapshot, never the form again.
  let pending = null;
  const hideEngineNote = () => { engineNote.hidden = true; };
  engineDownload.addEventListener('click', () => {
    if (!engineDownload.hidden && openFetch && pending?.engine) openFetch({ engine: pending.engine });
  });
  // what the report says: the engine itself (package) first, then the Google components (download)
  const engineVerdict = (report) => {
    const comps = report?.components || [];
    const emulator = comps.find((c) => c.id === 'emulator');
    const missing = comps.filter((c) => !c.optional && !c.installed);
    if (S.list?.manual_sdk_advice && (!emulator || missing.length)) return { kind: 'manual', missing };
    if (!emulator || !emulator.installed) return { kind: 'engine', missing };
    if (comps.some((c) => c.id === 'kernelsu-next' && !c.installed)) return { kind: 'ksu', missing };
    if (missing.length) return { kind: 'fetch', missing };
    return { kind: 'ok', missing: [] };
  };
  const showEngineNote = (v) => {
    engineNote.hidden = false;
    if (v.kind === 'manual') {
      engineNoteText.textContent = S.list.manual_sdk_advice;
      engineDownload.hidden = true;
      return;
    }
    if (v.kind === 'ksu') {
      engineNoteText.textContent = t('新引擎的 KernelSU 文件缺失或校验失败，请重新完整解压 ModAVD 发布包。');
      engineDownload.hidden = true;
      return;
    }
    if (v.kind === 'engine') {
      engineNoteText.textContent = t('新引擎不完整，或者不是这一版自带的：请重新安装或更新 ModAVD 整包，不能只下载组件。');
      engineDownload.hidden = true;
      return;
    }
    const names = v.missing.map((c) => c.name).join('、');
    const image = v.missing.some((c) => c.id === 'system-image');
    engineNoteText.textContent = t('新引擎的组件不全（{names}）。{what}，下载完成后直接点「新建」。', {
      names, what: image ? t('要先下载 Android 17 Google Play 系统镜像（约 2.2 GB）') : t('要先下载缺的组件'),
    });
    engineDownloadText.textContent = image ? t('下载 API 37 镜像（约 2.2 GB）') : t('下载新引擎的组件');
    engineDownload.hidden = !openFetch;
  };
  // the create only goes out when the selected engine's components are there; the check runs again on every
  // submit, so after the download the same filled-in form can create. snap is the choice taken at 新建.
  const checkEngine = async (snap, then) => {
    if (engineChecking) return;
    engineChecking = true;
    hideEngineNote();
    box.hidden = true;
    setBusy(ok, true, t('正在检查新引擎的组件…'));
    lockForm(true);
    let v;
    try {
      const report = await api.get('/api/components?engine=' + encodeURIComponent(snap.engine));
      if (ctl.closed) return; // closed / cancelled meanwhile: the answer is dropped
      v = engineVerdict(report);
    } catch (e) {
      if (ctl.closed) return;
      engineChecking = false;
      setBusy(ok, false);
      lockForm(false);
      showError(box, e);
      return;
    }
    engineChecking = false;
    setBusy(ok, false);
    lockForm(false);
    if (v.kind !== 'ok') {
      showEngineNote(v);
      return;
    }
    then();
  };
  if (next) {
    // Keep drafts separate: the custom controls replace the presets only for a back end that sends ranges.
    if (customResources(next)) {
      custom ??= nextPerformanceFields('c', next);
      performance = custom;
      performanceSlot.replaceChildren(performance.row);
    } else {
      presets.setMemory(next.memory_choices?.length ? next.memory_choices : MEM, next.default_memory_mb || 6144);
    }
    disk.setFixed(!next.disk?.grow);
  }
  // 数据盘加密: off by default (the back end's default is a plaintext /data); only where the engine can do it
  // (engines[].data_encryption_option). On sends data_encryption 'encrypted'; off sends nothing.
  const encrypt = next?.data_encryption_option
    ? h('input', { type: 'checkbox', id: 'c-encrypt', 'aria-describedby': 'c-encrypt-h' }) : null;
  const encryptRow = encrypt && inputRow(t('数据盘加密'), h('span', { class: 'checkbox p-switch' }, encrypt),
    hint(t('关闭时 /data 以明文保存，可在电脑上直接读取和修复；建好后不能更改'), 'c-encrypt-h'));
  if (encrypt) lockables.push(encrypt);
  // language and time zone: none here, the server sets both once from Windows (ModAVD/ModAVD#372)
  const box = errorBox();
  const ok = h('button', { class: 'btn btn-primary', type: 'submit' }, icon('plus'), h('span', { text: t('新建') }));
  const ctl = openDialog({
    title: t('新建实例'), sub: t('每台实例是一台独立的安卓模拟器，可以各登录一个游戏账号。'), cls: 'dlg-create', form: true, focus: '#c-title',
    body: h('div', { class: 'dlg-body' }, h('div', { class: 'fields' },
      inputRow(t('名称'), title, titleHint),
      free.length > 1 && inputRow(t('数量'), count, countHint),
      performanceSlot,
      display.row,
      disk.rows,
      encryptRow || null), engineNote, box),
    actions: { ok },
    onSubmit() {
      if (engineChecking) return;
      // Only a fresh press reads the form. The press after a download (pending) continues from the snapshot of
      // the press that started the download: same engine, same fields, though the form was never re-read.
      let snap = pending;
      if (!snap) {
        if (performance.validate && !performance.validate(box)) return;
        const d = disk.value();
        if (d === null) return;
        const n = free.length > 1 ? Number(count.value) : 1;
        if (!Number.isInteger(n) || n < 1 || n > free.length) {
          attr(count, 'aria-invalid', true);
          countHint.textContent = t('要填 1–{n} 之间的整数', { n: free.length });
          count.focus();
          return;
        }
        snap = {
          // Windows has one creation engine; a host that cannot run it keeps classic.
          engine: next ? 'next' : 'classic',
          title: title.value.trim() || undefined,
          count: n,
          disk: d,
          performance: performance.values(),
          display: display.values(),
          encrypt: !!encrypt?.checked,
        };
      }
      const create = () => {
        pending = null;
        return submit(ctl, ok, t('正在新建…'), box, async () => {
          const { resolution, dpi, orientation } = snap.display;
          // a job: the setup boots the instance headless for a few minutes; its card shows the progress
          const res = await api.post('/api/instances', {
            ...snap.performance,
            ...(snap.engine ? { engine: snap.engine } : {}),
            title: snap.title,
            // no size: 自动扩盘
            resolution, dpi,
            orientation: orientation === 'portrait' ? 'portrait' : undefined, data_partition_gb: snap.disk.auto ? undefined : snap.disk.gb,
            count: snap.count > 1 ? snap.count : undefined,
            data_encryption: snap.encrypt ? 'encrypted' : undefined,
          });
          // The manager owns the queue; the banner can cancel only this server-issued batch.
          if (res.batch_id) {
            for (const job of res.jobs) {
              const seen = S.jobs.get(job.id);
              if (seen && seen.state !== 'running') A.notifyJob(seen); // the stream finished before the queued POST snapshot arrived
              else S.watch.add(job.id);
            }
            A.onCreateBatch(res);
            return { title: t('正在依次新建 {n} 台实例', { n: res.jobs.length }),
              text: t('实例列表上方可以查看批次进度或取消。关掉窗口也会在后台继续。') };
          }
          // Older back ends still show each job in 问题反馈's 最近任务.
          for (const job of res.jobs || [res]) {
            A.onJob(job);
            S.watch.add(job.id);
          }
          if (res.jobs) return { title: t('正在依次新建 {n} 台实例', { n: res.jobs.length }), text: t('按编号一台做完再建下一台，每台{time}；进度在「问题反馈」的最近任务里，关掉窗口也会在后台做完。', { time: CREATE_TIME }) };
          return { title: t('正在新建实例 {index}', { index: res.index }), text: t('后台无头开机做完初始化后关机，{time}；关掉窗口也会在后台做完。', { time: CREATE_TIME }) };
        });
      };
      if (snap.engine === 'classic') {
        pending = null;
        void create();
        return;
      }
      pending = snap;
      void checkEngine(snap, create);
    },
  });
  // An edit after the answer drops the pending choice: the note (and its download) goes, and the next 新建 takes a
  // fresh snapshot of the form as it is then. Closing the dialog drops it too (the in-flight check sees closed).
  ctl.form.addEventListener('input', () => { pending = null; hideEngineNote(); });
  ctl.form.addEventListener('change', () => { pending = null; hideEngineNote(); });
  ctl.onClose.push(() => { pending = null; });
}

// ---- settings
// field: 'memory' focuses the memory choice (「调小内存」 on a 内存不够 failure in 问题反馈)
export function openSettings(i, field) {
  const inst0 = instance(i);
  if (!inst0 || settingsOpen.has(i)) return;
  const cfg = inst0.config || {};
  const initTitle = ownTitle(inst0);
  const initDiagnostics = inst0.diagnostics === true;
  const title = h('input', { class: 'input', id: 's-title', maxlength: '40', autocomplete: 'off', value: initTitle, placeholder: defaultName(i) });
  const diagnostics = h('input', { type: 'checkbox', id: 's-diagnostics', checked: initDiagnostics, 'aria-describedby': 's-diagnostics-h' });
  const initKeepalive = cfg.app_keepalive === true;
  const keepalive = h('input', { type: 'checkbox', id: 's-keepalive', checked: initKeepalive, 'aria-describedby': 's-keepalive-h' });
  const keepaliveRow = inputRow(t('应用保活'), h('span', { class: 'checkbox p-switch' }, keepalive),
    hint(inst0.engine_caps?.proxy_next_boot
      ? t('新引擎要冷启动后生效。关闭时，第三方应用退到后台满 60 秒后结束，切回前台会取消计时。')
      : t('下次开机生效。关闭时，第三方应用退到后台满 60 秒后结束，切回前台会取消计时。'), 's-keepalive-h'));
  const diagnosticsRow = inputRow(t('诊断模式'), h('span', { class: 'checkbox p-switch' }, diagnostics),
    hint(t('立即生效。历史日志上限 4 GiB、客体内存最多增加 48 MiB；日志可能包含账号信息，仅保存在本机。'), 's-diagnostics-h'));
  // The after-boot steps of these switches do not run on every engine: hide the row there, as the menu hides its items.
  if (!can(inst0, 'appKeepalive')) for (const row of keepaliveRow) row.hidden = true;
  if (!can(inst0, 'diagnostics')) for (const row of diagnosticsRow) row.hidden = true;
  const smartMemorySupported = inst0.engine === 'next' && inst0.engine_caps?.smart_memory_optimization === true;
  const initSmartMemory = cfg.smart_memory_optimization === true;
  const smartMemory = smartMemorySupported
    ? h('input', { type: 'checkbox', id: 's-smart-memory', checked: initSmartMemory, 'aria-describedby': 's-smart-memory-h' })
    : null;
  const smartMemoryRow = smartMemory && inputRow(t('智能优化内存'), h('span', { class: 'checkbox p-switch' }, smartMemory),
    hint(t('运行时智能管理内存，减低内存使用率，可能对游戏流畅性造成影响'), 's-smart-memory-h'));
  const initWindowFps = cfg.show_window_fps === true;
  const windowFps = inst0.engine === 'next' && typeof cfg.show_window_fps === 'boolean'
    ? h('input', { type: 'checkbox', id: 's-window-fps', checked: initWindowFps, 'aria-describedby': 's-window-fps-h' })
    : null;
  const windowFpsRow = windowFps && inputRow(t('显示 Android 帧率'), h('span', { class: 'checkbox p-switch' }, windowFps),
    hint(t('在模拟器窗口左上角显示安卓画面的实际帧率，下次打开窗口时生效。'), 's-window-fps-h'));
  const translator = ['auto', 'google', 'digitalis'].includes(cfg.next_translator)
    ? h('select', { class: 'select', id: 's-next-translator', name: 'next_translator' },
      [['auto', t('自动')], ['google', 'Google'], ['digitalis', 'Digitalis']].map(([value, text]) => h('option', { value, text })))
    : null;
  if (translator) translator.value = cfg.next_translator;
  const translatorRow = translator && inputRow(t('ARM64 转译层'), translator);
  const profile0 = cfg.device_profile || 'default';
  let profileLoaded = false;
  const profile = inst0.engine === 'next' && typeof cfg.device_profile === 'string' ? h('select', {
    class: 'select', id: 's-device-profile', name: 'device_profile',
    disabled: true,
  }, h('option', { value: profile0, text: t('正在读取机型…') })) : null;
  const profileRow = profile && inputRow(t('机型'), profile);
  const initSound = SOUND.some(([v]) => v === cfg.sound) ? cfg.sound : 'off';
  const sound = h('select', { class: 'select', id: 's-sound', name: 'sound', 'aria-describedby': 's-sound-h' },
    SOUND.map(([value, text]) => h('option', { value, text })));
  sound.value = initSound;
  const boss = bossKeyField(inst0.boss_key || '', () => dirty());
  const runNote = h('div', { class: 'note-box tone-warn', role: 'status' }, icon('info'), h('span', { text: t('实例运行中，内存、CPU、帧率、分辨率、DPI、数据盘和声音在下次开机生效。诊断设置立即生效。') }));
  const kv = h('dl', { class: 'kv' });
  // What the engine can do (InstanceInfo.engine_caps), the same per-instance limits as the menu (engineCapsOf).
  // null for a classic instance on Windows: the drawer is then exactly what it was.
  const caps = engineCapsOf(inst0);
  // No data disk changes for an engine without them (the size, 自动扩盘): the field is not shown at all.
  const diskEditable = !caps || caps.disk?.grow;
  const diskAuto0 = cfg.data_disk_mode !== 'manual';
  const diskGB0 = cfg.data_partition_gb || 16;
  // A deferred target may be lowered to the actual size, never below it.
  const actualBytes = inst0.data_growth?.actual_bytes;
  const diskFloor = actualBytes > 0 ? Math.ceil(actualBytes / (2 ** 30)) : diskGB0;
  const disk = diskField('s', cfg.data_disk_mode, diskGB0, Math.max(16, diskFloor));
  if (!diskEditable) for (const row of disk.rows) row.hidden = true;
  const performance = inst0.engine === 'next' && customResources(caps)
    ? nextPerformanceFields('s', caps, cfg)
    : performanceFields('s', cfg, caps?.memory_choices?.length ? caps.memory_choices : MEM);
  const display = displayFields('s', cfg);
  // language and time zone are Android's own after the first boot: no fields here (ModAVD/ModAVD#372)
  const box = errorBox();
  const save = h('button', { class: 'btn btn-primary', type: 'submit', 'aria-disabled': 'true' }, h('span', { text: t('保存') }));
  const del = btn('btn btn-danger-ghost left', [icon('trash'), t('删除…')], () => { if (!instance(i).running) openDelete(i); });
  let confirmation = null;
  const ctl = openDialog({
    title: t('设置'), sub: label(inst0), cls: 'drawer', form: true,
    focus: field === 'memory' ? '#s-memory_mb' : '#s-title',
    body: h('div', { class: 'dlg-body' }, runNote,
      h('h3', { class: 'sec-title', text: t('可以修改') }),
      h('div', { class: 'fields' },
        inputRow(t('名称'), title, hint(t('不填就显示「{name}」', { name: defaultName(i) }))),
        performance.row,
        display.row,
        disk.rows,
        inputRow(t('声音'), sound,
          hint(t('一直开启：带窗口和无头开机都有声音；只在带窗口时开启：无头开机（AUTO-MAS、脚本）不带声卡，省 CPU；不开启：都没有声音。下次开机生效，有声卡时会多占一些 CPU。'), 's-sound-h')),
        keepaliveRow,
        windowFpsRow,
        smartMemoryRow,
        profileRow,
        translatorRow,
        diagnosticsRow,
        boss.row),
      box,
      h('h3', { class: 'sec-title', text: t('实例信息') }), kv),
    actions: { left: del, ok: save },
    onSubmit: saveSettings,
  });
  settingsOpen.set(i, ctl);

  function changes() {
    const out = {};
    if (title.value.trim() !== initTitle) out.title = title.value.trim();
    if (diagnostics.checked !== initDiagnostics) out.diagnostics = diagnostics.checked;
    if (keepalive.checked !== initKeepalive) out.app_keepalive = keepalive.checked;
    if (smartMemory && smartMemory.checked !== initSmartMemory) out.smart_memory_optimization = smartMemory.checked;
    if (windowFps && windowFps.checked !== initWindowFps) out.show_window_fps = windowFps.checked;
    if (translator && translator.value !== cfg.next_translator) out.next_translator = translator.value;
    if (profileLoaded && !profile.disabled && profile.value && profile.value !== profile0) out.device_profile = profile.value;
    if (sound.value !== initSound) out.sound = sound.value;
    if (boss.changed()) out.boss_key = boss.value();
    Object.assign(out, performance.changes(), display.changes());
    // 自动扩盘 or a size; an invalid size is no change yet (saving shows the error)
    if (diskEditable) {
      const d = disk.value(true);
      if (d && d.auto && !diskAuto0) out.data_disk_auto = true;
      else if (d && !d.auto && (diskAuto0 || d.gb !== diskGB0)) out.data_partition_gb = d.gb;
    }
    return out;
  }
  function dirty() {
    if (!ctl.busy) attr(save, 'aria-disabled', Object.keys(changes()).length ? null : true);
  }
  ctl.form.addEventListener('input', dirty);
  ctl.form.addEventListener('change', dirty);
  if (profile) void loadProfiles();
  async function loadProfiles() {
    try {
      const data = await api.get('/api/instances/' + i + '/device-options');
      if (ctl.closed) return;
      if (!Array.isArray(data?.device_profiles)) throw new Error('device_profiles');
      const items = [h('option', { value: 'default', text: t('镜像默认机型') })];
      for (const p of data.device_profiles) {
        if (data.profile_available !== true && p.id !== profile0) continue;
        items.push(h('option', { value: p.id, text: !p.name ? p.model : p.name.endsWith(p.model) ? p.name : p.name + ' (' + p.model + ')' }));
      }
      if (!items.some((option) => option.value === profile0)) {
        items.push(h('option', { value: profile0, text: profile0 }));
      }
      profile.replaceChildren(...items);
      profile.value = profile0;
      profileLoaded = true;
      profile.disabled = data.profile_available !== true && profile0 === 'default';
      dirty();
    } catch {
      if (ctl.closed) return;
      profile.replaceChildren(h('option', { value: profile0, text: t('机型列表读取失败') }));
    }
  }
  // a broken saved section still stops the instance's launch: say so, though there are no fields for it
  if (inst0.regional && inst0.regional.error) showError(box, { message: t('语言/时区配置无效：{error}', { error: inst0.regional.error }), advice: t('修正 mas-avd.json 的 regional 设置后重试。') });

  async function saveSettings() {
    if (ctl.busy || save.getAttribute('aria-disabled') === 'true') return;
    if (performance.validate && !performance.validate(box)) return;
    if (diskEditable && disk.value() === null) return;
    const pending = changes();
    if (pending.diagnostics === false) {
      ctl.busy = true;
      diagnostics.disabled = true;
      box.hidden = true;
      setBusy(save, true, t('正在读取清理范围…'));
      try {
        const preview = await api.get(`/api/instances/${i}/diagnostics/preview`);
        if (ctl.closed) return;
        if (!preview || preview.index !== i || !Number.isSafeInteger(preview.files) || preview.files < 0 || !Number.isSafeInteger(preview.bytes) || preview.bytes < 0) {
          throw new Error(t('读不到诊断日志清理范围，请稍后重试'));
        }
        if (!await confirmDisable(preview)) return;
      } catch (e) {
        showError(box, e);
        return;
      } finally {
        ctl.busy = false;
        diagnostics.disabled = false;
        setBusy(save, false);
        dirty();
      }
      if (ctl.closed) return;
    }
    return submit(ctl, save, t('正在保存…'), box, async () => {
      const r = await api.patch(`/api/instances/${i}`, pending);
      const k = S.list.instances.findIndex((x) => x.index === i);
      if (k >= 0 && r.instance) S.list.instances[k] = r.instance;
      if (r.boss_key_taken) {
        // saved, but another program has the key: say so (the settings page marks it too)
        return { tone: 'warn', title: t('已保存，但老板键用不了'), text: t('{boss_key} 被别的程序占了，在设置里换一个。', { boss_key: r.instance.boss_key }) };
      }
      if ('diagnostics' in pending) {
        let text = t('诊断模式已开启，立即生效。');
        if (!pending.diagnostics) {
          const cleanup = r.diagnostics_cleanup;
          text = cleanup ? t('诊断模式已关闭，已清理 {files} 个文件（{bytes}）。', { files: cleanup.files, bytes: fmtBytes(cleanup.bytes) }) : t('诊断模式已关闭。');
        }
        if (r.applies_next_boot && Object.keys(pending).some((k) => k !== 'diagnostics')) text += t('其他设置在下次开机生效。');
        if (r.warnings && r.warnings.length) text += gap() + r.warnings.join(semi());
        return { title: t('已保存'), text };
      }
      return r.applies_next_boot ? { title: t('已保存，下次开机生效'), text: t('实例正在运行，这次开机还是原来的设置。') } : { title: t('已保存') };
    }, dirty);
  }

  function confirmDisable(preview) {
    return new Promise((resolve) => {
      let accepted = false;
      const desc = 's-diagnostics-off-' + i;
      const ok = h('button', { class: 'btn btn-danger', type: 'submit' }, h('span', { text: t('关闭并清理日志') }));
      const confirm = openDialog({
        title: t('关闭诊断模式？'), form: true, alert: true, desc,
        body: h('div', { class: 'dlg-body' }, h('p', { id: desc, text: t('预计清理 {files} 个日志文件（{bytes}）。', { files: preview.files, bytes: fmtBytes(preview.bytes) }) })),
        actions: { ok },
        onSubmit() { accepted = true; confirm.close(); },
      });
      confirmation = confirm;
      confirm.onClose.push(() => { confirmation = null; resolve(accepted); });
    });
  }

  // The data disk details (GET /api/instances/{i}/disk) are read once, when 详情 is opened; the list poll never asks
  // for them. Each row is shown only when the back end could read it (never a placeholder).
  let diskInfo = null;
  let diskLoading = false;
  async function openDiskDetails() {
    if (diskLoading || diskInfo) return;
    diskLoading = true;
    render();
    try {
      const info = await api.get(`/api/instances/${i}/disk`);
      if (ctl.closed) return;
      if (!info || info.index !== i) throw new Error(t('读不到数据盘的信息，请稍后重试'));
      diskInfo = info;
    } catch (e) {
      if (!ctl.closed) showError(box, e);
    } finally {
      diskLoading = false;
      if (!ctl.closed) render();
    }
  }
  function diskDetailRows() {
    if (!diskInfo) return [];
    const rows = [];
    const add = (info, prefix) => {
      if (info.logical_bytes > 0) rows.push([prefix + t('逻辑大小'), fmtBytes(info.logical_bytes)]);
      if (info.on_disk_bytes != null) rows.push([prefix + t('宿主占用'), fmtBytes(info.on_disk_bytes)]);
      if (info.sparse != null) rows.push([prefix + t('稀疏文件'), info.sparse ? t('是') : t('否')]);
    };
    add(diskInfo, '');
    if (diskInfo.backing) add(diskInfo.backing, t('后备盘') + ' · ');
    return rows;
  }
  const diskAction = (inst) => (!can(inst, 'diskInfo') || diskInfo ? null
    : btn('link-btn', diskLoading ? t('读取中…') : t('详情'), openDiskDetails, diskLoading ? { 'aria-disabled': 'true' } : null));

  let sig = '';
  const render = () => {
    const inst = instance(i);
    if (!inst) { ctl.close(); return; }
    if (display.syncOrientation(inst.config?.orientation || 'landscape')) dirty();
    display.headless(inst.running && inst.window === false);
    runNote.hidden = !inst.running;
    attr(del, 'aria-disabled', inst.running || null);
    del.title = inst.running ? t('先关机才能删除') : '';
    const rows = infoRows(inst, diskAction(inst), diskDetailRows());
    const s = JSON.stringify(rows.map((r) => r.slice(0, 3))) + (diskLoading ? '…' : '');
    if (s === sig) return;
    sig = s;
    kv.replaceChildren(...rows.flatMap(([k, v, extra, act]) => [h('dt', { text: cap(k) }),
      h('dd', null, h('span', { class: extra === 'mono' ? 'v mono' : 'v' }, v, extra && extra !== 'mono' && h('span', { class: 'dim', text: extra })), act)]));
  };
  const un = subscribe(render);
  render();
  dirty(); // an invalid saved Next rate can be repaired by saving the proposed default as-is
  ctl.onClose.push(() => { if (confirmation) confirmation.close(); un(); settingsOpen.delete(i); });
}

// ---- boss key (ModAVD/ModAVD#101)
// The key a KeyboardEvent.code stands for, as the manager writes it ("1", "A", "F5", "Num0", "PageUp"); '' when a boss
// key cannot use it. The code is the key's place, not its character: Ctrl+Alt+Shift+1 stays "1" on any layout.
const NAMED_KEYS = { Space: 'Space', PageUp: 'PageUp', PageDown: 'PageDown', End: 'End', Home: 'Home', Insert: 'Insert',
  Delete: 'Delete', ArrowLeft: 'Left', ArrowUp: 'Up', ArrowRight: 'Right', ArrowDown: 'Down' };
export function bossKeyName(code) {
  let m;
  if ((m = /^Digit([0-9])$/.exec(code))) return m[1];
  if ((m = /^Key([A-Z])$/.exec(code))) return m[1];
  if ((m = /^F([1-9]|1[0-9]|2[0-4])$/.exec(code))) return 'F' + m[1];
  if ((m = /^Numpad([0-9])$/.exec(code))) return 'Num' + m[1];
  return NAMED_KEYS[code] || '';
}

// bossKeyOf is the key combination of a keydown: { key } ("Ctrl+Alt+Shift+1"), { partial } while only modifiers are
// held, { error } for one a boss key cannot be, or null for keys the field lets through (Tab moves on).
export function bossKeyOf(e) {
  const mods = [e.ctrlKey && 'Ctrl', e.altKey && 'Alt', e.shiftKey && 'Shift'].filter(Boolean);
  if (e.metaKey || e.key === 'Meta' || e.key === 'OS') return { error: t('Win 的组合 Windows 自己留着用，换一个') };
  if (['Control', 'Alt', 'Shift', 'AltGraph'].includes(e.key)) return { partial: mods.join('+') };
  if (e.key === 'Tab' && !e.ctrlKey && !e.altKey) return null;
  const name = bossKeyName(e.code);
  if (!name) return { error: t('这个键不能用：要数字、字母、F1–F24、小键盘数字或 Home / End 这类键') };
  if (!mods.length) return { error: t('至少要带 Ctrl、Alt、Shift 中的一个') };
  return { key: [...mods, name].join('+') };
}

// bossKeyField is the 老板键 row of the settings drawer: click the field and press the combination; the × clears it.
// A key is tried at once (POST /api/boss-keys/check) and marked when another program has it. Hidden when this
// manager has no boss keys (not Windows).
function bossKeyField(initial, onChange) {
  let value = initial;
  const input = h('input', { class: 'input', id: 's-bosskey', readonly: true, autocomplete: 'off', value: initial,
    placeholder: t('无'), 'aria-describedby': 's-bosskey-h' });
  const warn = h('span', { class: 'bk-warn', role: 'img', title: t('这个键被别的程序占了，换一个'), 'aria-label': t('这个键被别的程序占了，换一个'), hidden: true }, icon('alert'));
  const clear = ibtn('x', t('清空老板键（这台不要老板键）'), () => set(''));
  const err = h('p', { class: 'f-err', role: 'alert', hidden: true });
  const help = hint(t('点一下输入框，再按想用的组合，至少带 Ctrl、Alt、Shift 中的一个。按一下藏起这台的窗口，再按一下叫回来；几台用同一个键就一起藏、一起显示。立即生效；关掉管理器窗口后留在托盘，照样能用。'), 's-bosskey-h');
  const label = h('label', { class: 'f-label', for: 's-bosskey', text: t('老板键') });
  const ctl = cell(h('span', { class: 'bosskey' }, input, clear, warn), err, help);
  label.hidden = ctl.hidden = true;
  let seq = 0;
  const check = async (key) => {
    const n = ++seq;
    if (!key) { warn.hidden = true; return; }
    try {
      const r = await api.post('/api/boss-keys/check', { key });
      if (n === seq) warn.hidden = !r.taken;
    } catch { if (n === seq) warn.hidden = true; }
  };
  function set(key) {
    err.hidden = true;
    value = key;
    input.value = key;
    onChange();
    check(key);
  }
  input.addEventListener('keydown', (e) => {
    const k = bossKeyOf(e);
    if (!k) return;
    e.preventDefault();
    e.stopPropagation();
    if (k.partial !== undefined) { input.value = k.partial ? k.partial + '+…' : value; return; }
    if (k.error) {
      input.value = value;
      err.replaceChildren(icon('alert'), h('span', { text: k.error }));
      err.hidden = false;
      return;
    }
    set(k.key);
  });
  // letting go of the modifiers without a key puts the value back
  input.addEventListener('keyup', (e) => { if (!e.ctrlKey && !e.altKey && !e.shiftKey) input.value = value; });
  input.addEventListener('blur', () => { input.value = value; });
  api.get('/api/boss-keys').then((r) => {
    if (!r || !r.supported) return;
    label.hidden = ctl.hidden = false;
    warn.hidden = !initial || !(r.taken || []).includes(initial);
  }).catch(() => {});
  return { row: [label, ctl], value: () => value, changed: () => value !== initial };
}

function infoRows(inst, diskAction, diskRows = []) {
  const p = inst.ports || {};
  const cfg = inst.config || {};
  const shm = inst.screencap || {};
  const port = S.list && S.list.adb_server_port;
  const gpuMode = gpuModeText(inst);
  return [
    [t('编号'), String(inst.index)],
    [t('状态'), inst.status === 'online' ? t('运行中 · PID {pid} · {uptime}', { pid: inst.pid, uptime: uptime(inst.started_at) }) : inst.status === 'starting' ? t('开机中 · PID {pid}', { pid: inst.pid }) : t('已关机')],
    [t('adb 地址'), inst.adb_address, 'mono', ibtn('copy', t('复制 adb 地址'), () => A.copy(inst.adb_address))],
    [t('序列号'), inst.serial, port ? t('私有 adb server {port} 上', { port }) : ''],
    [t('端口'), t('控制台 {console} · adb {adb} · gRPC {grpc}', { console: p.console, adb: p.adb, grpc: p.grpc })],
    [t('数据盘'), cfg.data_disk_mode === 'manual' ? t('{gb} GB（指定大小）', { gb: cfg.data_partition_gb }) : t('自动扩盘（{gb} GB）', { gb: cfg.data_partition_gb }),
      inst.data_space && inst.data_space.host_bytes >= 0 ? t('电脑上实际占 {size}', { size: fmtBytes(inst.data_space.host_bytes) }) : '', diskAction],
    ...(inst.engine === 'next' ? [[t('数据盘加密'), cfg.data_encryption === 'none' ? t('未加密（明文保存，建好后不能更改）') : t('已加密（建好后不能更改）')]] : []),
    ...(inst.data_growth ? [[t('数据盘扩容'), inst.data_growth.message, inst.data_growth.advice || '']] : []),
    ...diskRows,
    [t('显示'), cfg.width ? `${cfg.width}×${cfg.height} · ${cfg.dpi} dpi` : '—'],
    ...(gpuMode ? [[t('渲染方式'), gpuMode]] : []),
    [t('渲染器'), inst.renderer || cap(inst.initialized ? t('未知') : t('首次开机后才知道')), rendererNote(inst)],
    [t('截图共享内存'), shm.shm || '—', shm.shm ? (shm.shm_ready ? t('已就绪') : t('未就绪')) : ''],
    [t('首次初始化'), inst.initialized ? t('已完成') : t('还没做（首次开机时做，{time}）', { time: MIN12 })],
    // the record in mas-avd.json (InstanceInfo.play_store, play_store_partial); the card's 「更多操作」 menu adds or removes it
    inst.engine === 'next' && inst.play_store && !inst.legacy_next_image ? [t('Google Play 商店'), t('系统自带'), '']
      : inst.play_store_partial ? [t('Google Play 商店'), t('只装了一部分'), t('商店文件不全或版本过旧，请在「更多操作」里重新补全或移除')]
      : [t('Google Play 商店'), inst.play_store ? t('已补全') : t('没有'), inst.play_store ? '' : t('要用的话在实例的「更多操作」菜单里补全')],
    [t('报告 GLES 3.2'), cap(inst.gles32 ? t('开（实验）') : t('关')), inst.gles32 ? t('只改报的版本，实际渲染仍是 3.1；在「更多操作」里关闭') : t('实验功能，要用的话在实例的「更多操作」菜单里开启')],
    [t('路径'), inst.path, 'mono', ibtn('folder', t('打开实例目录'), () => A.openFolder('instance', inst.index))],
  ];
}

// ---- delete
export function openDelete(i) {
  const inst = instance(i);
  if (!inst) return;
  const who = quoted(inst);
  const descId = 'd-desc-' + i;
  const chk = h('input', { type: 'checkbox', id: 'd-ok' });
  // running: say so and offer the 关机 right here (the note hides by itself once the instance is off)
  const stopBtn = h('button', { class: 'btn btn-secondary btn-sm', type: 'button' });
  stopBtn.addEventListener('click', () => { if (stopBtn.getAttribute('aria-disabled') !== 'true') A.stop(i); });
  const runNote = h('div', { class: 'note-box tone-warn has-act', role: 'status' }, icon('alert'),
    h('span', { class: 'nb-text', text: t('实例正在运行，先关机才能删除。') }), stopBtn);
  const box = errorBox();
  const del = h('button', { class: 'btn btn-danger', type: 'submit', 'aria-disabled': 'true' }, icon('trash'), h('span', { text: t('永久删除') }));
  const ctl = openDialog({
    title: t('删除实例？'), cls: 'dlg-delete', form: true, focus: '#d-ok', alert: true, desc: descId,
    lead: h('span', { class: 'dlg-lead tone-err' }, icon('trash')),
    body: h('div', { class: 'dlg-body' },
      h('p', { class: 'danger-text', id: descId }, ...tNode(t('{who}会连同里面装的游戏、登录状态和所有数据一起永久删除，不能恢复。'), { who: h('strong', { text: who }) })),
      h('div', { class: 'path-box', text: inst.path }), runNote,
      h('label', { class: 'checkbox danger' }, chk, h('span', { text: t('我明白，所有数据都会删除') })), box),
    actions: { ok: del },
    onSubmit() {
      if (!chk.checked) chk.focus();
      submit(ctl, del, t('正在删除…'), box, async () => {
        await api.del(`/api/instances/${i}?confirm=1`);
        S.list.instances = S.list.instances.filter((x) => x.index !== i);
        const s = settingsOpen.get(i);
        if (s) s.close();
        return { title: t('已删除{who}', { who }) };
      }, sync);
    },
  });
  let stopSig = '';
  function sync() {
    const cur = instance(i);
    if (!cur) return;
    runNote.hidden = !cur.running;
    const job = lastJob(i, true);
    const stopping = S.pending[i] === 'stop' || cur.busy === 'stopping' || (job && job.kind === 'stop');
    if (stopSig !== String(stopping)) {
      stopSig = String(stopping);
      stopBtn.replaceChildren(...(stopping ? [h('span', { class: 'spin' }), h('span', { text: t('正在关机…') })] : [icon('power'), h('span', { text: t('关机') })]));
      attr(stopBtn, 'aria-busy', stopping || null);
      attr(stopBtn, 'aria-disabled', stopping || null);
    }
    if (!ctl.busy) attr(del, 'aria-disabled', chk.checked && !cur.running ? null : true);
  }
  chk.addEventListener('change', sync);
  ctl.onClose.push(subscribe(sync));
  sync();
}

// ---- delete several (ModAVD#240): tick the instances (running ones cannot be ticked), the names to be deleted are
// listed, one confirmation; then they are deleted one after another and the toast says which were and which not
export function openDeleteMany() {
  if (!S.list) return;
  const picks = new Map();
  const listEl = h('div', { class: 'pick-list' });
  for (const inst of S.list.instances) {
    const c = h('input', { type: 'checkbox' });
    const note = h('span', { class: 'muted' });
    picks.set(inst.index, { c, note });
    listEl.append(h('label', { class: 'checkbox' }, c, h('span', { text: quoted(inst, inst.index) }), note));
  }
  const descId = 'dm-desc';
  const desc = h('p', { class: 'danger-text', id: descId });
  const chk = h('input', { type: 'checkbox', id: 'dm-ok' });
  const box = errorBox();
  const del = h('button', { class: 'btn btn-danger', type: 'submit', 'aria-disabled': 'true' }, icon('trash'), h('span', { text: t('永久删除') }));
  const selected = () => [...picks].filter(([, p]) => p.c.checked && !p.c.disabled).map(([i]) => i);
  const ctl = openDialog({
    title: t('批量删除实例'), cls: 'dlg-delete', form: true, alert: true, desc: descId,
    lead: h('span', { class: 'dlg-lead tone-err' }, icon('trash')),
    body: h('div', { class: 'dlg-body' }, hint(t('勾上要删除的实例；在运行的要先关机。')), listEl, desc,
      h('label', { class: 'checkbox danger' }, chk, h('span', { text: t('我明白，勾上的实例所有数据都会删除') })), box),
    actions: { ok: del },
    onSubmit() {
      const sel = selected();
      if (!sel.length || !chk.checked) { chk.focus(); return; }
      submit(ctl, del, t('正在删除…'), box, async () => {
        const done = [];
        const failed = [];
        for (const i of sel) {
          const who = quoted(instance(i), i);
          try {
            await api.del(`/api/instances/${i}?confirm=1`);
            done.push(who);
            S.list.instances = S.list.instances.filter((x) => x.index !== i);
            const s = settingsOpen.get(i);
            if (s) s.close();
          } catch (e) {
            failed.push(t('{who}没删：{reason}', { who, reason: e.message || String(e) }));
          }
        }
        const deleted = done.length ? t('已删除{names}', { names: done.join(enumComma()) }) : '';
        if (!failed.length) return { title: t('已删除 {n} 台实例', { n: done.length }), text: deleted };
        return { tone: 'err', title: t('{n} 台实例没删', { n: failed.length }), text: [...failed, deleted].filter(Boolean).join(semi()) };
      }, sync);
    },
  });
  function sync() {
    for (const [i, p] of picks) {
      const cur = instance(i);
      p.c.disabled = !cur || cur.running;
      if (p.c.disabled) p.c.checked = false;
      setText(p.note, !cur ? t('已删除') : cur.running ? t('运行中，先关机') : '');
    }
    const sel = selected();
    desc.replaceChildren(...(sel.length
      ? tNode(t('{who}会连同里面装的游戏、登录状态和所有数据一起永久删除，不能恢复。'), { who: h('strong', { text: sel.map((i) => quoted(instance(i), i)).join(enumComma()) }) })
      : [t('勾上要删除的实例。')]));
    if (!ctl.busy) attr(del, 'aria-disabled', sel.length && chk.checked ? null : true);
  }
  listEl.addEventListener('change', sync);
  chk.addEventListener('change', sync);
  ctl.onClose.push(subscribe(sync));
  sync();
}
