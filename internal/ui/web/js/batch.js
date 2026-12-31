// 批量设置: what is to be changed on all the instances that are picked (multi.js). Only what the user has touched is here, and
// only where an instance has it differently is anything sent; the others stay as they are. The page is pane-batch.js. No DOM.

import { T } from './copy.js';
import { S, instance, update } from './store.js';
import { can, engineCapsOf } from './enginecaps.js';
import { hasSettings } from './cardlook.js';
import { bootGate } from './bootgate.js';
import { saved, patch, DPI_OF, changesDPI } from './edits.js';
import { allows } from './levels.js';
import { fmtMem, label } from './format.js';
import { askOnLine } from './notices.js';
import { toast } from './ui.js';
import * as A from './actions.js';

export const picks = { on: false, numbers: new Set() }; // multi.js writes it
export const pickedNow = () => (S.list?.instances || []).filter((x) => picks.numbers.has(x.index));
// the ones that can be changed at all: not one that is being made, nor one of an unknown version
export const settable = () => pickedNow().filter((x) => hasSettings(x) && can(x, 'change'));

// the settings, in the order they are said in
const KEYS = ['memory_mb', 'cpu', 'fps', 'resolution', 'dpi', 'orientation', 'sound', 'app_keepalive', 'smart_memory_optimization'];
const onOff = (on) => (on ? T.val.on : T.val.off);
const SAY = {
  memory_mb: (v) => T.batch.mem(fmtMem(v, '')), cpu: T.batch.cpu, fps: T.batch.fps, resolution: T.batch.res, dpi: T.batch.dpi, orientation: (v) => (v === 'portrait' ? T.set.port : T.set.land),
  sound: (v) => T.batch.is(T.set.snd, { always: T.set.sndOn, window: T.set.sndWin, off: T.set.sndOff }[v]),
  app_keepalive: (v) => T.batch.is(T.set.keep, onOff(v)), smart_memory_optimization: (v) => T.batch.is(T.set.smart, onOff(v)),
};

let values = {};
let saving = false;
export const isSavingAll = () => saving;

// whether the instance has the setting (as on its own page, pane-settings.js)
export function fits(inst, key) {
  if (key === 'app_keepalive') return can(inst, 'appKeepalive');
  return key !== 'smart_memory_optimization' || (inst.engine === 'next' && engineCapsOf(inst)?.smart_memory_optimization === true);
}

// what it will have. Another resolution comes with its usual density, unless one was chosen
function wanted(inst, key) {
  if (key in values) return values[key];
  if (key === 'dpi' && 'resolution' in values && values.resolution !== saved(inst, 'resolution')) return DPI_OF.get(values.resolution);
  return saved(inst, key);
}
function differs(inst, key) {
  if (!fits(inst, key)) return false;
  if (key === 'dpi' && 'dpi' in values) return changesDPI(inst, values.dpi);
  return wanted(inst, key) !== saved(inst, key);
}

// the value all of them will have; undefined when they differ
export function common(list, key) {
  const all = list.filter((x) => fits(x, key)).map((x) => wanted(x, key));
  return all.length && all.every((v) => v === all[0]) ? all[0] : undefined;
}
export const changedKeys = (list = settable()) => KEYS.filter((key) => list.some((x) => differs(x, key)));
export const isTouched = (key) => key in values;
// Chosen while others were picked, and one that is picked now cannot have it: it has to be chosen again, and nothing is saved
// before that. The value is kept, so without that instance it counts again.
const suits = (inst, key) => allows(inst, key, wanted(inst, key));
export const lostKeys = (list = settable()) => KEYS.filter((key) => key in values && list.some((x) => differs(x, key) && !suits(x, key)));

// What none of them is changed by is not kept: one picked later would be changed to it.
const prune = (key) => { if (key in values && !settable().some((x) => differs(x, key))) delete values[key]; };

