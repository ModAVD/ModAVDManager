// The parts of a form that several dialogs use.

import { h, showError, attr } from './dom.js';
import { update } from './store.js';
import { toast } from './ui.js';

export const hint = (text, id) => h('p', { class: 'f-hint', text, id });
export const cell = (...kids) => h('div', { class: 'f-ctl' }, kids);
export const errorBox = () => h('div', { class: 'form-error', role: 'alert', hidden: true });

export function setBusy(b, busy, text) {
  if (!b.idle) b.idle = [...b.childNodes];
  attr(b, 'aria-busy', busy || null);
  attr(b, 'aria-disabled', busy || null);
  b.replaceChildren(...(busy ? [h('span', { class: 'spin' }), h('span', { text })] : b.idle));
}

// Runs one submit: busy button, the API call, then close + toast, or the error inside the dialog.
export async function submit(ctl, b, text, box, work, onFail) {
  if (ctl.busy || b.getAttribute('aria-disabled') === 'true') return;
  ctl.busy = true;
  box.hidden = true;
  setBusy(b, true, text);
  try {
    const msg = await work();
    update();
    ctl.busy = false;
    ctl.close();
    if (msg) toast(msg);
  } catch (e) {
    ctl.busy = false;
    setBusy(b, false);
    if (onFail) onFail();
    showError(box, e);
  }
}
