package root

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
)

// PackageVersion is a ModAVD package version: 0.<minor>.<patch> (the first number is the stage, 0 while in beta).
// Through 0.40 the minor number was the emulator build (Pkg.BuildId mas-N); later versions are numbered on their own
// and the package says its emulator build in modavd-manifest.json's "build". Beta is K of the preview X.Y.Z-beta.K,
// which comes before the release X.Y.Z; 0 is a release. Only the package has previews: engine builds, components and
// min_updater are always X.Y.Z.
type PackageVersion struct{ Major, Minor, Patch, Beta int }

var (
	packageVersionRe = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:-beta\.([1-9][0-9]*))?$`)
	legacyTagRe      = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+-mas([0-9]+)$`)
)

// ParseVersion reads a ModAVD version: "v0.32.1" / "0.33.0" / "v0.62.0-beta.1"; the legacy tag "v37.2.10-mas32" is
// 0.32.0. ok=false for anything else.
func ParseVersion(text string) (PackageVersion, bool) {
	text = PyStrip(text)
	if m := legacyTagRe.FindStringSubmatch(text); m != nil {
		n, err := strconv.Atoi(m[1])
		return PackageVersion{Minor: n}, err == nil
	}
	m := packageVersionRe.FindStringSubmatch(text)
	if m == nil {
		return PackageVersion{}, false
	}
	var n [4]int
	for i, s := range m[1:] {
		if s == "" {
			continue // a release
		}
		var err error
		if n[i], err = strconv.Atoi(s); err != nil {
			return PackageVersion{}, false
		}
	}
	return PackageVersion{n[0], n[1], n[2], n[3]}, true
}

// IsLegacyTag is whether text is a tag of the old form v37.2.10-masN.
func IsLegacyTag(text string) bool { return legacyTagRe.MatchString(PyStrip(text)) }

// String is the version's identity, vX.Y.Z or vX.Y.Z-beta.K: the updater's state.json, MirrorChyan's current_version.
func (v PackageVersion) String() string { return "v" + v.Display() }

// Display is X.Y.Z or X.Y.Z-beta.K, for people and in file names.
func (v PackageVersion) Display() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Beta > 0 {
		s += fmt.Sprintf("-beta.%d", v.Beta)
	}
	return s
}

// Preview is whether v is a preview of a release.
func (v PackageVersion) Preview() bool { return v.Beta > 0 }

// Release is the release v is a preview of, v itself for a release. It is what a preview counts as wherever only
// X.Y.Z is known: the engine it carries, and the min_updater it satisfies.
func (v PackageVersion) Release() PackageVersion {
	v.Beta = 0
	return v
}

// Less orders versions by number, the previews of a release before it.
func (v PackageVersion) Less(o PackageVersion) bool {
	if c := cmp.Or(cmp.Compare(v.Major, o.Major), cmp.Compare(v.Minor, o.Minor), cmp.Compare(v.Patch, o.Patch)); c != 0 {
		return c < 0
	}
	return v.Beta != o.Beta && v.Beta != 0 && (o.Beta == 0 || v.Beta < o.Beta)
}

// engineBuild is the newest engine build a package of version v can carry.
func (v PackageVersion) engineBuild() EmuBuild {
	return EmuBuild{Major: v.Major, Minor: v.Minor, Patch: v.Patch}
}
