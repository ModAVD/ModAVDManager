// The instance that is being filled in: what has been chosen for it, whether it can be made now, and making it. Its card is
// draft-card.js, the page with everything pane-create.js. There is one at a time; it is kept until it is made or canceled,
// also while 多选 is on (then it is not shown) and when another language reloads the page (carry.js). No DOM.
//
// Language and time zone are no choice here: the server takes both from Windows (ModAVD/ModAVD#372).

import { T } from './copy.js';
import { api } from './api.js';
import { carry } from './carry.js';
import { S, hostCan, instance, update } from './store.js';
import { bootGate, bootGateFetch, bootGateHint } from './bootgate.js';
import { defaultOf, DPI_OF, validDimensions, customDPI } from './edits.js';
import { defaultName, fmtMem } from './format.js';
import { whyTask } from './receipts.js';
import { runCheck } from './panels.js';
import * as A from './actions.js';

const INDEXES = [0, 1, 2, 3, 4, 6, 7, 8, 9];
export const GB_MIN = 16;
const GB_MAX = 512;

// not what is being made: that has a task. Why it could not be made was said in the language before
let d = carry('draft', () => (d && !d.busy ? { ...d, wrong: null, missing: null } : null));
let away = false; // 多选 is on

export const draft = () => (away ? null : d);
export function hideDraft(on) { away = on; }

// There is one engine to make an instance with: the new one, and on a host that cannot run it the old one.
const next = () => S.list?.engines?.find((e) => e.kind === 'next') || null;
// what it will be, for whoever asks what an instance can have
export const likeInstance = () => (next() ? { engine: 'next', engine_caps: next() } : {});
export const fixedDisk = () => !!next() && !next().disk?.grow; // its storage has a size from the start and keeps it
export const canChooseStorage = () => !!next()?.storage_dir;
export const canEncrypt = () => !!next()?.data_encryption_option;

export function startDraft() {
  if (!S.list || d) return;
  const like = likeInstance();
  const usual = (key) => defaultOf(like, key);
  d = { name: '', storage: '', count: 1, memory_mb: usual('memory_mb'), cpu: usual('cpu'), fps: usual('fps'), resolution: 1080, width: '1600', height: '900', dpi: DPI_OF.get(1080), orientation: 'landscape',
    disk: 'auto', gb: '64', encrypt: false, wrong: null, missing: null, busy: '', made: null };
  update();
}

// canDrop: the request is out, and what it makes has its own 取消
export const canDrop = () => !!d && (!d.busy || d.busy === 'check');
export function dropDraft() {
  if (!canDrop()) return;
  d = null;
  update();
}

export function setDraft(key, value) {
  if (!d || d.busy) return;
  d[key] = value;
  if (key === 'resolution') d.manualDPI = false;
  if (key === 'dpi') d.manualDPI = true;
  if (key === 'resolution' || (['width', 'height'].includes(key) && !d.manualDPI)) {
    d.dpi = DPI_OF.get(d.resolution) ?? customDPI(d.width, d.height);
  }
  d.wrong = null; // that was said about another choice
  update();
}

// ---- how many, and which number it gets: the server takes the first free one after the highest, a gap only when none is left
// there (avd.FreeIndex); 5 is not used
export const room = () => INDEXES.filter((i) => !instance(i));
export const countOf = () => Math.max(1, Math.min(d.count, room().length));
export function autoName() {
  const free = room();
  const highest = Math.max(-1, ...(S.list?.instances || []).map((x) => x.index));
  return defaultName(free.find((i) => i > highest) ?? free[0] ?? 0);
}

const sized = () => fixedDisk() || d.disk === 'manual';
export const badDisplay = () => d.resolution === 0 && !validDimensions(d.width, d.height);
export const badSize = () => sized() && !(/^\d+$/.test(d.gb.trim()) && Number(d.gb) >= GB_MIN && Number(d.gb) <= GB_MAX);

// what the card says about it. plain: nothing but the memory and the processor differs from the usual
export function summary() {
  const n = countOf();
  const more = [d.resolution === 0 ? d.width + ' × ' + d.height : d.resolution !== 1080 && d.resolution + 'p', d.resolution !== 0 && d.orientation === 'portrait' && T.set.port, sized() && !badSize() && T.draft.limit(Number(d.gb)), d.encrypt && T.draft.enc, n > 1 && T.unit.sets(n)].filter(Boolean);
  if (fixedDisk() && d.gb === '64' && more.length === 1) more.length = 0; // every one has a limit there
  return { plain: !more.length && d.fps === defaultOf(likeInstance(), 'fps'), text: [T.card.cfg(d.cpu, fmtMem(d.memory_mb, ''), d.fps), ...more].join(' · ') };
}

