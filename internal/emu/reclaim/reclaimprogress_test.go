package reclaim

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/emu/disk"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func testReclaimService(t *testing.T, est map[int]time.Duration) *Service {
	t.Helper()
	dir := t.TempDir()
	r := &root.Root{Dir: dir}
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Service{
		Root: r,
		Log:  logx.Nop(),
		BootEstimate: func(i int) time.Duration {
			if d, ok := est[i]; ok {
				return d
			}
			return 30 * time.Second
		},
		WriteFileReplace: func(path string, data []byte, _ string) error {
			return os.WriteFile(path, data, 0o600)
		},
		NewRound: func() string { return "r1" },
	}
}

func TestReclaimBarHistoryAndPlan(t *testing.T) {
	est := map[int]time.Duration{}
	s := testReclaimService(t, est)
	b := s.NewBar(3, false, false, nil)
	check := func(b *Bar, want string) {
		t.Helper()
		got := ""
		last := 0
		for _, st := range b.Stages {
			got += fmt.Sprintf("%s:%s ", st.Name, st.Expect)
			if st.From != last || st.To <= st.From {
				t.Fatalf("bad boundary %+v after %d", st, last)
			}
			last = st.To
		}
		if got != want || last != contract.ProgressTotal {
			t.Fatalf("stages %q, end %d; want %q", got, last, want)
		}
	}
	check(b, "reclaim_boot:30s reclaim_trim:2s reclaim_wait:8s reclaim_stop:10s reclaim_compact:1m0s ")
	check(s.NewBar(3, false, true, nil), "reclaim_compact:1m0s ")
	check(s.NewBar(3, true, true, nil), "reclaim_stop:10s reclaim_compact:1m0s reclaim_restart:30s ")
	est[3] = 20 * time.Second
	for _, n := range []int{100, 5, 7, 9, 3, 1} {
		b.History.Record("reclaim_wait", time.Duration(n)*time.Second)
	}
	b.History.Record("reclaim_trim", time.Second)
	b.History.Record("reclaim_stop", 4*time.Second)
	b.History.Record("reclaim_compact", 10*time.Second)
	b.dirty = true
	b.Save()
	b = s.NewBar(3, true, false, nil)
	if len(b.History["reclaim_wait"]) != contract.BootHistoryMax {
		t.Fatalf("history %+v", b.History)
	}
	check(b, "reclaim_trim:1s reclaim_wait:5s reclaim_stop:4s reclaim_compact:10s reclaim_restart:20s ")
	if b.Stages[3].From != 250 || b.Stages[3].To != 500 {
		t.Fatalf("compact span %+v", b.Stages[3])
	}
	if s.NewBar(4, false, false, nil).Stages[0].Expect != 30*time.Second {
		t.Fatal("histories crossed instances")
	}
	if err := os.WriteFile(HistoryPath(s.Root, 3), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	check(s.NewBar(3, false, false, nil), "reclaim_boot:20s reclaim_trim:2s reclaim_wait:8s reclaim_stop:10s reclaim_compact:1m0s ")
}

func TestReclaimBarOverrunAndMonotone(t *testing.T) {
	s := testReclaimService(t, nil)
	var sent []contract.Progress
	b := s.NewBar(3, false, false, func(p contract.Progress) { sent = append(sent, p) })
	b.Begin("reclaim_boot", "boot")
	for _, done := range []int{25, 75, 60, 100} {
		b.Report(contract.Progress{Step: "done", Done: done, Total: 100})
	}
	if sent[2].Done != sent[3].Done || sent[4].Done != b.stage.To {
		t.Fatalf("nested boot: %+v", sent)
	}
	b.Begin("reclaim_trim", "trim")
	exp := b.stage.Expect
	if d := contract.EstimatedDone(exp, exp, contract.ProgressTotal); d != 850 {
		t.Fatalf("at estimate: %d", d)
	}
	last := 0
	for _, d := range []time.Duration{0, exp / 2, exp, 2 * exp, 10 * exp, 2000 * exp} {
		done := contract.EstimatedDone(d, exp, contract.ProgressTotal)
		if done < last || done >= contract.ProgressTotal || (d > exp && done <= 850) {
			t.Fatalf("at %s: %d after %d", d, done, last)
		}
		last = done
		b.Report(contract.Progress{Done: done, Total: contract.ProgressTotal})
	}
	if b.last >= b.stage.To {
		t.Fatal("estimate completed the stage")
	}
	b.Begin("reclaim_compact", "compact")
	b.Report(contract.Progress{Done: 100, Total: 100})
	last = 0
	for _, p := range sent {
		if p.Done < last || p.Done >= p.Total || p.Total != contract.ProgressTotal {
			t.Fatalf("bad progress %+v after %d", p, last)
		}
		last = p.Done
	}
	b.Finish("done")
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
	n, err := disk.CompactHostBytes(path)
	if err != nil {
		n = int64(len(data))
	}
	if n <= 0 {
		t.Fatalf("sample fixture: %d", n)
	}
	if got := disk.CompactWritten(path, n*2); got != 450 {
		t.Fatalf("half written: %d", got)
	}
	if got := disk.CompactWritten(path, n); got >= 900 || got <= 450 {
		t.Fatalf("metadata overshoot: %d", got)
	}
	if got := disk.CompactWritten(path, 0); got != 0 {
		t.Fatalf("unknown denominator: %d", got)
	}
	samples := make(chan contract.Progress, 1)
	stop := disk.WatchCompact(path, n*2, func(p contract.Progress) { samples <- p })
	defer stop()
	select {
	case p := <-samples:
		if p.Done != 450 || p.Total != contract.ProgressTotal {
			t.Fatalf("sample: %+v", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no progress while the rewrite is running")
	}
}
