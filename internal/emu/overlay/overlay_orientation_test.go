//go:build windows

package overlay

import (
	"testing"

	"modavd/internal/avd"
)

func TestBootOrientationPrefersRoundMarker(t *testing.T) {
	const testRound = "round-test"
	land, port := avd.OrientationLandscape, avd.OrientationPortrait
	for _, tc := range []struct {
		name       string
		mk         SetupMarkerView
		ok         bool
		configured string
		want       string
	}{
		{"marker of this round", SetupMarkerView{Round: testRound, Orientation: port}, true, land, port},
		{"marker of this round, landscape", SetupMarkerView{Round: testRound, Orientation: land}, true, port, land},
		{"marker names none", SetupMarkerView{Round: testRound}, true, port, port},
		{"marker of another round", SetupMarkerView{Round: "other", Orientation: port}, true, land, land},
		{"no marker", SetupMarkerView{}, false, port, port},
	} {
		if got := BootOrientation(tc.mk, tc.ok, testRound, tc.configured); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
