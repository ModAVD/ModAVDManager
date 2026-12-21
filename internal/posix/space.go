//go:build !windows

package posix

import (
	"math"
	"os"
	"syscall"
)

// AvailableBytesAt checks the mount referenced by the open descriptor.
func AvailableBytesAt(dir *os.File) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Fstatfs(int(dir.Fd()), &st); err != nil {
		return 0, err
	}
	return availableBytes(uint64(st.Bavail), uint64(st.Bsize))
}

// Statfs and Fstatfs both report blocks available to the caller.
func availableBytes(blocks, size uint64) (uint64, error) {
	if size == 0 {
		return 0, syscall.EINVAL
	}
	if blocks > math.MaxUint64/size {
		return 0, syscall.EOVERFLOW
	}
	return blocks * size, nil
}
