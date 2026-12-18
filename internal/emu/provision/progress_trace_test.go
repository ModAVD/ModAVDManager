package provision

import (
	"slices"
	"testing"
	"time"

	"modavd/internal/emu/contract"
)

func TestProgressTraceFoldsBootHeartbeatsAndKeepsStageDurations(t *testing.T) {
	begin := time.Unix(100, 0)
	var got []string
	tlog := ProgressTrace{Index: 3, Line: func(line string) { got = append(got, line) }}
	tlog.Observe(begin, contract.Progress{Step: "boot", Message: "starting"})
	tlog.Observe(begin.Add(time.Second), contract.Progress{Step: "boot", Message: "heartbeat"})
	tlog.Observe(begin.Add(2*time.Second), contract.Progress{Step: "boot", Message: "ready", BootComplete: true})
	tlog.Observe(begin.Add(3*time.Second), contract.Progress{Step: "create_stop", Message: "stopping"})
	tlog.Observe(begin.Add(5*time.Second), contract.Progress{Step: "done", Message: "finished"})
	tlog.Finish(begin.Add(6 * time.Second))
	want := []string{
		"create instance 3 [boot] starting",
		"create instance 3 [boot] ready",
		"create instance 3 [boot] elapsed=3s",
		"create instance 3 [create_stop] stopping",
		"create instance 3 [create_stop] elapsed=2s",
		"create instance 3 [done] finished",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("trace = %q; want %q", got, want)
	}
}
