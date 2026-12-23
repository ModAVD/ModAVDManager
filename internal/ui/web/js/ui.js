// Toasts, dialogs (native <dialog> with a focus trap), menus, clipboard.

import { t, cap } from './i18n.js';
import { T } from './copy.js';
import { h, icon, btn, ibtn, attr } from './dom.js';
import { tell } from './notices.js';

let host;
const stack = [];
const later = (fn, ms) => setTimeout(fn, matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : ms);

export function initUI() {
  host = document.getElementById('toasts');
}

// A modal dialog makes the rest of the page inert, so the toasts live inside the topmost dialog.
function placeHost() {
  const parent = stack.length ? stack[stack.length - 1].el : document.body;
  if (host.parentNode !== parent) parent.append(host);
}

// ---- toasts
// toast says something in passing: {tone, title, text, advice, action: {label, run}, acts: [{text, run}], ms}. On the page the
// status line has it (notices.js tell). While a dialog is open the page behind it is inert, so then it is a small panel
// inside the dialog.
export const inDialog = () => stack.length > 0;

export function toast(o) {
  const acts = o.acts || (o.action ? [{ text: o.action.label, run: o.action.run }] : []);
  const ms = o.ms || o.timeout;
  if (!inDialog()) {
    tell({ ...o, text: [o.text, o.advice].filter(Boolean).join('\n'), acts, ms });
    return;
  }
  const { tone = 'ok', title, advice } = o;
  const text = [o.word, o.text].filter(Boolean).join('\n'); // what the status line writes beside the title, and below it
  let timer = 0;
  const gone = () => {
    clearTimeout(timer);
    if (el.classList.contains('out')) return;
    el.classList.add('out');
    later(() => el.remove(), 170);
  };
  const arm = (wait) => { clearTimeout(timer); timer = setTimeout(gone, wait); };
  const el = h('div', { class: `toast tone-${tone}`, role: tone === 'err' ? 'alert' : 'status' },
    h('span', { class: 'toast-ic' }, icon({ ok: 'ok', err: 'bad', warn: 'alert' }[tone] || 'info')),
    h('div', { class: 'toast-body' },
      h('div', { class: 'toast-title', text: cap(title) }),
      text && h('div', { class: 'toast-text', text }),
      advice && h('div', { class: 'advice' }, icon('bulb'), h('span', { text: advice })),
      acts.map((a) => btn('link-btn', a.text, () => { gone(); a.run(); }))),
    ibtn('x', t('关闭提示'), () => gone()),
  );
  el.addEventListener('pointerenter', () => clearTimeout(timer));
  el.addEventListener('focusin', () => clearTimeout(timer));
  el.addEventListener('pointerleave', () => arm(2500));
  host.append(el);
  while (host.children.length > 4) host.firstElementChild.remove();
  arm(ms || (tone === 'err' ? 10000 : advice ? 7000 : 3200));
}

export function toastError(e) {
  if (!e || e.name === 'AbortError') return;
  const [title, advice] = e.name === 'TimeoutError' ? [t('ModAVD 后台程序响应超时'), t('请稍后重试')] : [e.message || String(e), e.advice];
  if (inDialog()) toast({ tone: 'err', title, advice });
  else tell({ tone: 'err', title: T.strip.bad, word: title, text: advice || '' });
}

// ---- dialogs
// onDialogClose(fn, signal): fn runs whenever a dialog has closed: what it changed can be read again
const closed = new Set();
export function onDialogClose(fn, signal) {
  closed.add(fn);
  signal.addEventListener('abort', () => closed.delete(fn));
}

// closeDialog(ctl, then): then runs when the page behind the dialog can be used again
export function closeDialog(ctl, then) {
  const ac = new AbortController();
  onDialogClose(() => { ac.abort(); then(); }, ac.signal);
  ctl.close();
}

// leaveDialogs(then): what comes next is on the page, so the dialogs over it close first. One that asks something before it
// closes may stay: then does not run.
export function leaveDialogs(then) {
  const top = stack.at(-1);
  if (top) closeDialog(top, () => leaveDialogs(then));
  else then();
}

