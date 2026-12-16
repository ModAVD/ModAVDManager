//go:build !windows

package keymap

import (
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
)

func systemKeymapSnapshot(*root.Root, int) keymapSnapshot { return keymapSnapshot{listErr: true} }

func findKeymapTarget(*root.Root, int, engine.Kind, keymapSnapshot) (host.Process, string) {
	return host.Process{}, "unknown"
}

func liveWindowSupportsProtocol(host.Process) bool { return false }
