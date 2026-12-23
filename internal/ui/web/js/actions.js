// Everything that changes something on the server, with the toasts that go with it.

import { t, comma, gap } from './i18n.js';
import { T } from './copy.js';
import { api } from './api.js';
import { S, update, instance } from './store.js';
import { toast, toastError, copyText } from './ui.js';
import { quoted, dur, gameStatusText, diskCompactText, diskReclaimText, playStoreText, ksuText, gles32Text } from './format.js';
import { openActivity, runCheck } from './panels.js';

const VERB = { 'import-game': t('导入游戏'), start: t('开机'), stop: t('关机'), install: t('安装 APK'), create: t('新建'), 'disk-compact': t('整理磁盘'), 'disk-reclaim': t('回收并整理磁盘'), clone: t('复制实例'),
  'app-root': t('修改应用 root 设置'), components: t('补全组件'), 'collect-info': t('收集问题信息'), 'playstore-install': t('补全 Google Play 商店'), 'playstore-uninstall': t('移除 Google Play 商店'),
  'playstore-import': t('导入 Google Play 商店的文件'), 'ksu-install': t('启用 KernelSU'), 'ksu-uninstall': t('移除 KernelSU'),
  'ksu-import': t('导入 KernelSU 组件文件'), 'ksu-module-install': t('导入 KernelSU 模块'), 'ksu-module-remove': t('移除 KernelSU 模块'),
  'bridge-restore': t('恢复执行桥'), 'gles32-on': t('开启报告 GLES 3.2'), 'gles32-off': t('关闭报告 GLES 3.2'),
  update: t('整包更新') };
// what the store needs once it is in an instance: registering its GSF ID (playstore.js openGSFID, the page is
// playstore.js UNCERTIFIED; not imported from there, as playstore.js imports this module)
const GSF = t('如果登录时提示「设备未经认证」，请在实例的「更多操作」中点击「复制设备编号（GSF ID）」，然后前往 https://www.google.com/android/uncertified/ 登记。');
// an import the server refused (components_rejected, details.reason) when its message has no advice of its own
const IMPORT_ADVICE = {
  unknown_file: t('要的是 Google 官方的 Google Play 版镜像压缩包 x86_64-34_r14.zip，或者从它里面取出的五个文件。'),
  mismatch: t('这个文件和 Google 发布的那份不一样（可能没下载完整或被改过），重新下载后再试。'),
  incomplete: t('五个文件要一起选上，或者只选镜像压缩包。'),
};

export function importAdvice(e) {
  return (e && (e.advice || (e.code === 'components_rejected' && IMPORT_ADVICE[e.details?.reason]))) || '';
}

// The root's components changed (a fetch or an import finished): 组件 and the Google Play Store state read again.
// Also read once when the page opens: whether KernelSU is offered on this root decides whether the instance menus
// show 「启用 KernelSU」 (store.js ksuOffered).
export function reloadComponents() {
  api.get('/api/components').then((v) => { S.components = v; S.componentsError = null; update(); }).catch(() => {});
}
const isBoot = (j) => j.kind === 'start';
// wraps an API action: errors become a toast with the message and advice
const safe = (fn) => async (...a) => { try { return await fn(...a); } catch (e) { toastError(e); } };

// The batch and each member can reach this window through a POST, GET or a job event. Keep the full membership
// separately from the bounded recent-job list, so earlier completed members do not disappear from the counts.
function createBatch(id) {
  let b = S.createBatches.get(id);
  if (!b) S.createBatches.set(id, (b = { id, jobs: new Map(), loaded: false, readAttempted: false, reading: false, readFailed: false,
    cancelRequested: false, cancelPending: false }));
  return b;
}

