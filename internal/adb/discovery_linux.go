//go:build linux && amd64

package adb

import (
	"os"
	"path/filepath"
	"strconv"
)

func emulatorDiscoveryDir(getenv func(string) string) string {
	if d := getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(d) {
		return filepath.Join(d, "avd", "running")
	}
	if d := filepath.Join("/run/user", strconv.Itoa(os.Getuid())); isDir(d) {
		return filepath.Join(d, "avd", "running")
	}
	return filepath.Join(emulatorUserDir(getenv), "avd", "running")
}
