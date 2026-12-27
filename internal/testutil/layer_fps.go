package testutil

import (
	"fmt"
	"strings"
)

// LayerFPSOutput simulates a 144 Hz display scheduling at 72 Hz, with one
// SurfaceView presenting 60 FPS. Consecutive rings share one complete row.
func LayerFPSOutput(command string) string {
	switch {
	case strings.HasPrefix(command, "dumpsys activity"):
		return "topResumedActivity=ActivityRecord{abc u0 org.example.private/.Play t1}\nmActiveSfDisplayMode={vsyncRate=144}\nmActiveRenderFrameRate=72"
	case strings.HasPrefix(command, "pidof 'org.example.private'"):
		return "42\nSurfaceView[org.example.private/org.example.private.Play](BLAST)#98"
	case strings.Contains(command, "--latency 'SurfaceView[org.example.private/org.example.private.Play](BLAST)#98'"):
		var b strings.Builder
		for j := 0; j <= 10; j++ {
			fmt.Fprintf(&b, "@%.2f\n6944444\n", 100+float64(j)*.3)
			for k := 18 * (j - 1); k <= 18*j; k++ {
				fmt.Fprintf(&b, "1 %d 2\n", 100_000_000_000+int64(k)*1_000_000_000/60)
			}
			fmt.Fprintf(&b, "!%.2f\n", 100+float64(j)*.3)
		}
		return b.String()
	}
	return ""
}
