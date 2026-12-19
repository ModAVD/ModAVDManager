package win

import (
	"os"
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
	for _, hwnd := range []uintptr{f.Tool, f.Main} {
		if ok, _, err := procSetPropW.Call(hwnd, uintptr(unsafe.Pointer(keymapWindowEpochProperty)), 3); ok == 0 {
			t.Fatal(err)
		}
		if EmulatorWindowKeymapEpoch(f.PID, 3) != (hwnd == f.Main) || EmulatorWindowKeymapEpoch(f.PID, 2) ||
			EmulatorWindowKeymapProtocol(f.PID) != (hwnd == f.Tool) {
			t.Fatal("guest epoch must match on the same main window")
		}
	}
}

func TestKeymapProtocolUsesMarkedWindowRegardlessOfInstanceTitle(t *testing.T) {
	const main = "Qt653QWindowIcon"
	for _, title := range []string{"Display 1", "My Extended Controls"} {
		t.Run(title, func(t *testing.T) {
			pid := uint32(os.Getpid())
			w := testWindows(t, []testWindow{
				{class: main, title: title},
				{class: main, title: title, owned: true},
				{class: "Qt653QWindowToolSaveBits", title: "Emulator"},
				{class: "Qt653QWindowPopupDropShadowSaveBits", title: title},
			})
			for _, hwnd := range w[1:] {
				if ok, _, err := procSetPropW.Call(hwnd, uintptr(unsafe.Pointer(keymapWindowProtocolProperty)), 1); ok == 0 {
					t.Fatal(err)
				}
			}
			if EmulatorWindowKeymapProtocol(pid) {
				t.Fatal("accepted a marked dialog, tool or popup")
			}
			if ok, _, err := procSetPropW.Call(w[0], uintptr(unsafe.Pointer(keymapWindowProtocolProperty)), 1); ok == 0 {
				t.Fatal(err)
			}
			if !EmulatorWindowKeymapProtocol(pid) {
				t.Fatalf("protocol not found on marked main window %q", title)
			}
		})
	}
}
