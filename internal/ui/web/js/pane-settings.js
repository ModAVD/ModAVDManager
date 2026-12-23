// The settings of an instance: the first page behind ⋯ (pane.js). Only what can be changed or done; how the instance is doing
// is on its card and in the status line. What the instance does not support is not shown (inst-rows.js, enginecaps.js).
//
// 性能, 显示, 声音 and 运行 are changes that wait for 保存 (edits.js). The name, 诊断模式 and the size of the card are done at once.

import { T } from './copy.js';
import { h, icon, btn, ibtn, attr, setText } from './dom.js';
import { api } from './api.js';
import * as A from './actions.js';
import { S, instance, update } from './store.js';
import { can, engineCapsOf } from './enginecaps.js';
import { label, ownTitle, defaultName, fmtBytes } from './format.js';
import { desk, sizeOf } from './desk.js';
import { SIZES } from './grid.js';
import { resizeCard } from './arrange.js';
import { quickRows, moreRows, systemRows, powerRow, removal } from './inst-rows.js';
import { change, valueOf, changed, saved, defaultOf, patch, DPI_OF } from './edits.js';
import { section, line, toggle, radios, choice, tip, entries, question, saveBar, SETTLE_MS } from './pane-parts.js';
import { toast, toastError, onDialogClose } from './ui.js';

// ---- the steps of the lists. An instance of the new engine says what it can have; the others have these
const MEM = [3072, 4096, 5120, 6144, 8192];
const CPU = [2, 4, 6];
const FPS = [15, 30, 60];
const DPI = [160, 240, 280, 320, 400, 480];

const upTo = (from, to, step) => Array.from({ length: Math.floor((to - from) / step) + 1 }, (_, k) => from + k * step);
const isRange = (caps, name) => Number.isInteger(caps?.['min_' + name]) && Number.isInteger(caps['max_' + name]);

function choicesOf(inst, key) {
  const caps = engineCapsOf(inst);
  const next = inst.engine === 'next' && ['cpu', 'memory_mb', 'fps'].every((name) => isRange(caps, name));
  if (key === 'cpu') return next ? upTo(caps.min_cpu, caps.max_cpu, 1) : CPU;
  if (key === 'fps') return next && caps.fps_choices?.length ? caps.fps_choices : FPS;
  if (!next) return caps?.memory_choices?.length ? caps.memory_choices : MEM;
  return [...new Set([...upTo(caps.min_memory_mb, caps.max_memory_mb, 512), caps.max_memory_mb])];
}

const TEXT = {
  memory_mb: (n) => (n % 512 ? n + ' MB' : n / 1024 + ' GB'),
  cpu: T.unit.core,
  fps: T.unit.fps,
};

// the steps, what the instance has (also while another one is chosen) and what is shown
const withOwn = (steps, inst, key, now) => [...new Set([...steps, saved(inst, key), now])].filter((n) => n != null).sort((a, b) => a - b);

// the groups of a list; the usual one is marked
function groupsOf(inst, key, now) {
  const values = withOwn(choicesOf(inst, key), inst, key, now);
  const option = (n) => [n, TEXT[key](n), n === defaultOf(inst, key) ? T.unit.def : ''];
  const part = (text, of) => ({ label: text, options: values.filter(of).map(option) });
  if (key === 'memory_mb' && inst.engine === 'next') return [part(T.unit.memLow, (n) => n < 4096), part(T.unit.memStd, (n) => n >= 4096)].filter((g) => g.options.length);
  if (key === 'fps' && values.length > 6) return [part(T.unit.std, (n) => n <= 60), part(T.unit.high, (n) => n > 60)];
  return [{ options: values.map(option) }];
}

let bossKeys = null; // whether this manager has them: asked once, and only when an instance has none set
const models = new Map(); // id -> name, of the devices an instance can say it is

