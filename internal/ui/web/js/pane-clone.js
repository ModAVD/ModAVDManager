// 复制实例: a new instance with everything this one has. Both modes require a stopped source.

import { T } from './copy.js';
import { h, btn, attr, setText } from './dom.js';
import { S, instance, lastJob, update } from './store.js';
import { label, shortBytes, diskBytes } from './format.js';
import { driveOf } from './receipts.js';
import { gate, taskRow, taskOf, notice, failedTask, lastOf, section, storageField, showUsage, line, toggle } from './pane-parts.js';
import { act } from './cards.js';
import * as A from './actions.js';

const MOST = 9; // instances
const SPARE = 2 * 2 ** 30; // the server keeps this much free beside the copy (emu clone.go)
const LONGEST = 40;

// 主号 2, or the next number that is free
function copyName(inst) {
  const [, base, n] = /^(.*?)(?: (\d+))?$/s.exec(label(inst));
  const names = new Set((S.list?.instances || []).map(label));
  for (let k = n ? Number(n) + 1 : 2; ; k++) {
    const name = `${base.slice(0, LONGEST - String(k).length - 1)} ${k}`;
    if (!names.has(name)) return name;
  }
}

const called = new Map(); // task -> the name it was given: the task itself does not say

export const clone = {
  title: T.page.clone,
  open(ctx) {
    const { id: i } = ctx;
    let refused = null;
    let typed = null; // another name than the one that is proposed
    const task = taskRow();
    const said = notice();
    const full = notice();
    const need = gate(ctx, 'off', T.clone.off);
    const input = h('input', { class: 'input', id: 'clone-name', maxlength: String(LONGEST), autocomplete: 'off', spellcheck: 'false', oninput: () => { typed = input.value; } });
    const storage = storageField(() => update());
    const folder = () => storage.el.hidden ? '' : storage.input.value.trim();
    let shared = false;
    const mode = toggle(T.clone.shared, (on) => { shared = on; update(); });
    const sharing = line(T.clone.shared, mode.el, { note: T.clone.mode });
    const room = notice();
    const go = h('button', { class: 'btn btn-primary is-wide', type: 'submit', text: T.act.copy });
    const note = h('p', { class: 'tip' });
    const form = h('form', { novalidate: true, onsubmit: (e) => { e.preventDefault(); void copy(); } }, h('label', { class: 'field-name', for: input.id, text: T.clone.name }), input, storage.el, sharing.el, room.el, go, note);
    let sending = false;

    async function copy() {
      if (sending || go.getAttribute('aria-disabled') === 'true') return;
      const name = input.value.trim();
      sending = true;
      refused = null;
      const job = await A.clone(i, name, (e) => {
        refused = { tone: 'err', title: e.message, text: e.advice, close: () => { refused = null; update(); } };
      }, folder(), shared && !folder());
      sending = false;
      if (!job) return;
      typed = null;
      storage.input.value = '';
      shared = false;
      if (name) called.set(job.id, name);
      update();
    }

    return {
      body: section('', task.el, said.el, full.el, need.el, form),
      update(inst) {
        const doing = taskOf(inst, ['clone']);
        const name = doing && called.get(lastJob(i, true)?.id);
        task.set(doing && { ...doing, title: name ? T.clone.ing(name) : T.doing.clone });
        said.set(doing ? null : refused || failedTask(i, ['clone']) || copied(i));
        const many = !doing && S.list.instances.length >= MOST;
        full.set(many ? { tone: 'warn', title: T.top.full, text: T.clone.full } : null);
        const shut = doing || many ? (need.el.hidden = true) : need.set(inst);
        form.hidden = shut;
        if (shut) return;
        storage.el.hidden = !inst.engine_caps?.storage_dir;
        // Only Windows supports instance storage outside the installation.
        // The server rechecks the actual paths under its lifecycle locks.
        const normal = (path) => path.replaceAll('\\', '/').replace(/\/+$/, '').toLowerCase();
        const external = !storage.el.hidden && inst.path && S.list.root &&
          normal(inst.path) !== normal(S.list.root) + '/avd/mas_' + i + '.avd';
        const separate = !!(external || folder());
        if (separate) shared = false;
        mode.set(shared, separate);
        sharing.say(separate ? T.clone.defaultOnly : T.clone.mode, false);
        const proposed = typed ?? copyName(inst);
        if (input.value !== proposed) input.value = proposed;
        const free = inst.data_space?.host_free_bytes ?? -1;
        const bytes = diskBytes(inst.data_space);
        // host_free_bytes is the source drive's reading. For another drive only the server knows how much is left.
        const drive = driveOf(folder() || S.list.root);
        const same = drive === driveOf(inst.path || S.list.root);
        // Only the server knows the private files and temporary space needed for a shared copy.
        const lacks = same && free >= 0 && (shared ? free <= SPARE : bytes >= 0 && free < bytes + SPARE);
        const reason = shared ? T.clone.reserve(shortBytes(SPARE)) : (drive ? T.part.roomOn : T.part.roomAny)(shortBytes(bytes + SPARE), shortBytes(free), drive);
        room.set(lacks ? { tone: 'err', title: T.part.room, text: reason, acts: [showUsage] } : null);
        attr(go, 'aria-disabled', lacks ? 'true' : null);
        setText(note, shared ? T.clone.warning : T.clone.note(shortBytes(bytes)));
      },
    };
  },
};

// the copy that was made, until something else is done to the instance or it is gone
function copied(i) {
  const job = lastOf(i, ['clone']);
  const made = job?.state === 'done' && lastJob(i) === job && instance(job.result?.instance?.index);
  if (!made) return null;
  return { tone: 'ok', title: T.done.clone(label(made)), acts: made.status === 'offline' && !lastJob(made.index, true) ? [{ text: T.act.boot, run: () => act(made.index, 'start') }] : [] };
}