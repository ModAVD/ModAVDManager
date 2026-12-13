//go:build !windows

package emu

import "context"

// sparseCopyFile is Windows-only for now; elsewhere the ordinary copy is used, so the clone still works and its
// sparse files may take their logical size until a platform-specific way is added.
func sparseCopyFile(context.Context, string, string, int64, []byte, func(int64)) (bool, error) {
	return false, nil
}
