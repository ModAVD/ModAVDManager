// What there is to say right now, the most urgent first. The status line (statusline.js) writes the first one and lists
// the rest; nothing here touches the page.
//
//   1 wrong   a start, a creation or a task failed; components are missing; the back end does not answer. Stays until it
//             is dealt with or 知道了 is clicked.
//   2 ask     a drive is nearly full, no graphics acceleration, an instance that stopped answering or that adb does not
//             reach. Yellow, said once.
//   3 now     a shutdown that can still be canceled, a phone that asks to be let in. Gone when its time is up.
//   4 done    what the user asked for is finished (tell). A few seconds, longer when there is something to click.
//   5 doing   starting, creating, shutting down, tasks: as long as they take, with the step they are at.
//   6 link    a phone is using an instance.
//
// 3 and 4 are short, so they borrow the line from what is above them and give it back.

import { T } from './copy.js';
import { S, hostCan, instance, jobsSorted, update } from './store.js';
import { declares } from './enginecaps.js';
import { label, softwareSetting } from './format.js';
import { spaced, leftOf } from './phone.js';
import { viewState, look, spaceNote } from './cardlook.js';
import { bootGateFetch, bootGateHint } from './bootgate.js';
import { progressOf, rootProgress } from './steps.js';
import { unseenProblems, markSeen } from './problems.js';
import { isSeen, see, unsee } from './pagestate.js';
import { driveOf, failedWord, inRoot, isFull, onlyAdb, taskName, whyFailed, whyHalf, whyTask } from './receipts.js';

export const LEVEL = { wrong: 1, ask: 2, now: 3, done: 4, doing: 5, link: 6 };

// ---- receipts: what was asked for is done
let ids = 0;
const receipts = [];

// tell puts a sentence on the status line for a while. tone: ok, info, warn, err; acts: [{text, run}]; name: whose start
// or creation this is: several in a row (kind start or create) become one sentence with their number. slot: of the same slot
// only the last one stays (the layout changed several times: one 撤销). last: ms after which it goes in any case, because its
// button does nothing any more then.
export function tell({ tone = 'ok', icon = '', title, word = '', text = '', acts = [], kind = '', name = '', slot = '', ms = 0, last = 0 }) {
  const now = Date.now();
  if (slot) for (let i = receipts.length - 1; i >= 0; i--) if (receipts[i].slot === slot) receipts.splice(i, 1);
  const stay = ms || (tone === 'err' ? 10000 : acts.length || text ? 6000 : 3200);
  const same = kind && receipts.find((r) => r.kind === kind && r.until > now);
  if (same) {
    if (!same.names.includes(name)) same.names.push(name);
    Object.assign(same, { title: T.done[kind](same.names), acts: [], word: '', text: '', until: now + stay });
  } else receipts.push({ id: ++ids, tone, icon, title: title || T.done[kind]([name]), word, text, acts, kind, slot, names: [name], until: now + stay, stay, last: last ? now + last : Infinity });
  setTimeout(update, stay + 50);
  if (last) setTimeout(update, last + 50);
  update();
}

// ---- a question that belongs to no card and no page: {title, word, text, yes: the word on the button, run, valid: () => whether
// there is still a reason to ask}. It stays until it is answered; there is one at a time.
let question = null;
export function askOnLine(q) { question = q; update(); }

// While the pointer is on the line nothing runs out; it gets a moment more after that.
export function holdReceipts(now = Date.now()) {
  for (const r of receipts) if (r.until > now) r.until = Math.max(r.until, Math.min(now + 1500, r.last));
}
export function dropReceipt(id) {
  const at = receipts.findIndex((r) => r.id === id);
  if (at >= 0) receipts.splice(at, 1);
  update();
}

// 关机 of several at once (multi.js) is one thing to say and to take back. A number leaves its group when it does not count
// down any more, so a later 关机 of it alone is its own.
let groups = 0;
const soon = []; // {id, of: the numbers still counting down}
export function shutTogether(indices) {
  if (indices.length > 1) soon.push({ id: ++groups, of: new Set(indices) });
}

