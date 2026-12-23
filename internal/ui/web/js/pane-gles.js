// OpenGL ES 版本: the version an Android 14 instance says it has (API.md "报告 GLES 3.2"). It is still drawn with 3.1; the Play
// Store goes by what is said. A change restarts the instance; it is written through the execution bridge, so 3.2 needs that.

import { T } from './copy.js';
import * as A from './actions.js';
import { can } from './enginecaps.js';
import { stateOf } from './inst-rows.js';
import { setText } from './dom.js';
import { section, question, tip, notice, taskRow, taskOf, failedTask, showIn } from './pane-parts.js';
import { asker, wide, lock } from './pane-ask.js';

export const gles = {
  title: T.page.gles,
  has: (inst) => can(inst, 'gles'),
  open(ctx) {
    const { id: i } = ctx;
    const q = asker();
    const task = taskRow();
    const failed = notice();
    const now = notice();
    const note = tip();
    const go = wide('', () => q.ask('go'));
    const ask = question(() => q.leave(go), () => { q.leave(go); void A.gles32(i, ctx.inst().gles32 ? 'off' : 'on'); });
    const body = section('', failed.el, now.el, note.el, go, ask.el);

    function show(inst) {
      if (!inst) return;
      const { off, v } = stateOf(inst);
      const busy = taskOf(inst);
      const high = !!inst.gles32;
      const noBridge = !high && inst.bridge === 'off';
      if (busy || noBridge) q.clear();
      task.set(busy);
      showIn(body, !busy);
      failed.set(busy ? null : failedTask(i, ['gles32-on', 'gles32-off']));
      now.set({ tone: high ? 'ok' : 'idle', title: T.gles.now(high ? '3.2' : '3.1'), text: noBridge ? T.bridge.first : '' });
      note.set(!high ? T.gles.tip31 : inst.play_store ? T.gles.tip32 : '');
      const yes = high ? T.gles.to31 : T.gles.to32;
      setText(go, yes);
      showIn(go, !noBridge && !q.any());
      lock(go, off, v.kind ? T.menu.taken : T.menu.wait);
      ask.set(q.any() ? { text: inst.running ? T.gles.askOn : T.gles.askOff, yes, disabled: off } : null);
    }

    return { body: [body, task.el], update: show, escape() { if (!q.any()) return false; q.leave(go); return true; } };
  },
};
