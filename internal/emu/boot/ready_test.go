package boot

import (
	"errors"
	"os"
	"testing"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/host"
	"modavd/internal/logx"
)

func fixture(t *testing.T) (ReadyStore, host.Process) {
	t.Helper()
	return ReadyStore{AvdHome: t.TempDir(), Log: logx.Nop(), Cap: time.Hour, ClockMS: func() int64 { return 2000 }, Write: func(p string, b []byte, _ string) error { return os.WriteFile(p, b, 0600) }, Marker: func(int, host.Process, time.Time) (ReadyMarker, bool) { return ReadyMarker{}, false }, ReleaseHeartbeat: func(int) {}}, host.Process{PID: 42, Created: 1}
}
func TestReadinessIsScopedToBootAndRound(t *testing.T) {
	s, q := fixture(t)
	tr := s.Begin(1, q, "boot-1", "round-1")
	defer tr.Close()
	tr.Step("tune")
	tr.Percent(3, 10)
	status := func(round, id string, held bool) contract.BootSetupState {
		return s.State(1, q, held, time.Now(), func() string { return id }, round)
	}
	if got := status("round-1", "boot-1", true); got.Ready || got.Step != "tune" || got.Progress != 27 {
		t.Fatalf("same boot: %+v", got)
	}
	if !status("round-2", "boot-1", true).Ready || !status("round-1", "boot-2", true).Ready || !status("round-1", "boot-1", false).Ready {
		t.Fatal("stale claim held a new boot")
	}
	tr.Finish()
	if !status("round-1", "boot-1", true).Ready {
		t.Fatal("finished setup was held")
	}
}
func TestFailedRecordReleasesHeartbeat(t *testing.T) {
	s, q := fixture(t)
	released := 0
	s.Write = func(string, []byte, string) error { return errors.New("unwritable") }
	s.ReleaseHeartbeat = func(i int) {
		if i == 1 {
			released++
		}
	}
	if tr := s.Begin(1, q, "boot", "round"); tr != nil || released != 1 {
		t.Fatalf("tracker=%v releases=%d", tr, released)
	}
}
