//go:build !darwin

package sharedisk

import "os"

// The temporary second name is consumed by the same-volume atomic swap.
func stageSource(from, to string) error { return os.Link(from, to) }

func transferred(original, staged os.FileInfo) bool { return os.SameFile(original, staged) }

const linksSource = true
