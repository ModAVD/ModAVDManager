// The changes to the settings of the instances that are not saved yet. Each instance has its own; they stay while the panel
// shows something else or is closed, until they are saved, discarded, or the instance is gone. Another language reloads the page:
// they come along (carry.js). Closing the window drops them. No DOM.
//
// A setting has the name it has in PATCH /api/instances/{i}. A change is one only while it differs from what the instance
// has: set back, or set elsewhere to the same (the title bar of the emulator turns the screen, the command line), it is none
// any more, and none again when that changes later.

import { api } from './api.js';
import { carry } from './carry.js';
import { S, update } from './store.js';
import { engineCapsOf } from './enginecaps.js';

// the density an instance gets with a resolution
export const DPI_OF = new Map([[1080, 280], [720, 240]]);
export const SOUNDS = ['always', 'window', 'off']; // when boots get a sound card; window leaves it out of the ones without a window
export function validDimensions(width, height) {
  const edge = (s) => /^\d+$/.test(s) && Number(s) >= 160 && Number(s) <= 4096 && Number(s) % 2 === 0;
  return edge(width) && edge(height);
}
export const customDPI = (width, height) => Math.min(Number(width), Number(height)) <= 720 ? 240 : 280;
export const displayBad = (inst) => valueOf(inst, 'resolution') === 0 && !validDimensions(valueOf(inst, 'width'), valueOf(inst, 'height'));

const DEFAULTS = { memory_mb: 6144, cpu: 6, fps: 60 };

export const defaultOf = (inst, key) => engineCapsOf(inst)?.['default_' + key] || DEFAULTS[key];

// what the instance has now
export function saved(inst, key) {
  const cfg = inst.config || {};
  switch (key) {
    case 'memory_mb': case 'cpu': return cfg[key] || defaultOf(inst, key);
    case 'fps': return cfg.fps_invalid === true ? null : cfg.fps || defaultOf(inst, key); // null: another one has to be chosen
    case 'resolution': return cfg.resolution ?? 1080;
    // upright for a portrait one, also where the canvas behind it is wide
    case 'width': return String((cfg.orientation === 'portrait' ? Math.min : Math.max)(cfg.width, cfg.height) || 1600);
    case 'height': return String((cfg.orientation === 'portrait' ? Math.max : Math.min)(cfg.width, cfg.height) || 900);
    case 'dpi': return cfg.dpi_setting || cfg.dpi || DPI_OF.get(cfg.resolution ?? 1080);
    case 'orientation': return cfg.orientation || 'landscape';
    case 'sound': return SOUNDS.includes(cfg.sound) ? cfg.sound : 'off';
    case 'next_translator': case 'graphics_backend': return cfg[key];
    // where InstallerX has failed or was turned off in KernelSU, Android's own is back: choosing InstallerX is a change
    // again, and another try
    case 'next_installer': return cfg.next_installer === 'installerx' && !inst.installer?.failed && inst.installer?.reason !== 'module_disabled' ? 'installerx' : 'stock';
    case 'host_gpu': return cfg.host_gpu || 'auto';
    case 'frame_generation': case 'super_resolution': return cfg[key] || 'off';
    case 'frame_multiplier': return cfg.frame_multiplier || 2;
    case 'device_profile': return cfg.device_profile || 'default';
    case 'soc_manufacturer': case 'soc_model': case 'gl_vendor': case 'gl_renderer': return cfg[key] || '';
    case 'data_limit': return cfg.data_disk_mode === 'manual' ? cfg.data_partition_gb || 16 : 'auto'; // auto, or GB
    default: return cfg[key] === true; // the switches
  }
}

const kept = carry('edits', () => ({ all: [...all], drafts: [...drafts] }));
const all = new Map(kept?.all); // index -> {setting: value}
const saving = new Set();
const own = (i) => all.get(i) || {};

export function valueOf(inst, key) {
  const mine = own(inst.index);
  if (key === 'dpi' && valueOf(inst, 'resolution') === 0) { // 0: it follows the size
    return (mine.dpi ?? inst.config?.dpi_setting) || customDPI(valueOf(inst, 'width'), valueOf(inst, 'height'));
  }
  return mine[key] ?? saved(inst, key);
}

// A DPI explicitly picked for a custom canvas is fixed. The saved setting is 0
// for automatic, even when the preview happens to show the same number.
export function changesDPI(inst, dpi, resolution = saved(inst, 'resolution')) {
  return dpi !== (resolution === 0 ? inst.config?.dpi_setting ?? 0 : saved(inst, 'dpi'));
}

function differs(inst, key) {
  const value = own(inst.index)[key];
  return key === 'dpi' ? changesDPI(inst, value, valueOf(inst, 'resolution')) : value !== saved(inst, key);
}
export const changed = (inst) => Object.keys(own(inst.index)).filter((key) => differs(inst, key));
export const isSaving = (i) => saving.has(i);

