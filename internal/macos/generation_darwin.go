package macos

import (
	"context"
	"os"

	"golang.org/x/sys/unix"
	"modavd/internal/posix/generation"
)

// OpenGenerationStore requires local APFS before creating installation state.
func OpenGenerationStore(base string, verify func(context.Context, generation.Ref) error, trial func(context.Context, generation.Ref, string) error) (*generation.Store, error) {
	return generation.OpenStore(base, verify, trial, requireLocalAPFS)
}

func requireLocalAPFS(path string) error {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return err
	}
	if !localAPFS(&st) {
		return &os.PathError{Op: "local APFS", Path: path, Err: unix.ENOTSUP}
	}
	return nil
}
