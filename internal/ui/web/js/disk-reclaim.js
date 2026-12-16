// 整理磁盘 on one instance: the whole manual reclaim (API.md "disk-reclaim") - boot if needed, trim and wait,
// shut down, compact, and bring a running instance back the way it ran. A running instance is asked first, since
// the job shuts it down; a stopped one just goes (the job boots it in the background and shuts it down again).

import { t, tNode } from './i18n.js';
import { h, icon } from './dom.js';
import { instance } from './store.js';
import { openDialog } from './ui.js';
import { quoted } from './format.js';
import * as A from './actions.js';

const asking = new Set(); // instances with the question on screen

export function openDiskReclaim(i) {
  const inst = instance(i);
  if (!inst || asking.has(i)) return;
  if (!inst.running) {
    A.diskReclaim(i, false);
    return;
  }
  const who = quoted(inst, i);
  const ok = h('button', { class: 'btn btn-primary', type: 'submit' }, icon('disk'), h('span', { text: t('关机并整理') }));
  asking.add(i);
  const ctl = openDialog({
    title: t('要关机整理磁盘吗？'), cls: 'dlg-store', form: true,
    body: h('div', { class: 'dlg-body' },
      h('p', { class: 'store-q' },
        tNode(t('{who}正开着。要关机整理，做完按原来的方式开回来。'), { who: h('strong', { text: who }) })),
      h('div', { class: 'note-box tone-info' }, icon('info'),
        h('span', { text: t('先回收已删除文件占的空间，再整理数据盘，几分钟。') }))),
    actions: { ok },
    onSubmit() {
      ctl.close();
      A.diskReclaim(i, true);
    },
  });
  ctl.onClose.push(() => asking.delete(i));
}
