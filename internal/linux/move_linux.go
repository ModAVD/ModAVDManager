//go:build linux && amd64

package linux

import (
	"os"

	"golang.org/x/sys/unix"
)

// RenameNoReplaceAt publishes relative to the directory already checked
// by the caller. Never emulate no-replace with a check followed by rename.
func RenameNoReplaceAt(dir int, src, dst string) error {
	return unix.Renameat2(dir, src, dir, dst, unix.RENAME_NOREPLACE)
}

func RenameNoReplace(src, dst string) error {
	if err := RenameNoReplaceAt(unix.AT_FDCWD, src, dst); err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	return nil
}
