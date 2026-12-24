//go:build linux && amd64

package window

import (
	"strconv"

	"modavd/internal/adb"
	"modavd/internal/host"
)

// Preview advertises under XDG_RUNTIME_DIR/avd/running. The AOSP window
// uses ANDROID_EMULATOR_DISCOVERY_DIR. Prefer the original launch
// environment when the manager adopts QEMU from another desktop session.
func bindWindowEngine(env []string, q host.Process, console int) []string {
	return append(env, "ANDROID_EMULATOR_DISCOVERY_DIR="+adb.WindowDiscoveryRoot(q),
		"MODAVD_WINDOW_CONSOLE="+strconv.Itoa(console))
}
