package adb

import (
	"os"
	"path/filepath"

	"modavd/internal/host"
	"modavd/internal/root"
)

// QemuInstanceOwnership also distinguishes a confirmed other instance from a
// process whose runtime file and lock do not yet prove anything. A changed
// SDK or port plan alone cannot prove that a running instance belongs elsewhere.
func QemuInstanceOwnership(r *root.Root, p host.Process, i int) (ours, other bool) {
	if r == nil || p.PID == 0 || p.Created == 0 {
		return false, false
	}
	dir := runningAvdDir(EmulatorDiscoveryDir(), p)
	if dir == "" {
		return QemuBelongsTo(r, p, i), false
	}
	expected := instanceDir(r, i)
	if samePath(dir, expected) {
		return true, false
	}
	if !filepath.IsAbs(dir) {
		return false, false
	}
	actual, err := openDirectoryInfo(dir)
	if err != nil || !actual.IsDir() {
		return false, false
	}
	target, err := openDirectoryInfo(expected)
	if err != nil || !target.IsDir() {
		return false, false
	}
	// A PID reused while reading its discovery entry belongs to neither
	// result from this snapshot. ImagePath rechecks the open process handle.
	if _, err := p.ImagePath(); err != nil {
		return false, false
	}
	if os.SameFile(actual, target) {
		return true, false
	}
	return false, true
}

// Obtain file IDs through open handles. os.SameFile on os.Stat results
// can return false when a later attempt to open one of the paths fails.
func openDirectoryInfo(path string) (os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}
