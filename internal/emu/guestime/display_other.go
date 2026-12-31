//go:build !darwin || !arm64 || !cgo

package guestime

func RunDisplayRelay() int { return 1 }
