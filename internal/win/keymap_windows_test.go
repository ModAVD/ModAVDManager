package win

import (
	"testing"
	"unsafe"
)

func TestEmulatorKeymapProtocolOnMainWindow(t *testing.T) {
	f := startFakeEmulator(t)
	set := func(hwnd, value uintptr) {
		t.Helper()
		if ok, _, err := procSetPropW.Call(hwnd, uintptr(unsafe.Pointer(keymapWindowProtocolProperty)), value); ok == 0 {
			t.Fatal(err)
		}
	}
	if EmulatorWindowKeymapProtocol(f.PID) {
		t.Fatal("legacy window reported protocol 1")
	}
	set(f.Tool, 1)
	set(f.Helper, 1)
	set(f.Main, 2)
	if EmulatorWindowKeymapProtocol(f.PID) {
		t.Fatal("accepted a helper, toolbar, or unknown protocol")
	}
	set(f.Main, 1)
	if !EmulatorWindowKeymapProtocol(f.PID) {
		t.Fatal("main window's protocol was not found")
	}
}
