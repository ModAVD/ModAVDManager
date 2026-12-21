//go:build !windows

package clonetree

import "context"

// KeepsHoles: no sparse copy here (see CopySparse), so the clone plan counts a file's whole length:
// that is what the ordinary copy writes.
func KeepsHoles() bool { return false }

// CopySparse is Windows-only for now; elsewhere the ordinary copy is used, so the clone still works and its
// sparse files take their logical size until a platform-specific way is added. The plan counts that full length
// (KeepsHoles), so the space precheck matches what the copy writes.
func CopySparse(context.Context, string, string, int64, []byte, func(int64)) (bool, error) {
	return false, nil
}
