//go:build linux && amd64

package game

import "testing"

func TestSupportedRequiresX11(t *testing.T) {
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("DISPLAY", "  ")
	if Supported(true) {
		t.Fatal("Wayland alone cannot present a game")
	}
	t.Setenv("DISPLAY", ":1")
	if !Supported(false) {
		t.Fatal("missing X11 support")
	}
}
