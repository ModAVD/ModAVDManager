package emu

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReclaimBarHistoryAndPlan(t *testing.T) {
	m := bootTestManager(t)
	b := m.newReclaimBar(3, false, false, nil)
	check := func(b *reclaimBar, want string) {
		t.Helper()
		got := ""
		last := 0
		for _, s := range b.stages {
			got += fmt.Sprintf("%s:%s ", s.name, s.expect)
			if s.from != last || s.to <= s.from {
				t.Fatalf("bad boundary %+v after %d", s, last)
			}
			last = s.to
		}
		if got != want || last != progressTotal {
			t.Fatalf("stages %q, end %d; want %q", got, last, want)
		}
	}
	check(b, "reclaim_boot:30s reclaim_trim:2s reclaim_wait:8s reclaim_stop:10s reclaim_compact:1m0s ")
	check(m.newReclaimBar(3, false, true, nil), "reclaim_compact:1m0s ")
	check(m.newReclaimBar(3, true, true, nil), "reclaim_stop:10s reclaim_compact:1m0s reclaim_restart:30s ")
	m.recordBootSeconds(3, 20)
	for _, n := range []int{100, 5, 7, 9, 3, 1} {
		b.history.record("reclaim_wait", time.Duration(n)*time.Second)
	}
	b.history.record("reclaim_trim", time.Second)
	b.history.record("reclaim_stop", 4*time.Second)
	b.history.record("reclaim_compact", 10*time.Second)
	b.dirty = true
	b.save()
	b = m.newReclaimBar(3, true, false, nil)
	if len(b.history["reclaim_wait"]) != bootHistoryMax {
		t.Fatalf("history %+v", b.history)
	}
	check(b, "reclaim_trim:1s reclaim_wait:5s reclaim_stop:4s reclaim_compact:10s reclaim_restart:20s ")
	if b.stages[3].from != 250 || b.stages[3].to != 500 {
		t.Fatalf("compact span %+v", b.stages[3])
	}
	if m.newReclaimBar(4, false, false, nil).stages[0].expect != defaultBootEstimate {
		t.Fatal("histories crossed instances")
	}
	if err := os.WriteFile(m.reclaimHistoryPath(3), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	check(m.newReclaimBar(3, false, false, nil), "reclaim_boot:20s reclaim_trim:2s reclaim_wait:8s reclaim_stop:10s reclaim_compact:1m0s ")
}

func TestReclaimBarOverrunAndMonotone(t *testing.T) {
	m := bootTestManager(t)
	var sent []Progress
	b := m.newReclaimBar(3, false, false, func(p Progress) { sent = append(sent, p) })
	b.begin("reclaim_boot", "boot")
	for _, done := range []int{25, 75, 60, 100} {
		b.report(Progress{Step: "done", Done: done, Total: 100})
	}
	if sent[2].Done != sent[3].Done || sent[4].Done != b.stage.to {
		t.Fatalf("nested boot: %+v", sent)
	}
	b.begin("reclaim_trim", "trim")
	exp := b.stage.expect
	if d := estimatedDone(exp, exp, progressTotal); d != 850 {
		t.Fatalf("at estimate: %d", d)
	}
	last := 0
	for _, d := range []time.Duration{0, exp / 2, exp, 2 * exp, 10 * exp, 2000 * exp} {
		done := estimatedDone(d, exp, progressTotal)
		if done < last || done >= progressTotal || (d > exp && done <= 850) {
			t.Fatalf("at %s: %d after %d", d, done, last)
		}
		last = done
		b.report(Progress{Done: done, Total: progressTotal})
	}
	if b.last >= b.stage.to {
		t.Fatal("estimate completed the stage")
	}
	b.begin("reclaim_compact", "compact")
	b.report(Progress{Done: 100, Total: 100})
	last = 0
	for _, p := range sent {
		if p.Done < last || p.Done >= p.Total || p.Total != progressTotal {
			t.Fatalf("bad progress %+v after %d", p, last)
		}
		last = p.Done
	}
	b.finish("done")
	if p := sent[len(sent)-1]; p.Done != p.Total || p.Step != "done" {
		t.Fatalf("completion: %+v", p)
	}
}

func TestReclaimBarWrittenBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "copy.cmp")
	data := make([]byte, 128<<10)
	for i := range data {
		data[i] = byte(i + 1)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	n, err := compactHostBytes(path)
	if err != nil {
		n = int64(len(data)) // hosts without an allocation probe use file length
	}
	if n <= 0 {
		t.Fatalf("sample fixture: %d", n)
	}
	if got := compactWritten(path, n*2); got != 450 {
		t.Fatalf("half written: %d", got)
	}
	if got := compactWritten(path, n); got >= 900 || got <= 450 {
		t.Fatalf("metadata overshoot: %d", got)
	}
	if got := compactWritten(path, 0); got != 0 {
		t.Fatalf("unknown denominator: %d", got)
	}
	// Observe the actual sampler on a harmless temporary file, not just its math.
	samples := make(chan Progress, 1)
	stop := watchCompact(path, n*2, func(p Progress) { samples <- p })
	defer stop()
	select {
	case p := <-samples:
		if p.Done != 450 || p.Total != progressTotal {
			t.Fatalf("sample: %+v", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no progress while the rewrite is running")
	}
}
