package macos

import (
	"os"

	"golang.org/x/sys/unix"
)

// SameAPFS checks both open descriptors because an instance can sit on a
// different volume from its workspace.
func SameAPFS(src, dir *os.File) (bool, error) {
	var a, b unix.Statfs_t
	if err := unix.Fstatfs(int(src.Fd()), &a); err != nil {
		return false, err
	}
	if err := unix.Fstatfs(int(dir.Fd()), &b); err != nil {
		return false, err
	}
	return a.Fsid == b.Fsid && localAPFS(&a) && localAPFS(&b), nil
}

func CloneFileAt(src, dir int, name string) error {
	return unix.Fclonefileat(src, dir, name, 0)
}
