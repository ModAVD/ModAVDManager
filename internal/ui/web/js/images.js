// The system image is the one required component with a choice (ModAVD/ModAVD#576): where the new engine is usable,
// Android 14 (the classic engine's image) or Android 17 (the new engine's) meets it. Everything here reads a check result
// (GET /api/check) and nothing else: the root's own facts, whichever entry put an image on the disk.
//
// Except on a declared Next-only package, check.components is the classic list. Where Android 14 is not installed
// and the new engine is usable on this root (the back end's own test: its files, its marker, its build), the back end says
// how the image item is met in check.system_image: `satisfied_by` is ["next"] (Android 17) or [] (neither). That field is
// the only thing that makes Android 17 count: the page never works it out from files that are there
// (engine_checks[next].missing lists files, and an engine whose marker does not match has all of them). Without the field
// there is no choice and the page is what it was. Where Android 14 is installed the field is absent, and engine_checks
// only says whether the Android 17 image is on the disk, for the optional list.

import { t } from './i18n.js';

export const IMAGE_CLASSIC_SIZE = t('约 1.5 GB');
export const IMAGE_NEXT_SIZE = t('约 2.2 GB');
// the name of the Android 17 image, in the format of the Android 14 one (the server names that one)
export const IMAGE_NEXT_NAME = t('系统镜像 Android 17 Google Play x86_64（新引擎预览）');
// the required row while neither is installed: one name, and which two it is
export const IMAGE_CHOICE_NAME = t('系统镜像');
export const IMAGE_CHOICE_NOTE = t('Android 14 约 1.5 GB，或 Android 17 Google Play（新引擎预览）约 2.2 GB');

// imageChoice(check): null when only Android 14 can meet the image item (no usable new engine, or an older back end);
// else which of the two meet the item: classic = Android 14 is installed, next = the back end says Android 17 meets it.
export function imageChoice(check) {
  const row = check && (check.components || []).find((x) => x.id === 'system-image');
  if (!row) return null;
  const si = check.system_image;
  if (si && !si.choice && si.images?.length === 1 && si.images[0].kind === 'next') {
    return { classic: false, next: row.installed, row, onlyNext: true };
  }
  if (si && si.choice && Array.isArray(si.satisfied_by)) {
    // Android 14 is not installed and the new engine is usable: the back end's answer
    return { classic: si.satisfied_by.includes('classic'), next: si.satisfied_by.includes('next'), row };
  }
  if (!row.installed) return null; // no usable new engine: Android 14 is the only image that counts
  // Android 14 is installed: the page's rows are the check's own. engine_checks tells whether Android 17 is on the disk
  // too, for the optional list only; the item is met either way.
  const gates = check.engine_checks;
  const next = Array.isArray(gates) && gates.find((x) => x.kind === 'next');
  if (!next || (next.missing || []).includes('emulator')) return null;
  return { classic: true, next: !(next.missing || []).includes('system-image'), row };
}

// requiredComponents(check): the rows of 必需组件. Android 14 installed, or no choice: the check's own rows. Else the
// system-image row is the one image that is there (Android 17, installed), or one row for the choice while neither is.
export function requiredComponents(check) {
  const rows = (check && check.components || []).filter((x) => !x.optional);
  const c = imageChoice(check);
  if (!c || c.classic || c.onlyNext) return rows;
  return rows.map((x) => {
    if (x.id !== 'system-image') return x;
    return c.next
      ? { ...x, name: IMAGE_NEXT_NAME, version: '', build: '', installed: true }
      : { ...x, name: IMAGE_CHOICE_NAME, version: '', build: '', note: IMAGE_CHOICE_NOTE, installed: false };
  });
}

// optionalImages(check): the other image, listed with 可选组件 once one is there: [{ kind, name, installed }].
// Neither installed: none (the required row is the choice).
export function optionalImages(check) {
  const c = imageChoice(check);
  if (!c || c.onlyNext || (!c.classic && !c.next)) return [];
  const classic = { kind: 'classic', name: c.row.name, installed: c.classic };
  const next = { kind: 'next', name: IMAGE_NEXT_NAME, installed: c.next };
  if (c.classic && c.next) return [next];
  return [c.classic ? next : classic];
}

// What 补全组件 asks for when the caller named no engine: 'choice' while neither image is installed (the dialog
// asks which), 'next' when only Android 17 is (its table: adb, and the image it already has), '' for the classic
// table, as before.
export function fetchMode(check) {
  const c = imageChoice(check);
  if (!c || c.classic) return '';
  return c.onlyNext || c.next ? 'next' : 'choice';
}

// The engine the create form starts on: the new engine when Android 17 is the only image on the disk, else classic.
export function defaultCreateEngine(check) {
  const c = imageChoice(check);
  return c && !c.classic && (c.onlyNext || c.next) ? 'next' : 'classic';
}
