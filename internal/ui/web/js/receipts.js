// What to say when a task the user started from this window has ended. A failed one needs no receipt: the status line shows
// it until it is looked at (notices.js). Returns what tell() and toast() take, or null.

import { T } from './copy.js';
import { comma, gap } from './i18n.js';
import { S, hostCan, instance } from './store.js';
import { fmtBytes, label } from './format.js';
import { appName } from './apps.js';

const size = (bytes) => fmtBytes(bytes).replace('.0 ', ' ');

// whose task it is and which: 主号：安装 APK
export function taskName(job, inst) {
  const what = T.job[job.kind === 'bridge-restore' && inst?.engine === 'next' ? 'bridgeOff' : job.kind] || job.kind;
  return inst ? T.job.of(label(inst), what) : what;
}
// what a failed task of a kind is called; made: whether there is an instance of the creation
export const failedWord = (kind, made = true) => ({ start: T.st.fail, create: made ? T.st.createN : T.strip.noInst, resume: T.st.createN, install: T.strip.apkBad, components: T.strip.getBad }[kind] || T.strip.bad);

// What to do about something that is not known better. It names 导出日志 only where there is one.
export const advise = (what) => T.advice[hostCan('reports') ? 'logs' : 'none'][what];

// Android runs and only adb does not reach it (InstanceInfo.adb_unavailable): no start that took too long.
export const onlyAdb = (error) => error?.details?.reason === 'adb_unavailable';

// The causes the server names in details.reason, with what to do about them.
function knownCause({ details: d } = {}) {
  if (d?.reason === 'hypervisor_access_denied') return T.strip.denied;
  if (d?.reason === 'graphics_driver_too_old') return T.strip.driver(d.graphics_card, d.driver_current, d.driver_required);
  if (d?.reason === 'graphics_card_too_old') return T.strip.card(d.graphics_card);
  return '';
}

// The emulator quit and only its log, in error.output, says more.
const quitUnknown = (e) => e.code === 'launch_failed' && /emulator\.exe|\bpid \d/.test([e.message, e.output].join('\n'));

// Why the first start of a creation failed, '' when only the log says. The server's advice is for the command line.
export function whyHalf(error) {
  const e = error || {};
  if (onlyAdb(e)) return advise('halfAdb');
  if (e.code === 'timeout') return knownCause(e) || advise('halfSlow');
  return knownCause(e) || (quitUnknown(e) ? advise('halfQuit') : '');
}

// Why a start failed, for people: of an emulator that quit only its exit code and the end of its log are known, which are in
// 问题反馈. up: the emulator is still running.
export function whyFailed(error, up = false) {
  const e = error || {};
  const known = knownCause(e);
  if (known) return known;
  if (onlyAdb(e)) return up ? T.strip.upNoAdb : advise('adb');
  if (e.code === 'insufficient_memory') return T.strip.memWhy;
  if (e.code === 'timeout') return up ? T.strip.slowUp : advise('slow');
  if (!up && !e.advice && quitUnknown(e)) return advise('quit');
  return [e.message, e.advice].filter(Boolean).join('\n') || advise('unknown');
}

// Why another task failed: {text, known}, known when the text says what to do about it.
const APK = [
  [/INSTALL_FAILED_(UPDATE|SHARED_USER)_INCOMPATIBLE/, () => T.apk.signed],
  [/INSTALL_FAILED_VERSION_DOWNGRADE/, () => T.apk.older],
  [/INSTALL_PARSE_FAILED|INSTALL_FAILED_INVALID_APK/, () => T.apk.broken],
  [/INSTALL_FAILED_(OLDER_SDK|NEWER_SDK|DEPRECATED_SDK_VERSION|NO_MATCHING_ABIS|CPU_ABI_INCOMPATIBLE)/, (inst) => T.apk.android(inst?.engine === 'next' ? 17 : 14)],
  [/INSTALL_FAILED_INSUFFICIENT_STORAGE/, () => T.apk.room],
];
export const driveOf = (dir) => /^([A-Za-z]):/.exec(dir || '')?.[1].toUpperCase() || '';
export function whyTask(job, inst) {
  const e = job.error || {};
  if (isFull(job)) return { text: driveOf(e.details.volume) ? T.strip.driveUp(driveOf(e.details.volume)) : T.strip.diskUp, known: true };
  const apk = job.kind === 'install' && APK.find(([what]) => what.test(e.message || '') || what.test(e.output || ''));
  if (apk) return { text: apk[1](inst), known: true };
  const advice = job.kind === 'playstore-import' ? importAdvice(e) : e.advice;
  return { text: [e.message, advice || (job.kind === 'collect-info' ? T.strip.logTip : advise('unknown'))].filter(Boolean).join('\n'), known: !!advice };
}
// a drive was full in the middle of it; inRoot: the one with the instances on it, which 设置 can show the use of
export const isFull = (job) => job.error?.details?.reason === 'disk_full';
export const inRoot = (job) => driveOf(job.error?.details?.volume) === driveOf(S.list?.root);

