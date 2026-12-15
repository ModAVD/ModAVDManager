//go:build windows

package emu

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/host"
)

// rotationTestSetup: a new-engine instance with a running engine process q that
// startFindQemu answers. Nothing real is started.
func rotationTestSetup(t *testing.T) (*Manager, int, host.Process) {
	t.Helper()
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	saved := startFindQemu
	t.Cleanup(func() { startFindQemu = saved })
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	return m, i, q
}

func orientationOf(t *testing.T, m *Manager, i int) string {
	t.Helper()
	in, err := avd.Get(m.Root, i)
	if err != nil {
		t.Fatal(err)
	}
	return in.Orientation()
}

func otherOrientation(o string) string {
	if o == avd.OrientationPortrait {
		return avd.OrientationLandscape
	}
	return avd.OrientationPortrait
}

// The window program's rotation callback is accepted for the engine of its
// window record, and the direction is saved.
func TestWindowProgramRotationSaved(t *testing.T) {
	m, i, q := rotationTestSetup(t)
	p := windowProgramFor(i, time.Now().Add(-30*time.Second))
	if err := m.writeWindowRecord(i, windowRecord{PID: p.PID, Created: p.Created, Engine: string(engine.Next),
		QemuPID: q.PID, QemuCreated: q.Created}); err != nil {
		t.Fatal(err)
	}
	want := otherOrientation(orientationOf(t, m, i))
	if err := m.saveUserOrientation(i, p, want); err != nil {
		t.Fatalf("window program rotation rejected: %v", err)
	}
	if got := orientationOf(t, m, i); got != want {
		t.Fatalf("orientation %q, want %q", got, want)
	}
}

// Any of the three window-record checks failing rejects the callback and leaves
// config.ini alone; a parent that is not the window program stays on the
// classic path, which rejects it as not being the running qemu.
func TestWindowProgramRotationRejected(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(p *host.Process, rec *windowRecord, q host.Process)
		want string
	}{
		{
			name: "PID not the record's",
			edit: func(p *host.Process, rec *windowRecord, _ host.Process) { rec.PID = p.PID + 1 },
			want: "PID",
		},
		{
			name: "creation time not the record's",
			edit: func(_ *host.Process, rec *windowRecord, _ host.Process) { rec.Created++ },
			want: "创建时间",
		},
		{
			name: "record of another boot",
			edit: func(_ *host.Process, rec *windowRecord, q host.Process) { rec.QemuPID = q.PID + 1 },
			want: "这次开机",
		},
		{
			name: "parent is not the window program",
			edit: func(p *host.Process, _ *windowRecord, _ host.Process) { p.Name = "another.exe" },
			want: "模拟器已退出",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, i, q := rotationTestSetup(t)
			p := windowProgramFor(i, time.Now().Add(-30*time.Second))
			rec := windowRecord{PID: p.PID, Created: p.Created, Engine: string(engine.Next),
				QemuPID: q.PID, QemuCreated: q.Created}
			tc.edit(&p, &rec, q)
			if err := m.writeWindowRecord(i, rec); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(avd.ConfigPath(m.Root, i))
			if err != nil {
				t.Fatal(err)
			}
			// A real rotation carries the angle; without it the compatibility path
			// for older callers would save the setting unverified.
			t.Setenv("MODAVD_USER_ROTATION", "1")
			err = m.saveUserOrientation(i, p, otherOrientation(orientationOf(t, m, i)))
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name the mismatch (%q)", err, tc.want)
			}
			after, err := os.ReadFile(avd.ConfigPath(m.Root, i))
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Error("config.ini changed")
			}
		})
	}
}

// The classic engine's qemu callback keeps its behaviour: the running qemu is
// accepted, a stale one (same PID, older creation time) is rejected.
func TestClassicQemuRotationUnchanged(t *testing.T) {
	m, _ := opsTestManager(t)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &i}); err != nil {
		t.Fatal(err)
	}
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	saved := startFindQemu
	t.Cleanup(func() { startFindQemu = saved })
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	// The boot record of this qemu skips the older-caller shortcut, as during a boot.
	m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created})

	want := otherOrientation(orientationOf(t, m, i))
	if err := m.saveUserOrientation(i, q, want); err != nil {
		t.Fatalf("classic qemu rotation rejected: %v", err)
	}
	if got := orientationOf(t, m, i); got != want {
		t.Fatalf("orientation %q, want %q", got, want)
	}

	stale := q
	stale.Created--
	if err := m.saveUserOrientation(i, stale, otherOrientation(want)); err == nil {
		t.Fatal("accepted a rotation from the previous qemu")
	}
	if got := orientationOf(t, m, i); got != want {
		t.Fatalf("stale rotation changed the orientation to %q", got)
	}
}
