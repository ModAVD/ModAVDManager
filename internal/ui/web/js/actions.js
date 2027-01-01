// Everything that changes something on the server, and what is said when it is done (receipts.js).

import { t, comma } from './i18n.js';
import { T } from './copy.js';
import { api } from './api.js';
import { S, update, instance, hostCan } from './store.js';
import { forget } from './desk.js';
import { toast, toastError, copyText, inDialog } from './ui.js';
import { label } from './format.js';
import { appFailed, batchReceipt, failedWord, receiptOf, taskName, whyFailed, whyTask } from './receipts.js';
import { openActivity, runCheck } from './panels.js';
import { zoomIn } from './zoom.js';
import { appName, appNamed, appsOf } from './apps.js';

// The root's components changed (a fetch or an import finished): 组件 and the Google Play Store state read again.
// Also read once when the page opens: whether KernelSU is offered on this root decides whether the instance menus
// show 「启用 KernelSU」 (store.js ksuOffered).
export function reloadComponents() {
  api.get('/api/components').then((v) => { S.components = v; S.componentsError = null; update(); }).catch(() => {});
}
// wraps an API action: errors become a toast with the message and advice
const safe = (fn) => async (...a) => { try { return await fn(...a); } catch (e) { toastError(e); } };

// The batch and each member can reach this window through a POST, GET or a job event. Keep the full membership
// separately from the bounded recent-job list, so earlier completed members do not disappear from the counts.
function createBatch(id) {
  let b = S.createBatches.get(id);
  // live: this page saw it going (or heard of it on the event stream), so its end is news here; reported: that was said
  if (!b) S.createBatches.set(id, (b = { id, jobs: new Map(), loaded: false, readAttempted: false, reading: false, readFailed: false,
    cancelRequested: false, cancelPending: false, live: false, reported: false }));
  return b;
}

export function onCreateBatch(v, before) {
  if (!v?.batch_id || !Array.isArray(v.jobs)) return;
  const b = createBatch(v.batch_id);
  b.readFailed = false;
  b.cancelRequested ||= v.cancel_requested === true;
  for (const j of v.jobs) if (!before || before.get(j.id) === b.jobs.get(j.id)) onJob(j);
  b.loaded = true; // only now are all members here
  reportBatch(b);
  update();
}

// A batch that has ended is told once, as a whole, and only when every member is known: no result is made up from some.
function reportBatch(b) {
  if (b.reported || !b.loaded || !b.live) return;
  const jobs = [...b.jobs.values()];
  if (jobs.some((j) => j.state === 'running')) return;
  b.reported = true;
  toast(batchReceipt(jobs));
}

// Recover whole-batch membership on reload and after a lost event stream. GET responses never undo a cancel.
export async function loadCreateBatch(id, retry = false) {
  const b = S.createBatches.get(id);
  if (!b || b.reading || (b.readAttempted && !retry)) return;
  b.readAttempted = true;
  b.reading = true;
  if (retry) update();
  const before = new Map(b.jobs);
  try {
    onCreateBatch(await api.get(`/api/create-batches/${encodeURIComponent(id)}`), before);
  } catch (e) {
    if (e.status === 404) {
      // The server no longer retains this completed batch. Do not invent a terminal result.
      S.createBatches.delete(id);
      for (const [jobID, job] of S.jobs) {
        if (job.batch_id === id) S.jobs.delete(jobID);
      }
    } else {
      b.readFailed = true;
    }
  } finally {
    b.reading = false;
    update();
  }
}

// Asked for with every render (app.js): a batch that is news here and of which not all members are known yet.
export function readCreateBatches() {
  for (const b of S.createBatches.values()) if (b.live && !b.loaded) void loadCreateBatch(b.id);
}

export function refreshCreateBatchReads() {
  for (const b of S.createBatches.values()) {
    if (b.reading) continue;
    if (!b.loaded) b.readAttempted = false;
    // Repair missing terminal events or a cancel accepted while this window was disconnected.
    if (b.loaded && [...b.jobs.values()].some(j => j.state === 'running')) {
      b.readAttempted = false;
      void loadCreateBatch(b.id);
    }
  }
  update();
}

