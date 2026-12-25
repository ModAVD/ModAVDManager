//go:build !windows

package host

import "errors"

// GPUMemories is only available on Windows.
func GPUMemories() ([]GPUMemory, error) { return nil, errors.ErrUnsupported }
