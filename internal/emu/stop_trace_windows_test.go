//go:build windows

package emu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/host"
	"modavd/internal/root"
)

// The shutdown timing of a windowed next instance records the wait for the
// window program as its own phase, and "stop return" comes after it: the total
// elapsed time includes that wait.
func TestStopNextWindowTimingTraced(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(4242, time.Now().Add(-time.Minute))
	f := &stopFake{syncOK: true}
	savedScan, savedOps := qemuScan, stopOpsOf
	t.Cleanup(func() { qemuScan, stopOpsOf = savedScan, savedOps })
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	stopOpsOf = func(*Manager, context.Context, int, host.Process) stopOps { return f.ops() }

	w := windowProgramFor(i, time.Now())
	validWindowRecord(t, m, i, w, m.Root.Ports().Console(i), q)
	const settle = 40 * time.Millisecond
	(&windowFakes{waited: func(got host.Process, d time.Duration) bool {
		if got != w || d != windowProgramExitWait {
			t.Errorf("waited for %v %v, want %v %v", got, d, w, windowProgramExitWait)
		}
		time.Sleep(settle)
		return true
	}}).install(t)

	res, err := m.Stop(context.Background(), i, StopOptions{expect: &q})
	if err != nil || res.Method != "graceful" {
		t.Fatalf("Stop = %+v, %v", res, err)
	}

	data, err := os.ReadFile(filepath.Join(m.Root.LogsDir(), root.AvdName(i)+"-shutdown-timing.log"))
	if err != nil {
		t.Fatal(err)
	}
	elapsed := map[string][]int64{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		head := strings.Fields(line)
		if len(head) < 5 {
			t.Fatalf("bad trace line %q", line)
		}
		var ms int64
		if _, err := fmt.Sscanf(head[1], "elapsed_ms=%d", &ms); err != nil {
			t.Fatalf("bad trace line %q", line)
		}
		key := strings.TrimPrefix(head[3], "phase=") + " " + head[4]
		elapsed[key] = append(elapsed[key], ms)
	}
	start, done, stop := elapsed["window start"], elapsed["window done"], elapsed["stop return"]
	if len(start) != 1 || len(done) != 1 || len(stop) != 1 {
		t.Fatalf("window/stop marks missing or repeated: %v", elapsed)
	}
	if wait := done[0] - start[0]; wait < int64(settle/time.Millisecond)-10 {
		t.Errorf("the window phase took %d ms, want about %d", wait, settle.Milliseconds())
	}
	if stop[0] < done[0] {
		t.Errorf("stop return (%d ms) was written before the window was settled (%d ms)", stop[0], done[0])
	}
}
