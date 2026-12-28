package provision

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

func TestCanceledAttemptCannotFinish(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	if err := os.MkdirAll(r.AvdHome(), 0755); err != nil {
		t.Fatal(err)
	}
	stop := filepath.Join(r.Dir, "stop.lock")
	acq := func(path string) (*host.FileLock, error) {
		l, ok, err := host.TryLock(path)
		if err != nil || !ok {
			t.Fatalf("lock: %v %v", ok, err)
		}
		return l, nil
	}
	a := Attempt{Root: r, Held: func(int) bool { return true }, LockStop: func(context.Context, int) (*host.FileLock, error) { return acq(stop) }, TryCreate: func(context.Context, int) (*host.FileLock, error) { return acq(filepath.Join(r.Dir, "create.lock")) }}
	if err := a.RequestCancelLocked(2); err != nil {
		t.Fatal(err)
	}
	l, err := a.Begin(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Unlock()
	if a.Canceled(2) {
		t.Fatal("previous cancellation leaked into new attempt")
	}
	if err := a.Set(2, Creating, "", ""); err != nil {
		t.Fatal(err)
	}
	lk, err := a.LockStop(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	err = a.RequestCancelLocked(2)
	lk.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := a.WatchCancel(ctx, cancel, 2)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("creator did not observe cancellation")
	}
	if err := a.Finish(t.Context(), 2); errs.CodeOf(err) != errs.Canceled || a.Recorded(2) != Creating {
		t.Fatalf("finish overwrote cancellation: %v", err)
	}
	a.Held = func(int) bool { return false }
	s, reason, _ := a.State(2)
	if s != Failed || reason != Interrupted {
		t.Fatalf("abandoned %q %q", s, reason)
	}
}
func TestHalfInstanceOccupiesIndex(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	i := 3
	if err := os.MkdirAll(avd.Dir(r, i), 0755); err != nil {
		t.Fatal(err)
	}
	if got := FilesOnDisk(r, i); len(got) != 1 || got[0] != avd.Dir(r, i) {
		t.Fatal(got)
	}
	if got := Leftovers(r, i); len(got) != 1 || got[0] == avd.Dir(r, i) {
		t.Fatalf("missing config not identified: %v", got)
	}
}