const FOCUSABLE = 'button, [href], input, select, textarea, summary, [tabindex]:not([tabindex="-1"])';
let seq = 0;

const focusables = (root) => [...root.querySelectorAll(FOCUSABLE)].filter((n) => !n.disabled && n.tabIndex !== -1
  && n.getClientRects().length && !(n.type === 'radio' && !n.checked));

// o: {title, sub, desc, body, foot | actions: {left, ok}, cls, lead, tools, form, onSubmit, light, focus, alert, beforeClose}
// desc: id of the element that describes the dialog (default: the sub line). tools: extra controls in the header row.
// Returns {el, form, titleEl, subEl, busy, onClose: [], close()}.
export function openDialog(o) {
  const id = 'dlg' + ++seq;
  const titleEl = h('h2', { class: 'dlg-title', id: id + 't', text: o.title });
  const subEl = h('p', { class: 'dlg-sub', id: id + 's', text: o.sub, hidden: !o.sub });
  const el = h('dialog', {
    class: 'dlg ' + (o.cls || ''), role: o.alert ? 'alertdialog' : 'dialog', 'aria-modal': 'true',
    'aria-labelledby': id + 't', 'aria-describedby': o.desc || (o.sub && id + 's'),
  }, h('header', { class: 'dlg-head' }, o.lead, h('div', { class: 'dlg-titles' }, titleEl, subEl), o.tools, ibtn('x', t('关闭'), () => close(), 'icon-btn dlg-x')));
  const parts = [o.body, o.actions ? h('footer', { class: 'dlg-foot' }, o.actions.left,
    o.actions.cancel === false ? null : btn('btn btn-ghost', t('取消'), () => close()), o.actions.ok) : o.foot];
  let form = null;
  if (o.form) {
    el.append((form = h('form', { class: 'dlg-form', novalidate: true }, parts)));
    form.addEventListener('submit', (e) => { e.preventDefault(); o.onSubmit(); });
  } else el.append(...parts.filter(Boolean));
  document.body.append(el);

  const opener = document.activeElement;
  const ctl = { el, form, titleEl, subEl, busy: false, onClose: [], isTop: () => stack.at(-1) === ctl, close };
  let checking = false;
  el.addEventListener('cancel', (e) => {
    if (!e.cancelable) return;
    e.preventDefault();
    if (!ctl.busy) close();
  });
  el.addEventListener('close', () => {
    if (ctl.closed) return;
    pop();
    remove();
  });
  el.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !e.defaultPrevented) {
      e.preventDefault();
      if (!ctl.busy) close();
      return;
    }
    if (e.key !== 'Tab') return;
    const list = focusables(el);
    const first = list[0];
    const last = list[list.length - 1];
    if (!first) return;
    if (e.shiftKey ? document.activeElement === first || document.activeElement === el : document.activeElement === last) {
      e.preventDefault();
      (e.shiftKey ? last : first).focus();
    }
  });
  let down = false;
  el.addEventListener('pointerdown', (e) => { down = e.target === el; });
  el.addEventListener('click', (e) => {
    if (o.light && down && e.target === el && !ctl.busy) close();
    down = false;
  });
  el.showModal();
  stack.push(ctl);
  placeHost();
  // forms focus their first field; panels focus the dialog itself (Tab then walks into it)
  let f = o.focus && el.querySelector(o.focus);
  if (!f && o.form) f = focusables(el.querySelector('.dlg-body'))[0];
  if (!f) {
    el.tabIndex = -1;
    f = el;
  }
  f.focus({ preventScroll: true });

  function pop() {
    ctl.closed = true;
    for (const fn of ctl.onClose) {
      try { fn(); } catch (err) { console.error(err); }
    }
    stack.splice(stack.indexOf(ctl), 1);
    placeHost();
  }

  function remove() {
    el.remove();
    const top = stack.at(-1)?.el;
    const target = opener?.isConnected && (!top || top.contains(opener)) ? opener : top;
    target?.focus({ preventScroll: true });
    for (const fn of closed) fn();
  }

  async function close() {
    if (ctl.closed || checking) return;
    if (o.beforeClose) {
      checking = true;
      try {
        if (!await o.beforeClose() || ctl.closed) return;
      } finally { checking = false; }
    }
    pop();
    el.classList.add('closing');
    later(() => {
      el.close();
      remove();
    }, 140);
  }
  return ctl;
}

