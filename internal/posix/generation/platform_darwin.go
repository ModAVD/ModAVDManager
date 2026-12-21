package generation

import (
	"context"
	"os"

	"modavd/internal/macos"
)

// OpenMacOSStore enforces local APFS before the installation is created.
func OpenMacOSStore(base string, verify func(context.Context, Ref) error, trial func(context.Context, Ref, string) error) (*Store, error) {
	return OpenStore(base, verify, trial, macos.RequireLocalAPFS)
}

func syncFile(f *os.File) error { return macos.SyncFile(f) }