// The countdowns of a group become one item, with the single ones as its members (statusline.js lists them below it). The
// last one left is itself again, under the group's key: it stays where the group was.
function joinSoon(out, does) {
  for (let i = soon.length - 1; i >= 0; i--) {
    const { id, of } = soon[i];
    const members = out.filter((x) => x.level === LEVEL.now && of.has(x.inst));
    for (const index of of) if (!members.some((x) => x.inst === index)) of.delete(index);
    if (!members.length) soon.splice(i, 1);
    else if (members.length === 1) members[0].key = 'soon' + id;
    else {
      // only when every one of them has its task: one click takes back all of them or none
      const acts = members.every((x) => x.acts[0]) ? [{ id: 'keepsoon' + id, text: T.act.cancel, run: () => members.forEach((x) => x.acts[0].run()) }] : [];
      out.splice(out.indexOf(members[0]), 0, { level: LEVEL.now, k: 'ask', key: 'soon' + id, icon: '', title: T.strip.soon(members.length), word: '', text: '', drain: true, since: members[0].since, acts, members });
      for (const x of members) out.splice(out.indexOf(x), 1);
    }
  }
}

// 知道了 was clicked on it: it is remembered like a failure that has been looked at. What is about an instance has a key that
// starts with its number and a colon: it goes with the instance (pagestate.js forgetOthers).
// also: what the same thing is called later on, or was called before it got worse.
const hush = (key, also = []) => { see([...also, key]); update(); };
// a drive that gets fuller is said again below these, in GB
const FULLER = [1, 5];
// Keep existing acknowledgements on the bundle drive and on hosts without drive letters.
function driveKey(inst) {
  const drive = driveOf(inst.path);
  return drive && drive !== driveOf(S.list?.root) ? 'drive:' + drive : 'drive';
}
const driveKeys = (key, below = 0) => [key, ...FULLER.filter((n) => n > below).map((n) => key + ':' + n)];

// The creations of one batch (S.createBatches) are one thing: one 取消 ends the whole of it, with one request. The single
// ones are its members (statusline.js lists them below it). With one left that one is itself again, unless the batch is
// being canceled.
function joinBatches(out, does) {
  for (const b of S.createBatches.values()) {
    const members = out.filter((x) => x.batch === b.id);
    const stopping = b.cancelRequested || b.cancelPending;
    if (members.length < (stopping ? 1 : 2)) continue;
    if (stopping) for (const x of members) x.acts = []; // each of them is being canceled already
    const share = members.reduce((sum, x) => sum + (x.progress.share || 0), 0) / members.length;
    const roam = members.every((x) => x.progress.roam);
    const progress = { share, roam, percent: roam ? '' : Math.floor(share * 100) + '%', fills: [share], grows: [1] };
    const stop = stopping ? { id: 'stopall' + b.id, text: T.createBatch.stopping, off: true, run: () => {} }
      : { id: 'stopall' + b.id, text: T.act.cancel, title: T.createBatch.keeps, run: () => does.cancelBatch(b.id) };
    out.splice(out.indexOf(members[0]), 0, { level: LEVEL.doing, k: 'busy', key: 'batch' + b.id, icon: '', title: T.strip.group.creating(members.length), word: '', text: '', progress, acts: [stop], members });
    for (const x of members) out.splice(out.indexOf(x), 1);
  }
}

