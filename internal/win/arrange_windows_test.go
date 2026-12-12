//go:build windows

package win

import (
	"testing"
	"unsafe"
)

func TestTileWindowsFitsMixedOrientationsWithinWorkArea(t *testing.T) {
	area := Rect{-1920, 40, 0, 1080}
	windows := []arrangeWindow{
		{frame: Rect{0, 0, 1280, 720}, toolbar: 60},
		{frame: Rect{0, 0, 720, 1280}, toolbar: 60},
		{frame: Rect{0, 0, 1024, 768}},
	}
	tiles := tileWindows(area, windows)
	if len(tiles) != len(windows) {
		t.Fatalf("got %d tiles for %d windows", len(tiles), len(windows))
	}
	var reserved []Rect
	for i, tile := range tiles {
		bounds := tile
		bounds.Left -= int32(windows[i].toolbar)
		bounds.Right += int32(windows[i].toolbar)
		if bounds.Left < area.Left || bounds.Top < area.Top || bounds.Right > area.Right || bounds.Bottom > area.Bottom {
			t.Fatalf("tile and toolbar %v are outside %v", bounds, area)
		}
		frame := windows[i].frame
		delta := tile.Width()*frame.Height() - tile.Height()*frame.Width()
		if delta < -frame.Height() || delta > frame.Width() {
			t.Fatalf("tile %v changed aspect ratio of %v", tile, frame)
		}
		for _, other := range reserved {
			if max(bounds.Left, other.Left) < min(bounds.Right, other.Right) &&
				max(bounds.Top, other.Top) < min(bounds.Bottom, other.Bottom) {
				t.Fatalf("tiles and toolbars overlap: %v and %v", bounds, other)
			}
		}
		reserved = append(reserved, bounds)
	}
}

func TestGeometryRecognizesCloakedWindow(t *testing.T) {
	hwnd := testWindows(t, []testWindow{{class: "QtArrangementQWindowIcon", title: "Cloaked window"}})[0]
	set := desktopDWM.NewProc("DwmSetWindowAttribute")
	value := uint32(1)
	hr, _, _ := set.Call(hwnd, 13, uintptr(unsafe.Pointer(&value)), unsafe.Sizeof(value)) // DWMWA_CLOAK
	if int32(hr) < 0 {
		t.Skipf("DWM composition unavailable: HRESULT %#x", hr)
	}
	g := GeometryOf(hwnd)
	if !g.Visible || !g.Cloaked {
		t.Fatalf("a cloaked window still has WS_VISIBLE: %+v", g)
	}
}
