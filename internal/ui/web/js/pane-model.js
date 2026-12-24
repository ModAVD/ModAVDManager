// 机型 of an instance: the phone that apps and games take it for.

import { T } from './copy.js';
import { h } from './dom.js';
import { api } from './api.js';
import { update } from './store.js';
import { change, changed, valueOf, saved } from './edits.js';
import { section, picks, tip, notice, saveBar } from './pane-parts.js';

// The devices there are, kept for whoever writes the name of one. free: the image of the instance can do it
const names = new Map(); // id -> name
export async function readModels(i, signal) {
  const x = await api.get(`/api/instances/${i}/device-options`, { signal });
  if (!Array.isArray(x?.device_profiles)) throw new Error('device_profiles');
  for (const p of x.device_profiles) names.set(p.id, p.name || p.model);
  return { free: x.profile_available === true, list: x.device_profiles };
}
// modelName: 系统默认, the name, or '' while it is not known
export const modelName = (inst) => (saved(inst, 'device_profile') === 'default' ? T.model.sys : names.get(inst.config.device_profile) || '');

export const model = {
  title: T.page.model,
  open(ctx) {
    const { id: i, signal } = ctx;
    let devices = null;
    let failed = false;
    const find = h('input', { class: 'input', type: 'search', autocomplete: 'off', spellcheck: 'false', placeholder: T.model.find, 'aria-label': T.model.find, oninput: () => page.update(ctx.inst()) });
    const list = picks(T.page.model, (id) => change(ctx.inst(), 'device_profile', id));
    const none = tip();
    const bad = notice();
    const note = h('p', { class: 'tip', text: T.model.note });
    const foot = saveBar(i);

    async function read() {
      failed = false;
      try { devices = await readModels(i, signal); } catch { failed = !signal.aborted; }
      if (!signal.aborted) update();
    }
    void read();

    const page = {
      body: section('', bad.el, find, none.el, list.el, note),
      foot: foot.el,
      update(inst) {
        foot.set(inst);
        const now = valueOf(inst, 'device_profile');
        const has = saved(inst, 'device_profile');
        const { free = false, list: all = [] } = devices || {};
        const stuck = !!devices && !free && has === 'default'; // nothing to choose
        bad.set(failed ? { tone: 'err', title: T.model.bad, acts: [{ text: T.act.retry, run: read }] } : null);
        find.hidden = list.el.hidden = !devices || stuck;
        note.hidden = stuck;
        if (!devices) return;
        // where the image cannot do it only the way back to the usual one is there
        const items = [{ value: 'default', text: T.model.sys }, ...all.filter((p) => free || p.id === has).map((p) => ({ value: p.id, text: p.name || p.model, note: p.name && !p.name.endsWith(p.model) ? p.model : '', more: p.manufacturer }))];
        if (!items.some((x) => x.value === has)) items.push({ value: has, text: has });
        const words = find.value.trim().toLowerCase();
        const found = items.filter((x) => [x.text, x.note, x.more].join(' ').toLowerCase().includes(words));
        const waits = inst.running && changed(inst).includes('device_profile');
        list.set(found.map((x) => ({ ...x, later: waits && x.value === now ? T.save.tagNext : '' })), now);
        none.set(stuck ? T.model.none : found.length ? '' : T.model.miss);
      },
    };
    return page;
  },
};