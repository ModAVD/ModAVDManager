// The form of a new instance, and the parts of a form that the other dialogs use too.

import { t } from './i18n.js';
import { T } from './copy.js';
import { h, icon, showError, attr } from './dom.js';
import { api } from './api.js';
import { S, update } from './store.js';
import { openDialog, toast } from './ui.js';
import { defaultName } from './format.js';
import * as A from './actions.js';

const MEM = [3072, 4096, 5120, 6144, 8192];
const CPU = [2, 4, 6];
const FPS = [60, 30, 15];
const RESOLUTION_DPI = new Map([[1080, 280], [720, 240]]);
const DPI = [160, 240, 280, 320, 400, 480];
const ORIENTATION = [['landscape', t('横屏')], ['portrait', t('竖屏')]];
const INDEXES = [0, 1, 2, 3, 4, 6, 7, 8, 9];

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

function nextPerformanceFields(prefix, caps) {
  const controls = [
    number('memory_mb', t('内存（MB）'), caps.memory_choices, n => n % 1024 ? n + ' MB' : n / 1024 + ' GB'),
    number('cpu', t('CPU 核数'), caps.cpu_choices, n => n === 1 ? t('1 核') : t('{n} 核', { n })),
    refreshRate(),
  ];
  return {
    row: selectRow(prefix + '-performance', t('性能'), null, controls),
    values: () => Object.fromEntries(controls.map(({ el }) => [el.name, Number(el.value)])),
    lockables: controls.map(({ el }) => el),
    validate(box) {
      for (const { el, choices, min, max, text } of controls) {
        const value = Number(el.value);
        if (choices) {
          if (choices.includes(value)) continue;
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
    const el = h('select', { class: 'select', id: prefix + '-fps', name: 'fps' }, choices.map(n => h('option', { value: String(n), text: n + ' Hz' })));
    el.value = String(caps.default_fps ?? 60);
    return { el, choices, field: h('label', null, h('span', { text: t('帧率（Hz）') }), el) };
  }

  function number(name, text, suggestions = [], label) {
    const id = prefix + '-' + name;
    const min = caps['min_' + name], max = caps['max_' + name];
    const list = h('datalist', { id: id + '-choices' }, suggestions.filter(n => n >= min && n <= max)
      .map(n => h('option', { value: String(n), label: label(n) })));
    const el = h('input', { class: 'input', id, name, type: 'number', step: 1, inputmode: 'numeric',
      min, max, required: true, value: String(caps['default_' + name]), list: list.id, title: min + '–' + max });
    return { el, min, max, text, field: h('label', null, h('span', { text }), el, list) };
  }
}

function performanceFields(prefix) {
  const memLabel = (n) => n % 1024 ? n + ' MB' : n / 1024 + ' GB';
  const memory = select('memory_mb', t('内存'), MEM, 6144, memLabel);
  const controls = [
    memory,
    select('cpu', 'CPU', CPU, 6, n => t('{n} 核', { n })),
    select('fps', t('帧率'), FPS, 60, n => n + ' Hz'),
  ];
  return {
    row: selectRow(prefix + '-performance', t('性能'), null, controls),
    values: () => Object.fromEntries(controls.map(({ el }) => [el.name, Number(el.value)])),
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
    return selectField(prefix + '-' + name, name, text, presets.map(value => [value, label(value)]), current);
  }
}

function displayFields(prefix) {
  const initial = { resolution: 1080, dpi: RESOLUTION_DPI.get(1080), orientation: 'landscape' };
  const resolutionSelect = select('resolution', t('分辨率'), Array.from(RESOLUTION_DPI.keys(), (value) => [value, value + 'p']));
  const dpiSelect = select('dpi', 'DPI', DPI.map((dpi) => [dpi, String(dpi)]));
  const orientationSelect = select('orientation', t('方向'), ORIENTATION);
  resolutionSelect.el.addEventListener('change', () => {
    dpiSelect.el.value = String(RESOLUTION_DPI.get(Number(resolutionSelect.el.value)));
  });
  const values = () => ({ resolution: Number(resolutionSelect.el.value), dpi: Number(dpiSelect.el.value), orientation: orientationSelect.el.value });
  return {
    row: selectRow(prefix + '-display', t('显示'), t('下次开机生效。换分辨率时 DPI 会改成对应的默认值。自动化工具里的分辨率也要跟着改。'), [resolutionSelect, dpiSelect, orientationSelect]),
    values,
    lockables: [resolutionSelect.el, dpiSelect.el, orientationSelect.el],
  };

  function select(name, text, options) {
    return selectField(prefix + '-' + name, name, text, options, initial[name]);
  }
}

// Data disk (ModAVD#153): 自动扩盘 (the default: 256 GB from the start, the host only pays for what is written) or a
// size the user sets; the size box shows only for the latter. minGB: the smallest size. value(quiet) is {auto: true}, {auto: false, gb}, or null after showing the error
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
    if (msg) toast(msg);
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
    toast({ tone: 'warn', title: T.top.fullWhy });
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
          // The manager owns the queue; the status line can cancel only this server-issued batch.
          if (res.batch_id) {
            for (const job of res.jobs) {
              const seen = S.jobs.get(job.id);
              if (seen && seen.state !== 'running') A.notifyJob(seen); // the stream finished before the queued POST snapshot arrived
              else S.watch.add(job.id);
            }
            A.onCreateBatch(res);
            return { title: t('正在依次新建 {n} 台实例', { n: res.jobs.length }),
              text: t('可在标题旁的状态条查看进度或取消。关闭窗口后，新建仍在后台继续。') };
          }
          // Older back ends still show each job in 问题反馈's 最近任务.
          for (const job of res.jobs || [res]) {
            A.onJob(job);
            S.watch.add(job.id);
          }
          return null; // the card and the status line show it from here on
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
