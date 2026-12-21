//go:build linux && amd64

package adb

import (
	"os"
	"path/filepath"
	"strconv"

	"modavd/internal/host"
)

func emulatorDiscoveryDir(getenv func(string) string) string {
	return filepath.Join(emulatorDiscoveryRoot(getenv), "avd", "running")
}

// WindowDiscoveryRoot gives the separate window the directory Preview
// launched with, even when another desktop session attaches the window.
func WindowDiscoveryRoot(q host.Process) string {
	if env, ok := processEnvironment(q); ok {
		return emulatorDiscoveryRoot(func(key string) string { return env[key] })
	}
	return emulatorDiscoveryRoot(os.Getenv)
}

func emulatorDiscoveryRoot(getenv func(string) string) string {
	if d := getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(d) {
		return d
	}
	if d := filepath.Join("/run/user", strconv.Itoa(os.Getuid())); isDir(d) {
		return d
	}
	return emulatorUserDir(getenv)
}
