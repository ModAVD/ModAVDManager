package appicons

import (
	"syscall"
	"testing"
	"unsafe"
)

// Windows itself loads the file, at the sizes the desktop shows.
func TestWindowsLoadsTheICO(t *testing.T) {
	r := testRoot(t)
	instance(t, r, 0, "2026-01-01T00:00:00")
	data := testPNG(t, IconEdge, 200)
	save(t, r, 0, App{Package: "com.example.a", Icon: data})
	path, err := ICO(r, hashOf(data))
	if err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	user32 := syscall.NewLazyDLL("user32.dll")
	load, destroy := user32.NewProc("LoadImageW"), user32.NewProc("DestroyIcon")
	for _, edge := range []uintptr{16, 32, 48, 256} {
		const imageIcon, fromFile = 1, 0x10
		h, _, why := load.Call(0, uintptr(unsafe.Pointer(name)), imageIcon, edge, edge, fromFile)
		if h == 0 {
			t.Fatalf("LoadImageW at %d: %v", edge, why)
		}
		destroy.Call(h)
	}
}
