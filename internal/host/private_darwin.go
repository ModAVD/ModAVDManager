package host

import (
	"os"

	"modavd/internal/posix"
)

func syncPrivateFile(f *os.File) error { return posix.SyncFile(f) }
