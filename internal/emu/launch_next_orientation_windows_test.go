//go:build windows

package emu

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// rotationTestSetup: a new-engine instance with a running engine process q that
// startFindQemu answers. Nothing real is started.
func rotationTestSetup(t *testing.T) (*Manager, int, *host.Process) {
	t.Helper()
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	saved := startFindQemu
	t.Cleanup(func() { startFindQemu = saved })
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	return m, i, &q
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

func configBytes(t *testing.T, m *Manager, i int) []byte {
	t.Helper()
	b, err := os.ReadFile(avd.ConfigPath(m.Root, i))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// windowRotationSetup writes a valid window program record of instance i next to engine q and
// returns the callback's parent process.
func windowRotationSetup(t *testing.T, m *Manager, i int, q host.Process) host.Process {
	t.Helper()
	p := windowProgramFor(i, time.Now().Add(-30*time.Second))
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	return p
}

// TestWindowProgramRotationFinishes: a rotation callback with a real angle and a setup marker
// of the current qemu goes through the whole path: the direction is saved, the marker keeps the
// click and the guest is told the quarter-turn.
func TestWindowProgramRotationFinishes(t *testing.T) {
	r, adbLog := portPlanRoot(t)
	m := New(r, logx.Nop())
	m.ADB.Exec = fakeAdbInProcess
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	saved := startFindQemu
	t.Cleanup(func() { startFindQemu = saved })
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }

	p := windowRotationSetup(t, m, i, q)
	inst, err := avd.Get(m.Root, i)
	if err != nil {
		t.Fatal(err)
	}
	want := otherOrientation(inst.Orientation())
	// The same parity as the launch setting's rotation, so the angle is accepted; the exact
	// quarter-turn is then the angle's.
	angle := (bootUserRotation(inst, want) + 2) % 4
	t.Setenv("MODAVD_USER_ROTATION", strconv.Itoa(angle))
	if err := m.writeSetupMarker(i, setupMarker{QemuPID: q.PID, QemuCreated: q.Created}); err != nil {
		t.Fatal(err)
	}

	if err := m.saveUserOrientation(i, p, want); err != nil {
		t.Fatalf("window program rotation rejected: %v", err)
	}
	if got := orientationOf(t, m, i); got != want {
		t.Errorf("orientation %q, want %q", got, want)
	}
	mk, ok := m.readSetupMarker(i)
	if !ok || mk.Orientation != want || mk.ClickedRotation == nil || *mk.ClickedRotation != angle {
		t.Errorf("marker = %+v %v, want orientation %q and clicked rotation %d", mk, ok, want, angle)
	}
	log, err := os.ReadFile(adbLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "wm user-rotation lock "+strconv.Itoa(angle)) {
		t.Errorf("the guest was not told the rotation %d: %s", angle, log)
	}
}

// TestWindowProgramRotationRejected: every mismatch of the window program, its record or the
// boot it names rejects the callback, and config.ini stays byte for byte the same. No case sets
// an angle: the new engine never takes the older-caller save.
func TestWindowProgramRotationRejected(t *testing.T) {
	for _, tc := range []struct {
		name       string
		drop       bool // no window record at all
		notRunning bool
		edit       func(m *Manager, i int, q *host.Process, p *host.Process, rec *windowRecord, f *windowFakes)
		want       string
	}{
		{
			name: "no angle, marker or boot record, parent not the window program",
			drop: true,
			edit: func(_ *Manager, _ int, _ *host.Process, p *host.Process, _ *windowRecord, _ *windowFakes) {
				p.Name = "another.exe"
			},
			want: "不是这个实例的窗口程序",
		},
		{
			name: "parent unavailable",
			drop: true,
			edit: func(_ *Manager, _ int, _ *host.Process, p *host.Process, _ *windowRecord, _ *windowFakes) {
				*p = host.Process{}
			},
			want: "不是这个实例的窗口程序",
		},
		{
			name:       "engine exited",
			notRunning: true,
			edit:       func(*Manager, int, *host.Process, *host.Process, *windowRecord, *windowFakes) {},
			want:       "模拟器已退出",
		},
		{
			name: "fishtank.exe of another directory",
			edit: func(m *Manager, _ int, _ *host.Process, _ *host.Process, _ *windowRecord, f *windowFakes) {
				f.image = func(host.Process) (string, error) {
					return filepath.Join(m.Root.Dir, "elsewhere", windowProgramName), nil
				}
			},
			want: "映像",
		},
		{
			name: "another instance",
			edit: func(m *Manager, i int, _ *host.Process, _ *host.Process, _ *windowRecord, f *windowFakes) {
				f.cmdline = func(host.Process) ([]string, error) {
					return windowProgramArgs(root.AvdName(i+1), m.Root.Ports().Console(i), 20391), nil
				}
			},
			want: "命令行",
		},
		{
			name: "another console",
			edit: func(m *Manager, i int, _ *host.Process, _ *host.Process, _ *windowRecord, f *windowFakes) {
				f.cmdline = func(host.Process) ([]string, error) {
					return windowProgramArgs(root.AvdName(i), m.Root.Ports().Console(i)+1, 20391), nil
				}
			},
			want: "命令行",
		},
		{
			name: "record of another engine",
			edit: func(_ *Manager, _ int, _ *host.Process, _ *host.Process, rec *windowRecord, _ *windowFakes) {
				rec.Engine = string(engine.Classic)
			},
			want: "引擎",
		},
		{
			name: "record without creation time",
			edit: func(_ *Manager, _ int, _ *host.Process, _ *host.Process, rec *windowRecord, _ *windowFakes) {
				rec.Created = 0
			},
			want: "创建时间",
		},
		{
			name: "record PID is another process",
			edit: func(_ *Manager, _ int, _ *host.Process, p *host.Process, rec *windowRecord, f *windowFakes) {
				rec.PID = p.PID + 1
				f.find = func(pid uint32) (host.Process, bool) {
					other := *p
					other.PID = rec.PID
					return other, pid == rec.PID
				}
			},
			want: "发出旋转请求的进程",
		},
		{
			name: "record creation time is not the process's",
			edit: func(_ *Manager, _ int, _ *host.Process, _ *host.Process, rec *windowRecord, _ *windowFakes) {
				rec.Created++
			},
			want: "创建时间",
		},
		{
			name: "record of another boot",
			edit: func(_ *Manager, _ int, q *host.Process, _ *host.Process, rec *windowRecord, _ *windowFakes) {
				rec.QemuPID = q.PID + 1
			},
			want: "这次开机",
		},
		{
			name: "launcher PID reused with another creation time",
			edit: func(_ *Manager, _ int, q *host.Process, p *host.Process, rec *windowRecord, f *windowFakes) {
				launcher := fakeProcessAt(777, time.Now().Add(-2*time.Minute))
				q.PPID = launcher.PID
				rec.QemuPID, rec.QemuCreated = 0, 0
				rec.EmulatorPID, rec.EmulatorCreated = launcher.PID, launcher.Created
				f.find = func(pid uint32) (host.Process, bool) {
					switch pid {
					case p.PID:
						return *p, true
					case launcher.PID:
						reused := launcher
						reused.Created++
						return reused, true
					}
					return host.Process{}, false
				}
			},
			want: "启动器",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, i, q := rotationTestSetup(t)
			if tc.notRunning {
				startFindQemu = func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil }
			}
			p := windowRotationSetup(t, m, i, *q)
			rec, ok := m.readWindowRecord(i)
			if !ok {
				t.Fatal("no window record")
			}
			f := &windowFakes{}
			tc.edit(m, i, q, &p, &rec, f)
			f.install(t)
			if tc.drop {
				os.Remove(m.windowRecordPath(i))
			} else if err := m.writeWindowRecord(i, rec); err != nil {
				t.Fatal(err)
			}
			before := configBytes(t, m, i)
			err := m.saveUserOrientation(i, p, otherOrientation(orientationOf(t, m, i)))
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name the mismatch (%q)", err, tc.want)
			}
			if after := configBytes(t, m, i); string(before) != string(after) {
				t.Error("config.ini changed")
			}
		})
	}
}

