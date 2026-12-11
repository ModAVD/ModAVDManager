package win

import "syscall"

var keymapWindowProtocolProperty, _ = syscall.UTF16PtrFromString("ModAVD.Keymap.Protocol")

// EmulatorWindowKeymapProtocol checks the protocol published on the live
// main window. A file left by another launch cannot set this property.
func EmulatorWindowKeymapProtocol(pid uint32) bool {
	windows, err := emulatorWindows(pid)
	if err != nil {
		return false
	}
	for _, hwnd := range windows {
		if IsEmulatorToolbar(hwnd) {
			continue
		}
		value := windowProperty(hwnd, keymapWindowProtocolProperty)
		if value == 1 && WindowProcessID(hwnd) == pid {
			return true
		}
	}
	return false
}
