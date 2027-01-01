// What an engine may allow, by the capabilities the back end gave (InstanceInfo.engine_caps). Shared by the card and
// its menu (cards.js), the settings drawer and the create form (forms.js), so all of them make one judgment.

import { S } from './store.js';

const ENGINE_ALLOWS = {
  boot: (x) => x.boot,
  resume: (x) => x.resume,
  bridge: (x) => x.bridge,
  store: (x) => x.play_store,
  kernelsu: (x) => x.kernelsu,
  gles: (x) => x.gles32,
  appProxy: (x) => x.app_proxy,
  appKeepalive: (x) => x.app_keepalive,
  diagnostics: (x) => x.diagnostics,
  compact: (x) => x.disk && x.disk.compact,
  diskInfo: (x) => x.disk && x.disk.info,
  keymap: (x) => x.known !== false && (x.keymap_manage ?? x.keymap),
  clone: (x) => x.clone,
  change: (x) => x.known, // settings, proxy: anything that changes the instance
};

// The engine's capabilities of an instance, whenever the back end gives them (InstanceInfo.engine_caps): a new
// engine's instance, and a classic instance on a host with its own limits (Linux), even when no engine beyond classic
// is offered. null = no limits known (a classic instance on Windows): the page is then exactly what it was and every
// item stays as before.
export function engineCapsOf(inst) {
  return inst?.engine_caps || null;
}

// can is the one judgment for an action the engine may not support: an action it cannot do is never offered, and
// clicking it sends nothing.
export function can(inst, action) {
  const caps = engineCapsOf(inst);
  return !caps || !!(ENGINE_ALLOWS[action] && ENGINE_ALLOWS[action](caps));
}

// declares: a field of engine_caps that came later. A classic instance on Windows, a version this manager does not know and an
// older back end say nothing about it: then it is old, what the page went by before.
export function declares(inst, field, old = true) {
  const caps = engineCapsOf(inst);
  return (caps?.known ? caps[field] : null) ?? old;
}

// A disk can still be shared when its allocation is unavailable.
export const isSharedDisk = (space) => !!space?.shared_object || space?.shared_bytes > 0;

// The emulator's window of an instance that runs: whether it can be shown from here, and closed while the instance goes on.
// One that is not open yet also needs its program (Info.window_start).
export const canShowWindow = (inst) => declares(inst, 'window_show', !!S.list?.arrange_windows_supported) && (inst.window !== false || S.info?.window_start !== false);
export const canCloseWindow = (inst) => declares(inst, 'window_detach', !!S.list?.arrange_windows_supported);
