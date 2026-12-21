package macos

import (
	"os"

	"golang.org/x/sys/unix"
)

// SameAPFS checks both open descriptors because an instance can sit on a
// different volume from its workspace.
func SameAPFS(src, dir *os.File) (bool, error) {
	a, err := fileSystem(src)
	if err != nil {
		return false, err
	}
	b, err := fileSystem(dir)
	if err != nil {
		return false, err
	}
	return a.Fsid == b.Fsid && localAPFS(&a) && localAPFS(&b), nil
}

func fileSystem(f *os.File) (unix.Statfs_t, error) {
	var st unix.Statfs_t
	conn, err := f.SyscallConn()
	if err != nil {
		return st, err
	}
	var statErr error
	if err := conn.Control(func(fd uintptr) {
		statErr = unix.Fstatfs(int(fd), &st)
	}); err != nil {
		return st, err
	}
	return st, statErr
}

func CloneFileAt(src, dir int, name string) error {
	return unix.Fclonefileat(src, dir, name, 0)
}