// collect: every notice, sorted. does: what the buttons call (app.js wires them).
export function collect(does, now = Date.now()) {
  const link = linkNotice(does, now);
  if (link) return [link]; // nothing else can be trusted meanwhile
  const out = [];
  const act = (id, text, run, short) => ({ id, text, run, short });
  const add = (level, k, item) => out.push({ level: LEVEL[level], k, acts: [], text: '', word: '', icon: '', ...item });

  const blocked = rootNotice();
  if (blocked) add('wrong', 'bad', { key: 'root', icon: 'puzzle', ...blocked, acts: [act('comp', blocked.missing ? T.act.getComp : T.act.how, () => does.components(blocked.missing))] });

  // what failed and has not been looked at, unless it was tried again since
  const newest = latestTries();
  const born = new Map(); // index -> when the instance that has the number now was created
  for (const j of jobsSorted()) {
    const index = j.kind === 'create' ? j.index : (j.kind === 'clone' || j.kind === 'import-instance') ? j.result?.instance?.index : null;
    if (index != null && !born.has(index)) born.set(index, j.created_at);
  }
  const down = new Set(); // instances whose start failed with the emulator still up: that is said, not 正在开机
  const adbSaid = new Set(); // of these, the ones where that already says that adb does not reach it
  for (const p of unseenProblems()) {
    const job = p.job && S.jobs.get(p.job);
    if (job && newest.get(kin(job)) !== job) continue;
    const index = p.inst ?? job.index;
    if (index >= 0 && !S.list) continue; // which instance that is, is not known yet
    const inst = instance(index);
    if (job && index >= 0 && kindOf(job) !== 'create' && Date.parse(born.get(index)) > Date.parse(job.created_at)) continue; // of the instance that had the number before
    const got = { id: 'got' + p.key, text: T.act.got, run: () => markSeen([p]) };
    const detail = act('detail' + p.key, T.act.detail, () => does.detail(p.job, p.inst));
    const log = inst && hostCan('reports') && act('log' + p.key, T.act.log, () => does.log(inst.index));
    const full = !!job && isFull(job);
    const usage = full && inRoot(job) && act('usage' + p.key, T.strip.usage, does.usage);
    const kind = job?.kind || 'create';
    if (kind === 'create' || kind === 'resume') {
      if (!inst) add('wrong', 'bad', { key: p.key, title: label({ index }), word: failedWord(kind, false), text: whyTask(job).text, got, acts: [detail] }); // it never got as far as an instance
      else if (inst.status === 'create_failed') {
        add('wrong', 'bad', { key: p.key, inst: index, title: label(inst), word: failedWord(kind), text: full ? whyTask(job).text : job?.error?.code === 'insufficient_memory' ? T.strip.halfMem : whyHalf(job?.error) || T.card.half, got,
          acts: [usage, act('resume' + p.key, T.act.resume, () => does.resume(index)), log, act('del' + p.key, T.act.del, () => does.remove(index))].filter(Boolean) });
      }
    } else if (kind === 'start' || kind === 'bridge-restore') {
      // it counts while nothing else has happened to the instance; the bridge that has to be put back has its own notice
      if (!inst || viewState(inst).failed !== job || mending(inst)) continue;
      const memory = job.error?.code === 'insufficient_memory';
      const text = full ? whyTask(job).text : whyFailed(job.error, inst.status !== 'offline');
      if (inst.status === 'offline') {
        const again = act('again' + p.key, T.act.reboot, () => does.start(index));
        add('wrong', 'bad', { key: p.key, inst: index, title: label(inst), word: T.st.fail, tail: memory ? T.strip.memTail : '', text, got, acts: [...(full ? [usage, again] : memory ? [again, log] : [log, again]), detail].filter(Boolean) });
      } else {
        // the emulator is still up: another start goes on where this one stopped
        down.add(index);
        if (onlyAdb(job.error)) {
          adbSaid.add(index);
          got.run = () => { see([adbKey(inst)]); markSeen([p]); }; // one 知道了 for the same thing
        }
        add('wrong', 'bad', { key: p.key, inst: index, title: label(inst), word: inst.status === 'online' ? T.st.bootPart : T.st.fail, text, got,
          acts: [usage, act('again' + p.key, T.act.retry, () => does.start(index)), log, detail].filter(Boolean) });
      }
    } else if (index < 0 || inst) {
      const why = whyTask(job, inst);
      const first = full ? usage : kind === 'components' ? act('get' + p.key, T.strip.getOn, () => does.components(true))
        : kind === 'collect-info' ? act('again' + p.key, T.act.retry, () => does.log()) : !why.known && log;
      add('wrong', 'bad', { key: p.key, inst: inst?.index, title: taskName(job, inst), word: failedWord(kind), text: why.text, got, acts: [first, detail].filter(Boolean) });
    }
  }

  const list = S.list?.instances || [];
  // there is room again, or the bridge is as it was: 知道了 was for that time only
  const spaces = list.filter((x) => x.data_space);
  const lowDrives = new Set(spaces.filter((x) => x.data_space.state === 'host_low').map(driveKey));
  const recovered = [...new Set(spaces.map(driveKey))].filter((key) => !lowDrives.has(key));
  unsee([...recovered.flatMap((key) => driveKeys(key)), ...spaces.filter((x) => x.data_space.state !== 'low').map((x) => x.index + ':room'),
    ...list.filter((x) => !x.bridge_recovery).map((x) => x.index + ':bridge')]);
  for (const inst of list) {
    const { index } = inst;
    const v = viewState(inst);
    if (v.held) {
      add('now', 'ask', { key: 'held' + index, inst: index, title: label(inst), word: T.st.grace, drain: true, since: v.since, acts: v.job ? [act('keep' + v.job.id, T.act.cancel, () => does.cancelJob(v.job.id))] : [] });
      continue;
    }
    const once = (key, item, level = 'ask', k = 'ask', also = []) => { if (!isSeen(key)) add(level, k, { key, icon: 'alert', got: { id: 'got' + key, text: T.act.got, run: () => hush(key, also) }, ...item }); };
    // it cannot be started any more, or only once the bridge is as it was
    if (inst.legacy_next_image) {
      once(index + ':old', { inst: index, title: label(inst), word: T.st.old, tail: T.strip.cantTail, text: T.card.old,
        acts: [hostCan('open_folders') && act('folder' + index, T.act.folder, () => does.folder(index)), act('new', T.page.create, does.create), act('del' + index, T.act.del, () => does.remove(index))].filter(Boolean) }, 'wrong', 'bad');
      continue;
    }
    if (mending(inst) && !v.kind && (v.key === 'offline' || v.key === 'error')) {
      const { failed } = v; // putting it back did not work, or the start after it did not
      once(failed ? `${index}:bridge:${failed.id}@${failed.created_at || ''}` : index + ':bridge', { inst: index, title: label(inst), word: T.strip.cant, text: inst.engine === 'next' ? T.strip.bridgeNext : T.strip.bridge,
        acts: [act('mend' + index, inst.engine === 'next' ? T.act.unbridge : T.act.mend, () => does.start(index)), failed && act('detail' + failed.id, T.act.detail, () => does.detail(failed.id))].filter(Boolean) }, 'wrong', 'bad', [index + ':bridge']);
    }
    // it hangs, and nobody is shutting it down (ModAVD/ModAVD#352)
    const stuck = `${index}:stuck:${inst.started_at || ''}`;
    if (hangs(inst, v, now) && !isSeen(stuck)) {
      const force = declares(inst, 'force_stop') && act('force' + stuck, T.act.force, () => does.force(index));
      add('ask', 'ask', { key: stuck, icon: 'alert', inst: index, title: label(inst), word: T.strip.stuck, text: force ? T.strip.stuckWhy : T.strip.stuckWait,
        acts: [act('wait' + stuck, T.strip.wait, () => hush(stuck)), force].filter(Boolean) });
      continue;
    }
    const low = spaceNote(inst);
    if (low?.own) once(index + ':room', { inst: index, title: label(inst), word: low.title, text: low.text });
    else if (low && lowDrives.delete(driveKey(inst))) { // one notice per drive
      const key = driveKey(inst);
      const step = FULLER.find((n) => inst.data_space.host_free_bytes < n * 2 ** 30);
      once(step ? key + ':' + step : key, { title: low.title, text: low.text, acts: [act('usage', T.strip.usage, does.usage)] }, 'ask', 'ask', step ? driveKeys(key, step) : []);
    }
    // Android runs, only adb does not reach it
    if (lasts(cutOff, index, inst.status === 'online' && inst.adb_unavailable === true && !v.kind, now) && !adbSaid.has(index)) {
      once(adbKey(inst), { inst: index, title: label(inst), word: T.strip.noAdb, text: T.strip.noAdbWhy });
    }
    if (inst.status === 'online' && inst.software_renderer && !inst.renderer_stale && !softwareSetting(inst)) {
      const soft = `${index}:soft:${inst.started_at || ''}`;
      once(soft, { inst: index, title: label(inst), word: T.strip.soft, tail: T.strip.softTail, text: T.strip.softWhy, acts: [act('got' + soft, T.act.got, () => hush(soft))], got: null });
    }
    // what is being done to it, by this manager or elsewhere
    const s = look(inst, v, { now });
    if (!s.progress || down.has(index)) continue;
    const job = v.job && v.kind !== 'start' && v.kind !== 'create' && v.kind !== 'stop' ? v.job : null;
    const { power } = s;
    const cancel = power.off ? null : power.act === 'stop' && v.key === 'starting' ? act('cancel' + index, T.act.cancelBoot, () => does.stop(index), T.act.cancel)
      : power.act === 'cancel-create' ? act('cancel' + index, T.act.cancelNew, () => does.cancelCreate(index), T.act.cancel)
        : job && (power.act === 'cancel-job' || v.kind === 'import-game') ? act('cancel' + index, T.act.cancel, () => does.cancelJob(job.id)) : null;
    add('doing', 'busy', { key: 'busy' + index, inst: index, batch: v.kind === 'create' ? v.job?.batch_id : undefined, verb: !job && v.key in T.strip.group ? v.key : '', title: job ? taskName(job, inst) : v.kind === 'install' ? taskName({ kind: v.kind }, inst) : label(inst), word: s.progress.text, progress: s.progress, acts: cancel ? [cancel] : [] });
  }
  joinSoon(out, does);

  if (question?.valid?.() === false) question = null;
  if (question) {
    const { title, word, text, yes, run } = question;
    const answer = (then) => () => { question = null; update(); then?.(); };
    add('now', 'ask', { key: 'ask', icon: 'refresh', title, word, text, acts: [act('ask.yes', yes, answer(run)), act('ask.no', T.act.cancel, answer())] });
  }

  // tasks of the root: components, logs, an update; and creations waiting for their turn, of which there is no instance yet
  for (const job of S.jobs.values()) {
    if (job.state !== 'running') continue;
    if (job.index >= 0) {
      if (job.kind === 'create' && S.list && !instance(job.index)) {
        add('doing', 'busy', { key: 'job' + job.id, batch: job.batch_id, verb: 'creating', title: label({ index: job.index }), word: T.step.wait, progress: progressOf('create', { name: 'queued' }), acts: [act('cancel' + job.id, T.act.cancel, () => does.cancelJob(job.id))] });
      }
      continue;
    }
    const p = job.progress;
    const { progress, canCancel } = rootProgress(job);
    add('doing', 'busy', { key: 'job' + job.id, icon: '', verb: '', title: T.job[job.kind] || p?.message || '', word: progress.text, progress,
      acts: canCancel ? [act('cancel' + job.id, T.act.cancel, () => does.cancelJob(job.id))] : [] });
  }
  joinBatches(out, does);

  // a batch whose members could not be read: nothing is said about how it ended, the read can be asked for again
  for (const b of S.createBatches.values()) {
    const key = 'unread' + b.id;
    if (!b.readFailed || b.reported || b.hushed) continue;
    add('ask', 'ask', { key, icon: 'alert', title: b.reading ? T.createBatch.reading : T.createBatch.unread,
      got: { id: 'got' + key, text: T.act.got, run: () => { b.hushed = true; update(); } }, // not with see(): the numbers of batches begin anew with the manager
      acts: b.reading ? [] : [act('read' + b.id, T.act.retry, () => does.readBatch(b.id))] });
  }

  // a phone that asks to be let in, with the digits to type on it; and the phones that are at an instance
  const ask = S.phone?.request;
  if (ask && leftOf(ask.expires_at)) {
    add('now', 'ask', { key: 'phone' + ask.id, icon: 'phone', title: T.phone.ask, word: spaced(ask.code), brief: T.phone.askCode(spaced(ask.code)), text: T.phone.askWhy,
      acts: [act('deny' + ask.id, T.phone.deny, () => does.refusePhone(ask.id))] });
  }
  const far = S.phone?.confirm; // one that is not in this network: somebody has to look at both screens
  if (far && leftOf(far.expires_at)) {
    add('now', 'ask', { key: 'far' + far.id, icon: 'phone', title: T.phone.farAsk[far.via], word: far.number, brief: T.phone.farNo(far.number), text: T.phone.farWhy(far.name),
      acts: [act('farYes' + far.id, T.phone.farYes, () => does.answerFar(far.id, true)), act('farNo' + far.id, T.phone.deny, () => does.answerFar(far.id, false))] });
  }
  for (const x of S.phone?.devices || []) {
    if (x.using == null) continue;
    add('link', 'info', { key: 'used' + x.id, icon: 'phone', title: T.phone.used, word: label(instance(x.using) || { index: x.using }), text: T.phone.usedWhy, acts: [act('cut' + x.id, T.phone.cut, () => does.cutPhone(x.id))] });
  }

  for (let i = receipts.length - 1; i >= 0; i--) if (receipts[i].until <= now) receipts.splice(i, 1);
  for (const r of receipts) {
    const k = { err: 'bad', warn: 'ask', info: 'info' }[r.tone] || 'done';
    add('done', k, { key: 'told' + r.id, icon: r.icon || { done: 'check', info: 'info' }[k] || 'alert', title: r.title, word: r.word, text: r.text,
      acts: r.acts.map((a, i) => act(`told${r.id}.${i}`, a.text, () => { dropReceipt(r.id); a.run(); })), got: r.tone === 'err' ? { id: 'got' + r.id, text: T.act.got, run: () => dropReceipt(r.id) } : null });
  }
  // the newest receipt first; everything else in the order above
  return out.map((x, i) => [x, i]).sort(([a, i], [b, j]) => a.level - b.level || (a.level === LEVEL.done ? j - i : i - j)).map(([x]) => x);
}

