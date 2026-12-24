//go:build darwin || linux

package game

import (
	"os/exec"
	"strings"
	"testing"
)

func TestP37DrawState(t *testing.T) {
	for _, tc := range []struct {
		prefix string
		want   bool
	}{
		{"", true}, {"Surface: shown=true    ", true}, {"Surface: shown=false  ", false}, {"title ", false},
	} {
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `dumpsys() { cat; }
`+windowProbe)
		cmd.Stdin = strings.NewReader(strings.Replace(sampleWindow, "mDrawState=", tc.prefix+"mDrawState=", 1))
		out, err := cmd.Output()
		if err != nil || drawnWindow(string(out), "com.example.game") != tc.want {
			t.Errorf("prefix %q: %v, %s", tc.prefix, err, out)
		}
	}
}