export async function cancelCreateBatch(id) {
  const b = S.createBatches.get(id);
  if (!b || b.cancelRequested || b.cancelPending || ![...b.jobs.values()].some(j => j.state === 'running')) return;
  b.cancelPending = true;
  update();
  try { onCreateBatch(await api.post(`/api/create-batches/${encodeURIComponent(id)}/cancel`)); }
  catch (e) { if (!b.cancelRequested) toastError(e); }
  finally { b.cancelPending = false; update(); }
}

// Job snapshots come from POST responses and from the event stream in either order: an older one never wins.
// ended: resolves with the terminal task, or null when the server no longer retains its result. It is heard of here,
// not on the page's redraw, which rests while the window is minimized.
const ends = new Map(); // id -> who waits
function settleEnded(id, result) {
  for (const done of ends.get(id) || []) done(result);
  ends.delete(id);
}
const ended = (id) => new Promise((done) => {
  const job = S.jobs.get(id);
  if (job && job.state !== 'running') done(job);
  else ends.set(id, [...(ends.get(id) || []), done]);
});

// Live events include the latest update snapshot after app.js rules out newer changes.
export function onJob(job, live = false) {
  if (!job || !job.id) return;
  const b = job.kind === 'create' && job.batch_id ? createBatch(job.batch_id) : null;
  if (b && (live || job.state === 'running')) b.live = true;
  const prev = S.jobs.get(job.id) || b?.jobs.get(job.id);
  if (b && job.batch_cancel_requested && !b.cancelRequested) { b.cancelRequested = true; update(); }
  if (job.kind === 'update' && job.state === 'running' && prev?.progress?.step === 'canceling' && job.progress?.step !== 'canceling') return;
  // A range retry discards this attempt's prefix. Ordinary replies can still be stale.
  const sameProgressScale = job.kind !== 'update' || (prev?.progress?.step === job.progress?.step &&
    prev?.progress?.total === job.progress?.total && !(live && job.progress?.step === 'downloading'));
  // A batch member moves once from the queue to active, regardless of the progress percentages on either side.
  const admitted = b && prev?.batch_stage === 'queued' && job.batch_stage === 'active';
  if (prev && job.state === 'running' && (prev.state !== 'running' ||
      (b && prev.batch_stage === 'active' && job.batch_stage === 'queued') ||
      (!admitted && prev.progress && (!job.progress || (sameProgressScale && job.progress.done < prev.progress.done))))) return;
  if (b) b.jobs.set(job.id, job);
  S.jobs.set(job.id, job);
  if (job.state !== 'running') settleEnded(job.id, job);
  // components were just installed: 组件 and its chip in the top bar read the root again (the server dropped its cached check)
  if (job.kind === 'components' && job.state === 'done' && prev && prev.state === 'running') runCheck(true);
  if ((job.kind === 'components' || job.kind === 'playstore-import' || job.kind === 'ksu-import' || job.kind === 'framegen-fetch') && job.state !== 'running' && prev && prev.state === 'running') reloadComponents();
  if (job.state !== 'running' && S.watch.delete(job.id)) notify(job);
  if (S.jobs.size > 80) {
    const old = [...S.jobs.values()].filter((j) => j.state !== 'running').sort((a, b) => Date.parse(a.created_at) - Date.parse(b.created_at));
    for (const j of old.slice(0, S.jobs.size - 80)) S.jobs.delete(j.id);
    for (const [id, batch] of S.createBatches) {
      if (batch === b || batch.cancelPending || batch.reading) continue;
      if (![...batch.jobs.values()].some(j => j.state === 'running' || S.jobs.has(j.id))) S.createBatches.delete(id);
    }
  }
  if (b) reportBatch(b);
  update();
}

export function notifyJob(job) { notify(job); }

