// Parts of the pages that show lists (应用, 导入游戏, 应用代理): something that folds, and a row that is ticked. Like those of
// pane-parts.js: built once, set writes what is different.

import { h, icon, btn, attr, setText } from './dom.js';

let seq = 0;

// unfold(name, body, onOpen): a row that shows body under it. set(value, name): what is written on its right, and its name
export function unfold(name, body, onOpen) {
  const id = 'pl' + ++seq;
  const text = h('span', { text: name });
  const value = h('span', { class: 'line-value' });
  const box = h('div', { class: 'unfolded', id, hidden: true }, body);
  const toggle = (open = box.hidden) => {
    box.hidden = !open;
    attr(head, 'aria-expanded', String(open));
    if (open) onOpen?.();
  };
  const head = btn('line is-entry is-fold', [h('span', { class: 'line-name' }, text), value, icon('chevron')], () => toggle(), { 'aria-expanded': 'false', 'aria-controls': id });
  return { el: h('div', { class: 'fold' }, head, box), head, box, toggle, set(now, title = name) { setText(value, now); setText(text, title); } };
}

// pick(role, onPick): role checkbox or radio. set({name, note, on, off, lead (an element, taken once), title})
export function pick(role, onPick) {
  const name = h('span');
  const note = h('small', { hidden: true });
  const lead = h('span', { class: 'pick-lead', hidden: true });
  const el = btn('line is-pick', [lead, h('span', { class: 'line-name' }, name, note), h('i', { class: 'tick is-' + role, 'aria-hidden': 'true' }, icon('check'))],
    () => { if (el.getAttribute('aria-disabled') !== 'true') onPick(el.getAttribute('aria-checked') !== 'true'); }, { role, 'aria-checked': 'false' });
  return { el, lead, set(x) {
    setText(name, x.name);
    setText(note, x.note);
    note.hidden = !x.note;
    if (x.lead && lead.hidden) { lead.append(x.lead); lead.hidden = false; }
    attr(el, 'aria-checked', String(!!x.on));
    attr(el, 'aria-disabled', x.off ? 'true' : null);
    attr(el, 'title', x.title || null);
  } };
}

// roving(el): the arrows go through the radios in el without choosing one (here a choice does something at once), and Tab
// comes to the chosen one, or to the first. Call the answer after every change.
export function roving(el) {
  const radios = () => [...el.querySelectorAll('[role="radio"]')];
  const at = (one) => { for (const x of radios()) x.tabIndex = x === one ? 0 : -1; };
  el.addEventListener('keydown', (e) => {
    const d = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[e.key];
    const all = radios();
    const now = all.indexOf(document.activeElement);
    if (!d || now < 0) return;
    e.preventDefault();
    const to = all[(now + d + all.length) % all.length];
    at(to);
    to.focus();
  });
  return () => {
    const all = radios();
    if (!all.includes(document.activeElement)) at(all.find((x) => x.getAttribute('aria-checked') === 'true') || all[0]);
  };
}
