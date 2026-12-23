package macos

import (
	"os"

	"golang.org/x/sys/unix"
)

// RenameNoReplace atomically moves a file or directory on the same volume,
// refusing any destination that already exists, including a symbolic link.
func RenameNoReplace(src, dst string) error {
	if err := unix.RenameatxNp(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_EXCL); err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	return nil
}