export function setAll(key, value) {
  if (saving) return;
  values = { ...values, [key]: value };
  if (key === 'resolution') delete values.dpi;
  // a density chosen with another resolution stays, else the usual one of that resolution would come
  if (!(key === 'dpi' && 'resolution' in values)) prune(key);
  update();
}
export function undo(key) {
  if (saving) return;
  delete values[key];
  if (key === 'resolution') prune('dpi');
  update();
}
export function forgetAll() {
  if (saving) return;
  values = {};
  update();
}

function patchOf(inst) {
  const body = Object.fromEntries(KEYS.filter((key) => differs(inst, key) && suits(inst, key)).map((key) => [key, wanted(inst, key)]));
  if ('resolution' in body) body.dpi = wanted(inst, 'dpi'); // always together
  return body;
}
const affected = (list) => list.map((inst) => [inst, patchOf(inst)]).filter(([, body]) => Object.keys(body).length);

// what is going to be done, in words: {text, later}
export function plan(list = settable()) {
  const todo = affected(list);
  const said = changedKeys(list).map((key) => {
    const what = [...new Set(todo.filter(([, body]) => key in body).map(([, body]) => body[key]))];
    return what.length === 1 ? SAY[key](what[0]) : '';
  }).filter(Boolean);
  // 智能优化内存 does not wait for the next start (pane-settings.js)
  const on = todo.filter(([inst, body]) => inst.running && Object.keys(body).some((key) => key !== 'smart_memory_optimization')).length;
  return { text: todo.length ? T.batch.sum(todo.length, ...said) : '', later: on ? T.batch.later(on) : '' };
}

// saveAll: each has its own request, and one that is refused does not keep the others from it. What was not saved is still a
// change: 保存 tries it again. Answers whether everything is.
export async function saveAll() {
  const todo = affected(settable());
  if (saving || lostKeys().length) return false;
  if (!todo.length) return true;
  saving = true;
  update();
  const results = await Promise.all(todo.map(async ([inst, body]) => {
    try { return { inst, r: await patch(inst.index, body) }; } catch (error) { return { inst, error }; }
  }));
  saving = false;
  const bad = results.filter((x) => x.error);
  const good = results.filter((x) => x.r);
  const later = good.filter((x) => x.r.applies_next_boot).map((x) => x.inst.index);
  const names = bad.map((x) => label(x.inst));
  if (!bad.length) values = {};
  update();
  const done = good.length ? (later.length ? T.batch.doneOn(good.length, later.length) : T.batch.done(good.length)) : '';
  const again = later.filter(canRestart);
  const lines = [...bad.map((x, k) => T.multi.why(names[k], [x.error.message, x.error.advice].filter(Boolean).join(' '))), ...good.flatMap((x) => (x.r.warnings || []).map((w) => T.multi.why(label(x.inst), w)))];
  const acts = again.length ? [{ text: T.batch.again, run: () => askRestart(again) }] : [];
  if (bad.length) toast({ slot: 'batch', tone: 'err', title: T.batch.failed(names), text: [...lines, done].filter(Boolean).join('\n'), acts });
  else toast({ slot: 'batch', title: done, text: lines.join('\n'), acts, ms: acts.length ? 9000 : 0 });
  return !bad.length;
}

// ---- 立即重启: a normal shutdown and a start, in the way it was running. One that could not be started again is not shut down.
function canRestart(i) {
  const inst = instance(i);
  return !!inst?.running && can(inst, 'boot') && !bootGate(inst) && !(inst.bridge_recovery && !inst.bridge_retry);
}

function askRestart(list) {
  const left = () => list.filter(canRestart);
  if (!left().length) return;
  askOnLine({ title: T.batch.ask(left().length), word: T.batch.askSave, text: T.batch.askTime, yes: T.batch.yes, valid: () => left().length > 0, run: () => { for (const i of left()) void restart(i); } });
}

async function restart(i) {
  const inst = instance(i);
  const bare = inst.window === false;
  const job = await A.stopForRestart(i);
  if (job === null) toast({ tone: 'warn', title: T.batch.restartUnknown(label(inst)), text: T.batch.restartByHand });
  else if (job?.state === 'done') await A.start(i, bare ? { headless: true } : {});
}
