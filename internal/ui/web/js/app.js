// Entry: theme, the optional mock backend (?mock=…), first load, the event stream and the top-level render.

import { T } from './copy.js'; // first: it loads the locale (and installs ?mock= before that) before the others run
import { setText, attr, fillCopy, hydrateIcons } from './dom.js';
import { S, update, subscribe, lastJob, instanceArchiveOffered } from './store.js';
import { api, connectEvents } from './api.js';
import { initUI, toast, radioRow } from './ui.js';
import { initGrid, renderGrid, act, moreOf } from './cards.js';
import { desk, adopt } from './desk.js';
import { loadPageState } from './pagestate.js';
import { initArrange, openLayout } from './arrange.js';
import { initDrop } from './drop.js';
import { initMulti, updateMulti, isPicking, leavePicking, batchButton } from './multi.js';
import { mountStatusLine } from './statusline.js';
import { isStale } from './notices.js';
import { bootGate, bootGateFetch, bootGateHint, setBootGateOpeners } from './bootgate.js';
import { maybeShowClassicHint } from './classic-hint.js';
import { draft } from './draft.js';
import { initDraft, openDraft, allOptions, tend } from './draft-card.js';
import { initBlank } from './blank.js';
import { openDelete } from './delete.js';
import { initPane, openPane, closePane, updatePane, paneAt } from './pane.js';
import { PAGES } from './pages.js';
import { runCheck, openFeedback, openComponents, openComponentFetch, openActivity, openManagerSettings, renderComponentsChip } from './panels.js';
import { zoomIn, zoomed } from './zoom.js';
import { loadUpdate, onUpdate, renderUpdatePill } from './update.js';
import { normalTheme, syncTheme } from './theme.js';
import { paint } from './paint.js';
import * as A from './actions.js';
import { appsChanged } from './apps.js';
import { onPhone, loadPhone, phoneSupported, refusePhone, cutPhone, answerFar } from './phone.js';

const params = new URLSearchParams(location.search);
const $ = (id) => document.getElementById(id);
const bootAt = Date.now();

const load = (k) => { try { return localStorage.getItem(k); } catch { return null; } }; // storage blocked: defaults
const save = (k, v) => { try { localStorage.setItem(k, v); } catch { /* storage blocked: not remembered */ } };

// ---- the words of index.html
hydrateIcons(document.body);
fillCopy(document, T);
window.modavdWindowLabels = { maximize: T.top.max, restore: T.top.restore };

// ---- theme: 跟随系统 / 浅色 / 深色, saved by the back end for this Windows user (the emulators' title bars follow it from
// their next start; theme.js), copied in this browser profile to show it at once (?theme= for screenshots, not saved).
// The interface colour is saved with it and is on the page before this module runs (paint.js; ?color= for screenshots).
let themePicked = false;
const setTheme = radioRow($('themeSeg'), (theme, remember) => {
  theme = normalTheme(theme);
  if (theme === 'system') delete document.documentElement.dataset.theme;
  else document.documentElement.dataset.theme = theme;
  window.modavdWindowTheme?.(theme);
  paint(); // the same colour in the other theme
  if (remember) {
    themePicked = true;
    save('modavd.theme', theme);
    api.put('/api/theme', { preference: theme }).catch(() => { /* an older back end: this profile still has it */ });
  }
  return theme;
});
if (params.get('color')) paint(params.get('color'));
const themeParam = params.get('theme');
// what the back end wrote into the page is the choice itself; the copy is for a page it did not write (the mock)
setTheme(themeParam || document.documentElement.dataset.theme || load('modavd.theme'), false);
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
// the focus ring is for the keyboard only (html.kbd): WebView2 focuses a dialog's first control on open and gives the focus
// back on close, which looked like an error frame to a mouse user. Tab, the arrows, Enter, Space and Escape turn it on, a pointer turns it off.
const NAV_KEYS = new Set(['Tab', 'ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight', 'Home', 'End', 'PageUp', 'PageDown', 'Enter', ' ', 'Escape']);
addEventListener('keydown', (e) => { if (NAV_KEYS.has(e.key)) document.documentElement.classList.add('kbd'); }, true);
addEventListener('pointerdown', () => document.documentElement.classList.remove('kbd'), true);

