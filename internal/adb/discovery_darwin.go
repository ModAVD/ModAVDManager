//go:build darwin && cgo

package adb

import "path/filepath"

// EmulatorDiscoveryDir follows the pinned core's ConfigDirs.cpp: HOME's cache
// directory, or the emulator user directory when HOME is empty. TMPDIR and
// ANDROID_USER_HOME do not select the discovery directory on Darwin.
func emulatorDiscoveryDir(getenv func(string) string) string {
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, "Library", "Caches", "TemporaryItems", "avd", "running")
	}
	return filepath.Join(emulatorUserDir(getenv), "avd", "running")
}
