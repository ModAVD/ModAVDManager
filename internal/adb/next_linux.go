//go:build linux && amd64

package adb

import (
	"modavd/internal/host"
	"modavd/internal/root"
)

func preparePlatformHome(*root.Root) error                          { return nil }
func matchesPlatformServer(*root.Root, int, map[string]string) bool { return true }

func macNextRuntime(*root.Root, host.Process, int, root.Platform) (RuntimeFile, bool) {
	return RuntimeFile{}, false
}