initUI();
A.setOnStartQueued((inst) => {
  void maybeShowClassicHint(inst, (i) => openPane({ id: i, page: 'import' }));
});
// a blocked 开机's way out (bootgate.js): the 组件 page, the new engine's download, or a toast
setBootGateOpeners({ openComponents, openComponentFetch, toast });
initGrid($('grid'));
initArrange($('grid'), () => isPicking() || zoomed() != null);
initDrop($('grid'));
// The entries of the top bar, each a page of the panel by its kind: a click opens it (byKey: with the keyboard), one more
// closes it.
const CHIPS = {
  phone: { chip: $('phoneChip'), open: (byKey) => openPane({ kind: 'phone' }, byKey) },
  comp: { chip: $('compChip'), open: (byKey) => openComponents('', byKey) },
  feed: { chip: $('feedbackChip'), open: (byKey) => openFeedback(byKey) },
  set: { chip: $('updChip'), open: (byKey) => openManagerSettings('', byKey) },
};
for (const [kind, { chip, open }] of Object.entries(CHIPS)) {
  chip.onclick = (e) => { if (paneAt()?.kind === kind) closePane(); else open(e.detail === 0); };
}
const renderChips = () => {
  for (const [kind, { chip }] of Object.entries(CHIPS)) attr(chip, 'aria-expanded', String(paneAt()?.kind === kind));
};
$('layoutBtn').onclick = () => openLayout($('layoutBtn'));
// How the user has his cards is known before the first one is drawn (?view=auto | free | list for screenshots, not saved)
let arranged = false;
const byParam = () => { const view = params.get('view'); if (view) desk.mode = ['free', 'list'].includes(view) ? view : 'auto'; };
loadPageState((saved) => { adopt(saved); byParam(); update(); }).then(() => { byParam(); arranged = true; update(); });
$('updPill').onclick = () => openManagerSettings('update');
const showBlank = initBlank({ box: $('emptyBox'), none: $('emptyState'), failed: $('failState'), retry: A.loadInstances });
const openCreateInstance = () => leavePicking(openDraft);
$('createBtn').onclick = $('emptyCreate').onclick = openCreateInstance;
$('importInstanceBtn').onclick = async () => (await import('./instance-archive.js')).openInstanceArchive();
$('arrangeBtn').onclick = async () => {
  const button = $('arrangeBtn');
  button.disabled = true;
  try { await A.arrangeWindows(); }
  finally { button.disabled = false; }
};

// ---- the status line: what is going on, and what its buttons do
const head = document.querySelector('.head');
// 新建实例: the button in the title row, or the large one where there is no instance yet
const createButton = () => ($('createBtn').hidden ? $('emptyCreate') : $('createBtn'));
const status = mountStatusLine(head, {
  before: $('ops'),
  does: {
    relink: () => reconnect(),
    components: (missing) => (missing ? openComponentFetch() : openComponents()),
    gate: (inst) => { const g = bootGate(inst); return g && { fetch: bootGateFetch(g), why: bootGateHint(g) }; },
    power: (inst, name) => act(inst.index, name),
    start: (i) => act(i, 'start'),
    stop: A.stop,
    force: (i) => A.stop(i, true),
    resume: A.resumeCreate,
    create: () => openCreateInstance(),
    remove: (i) => act(i, 'delete'),
    folder: (i) => act(i, 'folder'),
    cancelCreate: (i) => act(i, 'cancel-create'),
    cancelJob: A.cancelJob,
    cancelBatch: A.cancelCreateBatch,
    readBatch: (id) => A.loadCreateBatch(id, true),
    log: A.exportLogs,
    detail: openActivity,
    usage: () => openManagerSettings('usage'),
    refusePhone,
    answerFar,
    cutPhone,
  },
  bounds: () => {
    const from = head.getBoundingClientRect().left;
    return { left: $('instCount').getBoundingClientRect().right - from + 14, right: $('ops').getBoundingClientRect().left - from };
  },
});
addEventListener('resize', status.update);
// In this order Escape closes them: the status line, the panel, 多选, and last the card that is watched large (zoom.js).
// The panel on the right: when it closes the focus goes back to what opened it: the entry of the top bar, its card, or where that is gone to the first ⋯
initPane($('pane'), PAGES, ({ kind, id }) => CHIPS[kind]?.chip || (kind === 'batch' ? batchButton() : kind === 'new' ? allOptions() || createButton() : moreOf(id) || document.querySelector('.act-more') || $('emptyCreate')));
initDraft({ fetch: () => openComponentFetch({ engine: 'next' }), help: () => openComponents() }, createButton);
initMulti($('pickBtn'), document.querySelector('.app'), $('grid'));
// the time left counts down between two reports, and a notice that has had its time goes
setInterval(() => { if (document.visibilityState === 'visible') status.update(); }, 1000);