export function onCreateBatch(v, before) {
  if (!v?.batch_id || !Array.isArray(v.jobs)) return;
  const b = createBatch(v.batch_id);
  b.loaded = true;
  b.readFailed = false;
  b.cancelRequested ||= v.cancel_requested === true;
  for (const j of v.jobs) if (!before || before.get(j.id) === b.jobs.get(j.id)) onJob(j);
  update();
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
export function onJob(job) {
  if (!job || !job.id) return;
  const b = job.kind === 'create' && job.batch_id ? createBatch(job.batch_id) : null;
  const prev = S.jobs.get(job.id) || b?.jobs.get(job.id);
  if (b && job.batch_cancel_requested && !b.cancelRequested) { b.cancelRequested = true; update(); }
  const sameProgressScale = job.kind !== 'update' || prev?.progress?.step === job.progress?.step;
  // A batch member moves once from the queue to active, regardless of the progress percentages on either side.
  const admitted = b && prev?.batch_stage === 'queued' && job.batch_stage === 'active';
  if (prev && job.state === 'running' && (prev.state !== 'running' ||
      (b && prev.batch_stage === 'active' && job.batch_stage === 'queued') ||
      (!admitted && prev.progress && (!job.progress || (sameProgressScale && job.progress.done < prev.progress.done))))) return;
  if (b) b.jobs.set(job.id, job);
  S.jobs.set(job.id, job);
  // components were just installed: 组件 and its chip in the top bar read the root again (the server dropped its cached check)
  if (job.kind === 'components' && job.state === 'done' && prev && prev.state === 'running') runCheck(true);
  if ((job.kind === 'components' || job.kind === 'playstore-import' || job.kind === 'ksu-import') && job.state !== 'running' && prev && prev.state === 'running') reloadComponents();
  if (job.state !== 'running' && S.watch.delete(job.id)) notify(job);
  if (S.jobs.size > 80) {
    const old = [...S.jobs.values()].filter((j) => j.state !== 'running').sort((a, b) => Date.parse(a.created_at) - Date.parse(b.created_at));
    for (const j of old.slice(0, S.jobs.size - 80)) S.jobs.delete(j.id);
    for (const [id, batch] of S.createBatches) {
      if (batch === b || batch.cancelPending || batch.reading) continue;
      if (![...batch.jobs.values()].some(j => j.state === 'running' || S.jobs.has(j.id))) S.createBatches.delete(id);
    }
  }
  update();
}

export function notifyJob(job) { notify(job); }

function notify(job) {
  // components / collect-info belong to the root (index -1), not to an instance
  const who = job.index < 0 ? '' : quoted(instance(job.index), job.index);
  const r = job.result || {};
  const e = job.error || {};
  if (job.kind === 'update') {
    if (r.handoff) setTimeout(() => window.close(), 1200);
    return;
  }
  const activity = { label: t('查看详情'), run: () => openActivity(job.id) };
  if (job.state === 'failed') toast({ tone: 'err', title: who ? t('{who}{what}没有成功', { who, what: VERB[job.kind] || '' }) : t('{what}没有成功', { what: VERB[job.kind] || '' }), text: e.message, advice: job.kind === 'playstore-import' ? importAdvice(e) : e.advice, action: activity });
  else if (job.state === 'canceled') {
    if (e.details?.bridge_recovery === 'true') return toast({ tone: 'warn', title: e.message, advice: e.advice, action: activity });
    if (!isBoot(job)) return;
    if (e.details?.reason === 'stopped') toast({ tone: 'info', title: t('已取消'), text: e.message });
    else toast({ tone: 'info', title: t('已停止等待'), text: t('{who}的模拟器会继续开机。', { who }) });
  }
  else if (job.kind === 'bridge-restore' && r.next_bridge_restored) toast({ title: t('{who}已恢复原厂转译入口并开机', { who }) });
  else if (job.kind === 'bridge-restore') toast({ title: t('{who}已恢复执行桥并开机', { who }), text: t('已跳过这次更新。执行桥有新版本时会继续自动更新。') });
  else if (isBoot(job)) {
    const w = Math.max((r.warnings || []).length, (job.warnings || []).length);
    const warning = w && t('有 {w} 个设置步骤没成功', { w });
    const drawn = r.game?.window === 'drawn';
    const pkg = r.game && r.app?.package;
    const gameDetails = () => [pkg, gameStatusText(r), warning].filter(Boolean).join(' · ');
    if (r.game?.end) {
      return toast({ tone: 'warn', title: t('{who}的游戏会话已中断', { who }), text: gameDetails(), action: activity });
    }
    if (r.app && !r.app.ok) return toast({ tone: 'warn', title: t('{who}已开机，应用未能启动', { who }), text: r.app.message, advice: r.app.advice, action: activity });
    if (r.game?.window && !drawn) {
      return toast({ tone: w ? 'warn' : 'info', title: t('应用已到前台'), text: gameDetails(), action: activity });
    }
    const title = drawn ? t('{who}已启动游戏', { who }) : t('{who}已开机', { who });
    toast({ tone: w ? 'warn' : 'ok', title, action: w ? activity : null,
      text: [pkg, r.first_boot && t('首次初始化已完成'), r.total_seconds && t('用时 {time}', { time: dur(r.total_seconds) }), warning].filter(Boolean).join(comma()) });
  } else if (job.kind === 'components') toast({ title: t('组件补全完成'), text: t('已重新检查这台电脑。') });
  else if (job.kind === 'collect-info') toast({ title: t('问题信息已收集'), text: r.zip_path ? t('问题包：{zip_path}', { zip_path: r.zip_path }) : '', timeout: 9000 });
  else if (job.kind === 'create') toast({ title: t('{who}新建好了', { who }), text: t('初始化已做完，已关机；第一次开机和平常一样快。') });
  else if (job.kind === 'stop') toast({ title: t('{who}已关机', { who }) });
  else if (job.kind === 'import-game') {
    const games = Array.isArray(r) ? r : [];
    const failed = games.filter(g => g.error);
    const moved = games.filter(g => !g.error);
    const skipped = games.reduce((n, g) => n + (g.skipped_files || 0), 0);
    const dirs = games.reduce((n, g) => n + (g.skipped_dirs?.length || 0), 0);
    const summary = [t('已导入 {n} 个应用', { n: moved.length }), skipped ? t('跳过 {n} 个读不了的文件', { n: skipped }) : '', dirs ? t('跳过 {n} 个读不了的目录', { n: dirs }) : ''].filter(Boolean).join('，');
    if (failed.length) toast({ tone: 'warn', title: t('{who}的游戏只导入了一部分', { who }), text: summary + '。' + t('{n} 个应用没导入成功：{apps}', { n: failed.length, apps: failed.map(g => g.package).join('、') }) + ' ' + t('登录状态没有搬，请在新实例里重新登录。'), action: activity });
    else if (dirs) toast({ tone: 'warn', title: t('{who}的游戏只导入了一部分', { who }), text: summary + '。' + t('登录状态没有搬，请在新实例里重新登录。'), action: activity });
    else toast({ title: t('游戏已导入到{who}', { who }), text: summary + '。' + t('登录状态没有搬，请在新实例里重新登录。') });
  }
  else if (job.kind === 'install') toast({ title: t('安装完成'), text: t('{who}装好了 {name}', { who, name: r.package || 'APK' }) });
  // the sizes are the answer, so they stay long enough to read
  else if (job.kind === 'disk-compact') toast({ title: r.skipped ? t('{who}已跳过磁盘重写', { who }) : t('{who}磁盘整理好了', { who }), text: diskCompactText(r), timeout: 6000 });
  else if (job.kind === 'disk-reclaim') toast({ tone: r.reclaim_skipped ? 'info' : r.trim_confirmed ? 'ok' : 'warn', title: t('{who}磁盘整理好了', { who }), text: diskReclaimText(r), timeout: 9000 });
  else if (job.kind === 'clone' && r.instance) toast({ title: t('{who}已复制成{copy}', { who, copy: quoted(r.instance, r.instance.index) }), text: t('游戏、登录状态和设置都带过去了；两台的设备标识一样，别同时登同一个账号。'), timeout: 9000 });
  else if (job.kind === 'app-root') {
    toast({ title: t('{who}已保存应用 root 设置', { who }), tone: r.cleanup_pending ? 'warn' : 'ok',
      text: r.cleanup_pending ? t('待清除授权并重启，需带 KernelSU 开机') : r.enabled ? t('开机后请在 KernelSU 管理应用中选择要授权的应用。') : t('已关闭') });
  }
  else if (job.kind === 'playstore-install') {
    toast({ tone: r.installed ? 'ok' : 'warn', title: r.installed ? t('{who}已补全 Google Play 商店', { who }) : t('{who}的 Google Play 商店没装全', { who }),
      text: r.installed ? playStoreText(job.kind, r) + gap() + GSF : playStoreText(job.kind, r), action: r.installed ? null : activity, timeout: 12000 });
  } else if (job.kind === 'playstore-uninstall') {
    toast({ tone: r.state === 'absent' ? 'ok' : 'warn', title: r.state === 'absent' ? t('{who}已移除 Google Play 商店', { who }) : t('{who}的 Google Play 商店没移除干净', { who }),
      text: playStoreText(job.kind, r), action: r.state === 'absent' ? null : activity, timeout: 6000 });
  } else if (job.kind === 'gles32-on' || job.kind === 'gles32-off') {
    const done = job.kind === 'gles32-on' ? r.state === 'on' : r.state === 'off';
    toast({ tone: done ? 'ok' : 'warn', title: job.kind === 'gles32-on' ? (done ? t('{who}开启报告 GLES 3.2了', { who }) : t('{who}的开启报告 GLES 3.2没有生效', { who }))
      : (done ? t('{who}关闭报告 GLES 3.2了', { who }) : t('{who}的关闭报告 GLES 3.2没有生效', { who })),
      text: gles32Text(job.kind, r), action: done ? null : activity, timeout: (r.notes || []).length ? 14000 : 7000 });
  } else if (job.kind === 'playstore-import') {
    toast({ title: t('Google Play 商店的文件已就绪'), text: t('{text}要用的实例在「更多操作」里补全商店。', { text: playStoreText(job.kind, r) }), timeout: 9000 });
  } else if (job.kind === 'ksu-import') {
    toast({ title: t('KernelSU 组件文件已就绪'), text: t('{text}要用的实例在「更多操作」里启用 KernelSU。', { text: ksuText(job.kind, r) }), timeout: 9000 });
  } else if (job.kind === 'ksu-install') {
    toast({ tone: r.installed ? 'ok' : 'warn', title: r.installed ? t('{who}已启用 KernelSU', { who }) : t('{who}的 KernelSU 未完全生效', { who }), text: ksuText(job.kind, r), timeout: 9000 });
  } else if (job.kind === 'ksu-uninstall') {
    const warned = (r.warnings || []).length > 0;
    toast({ tone: r.state === 'absent' && !warned ? 'ok' : 'warn', title: t('{who}已移除 KernelSU', { who }),
      text: ksuText(job.kind, r), timeout: warned ? 12000 : 6000 });
  } else if (job.kind === 'ksu-module-install') {
    toast({ title: t('{who}已导入 KernelSU 模块', { who }), text: ksuText(job.kind, r), timeout: 9000 });
  } else if (job.kind === 'ksu-module-remove') {
    toast({ title: t('{who}已移除 KernelSU 模块', { who }), text: ksuText(job.kind, r), timeout: 6000 });
  }
}

// onErr: what to do when the server refuses at once (default: a toast with its message and advice)
async function run(i, kind, body, onErr = toastError) {
  S.pending[i] = kind;
  update();
  try {
    const job = await api.post(`/api/instances/${i}/${kind}`, body);
    const seen = S.jobs.get(job.id);
    if (seen && seen.state !== 'running') notify(seen); // the stream was faster than the response
    else {
      S.watch.add(job.id);
      onJob(job);
    }
    return job;
  } catch (e) {
    onErr(e);
  } finally {
    delete S.pending[i];
    update();
  }
}

let onStartQueued;
export function setOnStartQueued(fn) { onStartQueued = fn; }

// the manager boots with the window only (the server makes it so); there is no restart and no headless boot here
export const start = i => queueStart(i, {});
export const play = (i, launch) => queueStart(i, { launch, game: true });
async function queueStart(i, body) {
  const inst = instance(i);
  const job = await run(i, 'start', body);
  if (job) onStartQueued?.(inst); // the boot job is already running; never wait for the hint
  return job;
}
export const restoreBridge = (i) => run(i, 'bridge-restore', {});
export const stop = (i, force = false) => run(i, 'stop', { force });
export const cancelCreate = (i) => run(i, 'stop', { cancel_create: true });
// 重试初始化: the setup of a new instance that failed (its job is a create job)
export const resumeCreate = (i) => run(i, 'resume', {});

export const importGames = (i, source, games) => run(i, 'import-game', { ...source, games });

export async function install(i, file) {
  const fd = new FormData();
  fd.append('apk', file, file.name);
  if (await run(i, 'install', fd)) toast({ tone: 'info', title: t('正在安装'), text: `${file.name} → ${quoted(instance(i), i)}` });
}

// 整理磁盘 is the whole manual reclaim now (boot if needed, trim and wait, shut down, compact, back the same way);
// the page asks first when the instance is running (disk-reclaim.js).
export async function diskReclaim(i, yes = false) {
  if (await run(i, 'disk-reclaim', { yes })) toast({ tone: 'info', title: t('正在回收并整理磁盘'), text: t('{who}正在回收并整理，几分钟，做完回到原来的开关机状态', { who: quoted(instance(i), i) }), timeout: 5000 });
}

// 复制实例 (clone): copies the shut-down instance whole into a new one (minutes for a large data disk); the new one shows up when done
export async function clone(i) {
  if (await run(i, 'clone', {})) toast({ tone: 'info', title: t('正在复制实例'), text: t('{who}正在复制成一台新实例，期间不能开机', { who: quoted(instance(i), i) }), timeout: 5000 });
}

// 补全 / 移除 Google Play 商店 (action install | uninstall): a job that boots the instance cold once (playstore.js asks first)
export const playStore = (i, action, onErr) => run(i, 'playstore-' + action, {}, onErr);

export const appRoot = (i, enabled) => run(i, 'app-root', { enabled });

// KernelSU: enable / disable and one-click module install / remove
export const ksuInstall = (i, onErr) => run(i, 'ksu-install', {}, onErr);
export const ksuUninstall = (i, purge = false, onErr = toastError) => run(i, 'ksu-uninstall', { purge }, onErr);
export async function ksuModuleInstall(i, files) {
  const fd = new FormData();
  for (const f of files) fd.append('file', f, f.name);
  if (await run(i, 'ksu-modules/install', fd)) toast({ tone: 'info', title: t('正在导入 KernelSU 模块'), text: t('{who}正在刷入 {n} 个模块并冷启动', { who: quoted(instance(i), i), n: files.length }) });
}
export const ksuModuleRemove = (i, id) => run(i, 'ksu-modules/remove', { id });

// 开启 / 关闭报告 GLES 3.2 (action on | off): a job that boots the instance cold once (gles32.js asks first)
export const gles32 = (i, action, onErr) => run(i, 'gles32-' + action, {}, onErr);

// 导出日志 of one instance; the task's end says where the file is (notify, collect-info)
let exporting = null; // the instance whose logs this page asked for last
export const exportLogs = safe(async (i) => {
  if ([...S.jobs.values()].some((j) => j.kind === 'collect-info' && j.state === 'running')) return toast({ tone: 'info', title: exporting === i ? T.doing.log : T.doing.logOther });
  exporting = i;
  const job = await api.post('/api/diag/collect', { instances: [i] });
  const seen = S.jobs.get(job.id);
  if (seen && seen.state !== 'running') return notify(seen); // the stream was faster than the response
  S.watch.add(job.id);
  toast({ tone: 'info', title: T.doing.log });
  return onJob(job);
});

export const cancelJob = safe(async (id) => onJob(await api.post(`/api/jobs/${encodeURIComponent(id)}/cancel`)));
export const openHomepage = safe(() => api.post('/api/open', { what: 'homepage' }));
export const arrangeWindows = safe(async () => {
  const { count } = await api.post('/api/windows/arrange');
  toast({ title: count ? t('已排列 {n} 个窗口', { n: count }) : t('同一显示器上至少需要两个可见的实例窗口') });
});
export const openFolder = safe((what, index) => api.post('/api/open', index == null ? { what } : { what, index }));
export const input = safe((i, body) => api.post(`/api/instances/${i}/input`, body));

export async function copy(text) {
  if (!text) return;
  if (await copyText(text)) toast({ title: t('已复制'), text });
  else toast({ tone: 'err', title: t('没能复制'), text: t('浏览器不让写剪贴板，请手动选中复制。') });
}

export async function loadInstances() {
  try {
    S.list = await api.get('/api/instances');
    S.loadError = null;
  } catch (e) {
    if (!S.list) S.loadError = e;
  }
  update();
}
