//go:build linux && amd64

package host

import (
	"os"

	"modavd/internal/linux"
)

func FileInUse(path string) (bool, bool) { return linux.ReadOpenFiles().InUse(path) }

// InUseCheck reads the open files once, for a caller with many paths to ask about.
func InUseCheck() func(string) (bool, bool) { return linux.ReadOpenFiles().InUse }

func UnlinkRetained(path string, expected os.FileInfo, directory bool) error {
	return linux.UnlinkRetained(path, expected, directory)
}
