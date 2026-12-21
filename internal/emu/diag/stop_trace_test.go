package diag

import (
	"strings"
	"testing"
	"time"
)

func TestShutdownTimingUnknownProbe(t *testing.T) {
	trace := &ShutdownTrace{started: time.Now(), origin: "ordinary"}
	trace.Probe("private diagnostic", 255)
	trace.Finish("force", nil)
	s := trace.lines.String()
	for _, want := range []string{"probe-inconclusive rc=255", "phase=shutdown-property not-observed", "phase=qemu-exit not-observed"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %s in %s", want, s)
		}
	}
	if strings.Contains(s, "private diagnostic") {
		t.Fatal("Probe output was recorded")
	}
}
