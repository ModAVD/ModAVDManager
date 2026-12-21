package reclaim

import (
	"fmt"
	"strings"
	"testing"
)

// voldLog is one line in logcat's -v monotonic format.
func voldLog(at float64, pid, tid int, msg string) string {
	return fmt.Sprintf("%10.3f %4d %4d I vold    : %s", at, pid, tid, msg)
}

func TestTrimLogStateOf(t *testing.T) {
	parse := func(lines ...string) []VoldLine { return ParseVoldTrimLog(strings.Join(lines, "\n")) }
	cases := []struct {
		name   string
		lines  []VoldLine
		marker float64
		want   TrimLogState
		msg    string
	}{
		{"trimmed", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trimmed 4096 bytes on /data in 1000ms")), 10, TrimLogDone, ""},
		{"zero bytes", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trimmed 0 bytes on /data in 0ms")), 10, TrimLogDone, ""},
		{"failed", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trim failed on /data: Input/output error")), 10, TrimLogFailed, "Trim failed on /data: Input/output error"},
		{"before the marker", parse(voldLog(5, 1, 2, "Starting trim of /data"),
			voldLog(6, 1, 2, "Trimmed 4096 bytes on /data in 1000ms")), 10, TrimLogPending, ""},
		{"another mount", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trimmed 4096 bytes on /cache in 1000ms")), 10, TrimLogPending, ""},
		{"another thread", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 3, 4, "Trimmed 4096 bytes on /data in 1000ms")), 10, TrimLogPending, ""},
		{"overlapping rounds, the last", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(12, 3, 4, "Starting trim of /data"), voldLog(13, 3, 4, "Trimmed 4096 bytes on /data in 500ms")), 10, TrimLogDone, ""},
		{"maintenance ended without a result", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "idle maintenance completed")), 10, TrimLogFailed, "vold 的空闲维护结束了，但没有 /data 的回收结果"},
		{"maintenance ended before any start", parse(voldLog(10, 1, 2, "idle maintenance completed")), 10, TrimLogPending, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, msg := TrimLogStateOf(c.lines, c.marker)
			if got != c.want || msg != c.msg {
				t.Fatalf("= %v %q, want %v %q", got, msg, c.want, c.msg)
			}
		})
	}
}
