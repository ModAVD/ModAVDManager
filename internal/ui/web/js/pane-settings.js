// The settings of an instance: the first page behind ⋯ (pane.js). Only what can be changed or done; how the instance is doing
// is on its card and in the status line. What the instance does not support is not shown (inst-rows.js, enginecaps.js).
//
// 性能, 显示, 声音 and 运行 are changes that wait for 保存 (edits.js). The name, 诊断模式 and the size of the card are done at once.

import { T } from './copy.js';
import { h, icon, btn, ibtn, attr, setText } from './dom.js';
import { api } from './api.js';
import * as A from './actions.js';
import { S, instance, update } from './store.js';
import { can, declares, engineCapsOf } from './enginecaps.js';
import { groupsOf, densities, RESOLUTIONS, DIRECTIONS } from './levels.js';
import { label, ownTitle, defaultName, fmtBytes } from './format.js';
import { desk, sizeOf } from './desk.js';
import { SIZES } from './grid.js';
import { resizeCard } from './arrange.js';
import { quickRows, moreRows, systemRows, installerNote, powerRow, removal } from './inst-rows.js';
import { change, valueOf, changed, patch, displayBad } from './edits.js';
import { section, line, displayDimensions, toggle, radios, choice, tip, notice, entries, question, saveBar } from './pane-parts.js';
import { loadDiagnostics, frameRuntimes } from './diagnostics.js';
import { openComponents } from './panels.js';
import { readModels, modelName } from './pane-model.js';
import { toast, toastError, onDialogClose } from './ui.js';

let bossKeys = null; // whether this manager has them: asked once
let modelsRead = false; // the names of the devices are asked for once
const cards = { of: '', can: null }; // what the graphics cards can do with the runtimes of 补帧, asked once for the ones that are here

