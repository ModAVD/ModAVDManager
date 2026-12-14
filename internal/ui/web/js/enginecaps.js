// What an engine may allow, by the capabilities the back end gave (InstanceInfo.engine_caps). Shared by the card and
// its menu (cards.js), the settings drawer and the create form (forms.js), so all of them make one judgment.
import { previewEngines } from './store.js';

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
  keymap: (x) => x.keymap,
  clone: (x) => x.clone,
  change: (x) => x.known, // settings, proxy: anything that changes the instance
};

// The engine's capabilities of an instance, only when an engine beyond classic is offered: otherwise the page is
// exactly what it was and every item stays as before. null = no limits known (the classic engine).
export function engineCapsOf(inst) {
  return previewEngines() && inst && inst.engine_caps ? inst.engine_caps : null;
}

// can is the one judgment for an action the engine may not support: an action it cannot do is never offered, and
// clicking it sends nothing.
export function can(inst, action) {
  const caps = engineCapsOf(inst);
  return !caps || !!(ENGINE_ALLOWS[action] && ENGINE_ALLOWS[action](caps));
}
