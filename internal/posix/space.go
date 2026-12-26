//go:build darwin || linux

package posix

import (
	"math"
	"syscall"
)

// Statfs and Fstatfs both report blocks available to the caller.
func availableBytes(blocks uint64, size int64) (uint64, error) {
	if size <= 0 {
		return 0, syscall.EINVAL
	}
	if blocks > math.MaxUint64/uint64(size) {
		return 0, syscall.EOVERFLOW
	}
	return blocks * uint64(size), nil
}
