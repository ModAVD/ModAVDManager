//go:build !windows

package keymap

import (
	"modavd/internal/host"
	"modavd/internal/root"
)

func keymapProcess(*root.Root, int) (host.Process, string) { return host.Process{}, "unknown" }
func liveWindowSupportsProtocol(host.Process) bool         { return false }
