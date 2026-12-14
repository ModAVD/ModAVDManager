//go:build windows

package win

import "testing"

// The window program's main window: no owner, and neither a tool nor a popup window.
func TestWindowProgramWindow(t *testing.T) {
	for _, tc := range []struct {
		class string
		owned bool
		want  bool
	}{
		{"Qt653QWindowIcon", false, true},
		{"Qt653QWindowIcon", true, false},          // a dialog
		{"Qt653QWindowToolSaveBits", false, false}, // toolbar
		{"Qt653QWindowPopupDropShadowSaveBits", false, false},
		{"IME", false, false}, // not a Qt top-level window
	} {
		if got := windowProgramWindow(tc.class, tc.owned); got != tc.want {
			t.Errorf("windowProgramWindow(%q, %v) = %v, want %v", tc.class, tc.owned, got, tc.want)
		}
	}
}