async function notify(job) {
  if (job.kind === 'update') {
    if (job.result?.handoff) setTimeout(() => window.close(), 1200); // the new manager opens its own window
    return;
  }
  // a member of a batch that went well is told with the whole batch (reportBatch); a failed one is like any other
  if (job.kind === 'create' && job.batch_id && job.state === 'done') return;
  // which app it was is said by its name
  if (job.kind === 'install' && job.state === 'done' && job.result?.package) await appNamed(job.index, job.result.package);
  const receipt = receiptOf(job, { detail: (id) => openActivity(id), start, view: zoomIn, openApp, openExport: (id) => openFolder('collect-info', undefined, id) });
  if (receipt) toast(receipt.title ? receipt : { ...receipt, title: T.done[receipt.kind]([receipt.name]) });
  // the status line has a failure until it is looked at; behind a dialog it cannot be seen
  else if (job.state === 'failed' && inDialog()) {
    const inst = instance(job.index);
    const own = ['start', 'create', 'resume'].includes(job.kind); // the word says it all: 开机失败
    toast({ tone: 'err', title: (own ? label(inst || { index: job.index }) : taskName(job, inst)) + comma() + failedWord(job.kind, !!inst), text: job.kind === 'start' ? whyFailed(job.error, inst?.running) : whyTask(job, inst).text, acts: [{ text: T.act.detail, run: () => openActivity(job.id) }] });
  }
}

// A start/stop POST returns its admission snapshot, even if the job completed while the response was in flight.
// A cancel POST can also return a running view before cancellation takes effect. Remember a proven expiry
// only for matching lifecycle POSTs already in flight, until each request settles.
const lifecyclePosts = new Set();
export function forgetLifecycleJob(job) {
  for (const post of lifecyclePosts) {
    if (post.id === job.id || (post.index === job.index && post.kind === job.kind)) post.expired.add(job.id);
  }
  S.jobs.delete(job.id);
  S.watch.delete(job.id);
  settleEnded(job.id, null);
}

// onErr: what to do when the server refuses at once (default: a toast with its message and advice)
async function run(i, kind, body, onErr = toastError, opt = undefined, endpoint = `/api/instances/${i}/${kind}`, waitForEnd = false) {
  const lifecycle = kind === 'start' || kind === 'stop' ? {index: i, kind, expired: new Set()} : null;
  if (lifecycle) lifecyclePosts.add(lifecycle);
  S.pending[i] = body?.grace ? 'grace' : kind;
  update();
  try {
    const job = await api.post(endpoint, body, opt);
    const seen = S.jobs.get(job.id);
    if (seen && seen.state !== 'running') {
      notify(seen); // the stream was faster than the response
      return waitForEnd ? seen : job;
    } else {
      if (job.state === 'running' && lifecycle?.expired.has(job.id)) return waitForEnd ? null : undefined;
      S.watch.add(job.id);
      // An already observed lifecycle job is newer than (or equal to) its admission response.
      if (!lifecycle || job.state !== 'running' || !seen) onJob(job);
    }
    // Register the waiter before releasing the admission lifecycle. The finally block below still clears pending.
    return waitForEnd && job.state === 'running' ? ended(job.id) : job;
  } catch (e) {
    onErr(e);
  } finally {
    if (lifecycle) lifecyclePosts.delete(lifecycle);
    delete S.pending[i];
    update();
  }
}

let onStartQueued;
export function setOnStartQueued(fn) { onStartQueued = fn; }

// 开机 shows the emulator's window, 后台开机 (bare) does not. While it runs switchWindow changes that; there is no restart here
export const start = (i, bare = false) => queueStart(i, bare ? { headless: true } : {});
export const play = (i, launch) => queueStart(i, { launch, game: true });
async function queueStart(i, body) {
  const inst = instance(i);
  const job = await run(i, 'start', body);
  if (job) onStartQueued?.(inst); // the boot job is already running; never wait for the hint
  return job;
}

