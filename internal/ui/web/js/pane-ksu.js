// KernelSU of an Android 14 instance: turned on and off, and its modules (API.md KernelSU). All of it restarts the instance; one
// that is off is started in the background for it and shut down again, except for turning KernelSU off alone, which only
// takes the start files away.

import { T } from './copy.js';
import { h, icon, ibtn, setText, keyed } from './dom.js';
import { api } from './api.js';
import * as A from './actions.js';
import { S, hostCan, ksuOffered, update } from './store.js';
import { can } from './enginecaps.js';
import { stateOf } from './inst-rows.js';
import { openComponents } from './panels.js';
import { onDialogClose, toastError } from './ui.js';
import { section, line, question, tip, notice, taskRow, taskOf, lastOf, failedTask, showIn } from './pane-parts.js';
import { asker, wide, lock } from './pane-ask.js';

const KINDS = ['ksu-install', 'ksu-uninstall', 'ksu-module-install', 'ksu-module-remove'];

export const ksu = {
  title: T.page.ksu,
  has: (inst) => can(inst, 'kernelsu'),
  open(ctx) {
    const { id: i, signal } = ctx;
    const q = asker();
    let mods = null; // the modules, once they are read
    let modsBad = false;
    let readFor = ''; // the run of the instance they were read in
    let files = []; // the module files that were chosen

    const task = taskRow();
    const after = tip();

    // ---- off, and turned on
    const failed = notice();
    const now = notice();
    const risk = notice();
    const on = wide(T.ksu.yes, turnOn, 'btn-primary');
    const onNote = tip('is-mid');
    const onAsk = question(() => q.leave(on), () => { q.leave(); install(); });
    const top = section('', failed.el, now.el, risk.el, on, onNote.el, onAsk.el);

    function turnOn() { if (ctx.inst().running) q.ask('on'); else install(); }
    // files that are missing after all: what there is gets read again, and the page says so
    function install() { void A.ksuInstall(i, (e) => { if (e?.details?.reason === 'kernelsu_files_missing') A.reloadComponents(); else toastError(e); }); }

    // ---- the modules
    const rows = new Map();
    const list = h('div', { class: 'mods' });
    const listTip = tip('is-first');
    const reread = wide(T.act.retry, () => void readMods());
    const input = h('input', { type: 'file', multiple: true, accept: '.zip', hidden: true, tabindex: '-1', 'aria-hidden': 'true' });
    input.addEventListener('change', () => {
      files = [...input.files];
      input.value = '';
      if (files.length) q.ask('add');
    });
    const add = wide([icon('plus'), T.ksu.modAdd], () => input.click());
    const addNote = tip();
    addNote.set(T.ksu.modTip);
    const addAsk = question(() => q.leave(add), () => { q.leave(); void A.ksuModuleInstall(i, files); });
    const modBox = section(T.ksu.mods, listTip.el, list, reread, add, addAsk.el, addNote.el, input);

    function modRow(m) {
      const name = m.name || m.id;
      const x = ibtn('trash', T.ksu.modDel(name), () => { if (x.getAttribute('aria-disabled') !== 'true') q.ask('mod:' + m.id); }, 'icon-btn');
      const ask = question(() => q.leave(x), () => { q.leave(); void A.ksuModuleRemove(i, m.id); });
      return { el: h('div', null, line(name, x, { note: [m.version, m.author].filter(Boolean).join(' · ') }).el, ask.el), x, ask, name };
    }

    async function readMods() {
      const run = readFor;
      let got = null;
      mods = null;
      modsBad = false;
      update();
      try { got = (await api.get(`/api/instances/${i}/ksu-modules`, { signal })).modules || []; } catch { /* said on the page */ }
      if (signal.aborted || run !== readFor) return; // it has been shut down or started again since
      mods = got;
      modsBad = !got;
      update();
    }

    // ---- turned off; clean: what KernelSU has put into the instance goes too
    const clean = h('input', { type: 'checkbox', onchange: () => update() });
    const cleanRow = h('label', { class: 'checkbox' }, clean, h('span', { text: T.ksu.clean }));
    const off = wide('', () => { clean.checked = false; q.ask('off'); }, 'is-alarm');
    const offAsk = question(() => q.leave(off), () => {
      const { kernelsu, kernelsu_data: data } = ctx.inst();
      q.leave();
      void A.ksuUninstall(i, !!data && (!kernelsu || clean.checked));
    });
    offAsk.el.insertBefore(cleanRow, offAsk.el.lastElementChild);
    const end = h('section', { class: 'sec is-end' }, off, offAsk.el);

    function show(inst) {
      if (!inst) return;
      const { off: wait, v } = stateOf(inst);
      const why = v.kind ? T.menu.taken : T.menu.wait;
      const busy = taskOf(inst);
      const enabled = !!inst.kernelsu;
      const data = !!inst.kernelsu_data;
      const some = enabled || !!inst.kernelsu_partial;
      const offered = !enabled && ksuOffered();
      const missing = offered && !S.components.kernelsu.ready;
      const ready = offered && !missing;
      if ((q.is('on') && !ready) || (q.is('add') && !enabled) || (q.is('off') && !some)) q.clear();
      task.set(busy);
      after.set(busy && KINDS.includes(v.kind) ? T.ksu.after : '');

      showIn(top, !busy);
      const bad = busy ? null : failedTask(i, KINDS);
      const job = bad && lastOf(i, KINDS);
      const lost = !enabled && job?.kind === 'ksu-install';
      // it is as it was before only where the server says it has put it back: some failures end where they are
      failed.set(!lost ? bad : { ...bad, title: T.ksu.fail, text: [job.error?.details?.kernelsu_restored && T.ksu.failNote, bad.text].filter(Boolean).join('\n'),
        acts: [ready && !wait && { text: T.act.retry, run: turnOn }, hostCan('reports') && { text: T.act.log, run: () => A.exportLogs(i) }].filter(Boolean) });
      now.set(enabled ? { tone: 'ok', title: T.val.enabled, text: T.root.onNote }
        : { tone: 'idle', title: T.val.disabled, text: missing ? T.ksu.need : data ? T.ksu.left : '', acts: missing ? [{ text: T.play.get, run: () => openComponents('ksu') }] : [] });
      risk.set(offered ? { tone: 'warn', title: T.ksu.warn } : null);
      const plain = ready && !lost && !q.is('on');
      showIn(on, plain);
      lock(on, wait, why);
      onNote.set(plain ? T.ksu.note : '');
      onAsk.set(q.is('on') ? { text: inst.running ? T.ksu.ask : T.ksu.note, yes: inst.running ? T.ksu.askYes : T.ksu.yes, disabled: wait } : null);

      showIn(modBox, enabled && !busy);
      const run = enabled && !busy && !wait && v.key === 'online' ? String(inst.started_at_ms || inst.started_at || 'on') : '';
      if (run !== readFor) {
        readFor = run;
        mods = null;
        if (run) void readMods();
      }
      const shown = (run && mods) || [];
      if (q.any() && !['on', 'add', 'off'].some(q.is) && !shown.some((m) => q.is('mod:' + m.id))) q.clear();
      keyed(list, rows, shown, (m) => [m.id, m.name, m.version, m.author].join('\n'), modRow, (r, m) => {
        r.ask.set(q.is('mod:' + m.id) ? { text: T.ksu.modAsk, yes: T.ksu.modYes, bad: true, disabled: wait } : null);
      });
      listTip.set(!run ? T.ksu.modLater : modsBad ? T.ksu.modBad : !mods ? T.ksu.modRead : mods.length ? '' : T.ksu.modNone);
      showIn(reread, !!run && modsBad);
      showIn(add, !q.is('add'));
      lock(add, wait, why);
      addAsk.set(q.is('add') ? { text: (inst.running ? T.ksu.modAddOn : T.ksu.modAddOff)(files.length), yes: inst.running ? T.ksu.modAddYes : T.play.install, disabled: wait } : null);

      const wipe = !enabled && data; // it is off already: only what it left behind
      showIn(end, some && !busy);
      setText(off, wipe ? T.ksu.wipe : T.ksu.stop);
      showIn(off, !q.is('off'));
      lock(off, wait, why);
      cleanRow.hidden = wipe || !data;
      offAsk.set(q.is('off') ? { bad: true, disabled: wait, yes: wipe ? T.act.del : T.ksu.offYes,
        text: wipe ? (inst.running ? T.ksu.wipeOn : T.ksu.wipeOff) : inst.running ? T.ksu.offOn : data && clean.checked ? T.ksu.offClean : T.ksu.offOff } : null);
    }

    A.reloadComponents();
    onDialogClose(A.reloadComponents, signal);
    return { body: [top, modBox, end, task.el, after.el], update: show,
      escape() { if (!q.any()) return false; q.leave(q.is('off') ? off : q.is('add') ? add : on); return true; } };
  },
};
