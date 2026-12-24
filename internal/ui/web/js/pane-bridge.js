// 执行桥: what runs the ARM code of some games (API.md bridge-restore). Here it can be put back after an update that failed
// (Android 14), or turned off (Android 17); both start the instance, which has to be off. Installing it is for the command
// line. The button of the card leads here as well while the bridge keeps the instance from starting (inst-rows.js).

import { T } from './copy.js';
import { setText } from './dom.js';
import * as A from './actions.js';
import { bootGate, bootGateFetch, bootGateHint, openBootGate } from './bootgate.js';
import { stateOf, hasBridge } from './inst-rows.js';
import { whyFailed } from './receipts.js';
import { section, question, tip, notice, taskRow, taskOf, lastOf, failedTask, gate, showIn } from './pane-parts.js';
import { asker, wide, lock } from './pane-ask.js';

export const bridge = {
  title: T.page.bridge,
  has: hasBridge,
  open(ctx) {
    const { id: i } = ctx;
    const q = asker();
    const task = taskRow();
    const failed = notice();
    const now = notice();
    const note = tip();
    const toStop = gate(ctx, 'off', T.bridge.need);
    const toMend = gate(ctx, 'off', T.bridge.needMend);
    const missing = notice();
    const next = () => ctx.inst().engine === 'next';
    const go = wide('', () => { if (next()) q.ask('go'); else A.restoreBridge(i); }, 'btn-primary');
    const ask = question(() => q.leave(go), () => { q.leave(go); A.restoreBridge(i); });
    const body = section('', failed.el, now.el, note.el, toStop.el, toMend.el, missing.el, go, ask.el);

    function show(inst) {
      if (!inst) return;
      const { off } = stateOf(inst);
      const busy = taskOf(inst);
      const isNext = inst.engine === 'next';
      const bad = !!inst.bridge_recovery;
      const there = !!inst.bridge && inst.bridge !== 'off';
      const works = bad || (isNext && there); // something can be done here
      task.set(busy);
      showIn(body, !busy);
      const lost = busy ? null : failedTask(i, ['bridge-restore']);
      failed.set(lost && { ...lost, text: whyFailed(lastOf(i, ['bridge-restore']).error, inst.running) });
      now.set(bad ? { tone: 'err', title: inst.bridge_retry ? T.val.failed : T.bridge.bad, text: isNext ? T.bridge.badNext : inst.bridge_retry ? T.bridge.badRetry : T.bridge.badNote }
        : there ? { tone: 'ok', title: T.val.enabled } : { tone: 'idle', title: T.val.unused, text: T.bridge.offNote });
      note.set(bad ? '' : there ? (isNext ? T.bridge.tip : '') : T.bridge.offTip);

      // off first: 关机后才能停用, or 恢复
      const first = isNext ? toStop : toMend;
      const closed = works && !busy && first.set(inst);
      for (const g of [toStop, toMend]) if (!closed || g !== first) showIn(g.el, false);
      const lack = works && !closed && !busy ? bootGate(inst) : null; // it could not start then
      missing.set(lack && { tone: 'warn', title: bootGateHint(lack), acts: [{ text: bootGateFetch(lack) ? T.act.getComp : T.act.how, run: () => openBootGate(ctx.inst()) }] });
      const ready = works && !closed && !lack;
      if (!ready || !isNext) q.clear();
      setText(go, isNext ? T.act.unbridge : T.act.mend);
      showIn(go, ready && !q.any());
      lock(go, off || !!inst.busy, T.menu.taken);
      ask.set(q.any() ? { text: T.bridge.ask, yes: T.act.unbridge, disabled: off || !!inst.busy } : null);
    }

    return { body: [body, task.el], update: show,
      // from the card: what its button said
      show(field) { if (field !== 'go' || go.hidden) return; if (next()) q.ask('go'); else go.focus({ preventScroll: true }); },
      escape() { if (!q.any()) return false; q.leave(go); return true; } };
  },
};
