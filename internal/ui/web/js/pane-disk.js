// 存储空间 of an instance: what it takes on this computer, how large it may get, and 释放空间.

import { tNode } from './i18n.js';
import { T } from './copy.js';
import { h, btn, attr, setText } from './dom.js';
import { S, instance, lastJob } from './store.js';
import { can, isSharedDisk } from './enginecaps.js';
import { shortBytes, diskBytes, diskUsage } from './format.js';
import { viewState } from './cardlook.js';
import { canGrow } from './inst-rows.js';
import { driveOf, bytesOf } from './receipts.js';
import { change, changed, valueOf, saved, leastLimit, limitBad, limitWaits } from './edits.js';
import { section, line, radios, tip, question, saveBar, taskRow, taskOf, notice, failedTask, lastOf, showIn } from './pane-parts.js';
import * as A from './actions.js';

const TIDY = ['disk-reclaim', 'disk-compact'];

export const disk = {
  title: T.page.disk,
  open(ctx) {
    const { id: i } = ctx;

    const used = h('b');
    const left = h('span');
    const share = h('i');
    const bar = h('div', { class: 'disk-bar', 'aria-hidden': 'true' }, share);
    const plain = h('div', null, tNode(T.card.disk('{size}'), { size: used }));
    const split = h('div');
    const top = h('section', { class: 'sec' }, h('div', { class: 'disk-now' }, plain, split, left), bar);

    // ---- the limit: it grows by itself, or up to a size the user sets
    const first = (inst) => (saved(inst, 'data_limit') === 'auto' ? Math.max(leastLimit(inst), 64) : saved(inst, 'data_limit'));
    const way = radios(T.disk.size, [['auto', T.disk.auto], ['manual', T.disk.fix]], (x) => change(ctx.inst(), 'data_limit', x === 'auto' ? x : first(ctx.inst())));
    const input = h('input', { class: 'input', inputmode: 'numeric', maxlength: '3', autocomplete: 'off', 'aria-label': T.disk.maxAria, oninput: () => {
      const digits = input.value.replace(/\D/g, '');
      if (digits !== input.value) input.value = digits;
      change(ctx.inst(), 'data_limit', digits && Number(digits));
    } });
    const size = line(T.disk.max, h('span', { class: 'with-suffix' }, input, h('span', { class: 'suffix', text: 'GB' })), { note: T.disk.growOnly });
    attr(input, 'aria-describedby', size.el.querySelector('small').id);
    const autoTip = tip('has-more');
    const detach = tip();
    const fixed = h('span', { class: 'line-value' });
    const fixedRow = line(T.disk.max, fixed);
    const growth = notice();
    const crypt = h('span', { class: 'line-value' });
    const cryptRow = line(T.disk.enc, crypt, { note: T.disk.encNote });
    const later = h('em', { class: 'line-later', text: T.save.tagNext, hidden: true });
    const limit = section(T.disk.size, way.el, size.el, autoTip.el, fixedRow.el, detach.el, growth.el, cryptRow.el);
    limit.firstChild.append(later);

    // ---- 释放空间 may start an instance that is off, and shuts it down again; one that runs is shut down and started again,
    // so that is asked first
    let asking = false;
    let refused = null;
    let begun = false; // just now, on this page
    const words = h('span');
    const go = btn('btn btn-secondary', T.disk.tidy, () => {
      if (go.getAttribute('aria-disabled') === 'true') return;
      if (ctx.inst().running) ask(true);
      else start(false);
    });
    const row = h('div', { class: 'line' }, h('span', { class: 'line-name' }, words), go);
    const task = taskRow();
    const bad = notice();
    const rest = tip();
    const sure = question(() => ask(false), () => start(true));
    const tidy = section(T.disk.tidy, bad.el, task.el, row, rest.el, sure.el);

    function ask(on) {
      asking = on;
      page.update(ctx.inst());
      if (!on) go.focus({ preventScroll: true });
    }
    function start(yes) {
      asking = false;
      refused = null;
      begun = true;
      void A.diskReclaim(i, yes, (e) => {
        refused = { tone: 'err', title: e.message, text: e.advice, close: () => { refused = null; page.update(ctx.inst()); } };
      });
    }

    const foot = saveBar(i);
    const page = {
      body: [top, limit, tidy],
      foot: foot.el,
      update(inst) {
        const cfg = inst.config || {};
        const { host_bytes: bytes = -1, host_free_bytes: free = -1 } = inst.data_space || {};
        const shared = isSharedDisk(inst.data_space);
        const total = diskBytes(inst.data_space);
        top.hidden = !shared && !(bytes >= 0);
        plain.hidden = shared;
        split.hidden = !shared;
        setText(used, shortBytes(bytes));
        setText(split, shared ? diskUsage(inst.data_space, false) : '');
        left.hidden = !(free >= 0);
        bar.hidden = left.hidden || total < 0;
        const drive = driveOf(inst.path || S.list?.root);
        setText(left, drive ? T.disk.left(drive, shortBytes(free)) : T.disk.leftAny(shortBytes(free)));
        share.style.width = (bar.hidden ? 0 : total / (total + free || 1) * 100).toFixed(1) + '%';

        const grows = canGrow(inst);
        const now = valueOf(inst, 'data_limit');
        const auto = now === 'auto';
        const held = grows && limitWaits(inst);
        way.el.hidden = !grows;
        way.set(auto ? 'auto' : 'manual', held);
        size.el.hidden = !grows || auto;
        input.disabled = held;
        if (!auto && input.value !== String(now)) input.value = String(now);
        const wrong = limitBad(inst);
        attr(input, 'aria-invalid', wrong ? 'true' : null);
        size.say(wrong ? T.disk.bad(leastLimit(inst)) : T.disk.growOnly, wrong);
        autoTip.set(shared ? T.disk.paused : grows && auto ? T.disk.autoTip : '');
        detach.set(shared ? T.disk.detach(i) : '');
        setText(later, shared ? T.disk.shared : held ? T.disk.off : T.save.tagNext);
        later.hidden = !(held || inst.running && changed(inst).includes('data_limit'));
        fixedRow.el.hidden = grows;
        setText(fixed, (cfg.data_partition_gb || 16) + ' GB');
        const more = inst.data_growth;
        growth.set(more?.message ? { tone: more.advice ? 'warn' : 'info', title: more.message, text: more.advice } : null);
        cryptRow.el.hidden = inst.engine !== 'next' || !cfg.data_encryption;
        setText(crypt, cfg.data_encryption === 'none' ? T.val.off : T.val.on);

        tidy.hidden = !can(inst, 'compact');
        const v = viewState(inst);
        const doing = taskOf(inst);
        const still = inst.status === 'offline' || inst.status === 'online';
        const off = shared || !still || v.held || !!v.kind;
        task.set(doing);
        if (doing && begun) tidy.scrollIntoView({ block: 'nearest' });
        begun = false;
        if (shared || doing || !inst.running) asking = false;
        bad.set(doing ? null : refused || failedTask(i, TIDY));
        showIn(row, !doing && !asking);
        attr(go, 'aria-disabled', off ? 'true' : null);
        attr(go, 'title', shared ? T.disk.detach(i) : !off ? null : still && !v.held ? T.menu.taken : T.menu.wait);
        const said = doing ? null : outcome(i);
        setText(words, said?.title || T.disk.tidyNote);
        rest.set(asking ? '' : said?.text || '');
        sure.set(asking ? { text: T.disk.tidyAsk, yes: T.disk.tidyYes, disabled: off } : null);
        foot.set(inst);
      },
      show(field) {
        if (field === 'limit' && input.disabled) limit.scrollIntoView({ block: 'nearest' });
        else if (field === 'limit') input.focus();
        else if (field === 'tidy') tidy.scrollIntoView({ block: 'nearest' });
      },
      escape() {
        if (!asking) return false;
        ask(false);
        return true;
      },
    };
    return page;
  },
};

// what the last 释放空间 has done, until something else is done to the instance: {title, text}
function outcome(i) {
  const job = lastOf(i, TIDY);
  if (job?.state !== 'done' || lastJob(i) !== job || !instance(i)) return null;
  const r = job.result || {};
  const whole = job.kind === 'disk-reclaim';
  const bytes = bytesOf(whole ? r.compact : r);
  const trimmed = !whole || (r.trim_confirmed && !r.reclaim_skipped);
  return { title: bytes ? T.disk.freed(shortBytes(bytes)) : trimmed ? T.disk.freedNone : '', text: trimmed ? '' : r.reclaim_skipped ? T.done.freedRoot : T.done.freedLater };
}