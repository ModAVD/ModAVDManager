//go:build darwin && arm64 && cgo

package macos

import (
	"context"
	"errors"

	"modavd/internal/posix/generation"
)

// OpenGenerationStore binds the shared state machine to the macOS
// installation policy. The file format cannot override this check.
func OpenGenerationStore(base string, verify func(context.Context, generation.Ref) error, trial func(context.Context, generation.Ref, string) error) (*generation.Store, error) {
	return generation.OpenStore(base, verify, trial, requireGenerationVolume)
}

func requireGenerationVolume(path string) error {
	volume, err := VolumeFileSystem(path)
	if err != nil {
		return err
	}
	if volume != "apfs" {
		return errors.New("local APFS installation required")
	}
	return nil
}
