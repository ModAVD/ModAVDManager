package main

import (
	"syscall"
	"unsafe"
)

func init() {
	// an access violation inside a DLL, as one in modavd_extras.dll would be: address 1 is never readable
	crashes["dll"] = func() {
		var to [8]byte
		move := syscall.NewLazyDLL("ntdll.dll").NewProc("RtlMoveMemory")
		move.Call(uintptr(unsafe.Pointer(&to[0])), 1, uintptr(len(to)))
	}
}
