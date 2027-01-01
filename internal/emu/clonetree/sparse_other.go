//go:build !windows && !darwin && !linux

package clonetree

import (
	"context"
	"modavd/internal/host"
)

// KeepsHoles: no sparse copy here (see CopySparse), so the clone plan counts a file's whole length:
// that is what the ordinary copy writes.
func KeepsHoles() bool { return false }

// CopySparse falls back to the ordinary full-length copy on other hosts.
func CopySparse(context.Context, string, string, int64, []byte, func(int64)) (bool, error) {
	return false, nil
}

func occupied(path string) (uint64, error) { return host.AllocatedFileBytes(path) }
