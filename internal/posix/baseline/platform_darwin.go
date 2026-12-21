package baseline

import (
	"modavd/internal/macos"
	"modavd/internal/posix"
	"os"
)

func syncFile(f *os.File) error { return macos.SyncFile(f) }

const Clone Method = "apfs_clone"

func nativeDiskOps() diskOps {
	return diskOps{volumes: macos.SameAPFS, clone: macos.CloneFileAt, cloneMethod: Clone, free: posix.AvailableBytesAt, copy: copyRaw}
}

func renameNoReplace(src, dst string) error            { return macos.RenameNoReplace(src, dst) }
func renameNoReplaceAt(dir int, src, dst string) error { return macos.RenameNoReplaceAt(dir, src, dst) }
