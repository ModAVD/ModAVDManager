//go:build darwin && arm64 && cgo

package emu

import (
	"modavd/internal/host"
	"modavd/internal/macos"
	"modavd/internal/posix"
)

func holdGameWindow() (string, func()) {
	gate, err := posix.HoldGameWindow()
	if err != nil {
		return "", func() {}
	}
	return gate.Path(), gate.Release
}

func activateGameWindow(q host.Process) bool { return macos.ActivateGameWindow(q) }
