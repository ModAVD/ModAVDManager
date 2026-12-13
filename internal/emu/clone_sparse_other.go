//go:build !windows

package emu

import "context"

// sparseCopyKeepsHoles: no sparse copy here (see sparseCopyFile), so the clone plan counts a file's whole length:
// that is what the ordinary copy writes.
func sparseCopyKeepsHoles() bool { return false }

// sparseCopyFile is Windows-only for now; elsewhere the ordinary copy is used, so the clone still works and its
// sparse files take their logical size until a platform-specific way is added. The plan counts that full length
// (sparseCopyKeepsHoles), so the space precheck matches what the copy writes.
func sparseCopyFile(context.Context, string, string, int64, []byte, func(int64)) (bool, error) {
	return false, nil
}
