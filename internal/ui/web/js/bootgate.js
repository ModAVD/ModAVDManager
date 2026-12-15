// The one boot gate of an instance, by its engine: whether 开机 may be sent, and where a blocked one leads.
// CheckResult's own items are the classic engine's, so one result for every instance would block a new-engine
// instance on the classic API 34 image; CheckResult.engine_checks has each engine's own. It is a module of its
// own because the card, the list row, the retry after a failed boot and the viewer all use it (cards.js imports
// viewer.js, so the viewer cannot import cards.js).
//
// It reads the state and the texts only. What a blocked boot opens (a panel, a dialog, a toast) is wired in by
// app.js through setBootGateOpeners, so importing this module never pulls panels.js or diagnostics.js into a
// module graph (scripts/test_create_cancel.mjs loads cards.js with those modules as small stand-ins).

import { t } from './i18n.js';
import { S, previewEngines, rootBlocked } from './store.js';

let openers = {};

// setBootGateOpeners wires where openBootGate leads: { openComponents, openComponentFetch, toast }.
export function setBootGateOpeners(o) {
  openers = o || {};
}

// bootGate: null when a boot may be sent, else this instance's entry of the check (kind, ready, missing).
// Without the per-engine part (an older back end, or no engine beyond classic) the one check result is the
// gate, exactly as before.
export function bootGate(inst) {
  const k = previewEngines() && inst.engine === 'next' ? 'next' : 'classic';
  const gates = S.check && S.check.engine_checks;
  const gate = Array.isArray(gates) ? gates.find((x) => x.kind === k) : null;
  if (gate) return gate.ready ? null : gate;
  return rootBlocked() ? { kind: 'classic', missing: [] } : null;
}

// A classic instance is blocked only by its Android 14 image while the root itself can boot (Android 17 is the image that is there,
// so the root's check passes): 组件 shows nothing to fix, so the way on is the Android 14 download.
function classicImageOnly(gate) {
  const missing = gate.missing || [];
  return gate.kind === 'classic' && missing.length === 1 && missing[0] === 'system-image' && !rootBlocked();
}

// bootGateHint is the hover text of a blocked 开机.
export function bootGateHint(gate) {
  if (!gate) return '';
  const missing = gate.missing || [];
  if (classicImageOnly(gate)) return t('经典实例要先下载 Android 14 系统镜像：点这里下载');
  if (gate.kind !== 'next' || !missing.length) return t('这个目录现在还不能开机，先在顶栏「组件」里处理');
  return missing.includes('emulator')
    ? t('新引擎不完整：请重新安装或更新 ModAVD 整包')
    : t('新引擎的组件不全：点这里下载');
}

// openBootGate is where a blocked boot leads, by engine: the classic 组件 page (its reasons are the check's),
// the new engine's API 37 download, or the package advice when the engine itself is missing (it comes with
// the package, not a download). true = it was handled; no start is sent.
export function openBootGate(inst) {
  const gate = bootGate(inst);
  if (!gate) return false;
  const missing = gate.missing || [];
  if (classicImageOnly(gate)) openers.openComponentFetch?.({ engine: 'classic' });
  else if (gate.kind !== 'next' || !missing.length) openers.openComponents?.();
  else if (missing.includes('emulator')) openers.toast?.({ tone: 'err', title: t('新引擎不完整'), text: t('新引擎不完整，或者不是这一版自带的：请重新安装或更新 ModAVD 整包，不能只下载组件。') });
  else openers.openComponentFetch?.({ engine: 'next' });
  return true;
}
