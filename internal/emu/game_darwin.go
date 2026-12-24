//go:build darwin && arm64 && cgo

package emu

func GameSessionsSupported() bool { return configuredNextDisplay() != nil }