const mending = (inst) => !!inst.bridge_recovery && !inst.bridge_retry;

// Tries of the same thing: of each only the latest counts, so one that went well takes the failures before it along. The
// next APK is another thing, and a try that was canceled changes nothing.
const KIN = { resume: 'create', 'bridge-restore': 'start' };
const kindOf = (job) => KIN[job.kind] || job.kind;
const kin = (job) => `${job.index}:${kindOf(job)}:${job.target || ''}`;
function latestTries() {
  const newest = new Map();
  for (const job of jobsSorted()) if (job.state !== 'canceled' && !newest.has(kin(job))) newest.set(kin(job), job);
  return newest;
}

// index -> since when it has been going down by itself. A closed window or a shutdown in Android looks the same for some
// seconds (InstanceInfo.closing_itself); only what lasts longer hangs.
const going = new Map();
// index -> since when adb does not reach it (InstanceInfo.adb_unavailable). It may only be connecting again.
const cutOff = new Map();
const adbKey = (inst) => `${inst.index}:adb:${inst.started_at || ''}`;
const HANGS_MS = 12000;
const hangs = (inst, v, now) => lasts(going, inst.index, inst.closing_itself === true && !v.kind, now);
function lasts(since, index, is, now) {
  if (!is) return void since.delete(index);
  if (!since.has(index)) since.set(index, now);
  return now - since.get(index) > HANGS_MS;
}

