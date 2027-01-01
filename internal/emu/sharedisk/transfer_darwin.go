package sharedisk

import (
	"os"

	"golang.org/x/sys/unix"
)

// APFS shares immutable extents without sharing an inode. This keeps both
// arguments of macos.ReplaceFileDurable independent, as the host requires.
func stageSource(from, to string) error { return unix.Clonefile(from, to, unix.CLONE_NOFOLLOW) }

func transferred(original, staged os.FileInfo) bool {
	return !os.SameFile(original, staged) && staged.Mode().IsRegular()
}

const linksSource = false
