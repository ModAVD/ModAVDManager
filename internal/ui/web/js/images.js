import { T } from './copy.js';

// The required components of a check, as the page shows them. The back end
// names the rows: the new engine's (new instances are Android 17 only) and,
// while a classic instance exists, that instance's Android 14 image under the
// id classic-system-image. Nothing here decides anything itself.

// requiredComponents(check): the rows of 必需组件.
export function requiredComponents(check) {
  return ((check && check.components) || []).filter((x) => !x.optional);
}

export const partName = (x) => T.comp.part[x.id] || x.name || x.id;

// hasNextEngine(list): this host runs the new engine (GET /api/instances lists it in engines). Only there is the
// Android 14 image no longer downloaded and creating Android 14 instances retired; every other host keeps its
// classic components, store download included.
export function hasNextEngine(list) {
  return Array.isArray(list?.engines) && list.engines.some((e) => e.kind === 'next');
}