let opened = false;

// ---- render
function render() {
  const root = (S.info && S.info.root) || S.list;
  const list = S.list;
  if (root) {
    const ver = root.version;
    $('ver').hidden = !ver;
    setText($('ver'), ver);
    // the project page opens in the default browser; only where the backend can do that does the name become a link
    const link = $('brandLink');
    const canOpen = !!root.homepage_supported;
    if (link.disabled === canOpen) {
      link.disabled = !canOpen;
      link.title = canOpen ? T.top.home : '';
      link.onclick = canOpen ? () => A.openHomepage() : null;
    }
  }

  // 组件: red and glowing while the root cannot boot. No dot and no number (the maintainer on 12-02: 「不要数字和红点」).
  // Everything else that went wrong is in the status line.
  renderComponentsChip($('compChip'));
  $('phoneChip').hidden = !phoneSupported();
  renderChips();
  renderUpdatePill($('updPill'));

  const none = !!list && !list.instances.length;
  const failed = !list && S.loadError;
  if (list) {
    setText($('instCount'), T.unit.sets(list.instances.length));
    const full = list.instances.length >= 9;
    attr($('createBtn'), 'aria-disabled', full || null);
    $('createBtn').title = full ? T.top.full : '';
  }
  // An import has no card with a Cancel button, and another notice can take the status line.
  const rootJob = lastJob(-1, true);
  const canImport = !!list && instanceArchiveOffered();
  const importing = canImport && rootJob?.kind === 'import-instance';
  $('importInstanceBtn').hidden = !canImport || importing;
  $('importInstanceBtn').disabled = !!S.pending[-1] || !!rootJob;
  $('cancelImportBtn').hidden = !importing;
  $('cancelImportBtn').onclick = importing ? () => A.cancelJob(rootJob.id) : null;
  $('createBtn').hidden = none || !!failed;
  const cards = !!list && !none;
  $('layoutBtn').hidden = $('pickBtn').hidden = !cards;
  $('arrangeBtn').hidden = !cards || !root?.arrange_windows_supported;
  const blank = failed ? 'failed' : none && !draft() ? 'none' : '';
  $('grid').hidden = !!blank;
  showBlank(blank, S.loadError);
  tend();
  A.readCreateBatches();
  renderGrid(arranged);
  updateMulti();
  updatePane();

  // the event stream is down for a while: what is shown may be old
  $('grid').classList.toggle('stale', isStale() && !!list);
  status.update();

  // ?open=create | components | check (the old name of components) | feedback | phone | activity | update | settings:<i> (&field=memory_mb:
  // at that setting, &page=ksu: that page of it) | delete:<i> | keymap:<i> | apps:<i> | import:<i> | proxy:<i> | viewer:<i>  (deep links, screenshots)
  if (!opened && list) {
    opened = true;
    const [k, a] = (params.get('open') || '').split(':');
    const i = Number(a);
    const fn = { create: openCreateInstance, components: () => openComponents(), check: () => openComponents(), activity: () => openActivity(), update: () => openManagerSettings('update'), feedback: () => openFeedback(), phone: () => phoneRead.then(() => phoneSupported() && openPane({ kind: 'phone' })), settings: () => (params.get('page') && openPane({ id: i, page: params.get('page') })) || openPane({ id: i, field: params.get('field') || '' }), delete: () => openPane({ id: i, field: 'delete' }) || openDelete(i),
      keymap: () => openPane({ id: i, page: 'keymap' }), apps: () => openPane({ id: i, page: 'apps' }), import: () => openPane({ id: i, page: 'import' }), proxy: () => openPane({ id: i, page: 'proxy' }), viewer: () => zoomIn(i) }[k];
    if (fn) setTimeout(fn, 30);
  }
}

