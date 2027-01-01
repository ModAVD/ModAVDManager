// What an instance looks like now, in words and numbers: the card, the list row (and what follows them) all take it from
// here, so they always say the same. No DOM.

import { T } from './copy.js';
import { S, lastJob, jobsSorted, hostCan } from './store.js';
import { can, engineCapsOf, isSharedDisk } from './enginecaps.js';
import { pct } from './format.js';
import { needText, progressOf } from './steps.js';

// Failed starts that a later run has left behind. The command line or AUTO-MAS started the instance since, which makes no
// newer job here; by the job's id, because it stays so when that run is over. The server's times are whole seconds.
const past = new Set();
const isStart = (job) => job.kind === 'start' || job.kind === 'bridge-restore';
function isPast(inst, job) {
  if (isStart(job) && (inst.started_at_ms || Date.parse(inst.started_at)) >= Date.parse(job.finished_at) + 1000) past.add(job.id);
  return past.has(job.id);
}

// The instance's own state, refined by the job running on it. held: 关机 was clicked and can still be taken back.
const clicked = new Map(); // index -> when its 关机 was seen waiting: the countdown goes from there
export function viewState(inst) {
  const i = inst.index;
  const job = lastJob(i, true);
  let kind = (job && job.kind) || S.pending[i];
  const held = kind === 'grace' || (kind === 'stop' && job?.progress?.step === 'grace');
  if (held) {
    kind = '';
    if (!clicked.has(i)) clicked.set(i, Date.now());
  } else clicked.delete(i);
  let key = 'offline';
  if (kind === 'create' || kind === 'resume' || inst.status === 'creating') key = 'creating';
  else if (inst.status === 'create_failed') key = 'createfail';
  else if (kind === 'stop' || inst.busy === 'stopping') key = 'stopping';
  else if (kind === 'start' || inst.status === 'starting' || inst.busy === 'starting' || inst.busy === 'bridging') key = 'starting';
  else if (inst.status === 'online') key = 'online';
  // A boot that failed stays the state until the next boot (or 继续新建) starts: that is a newer job, and this one stops
  // being the last. Nothing on the card closes it.
  let failed = null;
  if (!kind) {
    const last = lastJob(i);
    if (last && last.state === 'failed' && !isPast(inst, last)) failed = last;
  }
  if (failed && key === 'offline' && isStart(failed)) key = 'error';
  return { key, job, kind, failed, held, since: clicked.get(i) };
}

// An instance that is being made, or whose creation was not finished, has nothing to set yet.
export const hasSettings = (inst) => !inst.storage_unavailable && !['creating', 'createfail'].includes(viewState(inst).key);

// Only the server can tell whether the original folder is still there to finish deleting.
export function storageAction(inst, v = viewState(inst)) {
  const off = !!(v.kind || v.held || inst.busy || inst.running || inst.creation === 'creating' || ['starting', 'stopping', 'online', 'creating'].includes(v.key));
  if (inst.storage_removing) return { act: 'resume-delete', text: T.storage.resume, icon: 'trash', off, why: T.storage.retry };
  return { act: 'forget-storage', text: T.storage.forget, icon: 'minus', off, why: inst.storage_root_moved ? T.storage.original : T.storage.check };
}

// Jobs that have the instance to themselves: it cannot be started or shut down meanwhile. The ones that can be
// canceled half way give it back.
export const HOLDS = new Set(['clone', 'export-instance', 'disk-compact', 'disk-reclaim', 'app-root', 'playstore-install', 'playstore-uninstall', 'ksu-install',
  'ksu-uninstall', 'ksu-module-install', 'ksu-module-remove', 'bridge-restore', 'gles32-on', 'gles32-off']);
const CANCELS = new Set(['clone', 'export-instance', 'disk-compact', 'disk-reclaim']);

