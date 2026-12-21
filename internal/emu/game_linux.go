//go:build linux && amd64

package emu

import "modavd/internal/host"

// Next starts or attaches its independent Fishtank window. QEMU is headless.
func holdGameWindow() (string, func())     { return "", func() {} }
func activateGameWindow(host.Process) bool { return true }
