//go:build !darwin || !arm64 || !cgo

package engine

func displayAvailable() bool { return false }