// What to do about an import of the Play Store's files that the server refused (components_rejected, details.reason), when its
// message has no advice of its own.
export function importAdvice(e) {
  return e?.advice || (e?.code === 'components_rejected' && T.refused[e.details?.reason]) || '';
}

// A batch of new instances that has ended (actions.js reportBatch), jobs: all its members. When all were made it is said
// like any creation; else how many came to what. Why one failed is where every failure is (notices.js).
export function batchReceipt(jobs) {
  const count = (state, stage) => jobs.filter((j) => j.state === state && (stage === undefined || (j.batch_stage === 'not_started') === stage)).length;
  const done = count('done');
  if (done === jobs.length) return { tone: 'ok', title: T.done.create(jobs.map((j) => label(instance(j.index) || { index: j.index }))) };
  const [canceled, skipped, failed] = [count('canceled', false), count('canceled', true), count('failed')];
  const word = [T.createBatch.done(done), canceled && T.createBatch.canceled(canceled), skipped && T.createBatch.skipped(skipped), failed && T.createBatch.failed(failed)].filter(Boolean).join(comma());
  return { tone: failed ? 'warn' : 'info', title: T.createBatch.over, word, ms: 9000 };
}

// An app that could not be opened: why, by its name, and where it can be seen. app: AppLaunch of the server, whose own words
// are the command line's; they are in the log. view(): what 查看画面 does.
export function appFailed(app, name, view) {
  const why = T.done.appWhy[app.code] || T.done.appWhy.app_launch_failed;
  const looks = app.code !== 'app_not_installed' && app.code !== 'canceled';
  return { text: why(name), acts: looks ? [{ text: T.act.view, run: view }] : [] };
}

