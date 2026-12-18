package shutdown

import (
	"context"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
)

func TestJustLaunched(t *testing.T) {
	waitStarted := time.Now()
	for _, c := range []struct {
		name    string
		created time.Time
		booting bool
		want    bool
	}{
		{"boot lock held", time.Time{}, true, true},
		{"created during the wait", waitStarted.Add(3 * time.Second), false, true},
		{"created just before (clock slack)", waitStarted.Add(-time.Second), false, true},
		{"there all along", waitStarted.Add(-10 * time.Minute), false, false},
		{"creation time unknown", time.Time{}, false, false},
	} {
		if got := JustLaunched(c.created, waitStarted, c.booting); got != c.want {
			t.Errorf("%s: justLaunched = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestWaitStartingQemu(t *testing.T) {
	ctx := context.Background()
	qemu := host.Process{PID: 4242}
	none := func() (host.Process, bool, error) { return host.Process{}, false, nil }
	always := func() bool { return true }
	const poll = 10 * time.Millisecond

	// The qemu appears on the third look while the start holds its lock.
	looks := 0
	find := func() (host.Process, bool, error) { looks++; return qemu, looks >= 3, nil }
	p, found, starting, err := WaitStartingQemu(ctx, 5*time.Second, poll, find, always)
	if err != nil || !found || starting || p.PID != 4242 || looks != 3 {
		t.Fatalf("appears: %+v %v %v %v looks %d", p, found, starting, err, looks)
	}

	// The start lets go without a qemu (it failed before launching): simply offline.
	held := 3
	_, found, starting, err = WaitStartingQemu(ctx, 5*time.Second, poll, none, func() bool { held--; return held > 0 })
	if err != nil || found || starting {
		t.Fatalf("start ended: %v %v %v", found, starting, err)
	}

	// The start lets go right after launching: the look after it finds the qemu.
	looks = 0
	find = func() (host.Process, bool, error) { looks++; return qemu, looks >= 2, nil }
	if _, found, starting, _ := WaitStartingQemu(ctx, 5*time.Second, poll, find, func() bool { return false }); !found || starting {
		t.Fatalf("launched then let go: %v %v", found, starting)
	}

	// Still starting when the wait is over.
	started := time.Now()
	_, found, starting, err = WaitStartingQemu(ctx, 100*time.Millisecond, 20*time.Millisecond, none, always)
	if err != nil || found || !starting || time.Since(started) < 100*time.Millisecond {
		t.Fatalf("still starting: %v %v %v after %v", found, starting, err, time.Since(started))
	}

	cctx, cancel := context.WithCancel(ctx)
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	if _, _, _, err := WaitStartingQemu(cctx, 5*time.Second, poll, none, always); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("cancel: %v", err)
	}

	for _, failAt := range []int{1, 2} {
		looks = 0
		find = func() (host.Process, bool, error) {
			looks++
			if looks == failAt {
				return host.Process{}, false, errs.New(errs.Unsupported, "test scan unsupported")
			}
			return host.Process{}, false, nil
		}
		if _, _, _, err := WaitStartingQemu(ctx, time.Second, poll, find, func() bool { return false }); errs.CodeOf(err) != errs.Unsupported {
			t.Errorf("scan error on look %d: %v", failAt, err)
		}
	}
}
