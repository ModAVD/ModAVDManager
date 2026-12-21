//go:build darwin && arm64 && cgo

package baseline

import "modavd/internal/macos"

const Clone Method = "apfs_clone"

func nativeDiskOps() diskOps {
	return diskOps{volumes: macos.SameAPFS, clone: macos.CloneFileAt, cloneMethod: Clone, free: diskFree, copy: copyRaw}
}

func renameNoReplace(src, dst string) error            { return macos.RenameNoReplace(src, dst) }
func renameNoReplaceAt(dir int, src, dst string) error { return macos.RenameNoReplaceAt(dir, src, dst) }