// openApp: an app of an instance, by its package. One that runs is left as it is, with a window or without; one that is off
// is started for it. Whether that can be done now: appsLook (cardlook.js).
const opening = new Map(); // index -> the request, with the app it is for
export const isOpening = (i, pkg) => opening.get(i)?.pkg === pkg;
export async function openApp(i, pkg) {
  const inst = instance(i);
  if (!inst || S.pending[i] || isOpening(i, pkg)) return;
  const app = appName(i, pkg);
  if (inst.status !== 'online') {
    toast({ tone: 'info', title: T.card.appBoot(app) });
    // where a game has a session of its own (Linux) the window comes first; what belongs to Android needs none
    const game = S.info?.game_sessions && !appsOf(i).find((x) => x.package === pkg)?.system;
    await queueStart(i, { launch: pkg, ...(game && { game: true }) });
    return;
  }
  opening.get(i)?.abort(); // only the last one that was clicked is waited for
  const request = Object.assign(new AbortController(), { pkg });
  opening.set(i, request);
  update();
  try {
    const res = await api.post(`/api/instances/${i}/launch`, { app: pkg }, { signal: request.signal });
    if (res.app.ok) toast({ title: T.card.appOpen(label(inst), app) });
    // shut down meanwhile: the card says it
    else if (instance(i)?.status === 'online') toast({ tone: 'warn', title: T.done.appBad(label(inst)), ...appFailed(res.app, app, () => zoomIn(i)) });
  } catch (e) {
    if (!request.signal.aborted) toastError(e);
  } finally {
    if (opening.get(i) === request) opening.delete(i);
    update();
  }
}

// sendToDesktop: a shortcut to an app on the desktop of this computer (S.info.desktop_shortcut); the instance need not run
const shortcutting = new Set(); // one request at a time for each app
export const isSending = (i, pkg) => shortcutting.has(i + ' ' + pkg);
export async function sendToDesktop(i, pkg) {
  const key = i + ' ' + pkg;
  if (shortcutting.has(key)) return;
  shortcutting.add(key);
  update();
  try {
    const res = await api.post(`/api/instances/${i}/shortcut`, { app: pkg });
    toast({ title: T.done.shortcut(res.name) });
  } catch (e) {
    toastError(e);
  } finally {
    shortcutting.delete(key);
    update();
  }
}

export const restoreBridge = (i) => run(i, 'bridge-restore', {});
export const stop = (i, force = false) => run(i, 'stop', { force });
export const stopForRestart = (i) => run(i, 'stop', { force: false }, undefined, undefined, undefined, true);
// 关机 of an instance that runs: the server waits three seconds first, in which the job can be canceled
export const stopSoon = (i) => run(i, 'stop', { grace: true });

// 删除: it is gone from the page at once
export async function remove(i) {
  await api.del(`/api/instances/${i}?confirm=1`);
  dropCard(i);
}

export async function resumeStorageDelete(i, localId, pendingId) {
  const target = pendingId !== undefined ? 'pending.' + encodeURIComponent(pendingId)
    : localId !== undefined ? 'local.' + encodeURIComponent(localId) : '1';
  await api.del(`/api/instances/${i}?confirm=1&resume_storage=${target}`);
  // A list refresh can already show a replacement at this index.
  const now = instance(i);
  if (now?.storage_removing && now.local_removal_id === localId && now.delete_pending_id === pendingId) dropCard(i);
}

export async function forgetStorage(i) {
  await api.post(`/api/instances/${i}/forget-storage`, { confirm_forget_storage: true });
  dropCard(i);
  await loadInstances();
}

function dropCard(i) {
  forget(i);
  S.list.instances = S.list.instances.filter((x) => x.index !== i);
  update();
}

export const cancelCreate = (i) => run(i, 'stop', { cancel_create: true });
// 重试初始化: the setup of a new instance that failed (its job is a create job)
export const resumeCreate = (i) => run(i, 'resume', {});