export const settings = {
  title: T.page.set,
  open(ctx) {
    const { id: i, signal } = ctx;
    const read = {};
    let asking = ''; // the question on the page: diag | force | del
    let logs = null; // what turning 诊断模式 off is going to delete
    // host_gpu is a string key, not a numeric setting. Read the cached host list only when the panel opens.
    let gpuList = null, gpuRead = false, gpuFailed = false, gpuBackend = true, gpuError = '';
    const gpuCapable = () => S.info?.host_gpu_supported === true && gpuBackend;
    const gpuDevices = () => (Array.isArray(gpuList) ? gpuList : []).filter((d) => d && typeof d.key === 'string' && d.key);
    const gpuGroups = (value) => {
      const devices = gpuDevices();
      const options = [['auto', T.set.auto], ...devices.map((d) => [d.key, d.name || d.key])];
      if (value && value !== 'auto' && !devices.some((d) => d.key === value)) options.push([value, gpuRead ? T.set.gpuMissingItem : T.set.gpuLoadingItem]);
      return [{ options }];
    };
    let working = ''; // diag | del: on its way
    const now = () => update();

    const name = nameHead(ctx);
    const quick = entries('quick', ctx.go);

    // the size of the card
    const size = radios(T.size.title, SIZES.map((x) => [x, T.size[x]]), (x) => resizeCard(i, x));
    const sizes = section(T.size.title, size.el);

    // ---- what is saved together
    const rows = {};
    const setting = (key, text, part, set, { note, even = true, later = T.save.tagNext } = {}) => {
      const row = line(text, part.el, { note, even });
      rows[key] = { ...row, part, show(inst, on, marks) { row.el.hidden = !on; if (!on) return; set(inst, valueOf(inst, key)); row.later(marks.has(key) ? later : ''); } };
      return row.el;
    };
    const edit = (key, of = (x) => x) => (value) => change(ctx.inst(), key, of(value));
    const list = (key, text) => { const part = choice(text, edit(key, Number)); return setting(key, text, part, (inst, value) => part.set(groupsOf([inst], key, value), value)); };
    const few = (key, text, options, of) => { const part = radios(text, options, edit(key, of)); return setting(key, text, part, (_, value) => part.set(String(value))); };
    const flag = (key, text, more) => { const part = toggle(text, edit(key)); return setting(key, text, part, (_, value) => part.set(value), { even: false, ...more }); };

    const gpuTip = tip();
    const gpu = choice(T.set.gpu, edit('host_gpu')); // stable string key, not the numeric list helper
    const gpuRow = setting('host_gpu', T.set.gpu, gpu, (inst, value) => {
      gpu.set(gpuGroups(value), value);
      const missing = value !== 'auto' && !gpuDevices().some((d) => d.key === value);
      gpuTip.set(!gpuRead ? T.set.gpuLoading : gpuFailed ? T.set.gpuReadFailed : gpuError ? T.set.gpuReadFailedDetail(gpuError) : !gpuDevices().length ? T.set.gpuNone : missing ? T.set.gpuMissing : '');
    });
    const ccd = choice(T.set.ccd, edit('ccd_affinity'));
    const ccdRow = setting('ccd_affinity', T.set.ccd, ccd, (inst, value) => {
      const groups = inst.config.ccd_groups;
      const options = [['auto', T.set.ccdDefault]];
      if (Array.isArray(groups) && groups.length >= 2) {
        options.push(['off', T.set.ccdOff], ['balanced', T.set.ccdBalanced]);
        for (const g of groups) options.push([String(g.id), T.set.ccdGroup(g.id, g.cores, g.cache_mib)]);
      }
      if (!options.some(([id]) => id === value)) options.push([value, T.set.ccdUnavailable]);
      ccd.set([{ options }], value);
    }, { note: T.set.ccdNote });
    const fpsBad = tip('is-bad');
    const perf = section(T.set.perf, list('memory_mb', T.set.mem), list('cpu', T.set.cpu), list('fps', T.set.fps), ccdRow, gpuRow, fpsBad.el, gpuTip.el);

    const resTip = tip();
    const dpi = choice(T.set.dpi, edit('dpi', Number));
    const dimensions = displayDimensions((key, value) => change(ctx.inst(), key, value));
    const disp = section(T.set.disp, few('resolution', T.set.res, [...RESOLUTIONS, ['0', T.set.custom]], Number), ...dimensions.el,
      setting('dpi', T.set.dpi, dpi, (inst, value) => dpi.set(densities(value, inst), value)),
      few('orientation', T.set.dir, DIRECTIONS), resTip.el);

    // the one setting of its group: the title of the group is its name
    const sound = radios(T.set.snd, [['always', T.set.sndOn], ['window', T.set.sndWin], ['off', T.set.sndOff]], edit('sound'));
    const soundLater = h('em', { class: 'line-later', text: T.save.tagNext, hidden: true });
    const soundTip = tip();
    const snd = section(T.set.snd, sound.el, soundTip.el);
    snd.firstChild.append(soundLater);

    const diag = toggle(T.set.diag, (on) => void setDiagnostics(on));
    const diagRow = line(T.set.diag, diag.el, { note: T.set.diagNote });
    const diagAsk = question(() => unask(diag.el), () => void setDiagnostics(false, true));
    const run = section(T.set.run, flag('app_keepalive', T.set.keep, { note: T.set.keepNote }), flag('smart_memory_optimization', T.set.smart, { note: T.set.smartNote, later: '' }), // it is there within seconds
      flag('show_window_fps', T.set.showfps, { later: T.save.tagWin }), diagRow.el, diagAsk.el);

    // ---- 补帧 and 超分辨率: what the window does to the picture
    const frames = choice(T.set.frames, edit('frame_generation'));
    const times = choice(T.set.times, edit('frame_multiplier', Number));
    const larger = choice(T.set.larger, edit('super_resolution'));
    const later = T.save.tagWin;
    const framesTip = tip();
    const framesBad = notice();
    const picture = section(T.set.picture,
      setting('frame_generation', T.set.frames, frames, (_, value) => frames.set([{ options: [['off', T.set.sndOff], ...frameRuntimes().map((x) => [x.id, x.name])] }], value), { later }),
      setting('frame_multiplier', T.set.times, times, (inst, value) => {
        const most = mostTimes(inst);
        times.set([{ options: Array.from({ length: most - 1 }, (_, k) => [k + 2, T.set.timesOf(k + 2)]) }], Math.min(value, most));
      }, { later }),
      framesTip.el, framesBad.el,
      setting('super_resolution', T.set.larger, larger, (_, value) => larger.set([{ options: [['off', T.set.sndOff], ...['1080p', '1440p', '2160p'].map((x) => [x, x])] }], value), { later }), h('p', { class: 'tip', text: T.set.framesNote }));
    const mostTimes = (inst) => cards.can?.[valueOf(inst, 'frame_generation')]?.max_multiplier || 2;

    if (!cards.can) cards.of = ''; // the last answer did not come: ask again, once for each time the page is opened
    // Only when XeSS or DLSS is chosen and here: the answer takes seconds, and nobody else waits for it.
    async function readCards(inst) {
      const chosen = valueOf(inst, 'frame_generation');
      const here = frameRuntimes().filter((x) => x.ready && x.id !== 'fsr').map((x) => x.id + x.version).join(' ');
      if (!frameRuntimes().some((x) => x.id === chosen && x.ready && x.id !== 'fsr') || cards.of === here) return;
      cards.of = here;
      cards.can = null;
      try {
        cards.can = (await api.get('/api/components/framegen-capabilities')).capabilities;
      } catch { cards.can = null; } // not known: 2, as before; the window says more in its log
      now();
    }
    // ---- what leads somewhere
    const more = entries('entries', ctx.go);
    const system = entries('entries', ctx.go);
    const translator = choice(T.page.translator, edit('next_translator'));
    const backend = choice(T.set.gfx, edit('graphics_backend'));
    let openGL = false; // whether KernelSU is there for it
    // what can be chosen now, and what is
    const backends = (inst) => (engineCapsOf(inst)?.graphics_backends || []).filter((x) => x !== 'opengl' || openGL || x === inst.config?.graphics_backend);
    const installer = choice(T.page.installer, edit('next_installer'));
    const installerTip = tip();
    const moreBox = section(T.act.more, more.el);
    const systemBox = section(T.set.sys, setting('next_translator', T.page.translator, translator,
      (_, value) => translator.set([{ options: [['auto', T.set.auto], ['google', 'Google'], ['digitalis', 'Digitalis']] }], value)),
      setting('graphics_backend', T.set.gfx, backend, (inst, value) => backend.set([{ options: backends(inst).map((x) => [x, { vulkan: 'Vulkan', opengl: 'OpenGL' }[x] || x]) }], value), { note: T.set.gfxNote }),
      setting('next_installer', T.page.installer, installer, (_, value) => installer.set([{ options: [['installerx', 'InstallerX'], ['stock', T.installer.own]] }], value)),
      installerTip.el, system.el);

    // ---- the end: 强制关机 and 删除
    const canForce = () => { const x = powerRow(ctx.inst()); return x.force && !x.disabled && declares(ctx.inst(), 'force_stop'); };
    const power = btn('btn btn-secondary', h('span', { text: T.act.force }), () => {
      if (power.getAttribute('aria-disabled') !== 'true' && canForce()) ask('force'); // the job can change before the next render
    });
    const del = btn('btn is-alarm', [icon('trash'), h('span', { text: T.act.del })], () => ask('del'));
    const two = h('div', { class: 'two' }, power, del);
    const forceAsk = question(() => unask(power), () => { const x = canForce() && powerRow(ctx.inst()); unask(power); if (x) x.run(); });
    const delAsk = question(() => { if (working !== 'del') unask(del); }, () => {
      const x = removal(ctx.inst());
      if (x.yes !== answer) return; // 关机 was clicked, and it has just gone off
      if (x.ok) void remove();
      else x.run();
    });
    let answer = ''; // what the question about 删除 offers
    const end = h('section', { class: 'sec is-end' }, two, forceAsk.el, delAsk.el);

    const bar = saveBar(i);

    function ask(what) { asking = what; now(); }
    function unask(back) { asking = ''; now(); requestAnimationFrame(() => back.focus({ preventScroll: true })); }

    async function setDiagnostics(on, sure = false) {
      if (working) return;
      working = 'diag';
      now();
      try {
        if (!on && !sure) {
          logs = await api.get(`/api/instances/${i}/diagnostics/preview`, { signal });
          const whole = (n) => Number.isSafeInteger(n) && n >= 0;
          if (!logs || logs.index !== i || !whole(logs.files) || !whole(logs.bytes)) throw new Error(T.set.diagBad);
          if (logs.files) { asking = 'diag'; return; } // there is something to lose: ask first
        }
        const r = await patch(i, { diagnostics: on });
        if (sure) unask(diag.el);
        const cleaned = r.diagnostics_cleanup;
        const text = (r.warnings || []).join('\n');
        if (!on) toast({ title: cleaned?.files ? T.set.diagDone(fmtBytes(cleaned.bytes)) : T.set.diagOff, text });
        else if (text) toast({ tone: 'warn', title: T.save.ok, text });
      } catch (e) { toastError(e); } finally {
        working = '';
        now();
      }
    }

    async function remove() {
      if (working) return;
      working = 'del';
      now();
      const was = label(ctx.inst());
      try {
        await A.remove(i);
        toast({ icon: 'trash', title: T.done.deleted(was) });
      } catch (e) { toastError(e); } finally {
        working = '';
        now();
      }
    }

    // What the server has to be asked for. Again when a dialog closes: it may have changed it.
    async function readMore() {
      const inst = instance(i);
      if (!inst) return;
      const jobs = [];
      if (S.list?.keymap_supported && can(inst, 'keymap')) {
        jobs.push(api.get(`/api/instances/${i}/keymap`, { signal }).then((x) => {
          read.scheme = (x?.enabled !== false && x?.profiles?.find((p) => p.id === x.activeProfileId)?.name) || T.val.disabled;
        }));
      }
      if (bossKeys == null) jobs.push(api.get('/api/boss-keys', { signal }).then((x) => { bossKeys = !!x?.supported; }));
      if (S.info?.host_gpu_supported === true) {
        gpuRead = false;
        gpuError = '';
        jobs.push(api.get('/api/host-gpus', { signal }).then((x) => {
          gpuRead = true;
          if (x?.supported === true) {
            gpuList = Array.isArray(x.devices) ? x.devices : [];
            gpuFailed = false;
            gpuBackend = true;
            gpuError = typeof x.error === 'string' ? x.error.trim() : '';
          } else { gpuBackend = false; gpuFailed = true; gpuError = ''; }
        }).catch(() => { if (!signal.aborted) { gpuRead = true; gpuFailed = true; gpuError = ''; } }));
      }
      if (inst.config?.graphics_backend) {
        jobs.push(readModels(i, signal).then((x) => { openGL = x.openGL; }).catch(() => {})); // not known: as it was
      } else if (inst.config?.device_profile && !modelName(inst) && !modelsRead) {
        modelsRead = true;
        jobs.push(readModels(i, signal).catch(() => { modelsRead = false; }));
      }
      if (jobs.length) await Promise.allSettled(jobs);
      if (!signal.aborted) now();
    }
    void readMore();
    if (!S.components) loadDiagnostics().catch(() => {}); // for 补帧; without the answer it is not shown
    onDialogClose(() => void readMore(), signal);

    return {
      head: name.el,
      body: [quick.el, sizes, perf, disp, snd, run, picture, moreBox, systemBox, end],
      foot: bar.el,
      update(inst) {
        const cfg = inst.config || {};
        const edited = changed(inst);
        const marks = new Set(inst.running ? edited : []); // what waits for the next start is marked while it runs
        const free = can(inst, 'change');
        const next = inst.engine === 'next';
        name.set(inst, free);
        quick.set(quickRows(inst));

        sizes.hidden = desk.mode === 'list';
        size.set(sizeOf(i));

        perf.hidden = disp.hidden = snd.hidden = !free;
        for (const key of ['memory_mb', 'cpu', 'fps', 'resolution', 'dpi', 'orientation']) rows[key].show(inst, free, marks);
        if (cfg.ccd_affinity !== 'auto' && valueOf(inst, 'ccd_affinity') !== 'auto') marks.delete('ccd_affinity');
        rows.ccd_affinity.show(inst, free && next && typeof cfg.ccd_affinity === 'string', marks);
        const hostGPU = free && gpuCapable();
        rows.host_gpu.show(inst, hostGPU, marks);
        if (!hostGPU) gpuTip.set('');
        fpsBad.set(cfg.fps_invalid && !edited.includes('fps') ? T.set.fpsBad : '');
        dimensions.set(valueOf(inst, 'resolution'), valueOf(inst, 'width'), valueOf(inst, 'height'), displayBad(inst));
        resTip.set(edited.some((k) => ['resolution', 'width', 'height'].includes(k)) ? T.set.resTip : '');
        sound.set(valueOf(inst, 'sound'));
        soundLater.hidden = !marks.has('sound');
        soundTip.set(valueOf(inst, 'sound') === 'window' ? T.set.sndTip : '');

        const diagnostics = free && can(inst, 'diagnostics');
        rows.app_keepalive.show(inst, free && can(inst, 'appKeepalive'), marks);
        rows.smart_memory_optimization.show(inst, free && next && engineCapsOf(inst)?.smart_memory_optimization === true, marks);
        rows.show_window_fps.show(inst, free && next && declares(inst, 'window_fps') && typeof cfg.show_window_fps === 'boolean', marks);
        const pictured = free && next && typeof cfg.frame_generation === 'string' && frameRuntimes().length > 0;
        const chosen = valueOf(inst, 'frame_generation');
        const runtime = frameRuntimes().find((x) => x.id === chosen);
        const cannot = !!runtime?.ready && chosen !== 'fsr' && cards.can?.[chosen]?.available === false;
        rows.frame_generation.show(inst, pictured, marks);
        rows.frame_multiplier.show(inst, pictured && !!runtime?.ready && mostTimes(inst) > 2, marks);
        rows.super_resolution.show(inst, pictured, marks);
        framesTip.set(pictured && chosen === 'dlss' ? T.set.framesDlss : '');
        framesBad.set(!pictured || !runtime ? null : !runtime.ready ? { tone: 'warn', title: T.set.framesMiss(runtime.name), text: '', acts: [{ text: T.act.getComp, run: () => openComponents(chosen) }] }
          : cannot ? { tone: 'warn', title: T.set.framesCant(runtime.name), text: '' } : null);
        picture.hidden = !pictured;
        if (pictured) void readCards(inst);
        diagRow.el.hidden = !diagnostics;
        diag.set(inst.diagnostics, working === 'diag');
        if (asking === 'diag' && !(diagnostics && inst.diagnostics)) asking = '';
        diagAsk.set(asking === 'diag' ? { text: T.set.diagAsk(logs.files, fmtBytes(logs.bytes)), yes: T.set.diagYes, disabled: !!working } : null);
        run.hidden = [...run.children].slice(1).every((x) => x.hidden);

        rows.next_translator.show(inst, free && ['auto', 'google', 'digitalis'].includes(cfg.next_translator), marks);
        rows.graphics_backend.show(inst, free && typeof cfg.graphics_backend === 'string' && backends(inst).length > 1, marks);
        const installs = free && typeof cfg.next_installer === 'string';
        rows.next_installer.show(inst, installs, marks);
        installerTip.set(installs ? installerNote(inst) : '');
        const list1 = moreRows(inst, { scheme: read.scheme, boss: bossKeys, model: modelName(inst) });
        more.set(list1);
        moreBox.hidden = !list1.length;
        system.set(systemRows(inst));

        power.hidden = !declares(inst, 'force_stop');
        const forced = canForce();
        if (asking === 'force' && !forced) asking = '';
        const covers = asking === 'force' || asking === 'del';
        attr(power, 'aria-disabled', forced ? null : 'true');
        attr(power, 'title', powerRow(inst).force ? null : T.set.forceOff);
        forceAsk.set(asking === 'force' ? { text: T.set.forceAsk, yes: T.act.force, bad: true } : null);
        const gone = removal(inst);
        answer = gone.yes;
        delAsk.set(asking !== 'del' ? null : working === 'del' ? { text: gone.text, yes: T.multi.deleting, bad: true, disabled: true }
          : { text: gone.text, yes: gone.yes, bad: gone.ok, disabled: gone.disabled });
        two.hidden = covers;
        bar.set(inst);
      },
      // a setting by its name in the request, or delete: the question
      show(field) {
        if (field === 'delete') return ask('del');
        const row = rows[field];
        if (!row || row.el.hidden) return undefined;
        row.el.scrollIntoView({ block: 'center' });
        return (row.part.el.querySelector?.('[tabindex="0"]') || row.part.el).focus({ preventScroll: true });
      },
      escape() {
        if (name.cancel()) return true;
        if (!asking) return false;
        if (working !== 'del') unask({ diag: diag.el, force: power, del }[asking]);
        return true;
      },
      close: name.close,
    };
  },
};

