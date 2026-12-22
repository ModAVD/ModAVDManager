//go:build windows

package ksu

import "modavd/internal/win"

func unityHostLoopback(port int, pid uint32) bool {
	return win.LoopbackListenerOnly(port, pid)
}
