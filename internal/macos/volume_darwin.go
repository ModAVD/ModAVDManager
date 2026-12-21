package macos

import (
	"os"

	"golang.org/x/sys/unix"
)

func VolumeFileSystem(path string) (string, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return "", err
	}
	return unix.ByteSliceToString(st.Fstypename[:]), nil
}

func localAPFS(st *unix.Statfs_t) bool {
	return st.Flags&unix.MNT_LOCAL != 0 && unix.ByteSliceToString(st.Fstypename[:]) == "apfs"
}

func RequireLocalAPFS(path string) error {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return err
	}
	if !localAPFS(&st) {
		return &os.PathError{Op: "local APFS", Path: path, Err: unix.ENOTSUP}
	}
	return nil
}

// SyncFile flushes the open file to stable storage before a namespace change.
func SyncFile(f *os.File) error {
	_, err := unix.FcntlInt(f.Fd(), unix.F_FULLFSYNC, 0)
	return err
}
