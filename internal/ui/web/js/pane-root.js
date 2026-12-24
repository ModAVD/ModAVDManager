// 应用 root 权限: whether apps of an Android 17 instance may ask for root (API.md AppRootStatus). Turning it on installs the
// KernelSU app, at once or at the next start; turning it off takes every grant back, which restarts an instance that runs.

import { T } from './copy.js';
import { h, attr, setText } from './dom.js';
import { api } from './api.js';
import * as A from './actions.js';
import { lastJob } from './store.js';
import { stateOf, hasRoot } from './inst-rows.js';
import { section, line, toggle, question, notice, taskRow, taskOf, failedTask, showIn } from './pane-parts.js';
import { asker, wide, lock } from './pane-ask.js';

export const root = {
  title: T.page.root,
  has: hasRoot,
  open(ctx) {
    const { id: i, signal } = ctx;
    const q = asker();
    let app; // whether the KernelSU app is there: true, false, null when Android did not say, undefined not read yet
    let readFor = ''; // the run of the instance that was read in

    const task = taskRow();
    const failed = notice();
    const now = notice();
    const sw = toggle(T.root.sw, (on) => { if (on) void A.appRoot(i, true); else q.ask('off'); });
    const row = line(T.root.sw, sw.el);
    const value = h('span', { class: 'line-value' });
    const appRow = line(T.root.app, value, { note: T.root.appNote });
    const warn = notice();
    // taking back did not get to its end: the switch is off already, and this does it again
    const again = wide(T.root.again, () => q.ask('off'));
    const asked = () => (row.el.hidden ? again : sw.el);
    const ask = question(() => q.leave(asked()), () => { q.leave(asked()); void A.appRoot(i, false); });
    const body = section('', failed.el, now.el, row.el, again, ask.el, appRow.el, warn.el);

    async function readApp() {
      try { app = (await api.get(`/api/instances/${i}/app-root`, { signal }))?.manager_installed ?? null; } catch { app = null; }
      if (!signal.aborted) show(ctx.inst());
    }

    function show(inst) {
      const state = inst?.next_app_root;
      if (!state) return;
      const { off, v } = stateOf(inst);
      const busy = taskOf(inst);
      task.set(busy);
      showIn(body, !busy);
      const bad = state.unreadable || state.settings_invalid;
      const left = !bad && state.cleanup_pending;
      const on = !bad && !left && !!state.enabled;
      const blocked = !bad && !!state.blocked; // by modavd.toml, or by the boot that runs
      // the boot that runs, or the next one of an instance that is off, is without KernelSU: nothing can ask for root in it
      const without = blocked && (!inst.running || !!state.boot_blocked);
      failed.set(busy ? null : failedTask(i, ['app-root']));
      now.set(state.unreadable ? { tone: 'warn', title: T.root.unread }
        : bad ? { tone: 'warn', title: state.cleanup_pending ? T.root.wrongLeft : T.root.wrong, text: T.root.fix }
          : left ? { tone: 'warn', title: T.root.left, text: blocked ? T.root.blocked : T.root.leftNote }
            : on ? { tone: blocked ? 'warn' : 'ok', title: without ? T.root.off : T.root.on, text: blocked ? T.root.blocked : T.root.onNote }
              : { tone: 'idle', title: T.root.off, text: blocked ? T.root.blocked : '' });

      const why = v.kind ? T.menu.taken : T.menu.wait;
      showIn(row.el, !bad && !left);
      sw.set(on, off || (blocked && !on)); // one that is on can still be turned off
      attr(sw.el, 'title', off ? why : null);
      // turned on while the instance is off: the app is installed at the next start
      const last = lastJob(i);
      row.later(on && !blocked && !inst.running && last?.kind === 'app-root' && last.state === 'done' && last.result?.enabled ? T.save.tagNext : '');
      if (!on && !left) q.clear();
      showIn(again, left && !q.any());
      lock(again, off, why);
      // a boot without KernelSU is not restarted for it (approot Run); one with it is, whatever modavd.toml says by now
      const restarts = inst.running && !state.boot_blocked;
      ask.set(q.any() ? { text: restarts ? T.root.askOn : T.root.askOff, yes: restarts ? T.root.yesOn : T.root.yesOff, disabled: off } : null);
      warn.set(!on && !bad && !q.any() ? { tone: 'warn', title: T.root.warn } : null);

      const run = on && !busy && !off && v.key === 'online' ? String(inst.started_at_ms || inst.started_at || 'on') : '';
      if (run !== readFor) {
        readFor = run;
        app = undefined;
        if (run) void readApp();
      }
      showIn(appRow.el, !!run && app !== undefined);
      setText(value, app == null ? T.root.appBad : app ? T.val.yes : T.val.no);
    }

    return { body: [body, task.el], update: show, escape() { if (!q.any()) return false; q.leave(asked()); return true; } };
  },
};
