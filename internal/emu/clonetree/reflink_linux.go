package clonetree

import (
	"os"

	"golang.org/x/sys/unix"
)

// FICLONE gives the destination its own writable inode. A filesystem
// without extent cloning may still support SEEK_DATA / SEEK_HOLE.
func reflink(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = unix.IoctlFileClone(int(dst.Fd()), int(src.Fd()))
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		if cleanupErr := os.Remove(to); cleanupErr != nil {
			return cleanupErr
		}
	}
	return err
}
