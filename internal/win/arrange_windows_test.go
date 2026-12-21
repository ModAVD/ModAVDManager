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

// movedWindow is one window the arrangement moved: its handle and the frame it was given.
type movedWindow struct {
	handle uintptr
	frame  Rect
}

// installArrangeFakes replaces the window side of the arrangement for one test.
func installArrangeFakes(t *testing.T, geometry func(uintptr) Geometry, area func(uintptr) (Rect, bool),
	pid func(uintptr) uint32, move func(uintptr, Rect, bool) bool) {
	t.Helper()
	savedGeometry, savedArea, savedPID, savedMove, savedShow :=
		arrangeGeometry, arrangeMonitorWorkArea, arrangeWindowPID, arrangeMove, arrangeShowNoActivate
	t.Cleanup(func() {
		arrangeGeometry, arrangeMonitorWorkArea, arrangeWindowPID, arrangeMove, arrangeShowNoActivate =
			savedGeometry, savedArea, savedPID, savedMove, savedShow
	})
	arrangeGeometry, arrangeMonitorWorkArea, arrangeWindowPID, arrangeMove = geometry, area, pid, move
	arrangeShowNoActivate = func(uintptr) {}
}

// fakeGeometry: every handle in frames is a visible window of that frame.
func fakeGeometry(frames map[uintptr]Rect) func(uintptr) Geometry {
	return func(h uintptr) Geometry {
		frame, ok := frames[h]
		if !ok {
			return Geometry{}
		}
		return Geometry{Exists: true, Visible: true, Frame: frame}
	}
}

func fakeOwner(owners map[uintptr]uint32) func(uintptr) uint32 {
	return func(h uintptr) uint32 { return owners[h] }
}

func finds(handles ...uintptr) func(uint32) ([]uintptr, error) {
	return func(uint32) ([]uintptr, error) { return handles, nil }
}

func noToolbar(uintptr) bool { return false }

// TestArrangeWindowsTilesBothEnginesOnOneScreen: a classic and a new engine's window on one
// screen are found their own way but tiled together; before, each engine's group had one
// window and was skipped.
func TestArrangeWindowsTilesBothEnginesOnOneScreen(t *testing.T) {
	area := Rect{0, 0, 1920, 1080}
	frames := map[uintptr]Rect{101: {0, 0, 800, 600}, 201: {0, 0, 1024, 768}}
	var moves []movedWindow
	installArrangeFakes(t, fakeGeometry(frames), func(uintptr) (Rect, bool) { return area, true },
		fakeOwner(map[uintptr]uint32{101: 1, 201: 2}), func(h uintptr, frame Rect, _ bool) bool {
			moves = append(moves, movedWindow{h, frame})
			return true
		})
	targets := []arrangeTarget{
		{pid: 1, find: finds(101), toolbar: noToolbar},
		{pid: 2, find: finds(201), toolbar: noToolbar},
	}
	n, err := arrangeWindows(targets)
	if err != nil || n != 2 {
		t.Fatalf("arranged %d windows, %v; want both", n, err)
	}
	want := tileWindows(area, []arrangeWindow{
		{handle: 101, pid: 1, frame: frames[101]},
		{handle: 201, pid: 2, frame: frames[201]},
	})
	if len(moves) != len(want) {
		t.Fatalf("moved %v, want %d windows", moves, len(want))
	}
	handles := []uintptr{101, 201}
	for k, move := range moves {
		if move.handle != handles[k] || move.frame != want[k] {
			t.Errorf("move %d = %+v, want handle %d at %v", k, move, handles[k], want[k])
		}
	}
}

// TestArrangeWindowsLeavesOneWindowPerScreen: one window on each of two screens stays where it
// is, as before (a group of one is not tiled).
func TestArrangeWindowsLeavesOneWindowPerScreen(t *testing.T) {
	first, second := Rect{0, 0, 1920, 1080}, Rect{1920, 0, 3840, 1080}
	frames := map[uintptr]Rect{101: {0, 0, 800, 600}, 201: {1920, 0, 1024, 768}}
	areas := map[uintptr]Rect{101: first, 201: second}
	moves := 0
	installArrangeFakes(t, fakeGeometry(frames), func(h uintptr) (Rect, bool) { return areas[h], true },
		fakeOwner(map[uintptr]uint32{101: 1, 201: 2}), func(uintptr, Rect, bool) bool {
			moves++
			return true
		})
	targets := []arrangeTarget{
		{pid: 1, find: finds(101), toolbar: noToolbar},
		{pid: 2, find: finds(201), toolbar: noToolbar},
	}
	n, err := arrangeWindows(targets)
	if err != nil || n != 0 || moves != 0 {
		t.Fatalf("arranged %d (moves %d), %v; want nothing for one window per screen", n, moves, err)
	}
}

// TestArrangeWindowsClassicOnlyMatchesPerEngineArrange: with only classic targets the group and
// the tiles are exactly what the per-engine call did: the same windows in the same order, the
// side toolbar counted, tiled by the same tileWindows.
func TestArrangeWindowsClassicOnlyMatchesPerEngineArrange(t *testing.T) {
	area := Rect{-1920, 40, 0, 1080}
	frames := map[uintptr]Rect{
		101: {0, 0, 60, 720}, // the side toolbar of instance 1
		102: {0, 0, 1280, 720},
		103: {0, 0, 720, 1280},
	}
	var moves []movedWindow
	installArrangeFakes(t, fakeGeometry(frames), func(uintptr) (Rect, bool) { return area, true },
		fakeOwner(map[uintptr]uint32{102: 1, 103: 2}), func(h uintptr, frame Rect, _ bool) bool {
			moves = append(moves, movedWindow{h, frame})
			return true
		})
	targets := []arrangeTarget{
		{pid: 1, find: finds(101, 102), toolbar: func(h uintptr) bool { return h == 101 }},
		{pid: 2, find: finds(103), toolbar: noToolbar},
	}
	if _, err := arrangeWindows(targets); err != nil {
		t.Fatal(err)
	}
	group := []arrangeWindow{
		{handle: 102, pid: 1, frame: frames[102], toolbar: 60},
		{handle: 103, pid: 2, frame: frames[103]},
	}
	want := tileWindows(area, group)
	if len(moves) != len(want) {
		t.Fatalf("moved %v, want %d windows", moves, len(want))
	}
	for k, move := range moves {
		if move.handle != group[k].handle || move.frame != want[k] {
			t.Errorf("move %d = %+v, want handle %d at %v", k, move, group[k].handle, want[k])
		}
	}
}