// Where 开机失败 / 新建未完成 come from: the reason (the hover text of the screen) and where 问题反馈 lands: job, the task's
// row; inst, for a creation that failed with no task of this manager behind it (from the command line), its own row.
export function failureOf(inst, v) {
  if (v.key === 'createfail') {
    const job = jobsSorted().find((j) => j.index === inst.index && (j.kind === 'create' || j.kind === 'resume'));
    return { text: inst.creation_error || T.card.half, advice: inst.creation_log ? T.card.log(inst.creation_log) : '',
      job: job ? job.id : null, inst: job ? null : inst.index };
  }
  if (v.key !== 'error') return null;
  const e = v.failed.error || {};
  return { text: e.message || T.card.unknown, advice: e.advice || '', job: v.failed.id, inst: null };
}

// Storage that is running out: the instance's own (own), or the drive its files are on. The server's texts for it are the
// command line's. null while there is room.
export function spaceNote(inst) {
  const space = inst.data_space || {};
  const gb = (bytes) => { const n = bytes / 2 ** 30; return n >= 10 ? Math.round(n) : Math.round(n * 10) / 10; };
  if (space.state === 'low') {
    const { data_partition_gb: size = 0, data_disk_mode: mode } = inst.config || {};
    return { own: true, title: T.low.own(gb(space.free_bytes)), text: isSharedDisk(space) ? T.low.full : mode === 'auto' && size < 256 ? T.low.soon : size < 512 ? T.low.more : T.low.full };
  }
  if (space.state !== 'host_low') return null;
  const drive = /^([a-z]):/i.exec(inst.path || S.list?.root || '')?.[1].toUpperCase();
  return { own: false, title: drive ? T.low.drive(drive, gb(space.host_free_bytes)) : T.low.disk(gb(space.host_free_bytes)), text: drive ? T.low.driveWhy(drive) : T.low.diskWhy };
}

// Why this version cannot do an action to the instance ('' when it can).
function cannot(inst, action) {
  if (can(inst, action)) return '';
  const caps = engineCapsOf(inst);
  if (!caps || !caps.known) return T.card.engine;
  return inst.legacy_next_image ? T.card.old : T.card.cant;
}

// The step a job had reached, by its id: a step never goes back, wherever it is shown.
const reached = new Map();

// How far the job on the instance is. A boot started elsewhere (the command line, AUTO-MAS) has no job here: the
// instance itself carries its progress.
function progressIn(inst, v, now) {
  const progress = progressAt(inst, v, now, (v.job && reached.get(v.job.id)) || 0);
  if (v.job) {
    if (reached.size > 50) reached.clear(); // of jobs long over
    reached.set(v.job.id, progress.at);
  }
  return progress;
}
function progressAt(inst, v, now, from) {
  const p = v.job && v.job.progress;
  const name = p?.step || '';
  if (v.key === 'creating') {
    // The job and the instance carry the same clock, so a quiet step (the shutdown at the end) counts down as well. A
    // creation that failed is shut down without one: that is not the last step of a good one.
    const undoing = name === 'create_stop' && !p.create_eta;
    const eta = undoing ? null : p?.create_eta ?? inst.create_eta;
    const rest = eta?.total_ms > 0 ? Math.max(0, eta.end_ms - now) : null;
    const elapsed = rest == null ? 0 : 1 - rest / eta.total_ms;
    const done = (pct(p) ?? inst.creation_progress ?? 0) / 100;
    const progress = progressOf('create', { share: Math.min(0.95, Math.max(done, elapsed)), name: undoing ? '' : name, left: rest == null ? null : rest / 1000, from: undoing ? 0 : from });
    return undoing ? { ...progress, text: T.st.stop } : progress;
  }
  if (v.key === 'starting' && !HOLDS.has(v.kind)) {
    const share = pct(p) ?? (inst.boot_progress > 0 ? Math.min(inst.boot_progress, 999) / 10 : null);
    const progress = progressOf('start', { share: share == null ? null : share / 100 });
    const growth = inst.data_growth; // the start waits for the storage to grow
    return growth?.state === 'growing' && growth.message ? { ...progress, text: growth.message } : progress;
  }
  // these report no share while they run (done 0 of 1000): a bar that says "working", not a stuck 0%
  const share = p && p.done > 0 ? pct(p) : null;
  const progress = progressOf(v.kind, { share: share == null ? null : share / 100, name, left: p?.remaining || null, from });
  return p?.estimate > 0 && !progress.left ? { ...progress, left: needText(p.estimate) } : progress;
}

