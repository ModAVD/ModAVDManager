//go:build !windows && (!darwin || !cgo) && (!linux || !amd64)

package adb

import (
	"os"
	"path/filepath"
	"time"

	"modavd/internal/host"
	"modavd/internal/root"
)

const OwnershipSupported = false

// QemuBelongsTo is unavailable until the non-Windows process and file-lock
// implementation is provided; callers conservatively reject the process.
func QemuBelongsTo(*root.Root, host.Process, int) bool { return false }

// The new engine is Windows-only in this version (engine.For): there is nothing to
// claim here, and the conservative answer is "not ours".
func QemuBelongsToNext(*root.Root, host.Process, int) bool { return false }

func NextRuntimeOf(*root.Root, host.Process, int) (RuntimeFile, bool) { return RuntimeFile{}, false }

// RunLockHeldBy is unavailable with this host's process and file-lock layer: an unconfirmed lock never permits
// anything.
func RunLockHeldBy(string, uint32, time.Time) bool { return false }

func EmulatorDiscoveryDir() string {
	if d := os.Getenv("ANDROID_EMULATOR_HOME"); d != "" {
		return filepath.Join(d, "avd", "running")
	}
	return filepath.Join(os.TempDir(), "avd", "running")
}