// does: detail(job id), view(i), start(i), openApp(i, package), openExport(job id)
export function receiptOf(job, does) {
  const r = job.result || {};
  const e = job.error || {};
  const i = job.index;
  const name = i < 0 ? '' : label(instance(i) || { index: i });
  const detail = { text: T.act.detail, run: () => does.detail(job.id) };
  const said = (title, more = {}) => ({ tone: 'ok', title, ...more });
  const odd = (title, text, more = {}) => ({ tone: 'warn', title, text, acts: [detail], ...more });
  if (job.state === 'failed') return null;
  if (job.state === 'canceled') {
    // What a canceled copy or import left behind is in no list, so it is said here: files of a copy that could not be deleted
    // (then the error has advice), an app that is only partly there.
    const archived = job.kind === 'import-instance' || job.kind === 'export-instance';
    const left = job.kind === 'clone' || archived ? e.advice : job.kind === 'import-game' && Array.isArray(job.result) && job.result.some((g) => g.incomplete);
    if (left) return odd(e.message, e.advice || '', { ms: 15000 });
    if (archived) return { tone: 'info', title: T.feed.canceled, acts: [detail] };
    if (e.details?.bridge_recovery === 'true') return odd(e.message, e.advice || '');
    // 取消等待 in 问题反馈 ends only the waiting. A start that a shutdown ended needs no word: the card says 正在关机.
    return job.kind === 'start' && e.details?.reason !== 'stopped' ? { tone: 'info', title: T.done.goesOn(name) } : null;
  }
  switch (job.kind) {
    case 'start': {
      // A warning is a sentence with no kind to it, so it says itself. 系统设置 is only what the result marks as owed.
      const owed = [r.setup_pending, r.language_pending].filter(Boolean).length;
      const notes = [...new Set([...(job.warnings || []), ...(r.warnings || [])])];
      const bad = r.app && !r.app.ok && appFailed(r.app, appName(i, r.app.package), () => does.view(i));
      if (r.game?.end) return odd(T.done.gameEnd(name), T.done.gameWhy[r.game.end] || (bad ? bad.text : ''));
      if (bad) return odd(T.done.appBad(name), bad.text, { acts: [...bad.acts, detail] });
      if (r.game?.window && r.game.window !== 'drawn') return odd(T.done.gameWait(name), T.done.gameLook);
      if (owed) return odd(T.done.start([name]), T.done.setupLeft(owed));
      if (notes.length > 1) return odd(T.done.start([name]), notes.join('\n'), { word: T.done.notes(notes.length) });
      if (notes.length) return odd(T.done.start([name]), notes[0]);
      if (r.game?.window) return said(T.done.game(name), { acts: [{ text: T.act.view, run: () => does.view(i) }] });
      if (r.app) return said(T.done.startApp(name, appName(i, r.app.package)), { acts: [{ text: T.act.view, run: () => does.view(i) }] });
      return { tone: 'ok', kind: 'start', name, acts: [{ text: T.act.view, run: () => does.view(i) }] };
    }
    case 'stop': {
      // a normal shutdown needs no word: the card says it
      const how = (r.method || '').replace('+terminate', '');
      if (r.system_crashed) return odd(T.done.stopped(name), T.done.stoppedCrashed);
      return how === 'force' ? said(T.done.forced(name)) : how === 'sync_kill' && r.synced !== false ? odd(T.done.forced(name), T.done.forcedSaved) : how === 'sync_kill' || how === 'console_kill' ? odd(T.done.forced(name), T.done.forcedLost) : null;
    }
    case 'create': return { tone: 'ok', kind: 'create', name, acts: [{ text: T.act.boot, run: () => does.start(i) }] };
    case 'bridge-restore': return r.next_bridge_restored ? said(T.done.bridgeOff(name)) : said(T.done.bridge(name), { text: T.done.bridgeNote });
    case 'components': return said(T.done.comp);
    case 'collect-info': return said(T.done.log(r.zip_size || fmtBytes(r.zip_bytes)), { text: r.zip_path || '', acts: hostCan('open_folders') ? [{ text: T.act.folder, run: () => does.openExport(job.id) }] : [], ms: 9000 });
    case 'import-game': {
      const games = Array.isArray(job.result) ? job.result : [];
      const failed = games.filter((g) => g.error).length;
      if (failed) return odd(T.done.importPart(games.length - failed, failed), '');
      if (games.some((g) => g.skipped_dirs?.length || g.skipped_files)) return odd(T.done.importSkip(name), '');
      return said(T.done.imported(name), games.length === 1 && { acts: [{ text: T.act.open, run: () => does.openApp(i, games[0].package) }] });
    }
    case 'install': return said(T.done.app(r.package ? appName(i, r.package) : 'APK', name), r.package && { acts: [{ text: T.act.open, run: () => does.openApp(i, r.package) }] });
    case 'disk-compact': return freed(name, r);
    case 'disk-reclaim': {
      if (r.reclaim_skipped) return odd(T.done.freedNot(name), T.done.freedRoot);
      return r.trim_confirmed ? freed(name, r.compact) : odd(bytesOf(r.compact) ? freed(name, r.compact).title : T.done.freedNot(name), T.done.freedLater);
    }
    case 'export-instance': return said(T.archive.exported(name), { text: T.archive.path(r.path), acts: [detail], ms: 9000 });
    case 'import-instance': return r.instance ? said(T.archive.imported(label(r.instance)), { text: T.archive.note, acts: [detail] }) : null;
    case 'clone': return r.instance ? said(T.done.clone(label(r.instance)), { text: T.done.cloneNote, acts: [{ text: T.act.boot, run: () => does.start(r.instance.index) }], ms: 9000 }) : null;
    case 'app-root':
      if (r.cleanup_pending) return r.blocked ? odd(T.done.rootLeft(name), T.root.blocked) : { tone: 'warn', title: T.done.rootLater(name) };
      return r.enabled ? said(T.done.root(name), { text: T.done.rootNote }) : said(T.done.rootOff(name));
    case 'playstore-install': return r.installed ? said(T.done.shop(name), { text: T.done.shopNote, ms: 12000 }) : odd(T.done.shopPart(name), T.done.shopPartNote);
    case 'playstore-uninstall': return r.state === 'absent' ? said(T.done.shopGone(name)) : odd(T.done.shopLeft(name), T.done.again);
    case 'framegen-fetch': return said(T.done.comp);
    case 'playstore-import': case 'ksu-import': return said(r.skipped ? T.done.filesSame : T.done.files);
    case 'ksu-install': return r.installed ? said(T.done.ksu(name)) : odd(T.done.ksuPart(name), advise('unknown'));
    case 'ksu-uninstall': return r.state === 'absent' && !(r.warnings || []).length ? said(T.done.ksuOff(name)) : odd(T.done.ksuOff(name), (r.warnings || []).join('\n') || advise('unknown'));
    case 'ksu-module-install': return said(T.done.mods(name, (r.installed || []).length));
    case 'ksu-module-remove': return said(T.done.modGone(name));
    case 'gles32-on': return r.state === 'on' ? said(T.done.gles(name, '3.2'), { text: (r.notes || []).join(gap()) }) : odd(T.done.glesNot(name), advise('unknown'));
    case 'gles32-off': return r.state === 'off' ? said(T.done.gles(name, '3.1')) : odd(T.done.glesNot(name), advise('unknown'));
    default: return null; // 更新: the settings page says it
  }
}

// what the file on this computer became smaller by; less than 1 MB is nothing
export const bytesOf = (compact) => (compact && !compact.skipped && compact.freed_bytes >= 2 ** 20 ? compact.freed_bytes : 0);
function freed(name, compact) {
  const bytes = bytesOf(compact);
  return { tone: 'ok', title: bytes ? T.done.freed(name, size(bytes)) : T.done.freedNone(name) };
}