// ---- menus: [{label, icon, run, disabled, danger, hint, title, checked} | {sep: true} | {label, choices: [{label, run, checked}]} |
// {label, note, list: [{key, label, lead, hint, title, checked, toggle}]} | falsy]
// checked (true or false): one of several of which one is on. choices: such a set in one row under its label.
// list: any number of them can be on, each with a tick; it scrolls when there are many. toggle changes one and answers whether
// it is on now; the menu stays. lead: an element in the place of the icon. note: beside the label. key: which one it is when the
// menu is filled again (refreshMenu).
let menu = null;
let closedBy = null;
// closedMenu(e): this press closed a menu; it is not the start of anything else
export const closedMenu = (e) => closedBy === e;

function closeMenu(refocus) {
  if (!menu) return;
  const m = menu;
  menu = null;
  m.ac.abort();
  m.el.remove();
  m.anchor.setAttribute('aria-expanded', 'false');
  if (refocus) m.anchor.focus();
}

// start: the menu begins where the button does instead of ending there
export function openMenu(anchor, items, { start = false } = {}) {
  const again = menu && menu.anchor === anchor;
  closeMenu(again);
  if (again) return;
  const el = h('div', { class: 'menu', role: 'menu' });
  const btns = [];
  const ac = new AbortController();
  menu = { el, btns, anchor, ac, start };
  fillMenu(menu, items);
  document.body.append(el);
  placeMenu(menu);
  anchor.setAttribute('aria-expanded', 'true');

  el.addEventListener('keydown', (e) => {
    const k = btns.indexOf(document.activeElement);
    const row = btns[k]?.parentNode.className === 'menu-row'; // left and right go on in a row of choices
    const to = { ArrowDown: k + 1, ArrowUp: k - 1, Home: 0, End: btns.length - 1, ...(row && { ArrowRight: k + 1, ArrowLeft: k - 1 }) }[e.key];
    if (to != null) {
      e.preventDefault();
      btns[(to + btns.length) % btns.length].focus();
    } else if (e.key === 'Escape') {
      e.preventDefault();
      closeMenu(true);
    } else if (e.key === 'Tab') closeMenu(false);
  });
  const away = () => closeMenu(false);
  document.addEventListener('pointerdown', (e) => { if (!el.contains(e.target) && !anchor.contains(e.target)) { closedBy = e; away(); } }, { capture: true, signal: ac.signal });
  // the window losing focus (not an element's blur: capture would see the button's own blur), resizing, scrolling anything
  addEventListener('blur', away, { signal: ac.signal });
  addEventListener('resize', away, { signal: ac.signal });
  addEventListener('scroll', (e) => { if (!el.contains(e.target)) away(); }, { capture: true, signal: ac.signal });
  (btns.find((b) => b.getAttribute('role') === 'menuitemradio' && b.getAttribute('aria-checked') === 'true') || btns.find((b) => !b.hasAttribute('aria-disabled')) || btns[0]).focus({ preventScroll: true });
}

// refreshMenu: there is news while the menu of this button is open. The focus stays on the entry it is on, and the list where it is.
export function refreshMenu(anchor, items) {
  if (menu?.anchor !== anchor) return;
  const { el, btns } = menu;
  const at = btns.indexOf(document.activeElement);
  const key = btns[at]?.getAttribute('data-key');
  const down = el.querySelector('.menu-list')?.scrollTop;
  fillMenu(menu, items);
  placeMenu(menu);
  const list = el.querySelector('.menu-list');
  if (list && down) list.scrollTop = down;
  if (at >= 0) ((key && btns.find((b) => b.getAttribute('data-key') === key)) || btns[Math.min(at, btns.length - 1)]).focus({ preventScroll: true });
}

