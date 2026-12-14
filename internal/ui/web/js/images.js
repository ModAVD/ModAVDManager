// The system image is the one required component with a choice (ModAVD/ModAVD#576): where the new engine is usable,
// Android 14 (the classic engine's image) or Android 17 (the new engine's) meets it. Everything here reads a check result
// (GET /api/check) and nothing else: the root's own facts, whichever entry put an image on the disk.
//
// check.components is the classic list (Android 14 is what its system-image row says); check.engine_checks has each
// engine's own gate, and the new engine's entry lists system-image in `missing` while Android 17 is not installed and
// emulator while the engine is not in the package. A root without the new engine has no choice and the page is
// what it was.

import { t } from './i18n.js';

export const IMAGE_CLASSIC_SIZE = t('约 1.5 GB');
export const IMAGE_NEXT_SIZE = t('约 2 GB');
// the name of the Android 17 image, in the format of the Android 14 one (the server names that one)
export const IMAGE_NEXT_NAME = t('系统镜像 Android 17 Google APIs x86_64（新引擎预览）');
// the required row while neither is installed: one name, and which two it is
export const IMAGE_CHOICE_NAME = t('系统镜像');
export const IMAGE_CHOICE_NOTE = t('Android 14 约 1.5 GB，或 Android 17（新引擎预览）约 2 GB');

// imageChoice(check): null when only Android 14 can meet the image item (no new engine in the package, or an older
// back end); else which of the two are installed.
export function imageChoice(check) {
  const gates = check && check.engine_checks;
  if (!Array.isArray(gates)) return null;
  const next = gates.find((x) => x.kind === 'next');
  if (!next || (next.missing || []).includes('emulator')) return null;
  const row = (check.components || []).find((x) => x.id === 'system-image');
  if (!row) return null;
  return { classic: !!row.installed, next: !(next.missing || []).includes('system-image'), row };
}

// requiredComponents(check): the rows of 必需组件. Android 14 installed, or no choice: the check's own rows. Else the
// system-image row is the one image that is there (Android 17, installed), or one row for the choice while neither is.
export function requiredComponents(check) {
  const rows = (check && check.components || []).filter((x) => !x.optional);
  const c = imageChoice(check);
  if (!c || c.classic) return rows;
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
  if (!c || (!c.classic && !c.next)) return [];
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
  return c.next ? 'next' : 'choice';
}

// The engine the create form starts on: the new engine when Android 17 is the only image on the disk, else classic.
export function defaultCreateEngine(check) {
  const c = imageChoice(check);
  return c && !c.classic && c.next ? 'next' : 'classic';
}
