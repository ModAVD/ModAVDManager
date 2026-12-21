//go:build !windows

package instancearchive

import (
	"os"
	"syscall"
)

func rawInput(path string) string { return path }

func makeSparse(*os.File) error        { return nil }
func publishNew(src, dst string) error { return os.Link(src, dst) }

// Reserve the new name before a POSIX rename can replace it. The Windows production path has
// a single no-replace move; this counterpart is also used by the isolated cross-platform tests.
func publishDirectory(src, dst string) error {
	if e := os.Mkdir(dst, 0700); e != nil {
		return e
	}
	if e := syscall.Rename(src, dst); e != nil {
		os.Remove(dst)
		return e
	}
	return nil
}
func LocalArchiveDir(string) bool { return true }

func rawAllocation(*os.File, int64) ([]byteRange, bool, error) { return nil, false, nil }
