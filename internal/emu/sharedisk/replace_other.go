//go:build !windows && (!darwin || !arm64 || !cgo)

package sharedisk

func checkVolume(string) error { return nil }

func replace(from, to string) error { return publish(from, to) }
