// The required components of a check, as the page shows them. The back end
// names the rows: the new engine's (new instances are Android 17 only) and,
// while a classic instance exists, that instance's Android 14 image under the
// id classic-system-image. Nothing here decides anything itself.

// requiredComponents(check): the rows of 必需组件.
export function requiredComponents(check) {
  return ((check && check.components) || []).filter((x) => !x.optional);
}
