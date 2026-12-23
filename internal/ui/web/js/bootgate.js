// The one boot gate of an instance, by its engine: whether 开机 may be sent, and where a blocked one leads.
// CheckResult.ready is a root summary. Use CheckResult.engine_checks to avoid blocking one engine on the other's
// components or allowing a boot on an unready engine. This is a module of its
// own because the card, the list row, the retry after a failed boot and the viewer all use it (cards.js imports
// viewer.js, so the viewer cannot import cards.js).
//
// It reads the state and the texts only. What a blocked boot opens (a panel, a dialog, a toast) is wired in by
// app.js through setBootGateOpeners, so importing this module never pulls panels.js or diagnostics.js into a
// module graph (scripts/test_create_cancel.mjs loads cards.js with those modules as small stand-ins).

import { T } from './copy.js';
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

// An existing Classic instance needs its own image even though the generic fetch now downloads Android 17.
// The Android 14 image is no longer offered for download.
function classicImageGone(gate) {
  const missing = gate.missing || [];
  return previewEngines() && gate.kind === 'classic' && missing.includes('system-image') && !missing.includes('emulator');
}

// bootGateHint is the hover text of a blocked 开机.
export function bootGateHint(gate) {
  if (!gate) return '';
  const missing = gate.missing || [];
  if (missing.length && S.list?.manual_sdk_advice) return S.list.manual_sdk_advice;
  if (classicImageGone(gate)) return T.gate.image;
  if (gate.kind === 'next' && missing.includes('emulator')) return T.gate.engine;
  return bootGateFetch(gate) ? T.gate.get : T.gate.any;
}

// bootGateFetch: what is missing can be downloaded here, so the button may say 下载组件.
export function bootGateFetch(gate) {
  const missing = gate.missing || [];
  return missing.length > 0 && !S.list?.manual_sdk_advice && !classicImageGone(gate) && !missing.includes('emulator');
}

// openBootGate is where a blocked boot leads, by engine: the classic 组件 page (its reasons are the check's),
// the new engine's API 37 download, or the package advice when the engine itself is missing (it comes with
// the package, not a download). true = it was handled; no start is sent.
export function openBootGate(inst) {
  const gate = bootGate(inst);
  if (!gate) return false;
  const missing = gate.missing || [];
  if (missing.length && S.list?.manual_sdk_advice) {
    openers.toast?.({ tone: 'err', title: T.gate.engineT, text: S.list.manual_sdk_advice });
  } else if (classicImageGone(gate) || gate.kind !== 'next' || !missing.length) openers.openComponents?.();
  else if (missing.includes('emulator')) openers.toast?.({ tone: 'err', title: T.gate.engineT, text: T.gate.engineX });
  else openers.openComponentFetch?.({ engine: 'next' });
  return true;
}
