//go:build windows

package win

import (
	"slices"
	"testing"
)

func TestTileTwoLandscapeWindowsSingleRowTopAligned(t *testing.T) {
	// A 1920x1080 display with a 40-pixel taskbar: the best layout is a
	// single row of two 960x540 windows, not the two-row area tie at 1080.
	area := Rect{0, 0, 1920, 1040}
	windows := []arrangeWindow{
		{frame: Rect{0, 0, 1280, 720}},
		{frame: Rect{0, 0, 1280, 720}},
	}
	want := []Rect{{0, 0, 960, 540}, {960, 0, 1920, 540}}
	if got := tileWindows(area, windows); !slices.Equal(got, want) {
		t.Fatalf("single row = %v, want %v", got, want)
	}
}

func TestArrangeTwoWindowsSingleRowUsesMonitorWorkTop(t *testing.T) {
	// Existing injected window entry point: actual Windows thread/DPI path
	// and grouping, but only synthetic handles, no user window is moved.
	area := Rect{-1920, 40, 0, 1080}
	otherArea := Rect{0, 0, 1920, 1040}
	frames := map[uintptr]Rect{
		101: {0, 0, 20, 720}, // classic side toolbar
		102: {0, 0, 1280, 720},
		201: {0, 0, 1280, 720}, // Next main window, without toolbar
		301: {0, 0, 1280, 720}, // one window alone on another monitor
	}
	var moves []movedWindow
	installArrangeFakes(t, fakeGeometry(frames), func(h uintptr) (Rect, bool) {
		if h == 301 {
			return otherArea, true
		}
		return area, true
	}, fakeOwner(map[uintptr]uint32{102: 1, 201: 2, 301: 3}), func(h uintptr, frame Rect, _ bool) bool {
		moves = append(moves, movedWindow{h, frame})
		return true
	})
	targets := []arrangeTarget{
		{pid: 1, find: finds(101, 102), toolbar: func(h uintptr) bool { return h == 101 }},
		{pid: 2, find: finds(201), toolbar: noToolbar},
		{pid: 3, find: finds(301), toolbar: noToolbar},
	}
	n, err := arrangeWindows(targets)
	want := []movedWindow{
		{102, Rect{-1900, 40, -980, 557}},
		{201, Rect{-960, 40, 0, 580}},
	}
	if err != nil || n != 2 || !slices.Equal(moves, want) {
		t.Fatalf("arranged %d, %v, moves %v; want %v", n, err, moves, want)
	}
}

func TestTileTwoWindowStackAndOtherCountsKeepOriginalAlignment(t *testing.T) {
	landscape := arrangeWindow{frame: Rect{0, 0, 1280, 720}}
	portrait := arrangeWindow{frame: Rect{0, 0, 720, 1280}}
	tests := []struct {
		name    string
		area    Rect
		windows []arrangeWindow
		want    []Rect
	}{
		{
			name:    "one window stays put",
			area:    Rect{0, 0, 1920, 1040},
			windows: []arrangeWindow{landscape},
		},
		{
			name:    "exact 16:9 area tie still chooses two rows",
			area:    Rect{0, 0, 1920, 1080},
			windows: []arrangeWindow{landscape, landscape},
			want:    []Rect{{480, 0, 1440, 540}, {480, 540, 1440, 1080}},
		},
		{
			name:    "two rows on vertical monitor remain centered in their cells",
			area:    Rect{100, -1920, 1180, 0},
			windows: []arrangeWindow{landscape, landscape},
			want:    []Rect{{100, -1744, 1180, -1137}, {100, -784, 1180, -177}},
		},
		{
			name:    "two portrait windows already at full work height",
			area:    Rect{0, 0, 1920, 1040},
			windows: []arrangeWindow{portrait, portrait},
			want:    []Rect{{187, 0, 772, 1040}, {1147, 0, 1732, 1040}},
		},
		{
			name:    "three windows in multiple rows",
			area:    Rect{0, 0, 1920, 1040},
			windows: []arrangeWindow{landscape, landscape, landscape},
			want:    []Rect{{18, 0, 942, 520}, {978, 0, 1902, 520}, {18, 520, 942, 1040}},
		},
		{
			name:    "three windows in a single row keep their original vertical center",
			area:    Rect{0, 0, 3000, 800},
			windows: []arrangeWindow{landscape, landscape, landscape},
			want:    []Rect{{0, 119, 1000, 681}, {1000, 119, 2000, 681}, {2000, 119, 3000, 681}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tileWindows(tt.area, tt.windows); !slices.Equal(got, tt.want) {
				t.Fatalf("tiles = %v, want %v", got, tt.want)
			}
		})
	}
}