// appsLook: what a click on one of its apps does: {act: 'open' | 'start' (it is off: started, and the app opened then) | '',
// why (not)}. s is look's answer. null when there are none to show: the instance is not made yet, or cannot be used any more.
export function appsLook(inst, v, s) {
  if (v.key === 'creating' || v.key === 'createfail' || inst.storage_unavailable || inst.legacy_next_image) return null;
  const no = (why) => ({ act: '', why: why || '' });
  if (v.held || v.key === 'starting' || v.key === 'stopping') return no(T.menu.wait);
  if (v.kind || inst.busy) return no(s.show.why || T.doing[v.kind] || T.st.busy);
  if (v.key === 'online') return { act: 'open', why: '' };
  if (inst.bridge_recovery && !inst.bridge_retry) return no(T.menu.mended); // that asks a question first
  return s.power.act === 'start' && !s.power.off ? { act: 'start', why: '' } : no(s.power.why);
}

// look: what to show. ctx: gate, what keeps this instance's engine from starting (bootgate.js: {why, fetch}); shot, how its picture is
// ('' fine, 'ing' the first one is on its way, 'bad' it cannot be read).
//
//   st       on | busy | stop | off | warn | bad: the colour of the card
//   word     the state in words (the list, screen readers)
//   sub      what the list writes instead of the settings line while something is being done
//   sun      the icon in the picture while there is no live one
//   progress progressOf's answer, or null; drain: a countdown instead
//   note     one sentence on the picture instead: {text, more}, more is what a click does
//   screen   what a click on the picture does
//   power, show  the two buttons: {act, text, icon, go (the main one), off, why}
export function look(inst, v, { gate = null, shot = '', now = Date.now() } = {}) {
  const view = { act: 'view', text: T.act.view, icon: 'expand' };
  const noView = { ...view, off: true, why: T.card.viewOff };
  const trash = { act: 'delete', text: T.act.del, icon: 'trash' };
  // label: what the bar says when its job has no steps of its own
  const busy = (word, label, power, sub = '') => {
    const progress = progressIn(inst, v, now);
    return { st: 'busy', word: progress.percent ? `${word} ${progress.percent}` : word, sub, sun: 'power',
      progress: { ...progress, text: progress.text || label }, screenWhy: label, power, show: { ...noView, why: label } };
  };

  if (inst.storage_unavailable) {
    const power = storageAction(inst, v);
    const word = inst.storage_removing ? T.storage.unfinished : inst.storage_root_moved ? T.storage.moved : T.storage.off;
    return { st: 'warn', word, sub: power.why, sun: 'alert', note: { text: inst.storage_removing ? word : power.why, more: '' },
      screenWhy: power.why, power, show: { ...noView, why: power.why } };
  }
  if (v.held) {
    return { st: 'stop', word: T.st.grace, sun: 'power', progress: { ...progressOf(''), text: T.st.grace, roam: false, drain: true, fills: [1], grows: [1] },
      power: { act: 'cancel-job', text: T.act.cancel, icon: 'x', off: !v.job, why: v.job ? '' : T.st.grace }, show: { ...noView, why: T.st.grace } };
  }
  if (HOLDS.has(v.kind)) {
    const text = v.kind === 'bridge-restore' && inst.engine === 'next' ? T.doing.bridgeOff : T.doing[v.kind];
    const cancel = CANCELS.has(v.kind) && v.job;
    return busy(T.st.busy, text, cancel ? { act: 'cancel-job', text: T.act.cancel, icon: 'x' } : { act: '', text: T.st.busy, off: true, why: text }, text);
  }
  if (v.key === 'creating') return busy(T.st.create, T.st.create, { act: 'cancel-create', text: T.act.cancel, icon: 'x', why: T.act.cancelNew });
  if (v.key === 'starting') {
    // the server takes a shutdown only once the boot is there to be stopped, and none while the bridge restarts the guest
    const again = inst.busy === 'bridging' || inst.setup_step === 'bridge-restart' || v.job?.progress?.step === 'bridge-restart';
    const off = again || !(v.job || inst.status === 'starting' || inst.busy === 'starting');
    const s = busy(T.st.boot, T.st.boot, { act: 'stop', text: T.act.cancel, icon: 'x', why: off ? T.st.boot : T.act.cancelBoot, off });
    if (inst.status !== 'online' || again) return s;
    // Android is up and only the settings after it are left: its picture is there and can be looked at. Not even those: an app
    // is being opened on an instance that has long been running, and what the button would do is shut it down.
    return { ...s, screen: 'view', screenWhy: '', show: view, power: inst.busy ? s.power : { act: 'stop-soon', text: T.act.stop, icon: 'power' } };
  }
  if (v.key === 'stopping') {
    return { st: 'stop', word: T.st.stop, sun: 'power', progress: { ...progressOf('stop'), text: T.st.stop },
      power: { act: '', text: T.st.stop, off: true, why: T.st.stop }, show: { ...noView, why: T.st.stop } };
  }
  if (v.key === 'online') {
    const doing = v.kind && T.doing[v.kind]; // importing a game, installing an app: the instance goes on, the bar is over its picture
    const running = doing && progressIn(inst, v, now);
    const note = doing ? null : shot === 'bad' ? { text: T.st.loadBad, more: T.act.retry } : null;
    return { st: 'on', word: T.st.on, sub: doing, sun: 'power', note,
      progress: running ? { ...running, text: running.text || doing } : shot === 'ing' ? { ...progressOf(''), text: T.st.loading } : null,
      screen: shot === 'bad' ? 'retry' : 'view', power: { act: 'stop-soon', text: T.act.stop, icon: 'power' }, show: view };
  }
  if (v.key === 'createfail') {
    const why = cannot(inst, 'resume');
    return { st: 'bad', word: T.st.createN, sun: 'alert', note: { text: T.st.createN, more: T.act.why }, screen: 'failure',
      power: { act: 'resume', text: T.act.resume, icon: 'refresh', go: true, off: !!why, why }, show: trash };
  }
  const why = cannot(inst, 'boot');
  if (inst.legacy_next_image) {
    return { st: 'warn', word: T.st.old, sun: 'alert', note: { text: T.st.old, more: '' }, screenWhy: T.card.old,
      power: hostCan('open_folders') ? { act: 'folder', text: T.act.folder, icon: 'folder' } : { act: '', text: T.act.boot, icon: 'power', off: true, why: T.card.old }, show: trash };
  }
  // the computer is not ready for this engine: whatever else there is to say, the button leads to what is missing
  const fix = gate && !why && { act: 'gate', text: gate.fetch ? T.act.getComp : T.act.how, icon: 'puzzle', go: true, why: gate.why };
  const log = hostCan('reports') ? { act: 'log', text: T.act.log, icon: 'download' } : noView;
  if (inst.bridge_recovery && !inst.bridge_retry && !why) {
    const power = fix || { act: 'start', text: inst.engine === 'next' ? T.act.unbridge : T.act.mend, icon: 'refresh', go: true };
    // putting it back failed, or the boot after it did: why is behind the picture
    if (v.key === 'error') return { st: 'bad', word: T.st.bridge, sun: 'alert', note: { text: T.st.bridge, more: T.act.why }, screen: 'failure', power, show: log };
    return { st: 'warn', word: T.st.bridge, sun: 'alert', note: { text: T.st.bridge, more: '' }, screen: fix ? 'gate' : 'start', screenWhy: fix ? gate.why : '', power, show: noView };
  }
  if (v.key === 'error') {
    return { st: 'bad', word: T.st.fail, sun: 'alert', note: { text: T.st.fail, more: T.act.why }, screen: 'failure',
      power: fix || { act: 'start', text: T.act.reboot, icon: 'power', go: true, off: !!why, why }, show: log };
  }
  if (fix) return { st: 'off', word: T.st.off, sun: 'puzzle', screen: 'gate', screenWhy: gate.why, power: fix, show: noView };
  // an instance that has never been started: the first boot sets it up, which takes longer
  const first = !why && !inst.initialized && !inst.creation ? T.card.first : '';
  return { st: 'off', word: T.st.off, sun: 'power', screen: why ? '' : 'start', screenWhy: why || first,
    power: { act: 'start', text: T.act.boot, icon: 'power', go: true, off: !!why, why: why || first },
    show: noView };
}
