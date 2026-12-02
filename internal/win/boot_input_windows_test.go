//go:build windows

package win

import (
	"testing"
	"unsafe"
)

func TestBootCoverWaitsForGuestInputBeforeExposingTitleBar(t *testing.T) {
	f := startFakeEmulator(t)
	set := func(hwnd uintptr, key *uint16, value uintptr) {
		t.Helper()
		if ok, _, err := procSetPropW.Call(hwnd, uintptr(unsafe.Pointer(key)), value); ok == 0 {
			t.Fatal(err)
		}
		t.Cleanup(func() { procRemovePropW.Call(hwnd, uintptr(unsafe.Pointer(key))) })
	}
	set(f.Main, bootContentTop, 33)
	h := startOverlay(t, OverlayOptions{})
	sync := func() (rect Rect, cover uintptr, accepted, toolbarCovered bool) {
		h.on(func(o *Overlay) {
			o.Sync(specsFor(f))
			cover = o.CoverOf(f.Main)
			rect = GeometryOf(cover).Frame
			accepted = o.GuestInputBlocked(f.Main)
			toolbarCovered = GeometryOf(o.CoverOf(f.Tool)).Visible
		})
		return
	}
	client := GeometryOf(f.Main).Client
	rect, cover, accepted, sidebar := sync()
	if rect != client || accepted || !sidebar || windowProperty(cover, bootCoverTarget) != f.Main {
		t.Fatalf("before QEMU acknowledges: rect=%v accepted=%v toolbar covered=%v", rect, accepted, sidebar)
	}
	set(f.Main, bootCoverAccepted, cover)
	SetWindowEnabled(f.Tool, false)
	rect, _, accepted, sidebar = sync()
	client.Top += 32
	if !accepted || sidebar || rect != client {
		t.Fatalf("after QEMU acknowledges: rect=%v want=%v accepted=%v toolbar covered=%v", rect, client, accepted, sidebar)
	}
	SetWindowEnabled(f.Tool, true)
	if _, _, _, sidebar := sync(); !sidebar {
		t.Fatal("toolbar took input again without a cover")
	}
	h.on(func(o *Overlay) { o.SetPassThrough(true) })
	rect, _, accepted, _ = sync()
	if accepted || rect != client || windowProperty(cover, bootCoverTarget) != 0 {
		t.Fatalf("during fade: rect=%v accepted=%v", rect, accepted)
	}
}