export const settings = {
  title: T.page.set,
  open(ctx) {
    const { id: i, signal } = ctx;
    const read = {};
    let asking = ''; // the question on the page: diag | force | del
    let logs = null; // what turning 诊断模式 off is going to delete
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
    const list = (key, text) => { const part = choice(text, edit(key, Number)); return setting(key, text, part, (inst, value) => part.set(groupsOf(inst, key, value), value)); };
    const few = (key, text, options, of) => { const part = radios(text, options, edit(key, of)); return setting(key, text, part, (_, value) => part.set(String(value))); };
    const flag = (key, text, more) => { const part = toggle(text, edit(key)); return setting(key, text, part, (_, value) => part.set(value), { even: false, ...more }); };

    const fpsBad = tip('is-bad');
    const perf = section(T.set.perf, list('memory_mb', T.set.mem), list('cpu', T.set.cpu), list('fps', T.set.fps), fpsBad.el);

    const resTip = tip();
    const dpi = choice(T.set.dpi, edit('dpi', Number));
    const disp = section(T.set.disp, few('resolution', T.set.res, [...DPI_OF.keys()].sort((a, b) => a - b).map((n) => [String(n), n + 'p']), Number),
      setting('dpi', T.set.dpi, dpi, (inst, value) => dpi.set([{ options: withOwn(DPI, inst, 'dpi', value).map((n) => [n, String(n)]) }], value)),
      few('orientation', T.set.dir, [['landscape', T.set.land], ['portrait', T.set.port]]), resTip.el);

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

    // ---- what leads somewhere
    const more = entries('entries', ctx.go);
    const system = entries('entries', ctx.go);
    const translator = choice(T.page.translator, edit('next_translator'));
    const moreBox = section(T.act.more, more.el);
    const systemBox = section(T.set.sys, setting('next_translator', T.page.translator, translator,
      (_, value) => translator.set([{ options: [['auto', T.set.auto], ['google', 'Google'], ['digitalis', 'Digitalis']] }], value)), system.el);

    // ---- the end: 后台开机 or 强制关机, and 删除
    const powerText = h('span');
    let force = null; // what the button is now, and since when
    let since = 0;
    const power = btn('btn btn-secondary', powerText, () => {
      if (power.getAttribute('aria-disabled') === 'true' || performance.now() - since < SETTLE_MS) return;
      const x = powerRow(ctx.inst());
      if (x.force !== force) return; // it is another one by now, only not on the page yet
      if (x.force) ask('force');
      else x.run();
    });
    const del = btn('btn is-alarm', [icon('trash'), h('span', { text: T.act.del })], () => ask('del'));
    const two = h('div', { class: 'two' }, power, del);
    const forceAsk = question(() => unask(power), () => { const x = powerRow(ctx.inst()); unask(power); if (x.force && !x.disabled) x.run(); });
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
      if (!inst.boss_key && bossKeys == null) jobs.push(api.get('/api/boss-keys', { signal }).then((x) => { bossKeys = !!x?.supported; }));
      const model = inst.config?.device_profile;
      if (model && model !== 'default' && !models.has(model)) {
        models.set(model, ''); // asked once
        jobs.push(api.get(`/api/instances/${i}/device-options`, { signal }).then((x) => { for (const p of x?.device_profiles || []) models.set(p.id, p.name || p.model); })
          .catch(() => models.delete(model)));
      }
      if (jobs.length) await Promise.allSettled(jobs);
      if (!signal.aborted) now();
    }
    void readMore();
    onDialogClose(() => void readMore(), signal);

    return {
      head: name.el,
      body: [quick.el, sizes, perf, disp, snd, run, moreBox, systemBox, end],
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
        fpsBad.set(cfg.fps_invalid && !edited.includes('fps') ? T.set.fpsBad : '');
        resTip.set(edited.includes('resolution') ? T.set.resTip : '');
        sound.set(valueOf(inst, 'sound'));
        soundLater.hidden = !marks.has('sound');
        soundTip.set(valueOf(inst, 'sound') === 'window' ? T.set.sndTip : '');

        const diagnostics = free && can(inst, 'diagnostics');
        rows.app_keepalive.show(inst, free && can(inst, 'appKeepalive'), marks);
        rows.smart_memory_optimization.show(inst, free && next && engineCapsOf(inst)?.smart_memory_optimization === true, marks);
        rows.show_window_fps.show(inst, free && next && typeof cfg.show_window_fps === 'boolean', marks);
        diagRow.el.hidden = !diagnostics;
        diag.set(inst.diagnostics, working === 'diag');
        if (asking === 'diag' && !(diagnostics && inst.diagnostics)) asking = '';
        diagAsk.set(asking === 'diag' ? { text: T.set.diagAsk(logs.files, fmtBytes(logs.bytes)), yes: T.set.diagYes, disabled: !!working } : null);
        run.hidden = [...run.children].slice(1).every((x) => x.hidden);

        rows.next_translator.show(inst, free && ['auto', 'google', 'digitalis'].includes(cfg.next_translator), marks);
        const list1 = moreRows(inst, { scheme: read.scheme, boss: bossKeys, model: models.get(cfg.device_profile) });
        more.set(list1);
        moreBox.hidden = !list1.length;
        system.set(systemRows(inst));

        const left = powerRow(inst);
        if (asking === 'force' && (!left.force || left.disabled)) asking = '';
        const covers = asking === 'force' || asking === 'del';
        if (left.force !== force || (two.hidden && !covers)) since = performance.now(); // it turned, or is back where 取消 was
        force = left.force;
        setText(powerText, force ? T.act.force : T.act.bare);
        attr(power, 'aria-disabled', left.disabled ? 'true' : null);
        attr(power, 'title', left.title || null);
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
