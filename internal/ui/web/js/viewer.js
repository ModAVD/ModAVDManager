// 画面 viewer (click = tap) and the log viewer.

import { t } from './i18n.js';
import { h, icon, btn, setText, attr } from './dom.js';
import { api } from './api.js';
import { S, subscribe, instance, rootBlocked } from './store.js';
import { openDialog } from './ui.js';
import { label } from './format.js';
import * as A from './actions.js';
import { displayTap } from './display.js';
import { createBootScreen } from './bootview.js';
import { openComponents } from './panels.js';

export function openViewer(i) {
  const inst = instance(i);
  if (!inst) return;
  const img = h('img', { class: 'vshot', alt: t('{name} 的当前画面', { name: label(inst) }), draggable: 'false' });
  // not live: the card's placeholder (number tile on the dot pattern), what is going on, and 开机 when it is off
  const phMsg = h('span');
  const phLead = h('span', { class: 'vph-lead' });
  const phSub = h('p', { class: 'vph-sub' });
  // the root cannot boot: 开机 opens 组件 at the reason, as on the card
  const startBtn = btn('btn btn-tonal', [icon('power'), t('开机')], () => { if (startBtn.getAttribute('aria-disabled') !== 'true') A.start(i); else if (rootBlocked()) openComponents(); });
  const ph = h('div', { class: 'ph vph' }, h('span', { class: 'ph-tile' }, h('span', { class: 'ph-num', text: String(i) })),
    h('p', { class: 'vph-text' }, phLead, phMsg), phSub, startBtn);
  const boot = createBootScreen();
  const frame = h('div', { class: 'viewer-frame off', role: 'group', 'aria-label': t('「{name}」的画面', { name: label(inst) }) }, img, ph, boot.el);
  const dot = h('span', { class: 'live-dot off' });
  const status = h('span');
  const adjustable = S.info?.live_screenshots !== false;
  const fps = h('input', { type: 'range', min: '2', max: '30', value: '15', 'aria-label': t('目标帧率') });
  const target = h('span', { text: t('目标 {fps} 帧/秒', { fps: fps.value }) });
  const keys = [['back', t('返回')], ['home', t('主页')], ['recents', t('最近任务')]].map(([k, name]) =>
    btn('btn btn-secondary btn-sm', [icon(k), name], () => { if (!frame.classList.contains('off')) A.input(i, { type: 'key', key: k }); }));
  const ctl = openDialog({
    title: t('「{name}」的画面', { name: label(inst) }), sub: t('点按画面即在模拟器上点按 · Esc 关闭'), cls: 'dlg-viewer', light: true,
    tools: h('div', { class: 'viewer-tools' }, h('span', { class: 'viewer-status' }, dot, status),
      adjustable && h('label', { class: 'viewer-rate' }, fps, target), h('div', { class: 'navkeys' }, keys)),
    body: h('div', { class: 'dlg-body' }, frame),
  });
  frame.setAttribute('aria-describedby', ctl.subEl.id);

  let alive = true;
  let url = null;
  let state = '';
  let timer, pending, frameID = '', fail = 0;
  let sampleStart = performance.now(), frames = 0, actual = null;
  const resetRate = () => { sampleStart = performance.now(); frames = 0; actual = null; };
  // s: live | wait | off | boot | error
  const setState = (s, text = '', sub = '') => {
    const blocked = s === 'off' && rootBlocked();
    if (state === s + text + sub + blocked) return;
    state = s + text + sub + blocked;
    const live = s === 'live';
    frame.classList.toggle('off', !live);
    ph.hidden = live || s === 'boot';
    boot.el.hidden = s !== 'boot';
    frame.classList.toggle('booting', s === 'boot');
    img.hidden = !live;
    dot.classList.toggle('off', !live);
    if (!live) {
      resetRate();
      setText(status, s === 'wait' ? t('正在取画面…') : t('没有画面'));
    }
    for (const b of keys) attr(b, 'aria-disabled', !live || null);
    phLead.replaceChildren(s === 'wait' || s === 'boot' ? h('span', { class: 'spin' }) : s === 'error' ? icon('alert') : '');
    setText(phMsg, text);
    setText(phSub, blocked ? t('这个目录现在还不能开机，先在顶栏「组件」里处理') : sub);
    phSub.hidden = !phSub.textContent;
    startBtn.hidden = s !== 'off' || text !== OFF;
    attr(startBtn, 'aria-disabled', blocked || null);
  };
  const OFF = t('实例没有开机');
  setState('wait', t('正在取画面…'));

  const schedule = (ms) => {
    clearTimeout(timer);
    if (alive && !pending && document.visibilityState === 'visible') timer = setTimeout(poll, ms);
  };
  async function poll() {
    if (!alive || document.visibilityState !== 'visible') return;
    const t0 = performance.now();
    const cur = instance(i);
    if (!cur) { setState('off', t('这台实例已经不在了')); return; }
    if (cur.status === 'starting' || S.pending[i] === 'start') {
      frameID = '';
      setState('boot', t('正在开机，开好后这里会显示画面'));
      boot.update(cur);
      schedule(500);
      return;
    }
    if (cur.status !== 'online') {
      frameID = '';
      setState('off', OFF, t('开机后这里会显示实时画面'));
      schedule(500);
      return;
    }

    pending = new AbortController();
    const signal = AbortSignal.any([pending.signal, AbortSignal.timeout(8000)]);
    let u;
    try {
      const query = adjustable ? `?after=${encodeURIComponent(frameID)}` : '';
      const res = await api.get(`/api/instances/${i}/screenshot${query}`, { raw: true, signal });
      if (res.status !== 204) {
        u = URL.createObjectURL(await res.blob());
        const im = new Image();
        im.src = u;
        await im.decode();
        signal.throwIfAborted();
        img.src = u;
        if (url) URL.revokeObjectURL(url);
        url = u;
        u = null;
        frameID = res.headers.get('X-Shot-Frame') || '';
        frames++;
      }
      signal.throwIfAborted();
      fail = 0;
      setState('live');
      const now = performance.now();
      if (now - sampleStart >= 1000) {
        actual = Math.round(frames * 1000 / (now - sampleStart));
        sampleStart = now;
        frames = 0;
      }
      setText(status, actual === null ? t('实时画面')
        : actual === 0 ? t('画面未变化') : t('实际 {fps} 帧/秒', { fps: actual }));
    } catch (e) {
      if (!pending.signal.aborted) {
        frameID = '';
        fail++;
        if (e.status === 409) setState('off', OFF, t('开机后这里会显示实时画面'));
        else if (e.name === 'TimeoutError') setState('error', t('取画面超时'), t('模拟器可能卡住了，过一会儿会再试'));
        else {
          const title = t('取不到画面');
          setState('error', title, [e.message === title ? '' : e.message, e.advice].filter(Boolean).join(' · '));
        }
      }
    } finally {
      if (u) URL.revokeObjectURL(u);
      let wait = adjustable ? 1000 / Number(fps.value) : document.hasFocus() ? 500 : 2000;
      if (fail) wait = Math.min(10000, 500 * 2 ** fail);
      if (pending.signal.aborted) wait = 0;
      pending = null;
      schedule(Math.max(0, wait - (performance.now() - t0)));
    }
  }
  const onVisibility = () => {
    resetRate();
    if (document.visibilityState !== 'visible') pending?.abort();
    schedule(0);
  };
  document.addEventListener('visibilitychange', onVisibility);
  fps.addEventListener('input', () => setText(target, t('目标 {fps} 帧/秒', { fps: fps.value })));
  schedule(0);

  frame.addEventListener('click', (e) => {
    if (frame.classList.contains('off')) return;
    const r = frame.getBoundingClientRect();
    // The screenshot is the running display; config may already describe the next boot.
    const tap = displayTap(r, img.naturalWidth, img.naturalHeight, e.clientX, e.clientY);
    if (!tap) return;
    const rip = h('span', { class: 'ripple' });
    rip.style.left = (e.clientX - r.left) + 'px';
    rip.style.top = (e.clientY - r.top) + 'px';
    frame.append(rip);
    setTimeout(() => rip.remove(), 600);
    A.input(i, tap);
  });
  const un = subscribe(() => {
    const cur = instance(i);
    if (!cur) return;
    setText(ctl.titleEl, t('「{name}」的画面', { name: label(cur) }));
    attr(frame, 'aria-label', t('「{name}」的画面', { name: label(cur) }));
    attr(img, 'alt', t('{name} 的当前画面', { name: label(cur) }));
  });
  ctl.onClose.push(() => {
    alive = false;
    clearTimeout(timer);
    pending?.abort();
    document.removeEventListener('visibilitychange', onVisibility);
    un();
    if (url) URL.revokeObjectURL(url);
  });
}

// ---- logs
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
