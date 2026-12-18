package boot

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/testutil"
)

// TestBootWaitDone: the boot wait's bar goes evenly to contract.BootEstimateShare of its span while the estimate lasts, then on
// towards its end without ever reaching it; it never goes back, and an estimate of zero is the default one.
func TestBootWaitDone(t *testing.T) {
	span := float64(WaitTo - WaitFrom)
	expect := 20 * time.Second
	if got := WaitDone(0, expect); got != WaitFrom {
		t.Errorf("at the start: %d, want %d", got, WaitFrom)
	}
	if got, want := WaitDone(10*time.Second, expect), WaitFrom+int(span*contract.BootEstimateShare/2); got != want {
		t.Errorf("half the estimate: %d, want %d", got, want)
	}
	if got, want := WaitDone(expect, expect), WaitFrom+int(span*contract.BootEstimateShare); got != want {
		t.Errorf("the estimate used up: %d, want %d", got, want)
	}
	// past the estimate: closer and closer to the end, never at it
	past := WaitDone(2*expect, expect)
	if past <= WaitDone(expect, expect) || past >= WaitTo {
		t.Errorf("one estimate over: %d", past)
	}
	if got := WaitDone(100*expect, expect); got != WaitTo-1 {
		t.Errorf("far over the estimate: %d, want %d", got, WaitTo-1)
	}
	last := -1
	for s := 0; s <= 600; s++ {
		got := WaitDone(time.Duration(s)*time.Second, expect)
		if got < last || got < WaitFrom || got >= WaitTo {
			t.Fatalf("at %d s: %d after %d", s, got, last)
		}
		last = got
	}
	// no estimate: the default one
	if WaitDone(defaultEstimate, 0) != WaitDone(defaultEstimate, defaultEstimate) {
		t.Error("an estimate of zero is not the default")
	}
	// a negative elapsed time (a clock step) is the start
	if got := WaitDone(-time.Second, expect); got != WaitFrom {
		t.Errorf("negative elapsed: %d", got)
	}
}

// TestBootEstimateOf: the median of the last boots; no history (or nothing usable in it) is the default.
func TestBootEstimateOf(t *testing.T) {
	cases := []struct {
		in   []float64
		want time.Duration
	}{
		{nil, defaultEstimate},
		{[]float64{0, -3}, defaultEstimate},
		{[]float64{25}, 25 * time.Second},
		{[]float64{40, 20, 22}, 22 * time.Second},        // one slow boot does not pull it
		{[]float64{20, 30, 22, 26}, 24 * time.Second},    // even: the middle two
		{[]float64{18, 0, 21, -1, 19}, 19 * time.Second}, // the unusable ones are left out
	}
	for _, c := range cases {
		if got := estimateOf(c.in); got != c.want {
			t.Errorf("estimateOf(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

// TestBootHistory: the instance's last contract.BootHistoryMax boot times are kept, and they give the estimate; a value that is
// no boot time is not recorded.
func TestBootHistory(t *testing.T) {
	s := ProgressStore{AvdHome: testutil.TempDir(t)}
	if got := s.Estimate(3); got != defaultEstimate {
		t.Fatalf("no history: %v", got)
	}
	if filepath.Dir(s.HistoryPath(3)) != s.AvdHome || filepath.Base(s.HistoryPath(3)) != ".mas_3.boot-times.json" {
		t.Fatalf("history path = %s", s.HistoryPath(3))
	}
	for _, seconds := range []float64{90, 91, 92, 20.04, 21, 0, -1, 22, 23, 24} {
		if err := s.RecordSeconds(3, seconds); err != nil {
			t.Fatal(err)
		}
	}
	h := s.readHistory(3)
	if len(h.Seconds) != contract.BootHistoryMax {
		t.Fatalf("history %v, want the last %d boots", h.Seconds, contract.BootHistoryMax)
	}
	want := []float64{20, 21, 22, 23, 24}
	for k := range want {
		if h.Seconds[k] != want[k] {
			t.Fatalf("history %v, want %v", h.Seconds, want)
		}
	}
	if got := s.Estimate(3); got != 22*time.Second {
		t.Errorf("estimate %v, want 22s", got)
	}
	// another instance has its own
	if got := s.Estimate(4); got != defaultEstimate {
		t.Errorf("instance 4: %v", got)
	}
	// a file that cannot be read is no history
	if err := os.WriteFile(s.HistoryPath(4), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := s.Estimate(4); got != defaultEstimate {
		t.Errorf("broken history: %v", got)
	}
}

func TestProgressWireFormat(t *testing.T) {
	store := ProgressStore{AvdHome: testutil.TempDir(t)}
	if err := store.Publish(3, "r1", "boot", 345); err != nil {
		t.Fatal(err)
	}
	path := store.ProgressPath(3)
	if filepath.Base(path) != ".mas_3.boot-progress.json" {
		t.Fatalf("unexpected progress path: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != `{"round":"r1","step":"boot","done":345}` {
		t.Fatalf("unexpected wire format: %s", got)
	}

	for _, bad := range []string{`{"round":"","step":"boot","done":345}`, `{"round":"r1","done":0}`, `{`} {
		if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		if sample, ok := store.Read(3); ok || sample != (contract.BootProgressSnapshot{}) {
			t.Fatalf("accepted invalid progress %q: %+v", bad, sample)
		}
	}
}
