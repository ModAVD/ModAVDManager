// 复制实例: says what it does and what it takes before it starts. A small dialog, until it is a page of the panel.

import { T } from './copy.js';
import { h } from './dom.js';
import { instance } from './store.js';
import { openDialog } from './ui.js';
import { label, shortBytes } from './format.js';
import * as A from './actions.js';

export function openClone(i) {
  const inst = instance(i);
  if (!inst) return;
  const ctl = openDialog({
    title: T.page.clone, sub: label(inst), cls: 'dlg-store', form: true, focus: '.btn-primary',
    body: h('div', { class: 'dlg-body' }, h('p', { class: 'store-q', text: T.clone.note(shortBytes(inst.data_space?.host_bytes ?? 0)) })),
    actions: { ok: h('button', { class: 'btn btn-primary', type: 'submit', text: T.act.copy }) },
    onSubmit() {
      ctl.close();
      void A.clone(i);
    },
  });
}
