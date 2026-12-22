//go:build !windows

package ksu

func unityHostLoopback(int, uint32) bool { return false }
