// Entry: theme, the optional mock backend (?mock=…), first load, the event stream and the top-level render.

import { t, translateStatic } from './i18n.js'; // first: it loads the locale (and installs ?mock= before that) before the others run
import { h, icon, btn, setText, attr, hydrateIcons } from './dom.js';
import { S, update, subscribe, runningCount } from './store.js';
import { api, connectEvents } from './api.js';
import { initUI } from './ui.js';
import { initGrid, renderGrid, viewState, setView } from './cards.js';
import { openCreate, openSettings, openDelete, openDeleteMany } from './forms.js';
import { openProxy } from './proxy.js';
import { runCheck, checkSummary, openCheck, openActivity, renderBanner } from './panels.js';
import { openViewer, openLogs } from './viewer.js';
import { loadUpdate, onUpdate, renderUpdateChip, openUpdate } from './update.js';
import { normalTheme, syncTheme } from './theme.js';
import * as A from './actions.js';

const params = new URLSearchParams(location.search);
const $ = (id) => document.getElementById(id);
const bootAt = Date.now();

const load = (k) => { try { return localStorage.getItem(k); } catch { return null; } }; // storage blocked: defaults
const save = (k, v) => { try { localStorage.setItem(k, v); } catch { /* storage blocked: not remembered */ } };

// A row of icon radios (roving tabindex, arrow keys move and pick). apply(v) returns the value it settled on.
function radioRow(el, apply) {
  const btns = [...el.children];
  const set = (v, remember) => {
    v = apply(v, remember);
    for (const b of btns) {
      b.setAttribute('aria-checked', b.dataset.v === v);
      b.tabIndex = b.dataset.v === v ? 0 : -1;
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

// ---- theme: 系统 / 浅色 / 深色, saved by the back end for this Windows user (the emulators' title bars follow it from
// their next start; theme.js), copied in this browser profile to show it at once (?theme= for screenshots, not saved)
hydrateIcons(document.body);
translateStatic(document); // the locale is loaded by i18n.js before this module runs
let themePicked = false;
const setTheme = radioRow($('themeSeg'), (theme, remember) => {
  theme = normalTheme(theme);
  if (theme === 'system') delete document.documentElement.dataset.theme;
  else document.documentElement.dataset.theme = theme;
  if (remember) {
    themePicked = true;
    save('modavd.theme', theme);
    api.put('/api/theme', { preference: theme }).catch(() => { /* an older back end: this profile still has it */ });
  }
  return theme;
});
const themeParam = params.get('theme');
setTheme(themeParam || load('modavd.theme'), false);
if (!themeParam) {
  syncTheme({ get: () => api.get('/api/theme'), put: (p) => api.put('/api/theme', { preference: p }), local: load('modavd.theme'),
    picked: () => themePicked })
    .then((theme) => {
      if (!theme || themePicked) return; // a pick made meanwhile wins (it is being saved)
      setTheme(theme, false);
      save('modavd.theme', theme);
    });
}

// ---- the mock backend for design work (?mock=…, never shipped: the server does not serve /dev/) is installed by i18n.js,
// before the locale is read

// ---- wiring
initUI();
initGrid($('grid'));
// ---- 卡片 / 列表 (?view= for screenshots, not remembered)
radioRow($('viewSeg'), (v, remember) => {
  v = v === 'list' ? 'list' : 'card';
  setView(v);
  if (remember) save('modavd.view', v);
  return v;
})(params.get('view') || load('modavd.view'), false);
$('rootChip').onclick = () => A.openFolder('root');
$('checkChip').onclick = openCheck;
$('updChip').onclick = openUpdate;
$('actBtn').onclick = openActivity;
$('createBtn').onclick = $('emptyCreate').onclick = openCreate;
$('deleteManyBtn').onclick = () => openDeleteMany();

const failBox = $('failState');
const sigs = {};
const changed = (k, v) => (sigs[k] === v ? false : ((sigs[k] = v), true));
let opened = false;

// ---- render
function render() {
  const root = (S.info && S.info.root) || S.list;
  const list = S.list;
  if (root) {
    const ver = root.version;
    $('ver').hidden = !ver;
    setText($('ver'), ver);
    const emu = ver || t('版本未知');
    const build = root.build_id && root.build_id !== ver ? root.build_id : '';
    $('ver').title = S.info
      ? (build ? t('模拟器 {emu}（{build}） · 管理器 {mgr}', { emu, build, mgr: S.info.version }) : t('模拟器 {emu} · 管理器 {mgr}', { emu, mgr: S.info.version }))
      : (build ? t('模拟器 {emu}（{build}）', { emu, build }) : t('模拟器 {emu}', { emu }));
    if (changed('root', root.root)) {
      setText($('rootPath'), root.root);
      $('rootChip').title = t('在资源管理器里打开 {root}', { root: root.root });
    }
  }

  const sum = checkSummary(S.check);
  const st = $('checkState');
  if (changed('check', S.checking && !S.check ? 'busy' : sum ? sum.text : S.checkError ? 'fail' : '')) {
    if (sum) { st.className = 'st tone-' + sum.tone; st.textContent = sum.text; }
    else if (S.checking) { st.className = 'st loading'; st.replaceChildren(h('span', { class: 'spin' }), t('检查中')); }
    else if (S.checkError) { st.className = 'st tone-idle'; st.textContent = t('没查成'); }
    $('checkChip').setAttribute('aria-label', t('电脑检查：{state}', { state: st.textContent }));
  }

  renderUpdateChip($('updChip'), $('updBadge'));

  const n = runningCount();
  $('actBadge').hidden = !n;
  setText($('actBadge'), n);
  $('actBtn').setAttribute('aria-label', n ? t('活动，{n} 个任务进行中', { n }) : t('活动'));

  renderBanner($('banner'));

  const none = !!list && !list.instances.length;
  const failed = !list && S.loadError;
  if (list) {
    setText($('instCount'), t('{n} 台', { n: list.instances.length }));
    const c = { online: 0, starting: 0, stopping: 0, offline: 0, creating: 0, createfail: 0 };
    for (const inst of list.instances) c[viewState(inst).key.replace('error', 'offline')]++;
    const parts = [['ok', c.online, t('运行中')], ['warn', c.starting, t('开机中')], ['warn', c.creating, t('新建中')], ['warn', c.stopping, t('关机中')], ['err', c.createfail, t('新建失败')], ['idle', c.offline, t('已关机')]].filter((p) => p[1]);
    if (changed('sum', parts.join('|'))) $('summary').replaceChildren(...parts.map(([tone, k, label]) => h('span', { class: 'sum-item tone-' + tone, text: `${k} ${label}` })));
    const full = list.instances.length >= 9;
    attr($('createBtn'), 'aria-disabled', full || null);
    $('createBtn').title = full ? t('最多 9 台实例（编号 0–9，5 除外）') : '';
  }
  $('createBtn').hidden = none || !!failed;
  $('deleteManyBtn').hidden = none || !!failed || !list || list.instances.length < 2;
  $('viewSeg').hidden = none || !!failed;
  $('summary').hidden = none;
  $('grid').hidden = !!failed || none;
  renderGrid();
  if (failed && failBox.err !== S.loadError) {
    failBox.err = S.loadError;
    failBox.replaceChildren(h('span', { class: 'banner-ic' }, icon('alert')), h('h2', { text: S.loadError.message }),
      S.loadError.advice && h('p', { text: S.loadError.advice }), btn('btn btn-secondary', [icon('refresh'), t('重试')], A.loadInstances));
  }
  $('emptyState').hidden = !none;
  failBox.hidden = !failed;
  $('emptyBox').hidden = !none && !failed;

  // the stream is down: a quiet bar first; after 10 s say that what is shown may be old, dim it, offer a retry
  const lost = S.conn === 'lost' || S.conn === 'auth' || (S.conn === 'connecting' && Date.now() - bootAt > 4000);
  const since = S.lostAt || bootAt;
  const stale = lost && S.conn !== 'auth' && Date.now() - since > 10000;
  $('reconnect').hidden = !lost;
  $('reconnect').classList.toggle('auth', S.conn === 'auth');
  $('reconnect').classList.toggle('stale', stale);
  setText($('reconnectText'), S.conn === 'auth' ? t('和后台的连接已失效，请关掉窗口后重新打开 ModAVD')
    : stale ? t('后台没有回应，显示的可能不是最新状态') : t('正在重新连接…'));
  $('reconnectBtn').hidden = !stale;
  $('grid').classList.toggle('stale', stale && !!list);

  // ?open=create | check | activity | update | settings:<i> | delete:<i> | proxy:<i> | viewer:<i> | logs:<i>  (deep links, screenshots)
  if (!opened && list) {
    opened = true;
    const [k, a] = (params.get('open') || '').split(':');
    const i = Number(a);
    const fn = { create: openCreate, check: openCheck, activity: openActivity, update: openUpdate, settings: () => openSettings(i), delete: () => openDelete(i),
      proxy: () => openProxy(i), viewer: () => openViewer(i), logs: () => openLogs(i, params.get('kind')) }[k];
    if (fn) setTimeout(fn, 30);
  }
}

subscribe(render);
update();
setTimeout(update, 4100);

// ---- data
const loadJobs = () => api.get('/api/jobs').then((r) => { for (const j of r.jobs || []) A.onJob(j); }).catch(() => {});
api.get('/api/info').then((info) => { S.info = info; update(); }).catch(() => {});
A.loadInstances();
loadJobs();
loadUpdate();
runCheck(false);
A.reloadComponents();

const probe = () => api.get('/api/info').then((info) => { S.info = info; }).catch((e) => { if (e.status === 401) { S.conn = 'auth'; update(); } });
let staleTimer = 0;
const events = connectEvents({
  open() {
    if (S.conn === 'lost' || S.conn === 'auth') { loadJobs(); loadUpdate(); } // changes while the stream was down
    S.conn = 'open';
    S.lostAt = 0;
    clearTimeout(staleTimer);
    update();
  },
  lost(closed) {
    if (S.conn === 'auth') return;
    S.conn = 'lost';
    if (!S.lostAt) {
      S.lostAt = Date.now();
      clearTimeout(staleTimer);
      staleTimer = setTimeout(update, 10100);
    }
    update();
    if (closed) probe();
  },
  instances(d) {
    S.list = d;
    S.loadError = null;
    update();
  },
  job: A.onJob,
  update: onUpdate,
  proxy(d) {
    S.proxyMarks = Object.fromEntries((d.marks || []).map((m) => [m.index, m]));
    update();
  },
  log(l) {
    S.logs.push(l);
    if (S.logs.length > 600) S.logs.splice(0, 100);
    update();
  },
});

// 重新连接: ask the server once and open a new stream right away; the 10 s grace starts over
$('reconnectBtn').onclick = () => {
  if (S.conn === 'auth') return;
  S.lostAt = Date.now();
  clearTimeout(staleTimer);
  staleTimer = setTimeout(update, 10100);
  update();
  probe();
  events.reconnect();
};
