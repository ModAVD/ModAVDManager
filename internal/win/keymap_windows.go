package win

import "syscall"

var keymapWindowProtocolProperty, _ = syscall.UTF16PtrFromString("ModAVD.Keymap.Protocol")
var keymapWindowEpochProperty, _ = syscall.UTF16PtrFromString("ModAVD.Keymap.GuestEpoch")

// EmulatorWindowKeymapProtocol checks the protocol published on the live
// main window. A file left by another launch cannot set this property.
func EmulatorWindowKeymapProtocol(pid uint32) bool {
	return EmulatorWindowKeymapEpoch(pid, 0)
}

// A zero epoch requires a legacy window. Removing the epoch from a paired
// receipt must not bypass the paired window and guest checks.
func EmulatorWindowKeymapEpoch(pid, epoch uint32) bool {
	// The instance may be named "Display 1" or "Extended Controls". Qt sets
	// the protocol property on the main HWND regardless of its title.
	windows, err := matchingProcessWindows(pid, func(hwnd uintptr, class string, owned bool) bool {
		return qtMainWindow(class, owned) && windowProperty(hwnd, keymapWindowProtocolProperty) == 1 &&
			windowProperty(hwnd, keymapWindowEpochProperty) == uintptr(epoch) && WindowProcessID(hwnd) == pid
	})
	return err == nil && len(windows) > 0
}
