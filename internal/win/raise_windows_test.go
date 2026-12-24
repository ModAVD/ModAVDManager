//go:build windows

package win

import (
	"slices"
	"testing"
)

// The order of the calls on one window, with the window side replaced: nothing on the user's desktop is touched.
func TestRaise(t *testing.T) {
	geometry, show, foreground, topmost, place := raiseGeometry, raiseShow, raiseForeground, raiseTopmost, raisePlace
	t.Cleanup(func() {
		raiseGeometry, raiseShow, raiseForeground, raiseTopmost, raisePlace = geometry, show, foreground, topmost, place
	})
	for _, tc := range []struct {
		name            string
		g               Geometry
		allowed, always bool // the foreground is given; the window is above all others already
		want            []string
	}{
		{"shown, the foreground is given", Geometry{Visible: true}, true, false, []string{"foreground"}},
		{"shown, refused", Geometry{Visible: true}, false, false, []string{"foreground", "topmost", "ordinary"}},
		{"kept above the others by the user", Geometry{Visible: true}, false, true, []string{"foreground"}},
		{"hidden", Geometry{}, true, false, []string{"show", "foreground"}},
		{"minimized", Geometry{Visible: true, Minimized: true}, false, false, []string{"restore", "foreground", "topmost", "ordinary"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			g := tc.g
			raiseGeometry = func(uintptr) Geometry { return g }
			raiseShow = func(_, cmd uintptr) {
				got = append(got, map[uintptr]string{swShow: "show", swRestore: "restore"}[cmd])
				g = Geometry{Visible: true}
			}
			raiseForeground = func(uintptr) bool { got = append(got, "foreground"); return tc.allowed }
			raiseTopmost = func(uintptr) bool { return tc.always }
			raisePlace = func(_, after uintptr) {
				got = append(got, map[uintptr]string{hwndTopmost: "topmost", hwndNoTopmost: "ordinary"}[after])
			}
			raise(7)
			if !slices.Equal(got, tc.want) {
				t.Errorf("%v, want %v", got, tc.want)
			}
		})
	}
	if found, err := RaiseWindow(0, true); found || err != nil {
		t.Errorf("no process: %v %v", found, err)
	}
}