export const importGames = (i, source, games) => run(i, 'import-game', { ...source, games });

// installing an APK: until the server has the whole file there is no task yet, and it can be stopped
const sending = new Map(); // index -> {name, stop}
export const sendingOf = (i) => sending.get(i);
export async function install(i, file) {
  if (sending.has(i)) return;
  const request = new AbortController();
  const fd = new FormData();
  fd.append('apk', file, file.name);
  sending.set(i, { name: file.name, stop: () => request.abort() });
  try { await run(i, 'install', fd, toastError, { signal: request.signal }); } finally {
    sending.delete(i);
    update();
  }
}

// the file is chosen in a dialog of Windows (S.info.apk_dialog): the server has its path then and copies nothing. Nobody waits
// for the dialog on the card; the task begins once a file was chosen.
let picking = false;
export async function pickInstall(i) {
  if (picking) return;
  picking = true;
  try {
    const job = await api.post(`/api/instances/${i}/install/pick`);
    if (!job.id) return; // canceled
    const seen = S.jobs.get(job.id);
    if (seen && seen.state !== 'running') notify(seen); // the stream was faster than the response
    else {
      S.watch.add(job.id);
      onJob(job);
    }
  } catch (e) {
    toastError(e);
  } finally {
    picking = false;
    update();
  }
}

// 释放空间 is the whole manual reclaim (boot if needed, trim and wait, shut down, compact, back the same way); the page asks
// first when the instance is running (pane-disk.js).
export const diskReclaim = (i, yes, onErr) => run(i, 'disk-reclaim', { yes }, onErr);

// 复制实例 (clone): copies the shut-down instance whole into a new one (minutes for a large data disk); the new one shows up when done
export const clone = (i, title, onErr, storageDir, shared = false) => run(i, 'clone', { title, ...(shared && { shared: true }), ...(storageDir && { storage_dir: storageDir }) }, onErr);

// 补全 / 移除 Google Play 商店 (action install | uninstall): a job that boots the instance cold once (pane-play.js asks first)
export const playStore = (i, action, onErr) => run(i, 'playstore-' + action, {}, onErr);

export const appRoot = (i, enabled) => run(i, 'app-root', { enabled });

// KernelSU: enable / disable and one-click module install / remove
export const ksuInstall = (i, onErr) => run(i, 'ksu-install', {}, onErr);
export const ksuUninstall = (i, purge = false, onErr = toastError) => run(i, 'ksu-uninstall', { purge }, onErr);
export async function ksuModuleInstall(i, files) {
  const fd = new FormData();
  for (const f of files) fd.append('file', f, f.name);
  await run(i, 'ksu-modules/install', fd);
}
export const ksuModuleRemove = (i, id) => run(i, 'ksu-modules/remove', { id });

// 开启 / 关闭报告 GLES 3.2 (action on | off): a job that boots the instance cold once (pane-gles.js asks first)
export const gles32 = (i, action, onErr) => run(i, 'gles32-' + action, {}, onErr);

// 导出日志 of one instance; the task's end says where the file is (notify, collect-info)
let exporting = null; // the instance whose logs this page asked for last
export const exportLogs = safe(async (i = exporting) => {
  if ([...S.jobs.values()].some((j) => j.kind === 'collect-info' && j.state === 'running')) return toast(exporting === i ? { tone: 'info', title: T.doing.log } : { tone: 'warn', title: T.doing.logOther });
  exporting = i;
  const job = await api.post('/api/diag/collect', i == null ? {} : { instances: [i] });
  const seen = S.jobs.get(job.id);
  if (seen && seen.state !== 'running') return notify(seen); // the stream was faster than the response
  S.watch.add(job.id);
  return onJob(job);
});

// The manager opens the chosen local file; no archive data is sent over HTTP.
export function archiveInstance(i, path, title, onErr) {
  return i == null
    ? run(-1, 'import-instance', { path, title }, onErr, undefined, '/api/instances/import')
    : run(i, 'export-instance', { path }, onErr, undefined, `/api/instances/${i}/export`);
}