// The limit of the storage can only grow; a new one that has not come true yet may still be taken back to the real size.
const MOST = 512; // GB
export function leastLimit(inst) {
  const real = inst.data_growth?.actual_bytes;
  return Math.max(16, real > 0 ? Math.ceil(real / 2 ** 30) : inst.config?.data_partition_gb || 16);
}
// The limit of an Android 17 instance changes only while it is off: the server refuses the whole request else. What was
// chosen before it started stays a change, and the rest is saved without it.
export const limitWaits = (inst) => inst.engine === 'next' && (!!inst.running || inst.status === 'starting' || inst.busy === 'starting');
export function limitBad(inst) {
  const n = valueOf(inst, 'data_limit');
  return !limitWaits(inst) && n !== 'auto' && n !== saved(inst, 'data_limit') && !(Number.isInteger(n) && n >= leastLimit(inst) && n <= MOST);
}

export function change(inst, key, value) {
  const mine = { ...own(inst.index), [key]: value };
  // another resolution comes with its usual density; back at the first one, so is the density, unless it was chosen
  if (key === 'resolution') {
    const usual = DPI_OF.get(valueOf(inst, 'resolution'));
    if (value !== 0) {
      delete mine.width;
      delete mine.height;
    } else delete mine.orientation; // the shape of the size says it from here on
    if (value !== 0 && value !== saved(inst, 'resolution')) mine.dpi = DPI_OF.get(value);
    else if (mine.dpi === usual || mine.dpi === 0) delete mine.dpi;
    // an instance made here has its preset's usual density written out: with a custom size that one follows the size
    const fixed = inst.config?.dpi_setting;
    if (value === 0 && mine.dpi == null && fixed && fixed === DPI_OF.get(saved(inst, 'resolution'))) mine.dpi = 0;
  }
  all.set(inst.index, mine);
  prune(inst);
  update();
}

// Keep edits while saving: the old value may be what the user wants back.
function prune(inst) {
  if (saving.has(inst.index)) return;
  const mine = own(inst.index);
  for (const key of Object.keys(mine)) if (!differs(inst, key)) delete mine[key];
}

export function discard(i) {
  all.delete(i);
  update();
}

// At every news about the instances. What is left of ones that are gone goes: a new one may get the number
export function keepOnly(indexes) {
  for (const x of [all, drafts]) for (const i of x.keys()) if (!indexes.includes(i)) x.delete(i);
  for (const inst of S.list?.instances || []) if (all.has(inst.index)) prune(inst);
}

// A page that saves with a request of its own keeps its changes here, as {what: value}, for the same reasons.
const drafts = new Map(kept?.drafts); // index -> {page: its changes}
export const draftOf = (i, page) => drafts.get(i)?.[page] || {};
export function keepDraft(i, page, changes) {
  drafts.set(i, { ...drafts.get(i), [page]: changes });
  update();
}

// patch: change settings at once. The answer's instance is on the page before the next event brings it.
export async function patch(i, body) {
  const r = await api.patch(`/api/instances/${i}`, body);
  const k = S.list?.instances.findIndex((x) => x.index === i) ?? -1;
  if (k >= 0 && r.instance) S.list.instances[k] = r.instance;
  update();
  return r;
}

export function patchOf(inst) {
  const body = Object.fromEntries(changed(inst).filter((key) => key !== 'data_limit' || !limitWaits(inst)).map((key) => [key, valueOf(inst, key)]));
  if (valueOf(inst, 'resolution') === 0 && ('resolution' in body || 'width' in body || 'height' in body)) {
    delete body.resolution;
    body.width = Number(valueOf(inst, 'width'));
    body.height = Number(valueOf(inst, 'height'));
    if ('dpi' in body) body.dpi = own(inst.index).dpi;
  } else if ('resolution' in body) body.dpi = valueOf(inst, 'dpi');
  if ('data_limit' in body) {
    Object.assign(body, body.data_limit === 'auto' ? { data_disk_auto: true } : { data_partition_gb: body.data_limit });
    delete body.data_limit;
  }
  return body;
}

export async function save(inst) {
  const i = inst.index;
  if (displayBad(inst)) return null;
  const submitted = own(i);
  const sent = patchOf(inst);
  if (saving.has(i) || !Object.keys(sent).length) return null;
  saving.add(i);
  update();
  try {
    const r = await patch(i, sent);
    const applied = (key) => key in sent || (key === 'resolution' && 'width' in sent);
    // what was changed meanwhile stays a change
    all.set(i, Object.fromEntries(Object.entries(own(i)).filter(([key, value]) => !applied(key) || submitted[key] !== value)));
    return r;
  } finally {
    saving.delete(i);
    update();
  }
}
