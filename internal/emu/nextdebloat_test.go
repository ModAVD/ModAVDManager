package emu

import (
	"fmt"
	"slices"
	"testing"
)

// Tests of the debloat step's platform-free pieces: the manifest, the package-list parsing, the readiness rule
// and the verification's missing list. The commands themselves go through the real entry in the windows-tagged
// tests (afterboot_next_test.go).

// TestNextDebloatManifest: nextDebloatPackages is the classic debloatPackages plus the two Google apps only the
// new engine's manifest carries (Gemini, Personal Safety); the classic list is unchanged.
func TestNextDebloatManifest(t *testing.T) {
	if !slices.Equal(nextDebloatPackages[:len(debloatPackages)], debloatPackages) {
		t.Errorf("nextDebloatPackages does not start with the classic list: %q", nextDebloatPackages)
	}
	for _, pkg := range []string{"com.google.android.apps.bard", "com.google.android.apps.safetyhub"} {
		if !slices.Contains(nextDebloatPackages, pkg) {
			t.Errorf("nextDebloatPackages lacks %s: %q", pkg, nextDebloatPackages)
		}
		if slices.Contains(debloatPackages, pkg) {
			t.Errorf("the classic debloatPackages gained %s: %q", pkg, debloatPackages)
		}
	}
}

// TestNextDebloatPackageSet: the "package:<name>" lines of `pm list packages` output, trimmed; anything else
// (other output, blank lines) is not a package.
func TestNextDebloatPackageSet(t *testing.T) {
	out := "package:com.android.settings\r\n  package:com.google.android.youtube  \r\nnot a package\r\n\r\npackage:com.example.x"
	set := nextDebloatPackageSet(out)
	if len(set) != 3 || !set["com.android.settings"] || !set["com.google.android.youtube"] || !set["com.example.x"] {
		t.Errorf("nextDebloatPackageSet = %v", set)
	}
	if set := nextDebloatPackageSet(""); len(set) != 0 {
		t.Errorf("empty output: %v", set)
	}
}

// fillerSet is a package list of n packages, Settings among them when withSettings.
func fillerSet(n int, withSettings bool) map[string]bool {
	set := map[string]bool{}
	if withSettings {
		set[settingsPackage] = true
	}
	for k := len(set); k < n; k++ {
		set[fmt.Sprintf("com.modavd.filler%03d", k)] = true
	}
	return set
}

// TestNextDebloatListReady: the readiness rule of waitNextDebloatList — enough packages for the list to be the
// whole image's, Settings in it, and the previous read's set the same (two reads in a row).
func TestNextDebloatListReady(t *testing.T) {
	full := fillerSet(nextDebloatListMinLines+1, true)
	grown := fillerSet(nextDebloatListMinLines+2, true)
	noSettings := fillerSet(nextDebloatListMinLines+1, false)
	short := fillerSet(nextDebloatListMinLines-1, true)
	sameSizeDifferent := fillerSet(nextDebloatListMinLines+1, true)
	sameSizeDifferent["com.example.replace"] = true
	delete(sameSizeDifferent, "com.modavd.filler001")
	for _, tc := range []struct {
		name      string
		set, prev map[string]bool
		want      bool
	}{
		{"the first complete read is not the second yet", full, nil, false},
		{"two identical complete reads", full, full, true},
		{"too few packages", short, short, false},
		{"Settings missing", noSettings, noSettings, false},
		{"the list grew", grown, full, false},
		{"the list shrank", full, grown, false},
		{"same size, different packages", sameSizeDifferent, full, false},
		{"nothing read yet is not ready", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nextDebloatListReady(tc.set, tc.prev); got != tc.want {
				t.Errorf("nextDebloatListReady = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestNextDebloatMissing: the verification's missing list keeps the targets' order and leaves the disabled ones
// out.
func TestNextDebloatMissing(t *testing.T) {
	targets := []string{"b", "a", "c"}
	if got := nextDebloatMissing(targets, map[string]bool{"a": true}); !slices.Equal(got, []string{"b", "c"}) {
		t.Errorf("nextDebloatMissing = %q, want [b c]", got)
	}
	if got := nextDebloatMissing(targets, map[string]bool{"a": true, "b": true, "c": true}); len(got) != 0 {
		t.Errorf("nothing missing: %q", got)
	}
}