export const cancelJob = safe(async (id) => {
  const current = S.jobs.get(id);
  const kind = current?.kind;
  if (kind === 'update') {
    if (current.state !== 'running' || current.progress?.step !== 'downloading' || S.cancelingUpdate === id) return;
    S.cancelingUpdate = id;
    update();
  }
  const lifecycle = kind === 'start' || kind === 'stop' ? {id, expired: new Set()} : null;
  if (lifecycle) lifecyclePosts.add(lifecycle);
  try {
    const job = await api.post(`/api/jobs/${encodeURIComponent(id)}/cancel`);
    if (job.state !== 'running' || !lifecycle?.expired.has(id)) onJob(job);
  } finally {
    if (lifecycle) lifecyclePosts.delete(lifecycle);
    if (S.cancelingUpdate === id) {
      S.cancelingUpdate = null;
      update();
    }
  }
});
export const openHomepage = safe(() => api.post('/api/open', { what: 'homepage' }));
export const arrangeWindows = safe(async () => {
  const { count } = await api.post('/api/windows/arrange');
  toast(count ? { icon: 'windows', title: T.layout.windows(count) } : { tone: 'warn', title: T.layout.windows2 });
});
export const openFolder = safe((what, index, job) => api.post('/api/open', { what, ...(index == null ? {} : { index }), ...(job ? { job } : {}) }));
// folderAct: the button of a notice that opens a folder; none where the manager cannot open one
export const folderAct = (...where) => (hostCan('open_folders') ? [{ text: T.act.folder, run: () => openFolder(...where) }] : []);
// 截图 of a screen that is watched large, into the user's Pictures folder
export const saveShot = safe(async (i) => {
  await api.post(`/api/instances/${i}/screenshot`);
  toast({ icon: 'camera', title: T.stage.shotOk, acts: folderAct('pictures') });
});
// 打开窗口: the emulator's window comes to the front; an instance that runs in the background gets one. Only where the windows
// are managed is it certain that it came to the front
export const showWindow = safe(async (i) => {
  const inst = instance(i);
  await api.post(`/api/instances/${i}/window`);
  toast({ icon: 'window', title: (inst?.window === false || !S.list?.arrange_windows_supported ? T.stage.winOpen : T.stage.winTo)(label(inst || { index: i })) });
});
// 后台运行 / 打开窗口 in the settings of an instance: its window closes and it runs on without one, or it gets one again. The
// button takes no click for a moment: the second one of a double click would undo the first.
const switching = new Set();
export const isSwitching = (i) => switching.has(i);
export async function switchWindow(i) {
  if (switching.has(i)) return;
  switching.add(i);
  update();
  const rest = new Promise((r) => setTimeout(r, 800));
  try {
    if (instance(i)?.window === false) await showWindow(i);
    else {
      await api.del(`/api/instances/${i}/window`);
      toast({ icon: 'monitorOff', title: T.stage.winOff(label(instance(i) || { index: i })) });
    }
  } catch (e) { toastError(e); } finally {
    await rest;
    switching.delete(i);
    update();
  }
}
// typing at the large picture: zoom.js says what went wrong, and not at every letter
export const type = (i, body) => api.post(`/api/instances/${i}/input`, body);
export const input = safe((i, body) => api.post(`/api/instances/${i}/input`, body));

export async function copy(text) {
  if (!text) return;
  if (await copyText(text)) toast({ title: t('已复制'), text });
  else toast({ tone: 'err', title: t('没能复制'), text: t('浏览器不让写剪贴板，请手动选中复制。') });
}

export async function loadInstances() {
  const initial = !S.list;
  try {
    const list = await api.get('/api/instances');
    if (initial && S.list) return; // keep the first live snapshot, but always apply explicit refreshes
    S.list = list;
    S.loadError = null;
  } catch (e) {
    if (!S.list) S.loadError = e;
  }
  update();
}
