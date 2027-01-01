//go:build !darwin && !linux

package clonetree

// Windows keeps allocated ranges with CopySparse.
func cloneExtents(string, string, int64) (bool, error) { return false, nil }
