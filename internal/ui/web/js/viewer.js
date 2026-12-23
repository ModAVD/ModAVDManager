// The log viewer.

import { t } from './i18n.js';
import { h, icon, btn, attr } from './dom.js';
import { api } from './api.js';
import { instance } from './store.js';
import { openDialog } from './ui.js';
import { label } from './format.js';
import * as A from './actions.js';

const LOGCAT_LVL = /^\S+\s+\S+\s+\d+\s+\d+\s+([VDIWEF])\s/;

function lineClass(kind, line) {
  if (kind === 'logcat') {
    const m = LOGCAT_LVL.exec(line);
    return m ? { E: 'error', F: 'error', W: 'warn', V: 'dim', D: 'dim' }[m[1]] || '' : '';
  }
  return /^(ERROR|FATAL|PANIC)\b/.test(line) ? 'error' : /^WARNING\b/.test(line) ? 'warn' : '';
}

export function openLogs(i, kind0) {
  const inst = instance(i);
  if (!inst) return;
  let kind = kind0 === 'logcat' ? 'logcat' : 'emulator';
  let lines = 300;
  let follow = true;
  let text = null;
  let seq = 0;

  const tabs = [['emulator', t('模拟器')], ['logcat', 'logcat']].map(([k, name]) =>
    btn('tab', name, () => setKind(k), { role: 'tab', id: `lt-${k}`, 'aria-controls': 'logview' }));
  const tablist = h('div', { class: 'tabs', role: 'tablist', 'aria-label': t('日志种类') }, tabs);
  tablist.addEventListener('keydown', (e) => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
    e.preventDefault();
    setKind(kind === 'emulator' ? 'logcat' : 'emulator');
    tabs[kind === 'emulator' ? 0 : 1].focus();
  });
  const sel = h('select', { class: 'select', 'aria-label': t('显示的行数') }, [300, 1000, 3000].map((n) => h('option', { value: String(n), text: t('最近 {n} 行', { n }) })));
  sel.addEventListener('change', () => { lines = Number(sel.value); load(true); });
  const chk = h('input', { type: 'checkbox', checked: true });
  chk.addEventListener('change', () => { follow = chk.checked; if (follow) load(true); });
  const view = h('pre', { class: 'logview', id: 'logview', role: 'tabpanel', tabindex: '0' });
  // scrolling up to read stops 实时跟随; scrolling back to the end turns it on again
  view.addEventListener('scroll', () => {
    if (text == null) return;
    const atEnd = view.scrollHeight - view.scrollTop - view.clientHeight <= 32;
    if (atEnd !== follow) follow = chk.checked = atEnd; // the next 3 s tick reloads
  }, { passive: true });
  // a selection inside the log survives: no refresh while there is one
  const selecting = () => { const s = getSelection(); return !!s && !s.isCollapsed && view.contains(s.anchorNode); };
  const ctl = openDialog({
    title: t('「{name}」的日志', { name: label(inst) }), sub: inst.serial, cls: 'dlg-logs', light: true,
    body: h('div', { class: 'dlg-body' },
      h('div', { class: 'logs-bar' }, tablist, h('span', { class: 'spacer' }), sel,
        h('label', { class: 'checkbox' }, chk, h('span', { text: t('实时跟随') })), btn('btn btn-secondary', [icon('refresh'), t('刷新')], () => load(true))),
      view),
    foot: h('footer', { class: 'dlg-foot' }, h('span', { class: 'foot-note', text: t('最新那份日志的末尾。完整日志在日志目录里。') }),
      btn('btn btn-ghost', [icon('folder'), t('打开日志目录')], () => A.openFolder('logs'))),
  });

  function setKind(k) {
    kind = k;
    for (const tab of tabs) {
      attr(tab, 'aria-selected', tab.id === `lt-${k}`);
      tab.tabIndex = tab.id === `lt-${k}` ? 0 : -1;
    }
    attr(view, 'aria-labelledby', `lt-${k}`);
    text = null;
    load(true);
  }

  function showState(ic, msg, sub) {
    text = null;
    view.replaceChildren(h('div', { class: 'log-state' }, ic === 'spin' ? h('span', { class: 'spin' }) : icon(ic), h('div', { text: msg }), sub && h('div', { class: 'muted', text: sub })));
  }

  async function load(manual) {
    const my = ++seq;
    // Keep a selected log line intact.  The next interval (or a manual refresh after
    // the selection is cleared) will fetch the newest tail without replacing it mid-read.
    if (text != null && selecting()) return;
    if (manual && text == null) showState('spin', t('正在读取日志…'));
    try {
      const body = await api.get(`/api/instances/${i}/log?kind=${kind}&lines=${lines}`);
      if (my !== seq || body === text) return;
      const atEnd = view.scrollHeight - view.scrollTop - view.clientHeight < 32;
      if (!body.trim()) { showState('file', t('日志是空的')); return; }
      text = body;
      view.replaceChildren(...body.replace(/\n$/, '').split('\n').map((l) => h('span', { class: 'll ' + lineClass(kind, l), text: l })));
      if (follow || atEnd || manual) view.scrollTop = view.scrollHeight;
    } catch (e) {
      if (my !== seq) return;
      if (e.status === 404) showState('file', kind === 'logcat' ? t('还没有 logcat 日志') : t('还没有模拟器日志'), t('实例开过一次机才会有日志。'));
      else showState('alert', e.message, e.advice);
    }
  }

  setKind(kind);
  const timer = setInterval(() => { if (follow && document.visibilityState === 'visible' && !selecting()) load(); }, 3000);
  ctl.onClose.push(() => { clearInterval(timer); seq++; });
}
