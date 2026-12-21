package baseline

import (
	"modavd/internal/linux"
	"modavd/internal/posix"
)

// Use a fresh sparse disk and require atomic no-replace publication.
// No assumption about reflink support on the destination filesystem.
func nativeDiskOps() diskOps { return diskOps{free: posix.AvailableBytesAt, copy: copyRaw} }

func renameNoReplace(src, dst string) error            { return linux.RenameNoReplace(src, dst) }
func renameNoReplaceAt(dir int, src, dst string) error { return linux.RenameNoReplaceAt(dir, src, dst) }
