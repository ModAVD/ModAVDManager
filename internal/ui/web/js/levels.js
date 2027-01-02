// The steps a setting can have, and the lists they make (pane-parts.js choice): for one instance, for several at once, and for
// one that is not made yet. An instance of the new engine says what it can have; the others have the ones here. No DOM.

import { T } from './copy.js';
import { engineCapsOf } from './enginecaps.js';
import { defaultOf, saved, DPI_OF } from './edits.js';

const MEM = [3072, 4096, 5120, 6144, 8192];
const CPU = [2, 4, 6];
const FPS = [15, 30, 60];
const DPI = [160, 240, 280, 320, 400, 480];

// One list for the size and the direction: 720 × 1280 is portrait. The API has them as resolution and orientation; a custom
// size has its direction in its shape.
const WIDTH = { 1080: 1920, 720: 1280 };
export const screenOf = (resolution, orientation) => (resolution ? resolution + (orientation === 'portrait' ? 't' : '') : '0');
export const screenParts = (value) => ({ resolution: parseInt(value, 10), orientation: value.endsWith('t') ? 'portrait' : 'landscape' });
const sized = (tall) => [...DPI_OF.keys()].map((n) => [n + (tall ? 't' : ''), tall ? `${n} × ${WIDTH[n]}` : `${WIDTH[n]} × ${n}`]);
export const screens = (custom) => [{ label: T.set.land, options: sized(false) }, { label: T.set.port, options: sized(true) }, ...(custom ? [{ options: [['0', T.set.custom]] }] : [])];

const upTo = (from, to, step) => Array.from({ length: Math.floor((to - from) / step) + 1 }, (_, k) => from + k * step);
const isRange = (caps, name) => Number.isInteger(caps?.['min_' + name]) && Number.isInteger(caps['max_' + name]);

function choicesOf(inst, key) {
  const caps = engineCapsOf(inst);
  const next = inst.engine === 'next' && ['cpu', 'memory_mb', 'fps'].every((name) => isRange(caps, name));
  if (key === 'cpu') return next ? upTo(caps.min_cpu, caps.max_cpu, 1) : CPU;
  if (key === 'fps') return next && caps.fps_choices?.length ? caps.fps_choices : FPS;
  if (!next) return caps?.memory_choices?.length ? caps.memory_choices : MEM;
  return [...new Set([...upTo(caps.min_memory_mb, caps.max_memory_mb, 512), caps.max_memory_mb])];
}

// whether the instance can be given this value
export function allows(inst, key, value) {
  if (key === 'dpi') return DPI.includes(value);
  return !['memory_mb', 'cpu', 'fps'].includes(key) || choicesOf(inst, key).includes(value);
}

const TEXT = {
  memory_mb: (n) => (n % 512 ? n + ' MB' : n / 1024 + ' GB'),
  cpu: T.unit.core,
  fps: T.unit.fps,
};

// the groups of a list: the steps all of these instances have, and what is shown (null when they differ); of one alone also
// what it has, while another one is chosen. The usual one is marked.
export function groupsOf(insts, key, now) {
  const common = insts.map((inst) => choicesOf(inst, key)).reduce((a, b) => a.filter((n) => b.includes(n)));
  const values = [...new Set([...common, insts.length === 1 ? saved(insts[0], key) : null, now])].filter((n) => n != null).sort((a, b) => a - b);
  const option = (n) => [n, TEXT[key](n), insts.every((inst) => n === defaultOf(inst, key)) ? T.unit.def : ''];
  const part = (text, of) => ({ label: text, options: values.filter(of).map(option) });
  if (key === 'memory_mb' && insts.every((inst) => inst.engine === 'next')) return [part(T.unit.memLow, (n) => n < 4096), part(T.unit.memStd, (n) => n >= 4096)].filter((g) => g.options.length);
  if (key === 'fps' && values.length > 6) return [part(T.unit.std, (n) => n <= 60), part(T.unit.high, (n) => n > 60)];
  return [{ options: values.map(option) }];
}

export const densities = (now, inst = null) => [{ options: [...new Set([...DPI, inst && saved(inst, 'dpi'), now])].filter((n) => n != null).sort((a, b) => a - b).map((n) => [n, String(n)]) }];
