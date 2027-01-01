//go:build windows || (darwin && arm64 && cgo)

package sharedisk

import (
	"modavd/internal/emu/disk"
	"modavd/internal/host"
)

func checkVolume(path string) error { return disk.RequireSharedFS(path) }

func replace(from, to string) error { return host.ReplaceFileDurable(from, to) }