function fillMenu({ el, btns }, items) {
  btns.length = 0;
  el.replaceChildren();
  const entry = (cls, it, kids) => {
    const act = () => {
      if (it.disabled) return;
      if (it.toggle) return void b.setAttribute('aria-checked', String(it.toggle()));
      closeMenu(true);
      it.run();
    };
    const b = btn(cls, kids, act, { role: it.checked == null ? 'menuitem' : it.toggle ? 'menuitemcheckbox' : 'menuitemradio',
      'aria-checked': it.checked == null ? null : String(it.checked), 'data-action': it.action, 'data-key': it.key, tabindex: '-1', 'aria-disabled': it.disabled && 'true', title: it.title });
    btns.push(b);
    return b;
  };
  for (const it of items) {
    if (!it) continue;
    if (it.sep) {
      if (btns.length && (el.lastChild.tagName === 'BUTTON' || el.lastChild.className === 'menu-list')) el.append(h('div', { class: 'menu-sep', role: 'separator' }));
      continue;
    }
    if (it.list) {
      const row = (x, k) => [k > 0 && x.apart && h('div', { class: 'menu-sep', role: 'separator' }),
        entry('menu-item', x, [x.lead, h('span', { text: x.label }), x.hint && h('span', { class: 'menu-hint', text: x.hint }), h('span', { class: 'menu-tick' }, icon('check'))])];
      el.classList.add('has-list');
      el.append(h('div', { class: 'menu-cap', 'aria-hidden': 'true' }, h('span', { text: it.label }), it.note && h('span', { class: 'menu-hint', text: it.note })),
        h('div', { class: 'menu-list', role: 'group', 'aria-label': [it.label, it.note].filter(Boolean).join(' ') }, it.list.map(row)));
      continue;
    }
    if (it.choices) {
      el.append(h('div', { class: 'menu-cap', 'aria-hidden': 'true', text: it.label }),
        h('div', { class: 'menu-row', role: 'group', 'aria-label': it.label }, it.choices.map((x) => entry('', x, x.label))));
      continue;
    }
    el.append(entry('menu-item' + (it.danger ? ' danger' : ''), it, [it.icon && icon(it.icon), h('span', { text: it.label }), it.hint && h('span', { class: 'menu-hint', text: it.hint })]));
  }
  if (el.lastChild.className === 'menu-sep') el.lastChild.remove();
}

function placeMenu({ el, anchor, start }) {
  const r = anchor.getBoundingClientRect();
  let top = r.bottom + 6;
  el.classList.remove('up');
  if (el.classList.contains('has-list')) el.style.maxHeight = Math.max(r.top, innerHeight - r.bottom) - 14 + 'px'; // the list gives way
  if (top + el.offsetHeight > innerHeight - 8) {
    top = Math.max(8, r.top - el.offsetHeight - 6);
    el.classList.add('up');
  }
  el.style.left = Math.max(8, Math.min(start ? r.left : r.right - el.offsetWidth, innerWidth - el.offsetWidth - 8)) + 'px';
  el.style.top = top + 'px';
}

// ---- clipboard (127.0.0.1 is a secure context; the textarea path is for a denied permission)
export async function copyText(t) {
  try {
    await navigator.clipboard.writeText(t);
    return true;
  } catch {
    const ta = h('textarea', { class: 'sr-only', readonly: true });
    ta.value = t;
    document.body.append(ta);
    ta.select();
    let ok = false;
    try { ok = document.execCommand('copy'); } catch { /* no clipboard at all */ }
    ta.remove();
    return ok;
  }
}

// A row of icon radios (roving tabindex, arrow keys move and pick). apply(v) returns the value it settled on.
export function radioRow(el, apply) {
  const btns = [...el.children];
  const set = (v, remember) => {
    v = apply(v, remember);
    for (const b of btns) {
      attr(b, 'aria-checked', String(b.dataset.v === v));
      attr(b, 'tabindex', b.dataset.v === v ? '0' : '-1');
    }
  };
  for (const b of btns) b.addEventListener('click', () => set(b.dataset.v, true));
  el.addEventListener('keydown', (e) => {
    const d = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
    if (!d) return;
    e.preventDefault();
    const next = btns[(btns.findIndex((b) => b.tabIndex === 0) + d + btns.length) % btns.length];
    set(next.dataset.v, true);
    next.focus();
  });
  return set;
}