subscribe(render);
update();
setTimeout(update, 4100);

// ---- data
// A job created between the initial HTTP read and the first SSE subscription emits no event to this page.
let jobRead = 0;
let appliedJobRead = 0;
const readingJobs = new Set();
const lifecycleJob = j => j.kind === 'start' || j.kind === 'stop';
// HTTP snapshots can overlap at the first subscription or on another reconnect. Keep their provenance separate
// from a job we heard about from the stream or an action response, whose object replaces the earlier view.
const jobSnapshotRead = new WeakMap();
const loadJobs = () => {
  const read = ++jobRead;
  const before = new Map(S.jobs);
  const streamed = new Set();
  readingJobs.add(streamed);
  return api.get('/api/jobs').then((r) => {
    if (read < appliedJobRead) return;
    appliedJobRead = read;
    // The server retains running jobs. Only the latest complete read can forget a missing known lifecycle job,
    // including a row introduced by an older overlapping read. A job event or an unknown new admission stays.
    if (read === jobRead && Array.isArray(r.jobs)) {
      const present = new Set(r.jobs.map(j => j.id));
      let changed = false;
      for (const j of S.jobs.values()) {
        if (j.state !== 'running' || !lifecycleJob(j) || present.has(j.id) || streamed.has(j.id)) continue;
        if (!before.has(j.id) && !(jobSnapshotRead.get(j) < read)) continue;
        A.forgetLifecycleJob(j);
        changed = true;
      }
      if (changed) update();
    }
    for (const j of r.jobs || []) {
      const life = lifecycleJob(j);
      const updateJob = j.kind === 'update';
      const current = S.jobs.get(j.id);
      if (streamed.has(j.id) && (!life || j.state === 'running' || current?.state !== 'running')) continue;
      if (life || updateJob) {
        // A known terminal result may advance a running view. Otherwise a read must not replace a newer
        // stream/action view (a completed job can still receive warnings).
        if (current && before.get(j.id) !== current && !(jobSnapshotRead.get(current) < read) &&
            (j.state === 'running' || current.state !== 'running')) continue;
        jobSnapshotRead.set(j, read);
      }
      // Only the latest unchallenged read can reveal a retry missed while disconnected.
      A.onJob(j, updateJob && read === jobRead);
    }
    A.refreshCreateBatchReads();
  }).catch(() => {}).finally(() => readingJobs.delete(streamed));
};
api.get('/api/info').then((info) => { S.info = info; update(); }).catch(() => {});
A.loadInstances();
loadJobs();
loadUpdate();
const phoneRead = loadPhone();
runCheck(false);
A.reloadComponents();

const probe = () => api.get('/api/info').then((info) => { S.info = info; }).catch((e) => { if (e.status === 401) { S.conn = 'auth'; update(); } });
let staleTimer = 0;
let silent = false; // 重新连接 was clicked: say when it worked, however soon
const events = connectEvents({
  open() {
    loadJobs(); // changes before the first subscription or while the stream was down
    const back = silent || isStale();
    silent = false;
    if (S.conn === 'lost' || S.conn === 'auth') { loadUpdate(); loadPhone(); appsChanged(); }
    S.conn = 'open';
    S.lostAt = 0;
    clearTimeout(staleTimer);
    if (back) toast({ title: T.done.linked });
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
  job(j) {
    if (j.kind === 'update' || (j.kind === 'create' && j.batch_id) || lifecycleJob(j)) for (const read of readingJobs) read.add(j.id);
    A.onJob(j, true);
  },
  update: onUpdate,
  proxy(d) {
    S.proxyMarks = Object.fromEntries((d.marks || []).map((m) => [m.index, m]));
    update();
  },
  apps: (d) => appsChanged(d.index),
  phone: onPhone,
  log(l) {
    S.logs.push(l);
    if (S.logs.length > 600) S.logs.splice(0, 100);
    update();
  },
});

// 重新连接: ask the server once and open a new stream right away; the ten seconds of grace start over
function reconnect() {
  if (S.conn === 'auth') return;
  silent = true;
  S.lostAt = Date.now();
  clearTimeout(staleTimer);
  staleTimer = setTimeout(update, 10100);
  update();
  probe();
  events.reconnect();
}
