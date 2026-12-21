//go:build darwin || linux

package posix

import (
	"os"
	"syscall"
)

// AvailableBytesAt checks the mount referenced by the open descriptor.
// Control keeps the descriptor live even when another goroutine closes dir.
func AvailableBytesAt(dir *os.File) (uint64, error) {
	if dir == nil {
		return 0, os.ErrInvalid
	}
	conn, err := dir.SyscallConn()
	if err != nil {
		return 0, err
	}
	var st syscall.Statfs_t
	var statErr error
	if err = conn.Control(func(fd uintptr) {
		statErr = syscall.Fstatfs(int(fd), &st)
	}); err != nil {
		return 0, err
	}
	if statErr != nil {
		return 0, statErr
	}
	return availableBytes(uint64(st.Bavail), int64(st.Bsize))
}