// The name in the title: a click turns it into a field. Enter, ✓ or leaving the field keep what is typed, Escape does not.
// What could not be saved is in the field again, at once or at the next click.
const unsent = new Map(); // index -> {value: what was typed, was: the name it had}
function nameHead(ctx) {
  const { id: i } = ctx;
  const text = h('span');
  const show = btn('pane-name', [text, icon('pen')], start, { title: T.act.rename });
  const plain = h('span');
  const title = h('h2', null, show, plain);
  const input = h('input', { class: 'input', maxlength: '40', autocomplete: 'off', spellcheck: 'false', 'aria-label': T.set.name, placeholder: defaultName(i) });
  const field = h('div', { class: 'pane-rename', hidden: true }, input, ibtn('check', T.act.save, () => void keep(true), 'icon-btn'));
  const el = h('div', { class: 'pane-title' }, title, field);
  let sent = null; // what was typed, until the instance has it

  function start() {
    const own = ownTitle(ctx.inst());
    const kept = unsent.get(i);
    input.value = kept?.was === own ? kept.value : own;
    title.hidden = true;
    field.hidden = false;
    input.focus({ preventScroll: true });
    input.select();
  }
  function end(focus) {
    title.hidden = false;
    field.hidden = true;
    if (focus) show.focus({ preventScroll: true });
  }
  async function keep(focus) {
    if (field.hidden) return;
    const inst = instance(i);
    const value = input.value.trim();
    end(focus);
    unsent.delete(i);
    if (!inst || value === ownTitle(inst)) return;
    sent = value || defaultName(i);
    update();
    try { await patch(i, { title: value }); } catch (e) {
      unsent.set(i, { value, was: ownTitle(inst) });
      if (focus && el.isConnected && document.activeElement === show) start(); // the user is still at it
      toastError(e);
    } finally {
      sent = null;
      update();
    }
  }
  input.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); void keep(true); } });
  // not when only the window has lost the focus
  field.addEventListener('focusout', (e) => { if (!field.contains(e.relatedTarget)) setTimeout(() => { if (!field.contains(document.activeElement)) void keep(false); }, 0); });

  return {
    el,
    set(inst, free) {
      const name = sent ?? label(inst);
      show.hidden = !free;
      plain.hidden = free;
      setText(text, name);
      setText(plain, name);
    },
    cancel() {
      if (field.hidden) return false;
      unsent.delete(i);
      end(true);
      return true;
    },
    close() { if (field.isConnected && !field.hidden) void keep(false); },
  };
}