// ---- What keeps any instance from being made now: {kind, title, text}, or null. kind: full (nothing to do here), fetch (the
// download is what helps), help (组件 says what does). The judgment is that of 开机 (bootgate.js).
export function obstacle() {
  if (!room().length) return { kind: 'full', title: T.top.full, text: T.create.full };
  const gate = bootGate({ ...likeInstance(), path: d?.storage?.trim() });
  const off = (id) => (S.check?.items || []).find((x) => x.id === id && x.ok === false);
  const noVirt = !!(off('acceleration') || off('acceleration-next'));
  if (gate && bootGateFetch(gate)) return fetchFirst(gate.missing, noVirt);
  // the root was asked again after 新建, and the check has not come to it yet
  if (d?.missing && d.missing.check === S.check) return fetchFirst(d.missing.ids, noVirt);
  if (!gate) return null;
  if (gate.missing?.length) return { kind: 'help', title: T.create.cant, text: bootGateHint(gate) };
  if (noVirt && hostCan('windows_features')) return { kind: 'help', title: T.strip.noVirt, text: T.create.virt };
  const wrong = (S.check?.items || []).filter((x) => x.blocking && x.ok === false);
  return { kind: 'help', title: T.create.cant, text: wrong.flatMap((x) => [x.reason, x.advice]).filter(Boolean).join('\n') || bootGateHint(gate) };
}
const fetchFirst = (ids, noVirt) => ({ kind: 'fetch', title: T.strip.comp,
  text: [ids.length === 1 && ids[0] === 'system-image' ? T.create.image : T.strip.compWhy, noVirt && T.strip.compVirt].filter(Boolean).join('\n') });

// What the root's own report says about the new engine (GET /api/components?engine=next): the engine itself comes with ModAVD,
// the rest can be downloaded. null when everything is there.
function verdict(report) {
  const comps = report?.components || [];
  const emulator = comps.find((c) => c.id === 'emulator');
  const missing = comps.filter((c) => !c.optional && !c.installed).map((c) => c.id);
  if (S.list?.manual_sdk_advice && (!emulator || missing.length)) return { wrong: { title: T.strip.comp, text: S.list.manual_sdk_advice } };
  if (!emulator?.installed || comps.some((c) => c.id === 'kernelsu-next' && !c.installed)) return { wrong: { title: T.gate.engineT, text: T.gate.engineX } };
  return missing.length ? { missing } : null;
}

// make: ask for it. The components are looked at right before, whatever the last check said; nothing can be changed meanwhile.
// Answers false when it could not be: why is in draft().wrong or in obstacle(), and everything chosen is still there.
export async function make() {
  if (!d || d.busy || badSize() || badDisplay() || obstacle()) return false;
  const mine = d;
  const engine = next() ? 'next' : 'classic';
  Object.assign(mine, { busy: 'check', wrong: null, missing: null, count: countOf() });
  update();
  try {
    if (engine === 'next') {
      const no = verdict(await api.get('/api/components?engine=next'));
      if (d !== mine) return true; // canceled meanwhile
      if (no) {
        mine.wrong = no.wrong || null;
        if (no.missing) {
          mine.missing = { ids: no.missing, check: S.check };
          void runCheck(true); // the status line and the cards did not know either
        }
        return false;
      }
    }
    mine.busy = 'send';
    const name = mine.name.trim();
    const res = await api.post('/api/instances', {
      memory_mb: mine.memory_mb, cpu: mine.cpu, fps: mine.fps, engine, title: name || undefined,
      dpi: mine.resolution === 0 && !mine.manualDPI ? undefined : mine.dpi,
      ...(mine.resolution === 0 ? { width: Number(mine.width), height: Number(mine.height) } : { resolution: mine.resolution }),
      orientation: mine.resolution !== 0 && mine.orientation === 'portrait' ? 'portrait' : undefined,
      data_partition_gb: sized() ? Number(mine.gb) : undefined, // no size: it grows by itself
      storage_dir: canChooseStorage() ? mine.storage?.trim() || undefined : undefined,
      count: mine.count > 1 ? mine.count : undefined,
      data_encryption: mine.encrypt && canEncrypt() ? 'encrypted' : undefined,
    });
    // several: a task each, one after the other; the status line can cancel all of them by the batch
    const jobs = res.jobs || [res];
    for (const job of jobs) {
      const seen = S.jobs.get(job.id);
      if (seen && seen.state !== 'running') A.notifyJob(seen); // its end was heard of before this answer came
      else S.watch.add(job.id);
      if (!res.batch_id) A.onJob(job);
    }
    if (res.batch_id) A.onCreateBatch(res);
    mine.made = { id: jobs[0].id, index: jobs[0].index };
    return true;
  } catch (e) {
    if (d !== mine) return true;
    mine.wrong = { title: T.strip.noInst, text: [e.message, e.advice].filter(Boolean).join('\n') };
    return false;
  } finally {
    mine.busy = mine.made ? 'made' : '';
    update();
  }
}

// tendDraft: after every change. The draft goes when the instance it has become is there. Where nothing came of it, what was
// chosen is not lost: answers true when it has just come back with the reason.
export function tendDraft() {
  if (!d?.made) return false;
  const job = S.jobs.get(d.made.id);
  if (!instance(d.made.index)) {
    if (job?.state === 'running') return false;
    if (job?.state === 'failed' && d.count === 1) {
      Object.assign(d, { busy: '', made: null, wrong: { title: T.strip.noInst, text: whyTask(job).text } });
      return true;
    }
  }
  d = null;
  return false;
}
