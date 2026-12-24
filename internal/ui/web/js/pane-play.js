// The Play Store of an Android 14 instance (API.md "Google Play 商店"): put in and taken out, each with a restart, and the
// number Google wants registered before one can sign in. It needs the root's files (组件) and the execution bridge.

import { T } from './copy.js';
import { h, btn, ibtn, setText } from './dom.js';
import { api } from './api.js';
import * as A from './actions.js';
import { S, update } from './store.js';
import { can } from './enginecaps.js';
import { hasNextEngine } from './images.js';
import { stateOf } from './inst-rows.js';
import { openComponents } from './panels.js';
import { copyText, onDialogClose, toast, toastError } from './ui.js';
import { section, question, tip, notice, taskRow, taskOf, failedTask, gate, showIn } from './pane-parts.js';
import { asker, wide, lock } from './pane-ask.js';

export const play = {
  title: T.page.play,
  has: (inst) => can(inst, 'store'),
  open(ctx) {
    const { id: i, signal } = ctx;
    const q = asker();
    const task = taskRow();
    const failed = notice();
    const now = notice();
    const put = wide('', () => q.ask('in'), 'btn-primary');
    const out = wide(T.play.remove, () => q.ask('out'), 'is-alarm');
    const ask = question(() => q.leave(q.is('in') ? put : out), () => {
      const install = q.is('in');
      q.leave();
      // files that are missing after all: what there is gets read again, and the page says so
      void A.playStore(i, install ? 'install' : 'uninstall', (e) => { if (e?.details?.reason === 'playstore_files_missing') A.reloadComponents(); else toastError(e); });
    });
    const main = section('', failed.el, now.el, h('div', { class: 'side' }, put, out), ask.el);

    // ---- the number to register
    let id = null; // {decimal, hex}
    let state = ''; // reading | copied | none | byHand
    const need = gate(ctx, 'on', T.gsf.need);
    const word = h('span');
    const copy = btn('btn btn-secondary', word, () => void readId());
    const say = tip();
    const dec = h('dd');
    const hex = h('dd');
    const numbers = h('dl', { class: 'ids', hidden: true }, h('dt', { text: T.gsf.dec }), dec, h('dt', { text: T.gsf.hex }), hex,
      ibtn('copy', T.gsf.hexCopy, async () => { if (await copyText(id.hex)) toast({ title: T.gsf.copied, text: id.hex }); }));
    const step = (text, ...more) => h('li', null, h('span', { text }), more);
    const ways = h('div', null,
      h('ol', { class: 'ways' }, step(T.gsf.way1, copy), step(T.gsf.way2, btn('btn btn-secondary', T.act.open, () => void register())), step(T.gsf.way3)),
      say.el, numbers, h('p', { class: 'tip', text: T.gsf.tip }));
    const gsf = section(T.gsf.title, need.el, ways);

    async function readId() {
      if (state === 'reading') return;
      state = 'reading';
      update();
      try {
        id = await api.get(`/api/instances/${i}/playstore-gsfid`, { signal });
        state = (await copyText(id.decimal)) ? 'copied' : 'byHand';
      } catch (e) {
        state = e?.details?.reason === 'no_gsf_id' ? 'none' : '';
        if (!state) toastError(e);
      }
      if (!signal.aborted) update();
    }
    async function register() {
      try {
        await api.post('/api/open', { what: 'uncertified' });
        toast({ title: T.gsf.opened });
      } catch (e) { toastError(e); }
    }

    function show(inst) {
      if (!inst) return;
      const { off, v } = stateOf(inst);
      const why = v.kind ? T.menu.taken : T.menu.wait;
      const busy = taskOf(inst);
      const there = !!inst.play_store;
      const part = !there && !!inst.play_store_partial;
      const files = S.components?.play_store;
      const missing = !there && !!files && !files.ready;
      const noBridge = !there && can(inst, 'bridge') && inst.bridge === 'off';
      const own = hasNextEngine(S.list); // its files are not offered for download any more
      if ((q.is('in') && (there || missing || noBridge)) || (q.is('out') && !there && !part)) q.clear();
      task.set(busy);
      showIn(main, !busy);
      failed.set(busy ? null : failedTask(i, ['playstore-install', 'playstore-uninstall']));
      now.set({ tone: there ? 'ok' : part ? 'warn' : 'idle', title: there ? T.val.yes : part ? T.val.part : T.val.no,
        text: [part && T.play.partNote, noBridge ? T.bridge.first : missing && (own ? T.play.needOwn : T.play.need)].filter(Boolean).join('\n'),
        acts: missing && !noBridge ? [{ text: own ? T.play.own : T.play.get, run: () => openComponents('playStore') }] : [] });
      setText(put, part ? T.play.again : T.play.install);
      showIn(put, !there && !missing && !noBridge && !q.any());
      showIn(out, (there || part) && !q.any());
      lock(put, off, why);
      lock(out, off, why);
      const on = !!inst.running;
      ask.set(q.is('in') ? { text: on ? T.play.askOn : T.play.askOff, yes: part ? T.play.again : T.play.install, disabled: off }
        : q.is('out') ? { text: on ? T.play.goneOn : T.play.goneOff, yes: T.play.remove, bad: true, disabled: off } : null);

      showIn(gsf, there && !busy);
      showIn(ways, there && !busy && !need.set(inst));
      setText(word, state === 'copied' ? T.gsf.copied : T.act.copy);
      lock(copy, state === 'reading');
      say.set(state === 'none' ? T.gsf.none : state === 'byHand' ? T.gsf.byHand : '');
      numbers.hidden = !id;
      setText(dec, id?.decimal);
      setText(hex, id?.hex);
    }

    A.reloadComponents();
    onDialogClose(A.reloadComponents, signal);
    return { body: [main, gsf, task.el], update: show, escape() { if (!q.any()) return false; q.leave(q.is('in') ? put : out); return true; } };
  },
};