// TestRotationRejectsUnreadableEngine: an engine type that cannot be read refuses the
// callback before anything is written.
func TestRotationRejectsUnreadableEngine(t *testing.T) {
	m, i, _ := rotationTestSetup(t)
	if err := os.WriteFile(m.Root.MetadataPath(), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := configBytes(t, m, i)
	err := m.saveUserOrientation(i, host.Process{PID: 4242, Name: "another.exe"}, avd.OrientationPortrait)
	if err == nil {
		t.Fatal("accepted")
	}
	if after := configBytes(t, m, i); string(before) != string(after) {
		t.Error("config.ini changed")
	}
}

// TestClassicRotationRejectsWindowCallback: a classic instance never takes the window program's
// callback for the running qemu, even with a window record of the new engine.
func TestClassicRotationRejectsWindowCallback(t *testing.T) {
	m, _ := opsTestManager(t)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &i}); err != nil {
		t.Fatal(err)
	}
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	saved := startFindQemu
	t.Cleanup(func() { startFindQemu = saved })
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	p := windowProgramFor(i, time.Now().Add(-30*time.Second))
	if err := m.writeWindowRecord(i, windowRecord{PID: p.PID, Created: p.Created, Engine: string(engine.Next),
		QemuPID: q.PID, QemuCreated: q.Created}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MODAVD_USER_ROTATION", "1")
	before := configBytes(t, m, i)
	err := m.saveUserOrientation(i, p, otherOrientation(orientationOf(t, m, i)))
	if err == nil {
		t.Fatal("accepted")
	}
	if !strings.Contains(err.Error(), "模拟器已退出") {
		t.Errorf("error %q, want the classic emulator-gone message", err)
	}
	if after := configBytes(t, m, i); string(before) != string(after) {
		t.Error("config.ini changed")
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
