//go:build windows

package win

import (
	"runtime"
	"syscall"
	"unsafe"
)

var (
	desktopDWM    = syscall.NewLazyDLL("dwmapi.dll")
	getDWMWAttr   = desktopDWM.NewProc("DwmGetWindowAttribute")
	desktopOLE    = syscall.NewLazyDLL("ole32.dll")
	desktopInit   = desktopOLE.NewProc("CoInitializeEx")
	desktopUninit = desktopOLE.NewProc("CoUninitialize")
	desktopCreate = desktopOLE.NewProc("CoCreateInstance")

	desktopClass     = syscall.GUID{Data1: 0xaa509086, Data2: 0x5ca9, Data3: 0x4c25, Data4: [8]byte{0x8f, 0x95, 0x58, 0x9d, 0x3c, 0x07, 0xb4, 0x8a}}
	desktopInterface = syscall.GUID{Data1: 0xa5cd92ff, Data2: 0x29be, Data3: 0x454c, Data4: [8]byte{0x8d, 0x04, 0xd8, 0x28, 0x79, 0xfb, 0x3f, 0x1b}}
)

func windowCloaked(hwnd uintptr) bool {
	const dwmwaCloaked = 14
	var flags uint32
	hr, _, _ := getDWMWAttr.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags))
	return int32(hr) >= 0 && flags != 0
}

// WindowDesktop reads the virtual desktop registered for a top-level window.
// A zero ID means Windows could not identify a desktop for this window.
func WindowDesktop(hwnd uintptr) syscall.GUID {
	if hwnd == 0 {
		return syscall.GUID{}
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := desktopInit.Call(0, 2) // COINIT_APARTMENTTHREADED
	if int32(hr) >= 0 {
		defer desktopUninit.Call()
	} else if uint32(hr) != 0x80010106 { // RPC_E_CHANGED_MODE: this thread already has COM
		return syscall.GUID{}
	}

	type manager struct {
		vtable *struct{ query, addRef, release, isCurrent, getID, move uintptr }
	}
	var desktop *manager
	hr, _, _ = desktopCreate.Call(uintptr(unsafe.Pointer(&desktopClass)), 0, 1, // CLSCTX_INPROC_SERVER
		uintptr(unsafe.Pointer(&desktopInterface)), uintptr(unsafe.Pointer(&desktop)))
	if int32(hr) < 0 || desktop == nil {
		return syscall.GUID{}
	}
	p := uintptr(unsafe.Pointer(desktop))
	defer syscall.SyscallN(desktop.vtable.release, p)
	var id syscall.GUID
	hr, _, _ = syscall.SyscallN(desktop.vtable.getID, p, hwnd, uintptr(unsafe.Pointer(&id)))
	if int32(hr) >= 0 {
		return id
	}
	return syscall.GUID{}
}

// DesktopForeground returns the foreground window when it belongs to id.
func DesktopForeground(id syscall.GUID) uintptr {
	if id == (syscall.GUID{}) {
		return 0
	}
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd != 0 && !windowCloaked(hwnd) && WindowDesktop(hwnd) == id {
		return hwnd
	}
	return 0
}

func StillForeground(hwnd uintptr) bool {
	current, _, _ := procGetForegroundWindow.Call()
	return hwnd != 0 && hwnd == current && !windowCloaked(hwnd)
}