// The event stream is down. For the first ten seconds only that it is being connected again; after that what is shown may
// be old, and the user can ask at once.
function linkNotice(does, now) {
  const item = { key: 'link', level: LEVEL.wrong, word: '', text: '', icon: 'alert', acts: [] };
  if (S.conn === 'auth') return { ...item, k: 'bad', title: T.strip.lost, word: T.strip.lostDo, text: T.strip.staleOff };
  if (!lostSince(now)) return null;
  if (!isStale(now)) return { ...item, k: 'busy', icon: '', title: T.strip.linking, progress: { ...progressOf(''), text: '' } };
  return { ...item, k: 'bad', title: T.strip.dead, text: T.strip.stale, acts: [{ id: 'relink', text: T.act.relink, run: does.relink }] };
}

const opened = Date.now();
const lostSince = (now) => (S.conn === 'lost' ? S.lostAt || now : S.conn === 'connecting' && now - opened > 4000 ? S.lostAt || opened : 0);
// isStale: what is shown may be old (the desk is dimmed then)
export const isStale = (now = Date.now()) => S.conn === 'auth' || (lostSince(now) > 0 && now - lostSince(now) > 10000);

// Why no instance can start on this computer now (GET /api/check), or null.
function rootNotice() {
  const c = S.check;
  if (!c || c.ready !== false) return null;
  const wrong = (c.items || []).filter((x) => x.blocking && x.ok === false);
  const has = (id) => wrong.some((x) => x.id === id);
  const noVirt = has('acceleration') || has('acceleration-classic');
  if (has('components')) {
    // not everything that is missing can be downloaded here (bootgate.js): the emulator itself comes with ModAVD
    const gates = (c.engine_checks || []).filter((g) => !g.ready && g.missing?.length);
    if (!gates.length || gates.some(bootGateFetch)) {
      const image = gates.length > 0 && gates.every((g) => g.missing.length === 1 && g.missing[0] === 'system-image');
      return { missing: true, title: T.strip.comp, word: T.strip.compCant, text: [image ? T.strip.compImage : T.strip.compWhy, noVirt && T.strip.compVirt].filter(Boolean).join('\n') };
    }
    return { missing: false, title: T.strip.notReady, text: bootGateHint(gates[0]) };
  }
  // the steps are those of Windows; elsewhere the check says what to do
  if (noVirt && hostCan('windows_features')) return { missing: false, title: T.strip.noVirt, word: T.strip.cant, text: T.strip.virtWhy };
  return { missing: false, title: T.strip.notReady, text: wrong.flatMap((x) => [x.reason, x.advice]).filter(Boolean).join('\n') };
}
