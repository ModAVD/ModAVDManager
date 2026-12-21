//go:build windows

package boot

import (
	"modavd/internal/emu/contract"
	"modavd/internal/host"
	"syscall"
	"testing"
	"time"
)

func filetimeOf(t time.Time) uint64 {
	ft := syscall.NsecToFiletime(t.UnixNano())
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

// TestSetupMarkerUse: a marker is picked up only for its own boot and only before its deadline: valid_until (set by
// the start that launched the boot from its own timeout), else SetupMarkerMaxAge after qemu started (markers of an
// older modavd). A marker past it is stale (deleted), one of another boot is simply not ours.
func TestSetupMarkerUse(t *testing.T) {
	now := time.Date(2026, 10, 28, 18, 0, 0, 0, time.UTC)
	qemuAt := func(age time.Duration) host.Process {
		return host.Process{PID: 4000, PPID: 3000, Name: "qemu-system-x86_64-headless.exe", Created: filetimeOf(now.Add(-age))}
	}
	markerOf := func(q host.Process) SetupMarker {
		return SetupMarker{QemuPID: q.PID, QemuCreated: q.Created, EmulatorPID: 3000, EmulatorCreated: q.Created - 1}
	}
	// the marker a start with this timeout writes once it has found qemu
	launchedWith := func(q host.Process, timeout time.Duration) SetupMarker {
		mk := markerOf(q)
		mk.ValidUntil = q.StartedAt().Add(Window(timeout)).Unix()
		return mk
	}
	young := qemuAt(2 * time.Minute)
	cases := []struct {
		name       string
		mk         SetupMarker
		ok         bool
		q          host.Process
		use, stale bool
	}{
		// markers without valid_until: SetupMarkerMaxAge
		{"old marker, 2 min old", markerOf(young), true, young, true, false},
		{"old marker, just under the limit", markerOf(qemuAt(SetupMarkerMaxAge - time.Second)),
			true, qemuAt(SetupMarkerMaxAge - time.Second), true, false},
		{"old marker, at the limit", markerOf(qemuAt(SetupMarkerMaxAge)), true, qemuAt(SetupMarkerMaxAge), false, true},
		{"old marker, 2 h old", markerOf(qemuAt(2 * time.Hour)), true, qemuAt(2 * time.Hour), false, true},
		// the host clock went back: a boot "from the future" is still this one
		{"old marker, clock skew", markerOf(qemuAt(-time.Minute)), true, qemuAt(-time.Minute), true, false},
		{"only the emulator recorded", SetupMarker{EmulatorPID: 3000, EmulatorCreated: young.Created - 1}, true, young,
			true, false},
		// valid_until from the launching start's own timeout
		{"default timeout, 14 min", launchedWith(qemuAt(14*time.Minute), contract.DefaultBootTimeout), true,
			qemuAt(14 * time.Minute), true, false},
		{"default timeout, 15 min", launchedWith(qemuAt(15*time.Minute), contract.DefaultBootTimeout), true,
			qemuAt(15 * time.Minute), false, true},
		{"30 min timeout, 20 min", launchedWith(qemuAt(20*time.Minute), 30*time.Minute), true,
			qemuAt(20 * time.Minute), true, false},
		{"30 min timeout, 32 min (it has just timed out)", launchedWith(qemuAt(32*time.Minute), 30*time.Minute), true,
			qemuAt(32 * time.Minute), true, false},
		{"30 min timeout, just under 40 min", launchedWith(qemuAt(40*time.Minute-time.Second), 30*time.Minute), true,
			qemuAt(40*time.Minute - time.Second), true, false},
		{"30 min timeout, 40 min", launchedWith(qemuAt(40*time.Minute), 30*time.Minute), true,
			qemuAt(40 * time.Minute), false, true},
		{"60 min timeout, 69 min", launchedWith(qemuAt(69*time.Minute), time.Hour), true, qemuAt(69 * time.Minute),
			true, false},
		{"60 min timeout, 2 h", launchedWith(qemuAt(2*time.Hour), time.Hour), true, qemuAt(2 * time.Hour), false, true},
		{"1 min timeout, 14 min", launchedWith(qemuAt(14*time.Minute), time.Minute), true, qemuAt(14 * time.Minute),
			true, false},
		// valid_until wins over SetupMarkerMaxAge both ways: a short one is not stretched to 15 minutes either
		{"valid_until before 15 min", func() SetupMarker {
			mk := markerOf(qemuAt(10 * time.Minute))
			mk.ValidUntil = now.Add(-time.Minute).Unix()
			return mk
		}(), true, qemuAt(10 * time.Minute), false, true},
		{"30 min timeout, another boot", launchedWith(qemuAt(time.Hour), 30*time.Minute), true, young, false, false},
		{"no marker", SetupMarker{}, false, young, false, false},
		{"unreadable marker", markerOf(young), false, young, false, false},
	}
	for _, c := range cases {
		use, stale := Use(c.mk, c.ok, c.q, now)
		if use != c.use || stale != c.stale {
			t.Errorf("%s: Use = %v %v, want %v %v", c.name, use, stale, c.use, c.stale)
		}
	}
}

// TestSetupMarkerDeadline: valid_until when set, else SetupMarkerMaxAge after qemu started, else unknown.
func TestSetupMarkerDeadline(t *testing.T) {
	started := time.Date(2026, 10, 28, 17, 0, 0, 0, time.UTC)
	q := host.Process{PID: 4000, Created: filetimeOf(started)}
	mk := SetupMarker{QemuPID: 4000, QemuCreated: q.Created}
	if got := mk.Deadline(q); !got.Equal(started.Add(SetupMarkerMaxAge)) {
		t.Errorf("without valid_until: %v", got)
	}
	if !mk.Until().IsZero() {
		t.Errorf("until without valid_until: %v", mk.Until())
	}
	mk.ValidUntil = started.Add(40 * time.Minute).Unix()
	if got := mk.Deadline(q); !got.Equal(started.Add(40 * time.Minute)) {
		t.Errorf("with valid_until: %v", got)
	}
	if got := (SetupMarker{}).Deadline(host.Process{PID: 4000}); !got.IsZero() {
		t.Errorf("nothing known: %v", got)
	}
}
