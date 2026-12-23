// 存储空间 of an instance: how large it may get, and 释放空间. A small dialog, until it is a page of the panel.

import { T } from './copy.js';
import { h, icon, btn, attr } from './dom.js';
import { instance, subscribe } from './store.js';
import { can } from './enginecaps.js';
import { patch } from './edits.js';
import { openDialog } from './ui.js';
import { label } from './format.js';
import { viewState } from './cardlook.js';
import { canGrow } from './inst-rows.js';
import { radios } from './pane-parts.js';
import { errorBox, hint, submit } from './forms.js';
import { openDiskReclaim } from './disk-reclaim.js';

const MOST = 512; // GB

export function openStorage(i) {
  const inst = instance(i);
  if (!inst) return;
  const box = errorBox();
  const limit = canGrow(inst) ? limitField(inst, () => sync()) : null;
  const ok = limit && h('button', { class: 'btn btn-primary', type: 'submit', 'aria-disabled': 'true' }, h('span', { text: T.act.save }));
  // 释放空间 may start an instance that is off (and shuts it down again) or shut a running one down and start it again:
  // both are offered, and disk-reclaim.js asks before it shuts one down
  const tidy = can(inst, 'compact') && btn('btn btn-secondary', [icon('disk'), h('span', { text: T.disk.tidy })], () => {
    if (tidy.getAttribute('aria-disabled') === 'true') return;
    ctl.close();
    openDiskReclaim(i);
  });
  const ctl = openDialog({
    title: T.page.disk, sub: label(inst), cls: 'dlg-store', form: true,
    body: h('div', { class: 'dlg-body' }, limit?.el,
      tidy && h('div', { class: 'disk-tidy' }, h('div', null, h('span', { text: T.disk.tidy }), hint(T.disk.tidyNote)), tidy), box),
    actions: ok ? { ok } : undefined,
    onSubmit() {
      const body = limit?.changes(true);
      if (!body || !Object.keys(body).length) return undefined;
      return submit(ctl, ok, T.act.save, box, async () => {
        const r = await patch(i, body);
        return { title: r.applies_next_boot ? T.save.next : T.save.ok };
      }, sync);
    },
  });
  function sync() {
    if (!limit || ctl.busy) return;
    const body = limit.changes(); // null: a size that cannot be; saving says so
    attr(ok, 'aria-disabled', !body || Object.keys(body).length ? null : 'true');
  }
  const render = () => {
    const now = instance(i);
    if (!now) return void ctl.close();
    if (!tidy) return undefined;
    const v = viewState(now);
    const still = now.status === 'offline' || now.status === 'online';
    const off = !still || v.held || !!v.kind;
    attr(tidy, 'aria-disabled', off ? 'true' : null);
    return attr(tidy, 'title', !off ? null : still ? T.menu.taken : T.menu.wait);
  };
  ctl.onClose.push(subscribe(render));
  render();
}

// 自动扩展, or a limit the user sets. changes(say): what to send, {} for nothing, null for a size that cannot be
function limitField(inst, onChange) {
  const cfg = inst.config || {};
  const auto = cfg.data_disk_mode !== 'manual';
  const size = cfg.data_partition_gb || 16;
  // it can only grow, but a new size that has not come true yet may still be taken back to the real one
  const real = inst.data_growth?.actual_bytes;
  const least = Math.max(16, real > 0 ? Math.ceil(real / (2 ** 30)) : size);
  let mode = auto ? 'auto' : 'manual';
  const way = radios(T.disk.size, [['auto', T.disk.auto], ['manual', T.disk.fix]], (value) => { mode = value; draw(); onChange(); });
  const input = h('input', { class: 'input', id: 'ds-size', type: 'number', min: String(least), max: String(MOST), step: '1', inputmode: 'numeric',
    value: String(auto ? Math.max(least, 64) : size), 'aria-label': T.disk.maxAria, 'aria-describedby': 'ds-note', oninput: () => { draw(); onChange(); } });
  const box = h('span', { class: 'with-suffix' }, input, h('span', { class: 'suffix', text: 'GB' }));
  const note = hint('', 'ds-note');
  const el = h('div', { class: 'disk-limit' }, h('span', { class: 'f-label', text: T.disk.size }), way.el, box, note);
  const good = () => { const n = Number(input.value); return !!input.value.trim() && Number.isInteger(n) && n >= least && n <= MOST; };
  function draw(wrong = false) {
    way.set(mode);
    box.hidden = mode === 'auto';
    note.textContent = mode === 'auto' ? T.disk.autoTip : wrong ? T.disk.bad(least) : T.disk.growOnly;
    note.classList.toggle('is-bad', wrong);
    attr(input, 'aria-invalid', wrong ? 'true' : null);
  }
  draw();
  return { el, changes(say) {
    if (mode === 'auto') return auto ? {} : { data_disk_auto: true };
    if (!good()) {
      if (say) { draw(true); input.focus(); }
      return null;
    }
    const n = Number(input.value);
    return auto || n !== size ? { data_partition_gb: n } : {};
  } };
}
