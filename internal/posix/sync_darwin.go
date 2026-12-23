package posix

import (
	"os"

	"golang.org/x/sys/unix"
)

// SyncFile flushes the file to stable storage before a namespace change.
func SyncFile(f *os.File) error {
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var flushErr error
	if err := conn.Control(func(fd uintptr) {
		for {
			_, flushErr = unix.FcntlInt(fd, unix.F_FULLFSYNC, 0)
			if flushErr != unix.EINTR {
				return
			}
		}
	}); err != nil {
		return err
	}
	return flushErr
}
