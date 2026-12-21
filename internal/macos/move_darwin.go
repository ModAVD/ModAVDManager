package macos

import (
	"os"

	"golang.org/x/sys/unix"
)

// RenameNoReplaceAt publishes relative to the already checked directory.
func RenameNoReplaceAt(dir int, src, dst string) error {
	return unix.RenameatxNp(dir, src, dir, dst, unix.RENAME_EXCL)
}

// RenameNoReplace atomically moves a file or directory on the same volume,
// refusing any destination that already exists, including a symbolic link.
func RenameNoReplace(src, dst string) error {
	if err := RenameNoReplaceAt(unix.AT_FDCWD, src, dst); err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	return nil
}
