// 机型 of an instance: the phone that apps and games take it for. A small dialog, until it is a page of the panel.

import { T } from './copy.js';
import { h } from './dom.js';
import { api } from './api.js';
import { instance } from './store.js';
import { patch } from './edits.js';
import { openDialog } from './ui.js';
import { label } from './format.js';
import { errorBox, hint, submit } from './forms.js';

const nameOf = ({ name, model }) => (!name ? model : name.endsWith(model) ? name : `${name} (${model})`);

export function openModel(i) {
  const inst = instance(i);
  if (!inst) return;
  const saved = inst.config.device_profile || 'default';
  const note = hint(T.model.note, 'dm-note');
  const list = h('select', { class: 'select', id: 'dm-list', disabled: true, 'aria-label': T.page.model, 'aria-describedby': 'dm-note', onchange: sync },
    h('option', { value: saved, text: saved === 'default' ? T.model.sys : saved }));
  const ok = h('button', { class: 'btn btn-primary', type: 'submit', 'aria-disabled': 'true' }, h('span', { text: T.act.save }));
  const box = errorBox();
  function sync() {
    if (list.value === saved) ok.setAttribute('aria-disabled', 'true');
    else ok.removeAttribute('aria-disabled');
  }
  const ctl = openDialog({
    title: T.page.model, sub: label(inst), cls: 'dlg-store', form: true, focus: '#dm-list',
    body: h('div', { class: 'dlg-body' }, list, note, box),
    actions: { ok },
    onSubmit: () => submit(ctl, ok, T.act.save, box, async () => {
      const r = await patch(i, { device_profile: list.value });
      return { title: r.applies_next_boot ? T.save.next : T.save.ok };
    }, sync),
  });
  api.get(`/api/instances/${i}/device-options`).then((x) => {
    if (ctl.closed) return;
    if (!Array.isArray(x?.device_profiles)) throw new Error('device_profiles');
    const free = x.profile_available === true;
    // where the image cannot do it only the way back to the usual one is there
    const options = [['default', T.model.sys], ...x.device_profiles.filter((p) => free || p.id === saved).map((p) => [p.id, nameOf(p)])];
    if (!options.some(([id]) => id === saved)) options.push([saved, saved]);
    list.replaceChildren(...options.map(([value, text]) => h('option', { value, text })));
    list.value = saved;
    list.disabled = !free && saved === 'default';
    if (list.disabled) note.textContent = T.model.none;
    else list.focus({ preventScroll: true });
  }).catch(() => { if (!ctl.closed) note.textContent = T.model.bad; });
}
