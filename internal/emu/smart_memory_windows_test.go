package emu

import (
	"os"
	"strings"
	"testing"
	"time"

	emuwindow "modavd/internal/emu/window"
	"modavd/internal/host"
	"modavd/internal/root"
)

func TestSmartMemoryCycleWindowState(t *testing.T) {
	tests := []struct {
		name            string
		record          string
		unrecorded      string
		windowOpening   bool
		foregroundKnown bool
		foreground      bool
		wantReclaim     bool
	}{
		{name: "confirmed headless", wantReclaim: true},
		{name: "headless alongside another instance", unrecorded: "other", wantReclaim: true},
		{name: "window still opening", windowOpening: true},
		{name: "window PID record missing", unrecorded: "ours"},
		{name: "PID record malformed", record: "malformed"},
		{name: "PID record unreadable", record: "unreadable"},
		{name: "snapshot unavailable", unrecorded: "snapshot error"},
		{name: "window ownership unreadable", unrecorded: "ownership error"},
		{name: "window ownership unconfirmed", unrecorded: "unknown args"},
		{name: "recorded ownership unconfirmed", record: "unverified"},
		{name: "recorded window foreground", record: "valid", foregroundKnown: true, foreground: true},
		{name: "recorded window focus unknown", record: "valid"},
		{name: "recorded window background", record: "valid", foregroundKnown: true, wantReclaim: true},
		{name: "recorded window background with unrecorded viewer", record: "valid", unrecorded: "ours", foregroundKnown: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := nextInstance(t, m)
			started := time.Now().Add(-time.Minute)
			q := fakeProcessAt(900, started)
			viewer := windowProgramFor(i, started.Add(time.Second))
			w := bootWatch{m: m, i: i, q: q}
			console := m.Root.Ports().Console(i)
			var processes []host.ProcessCounters
			switch tt.record {
			case "valid", "unverified":
				validWindowRecord(t, m, i, viewer, console, q)
				processes = append(processes, host.ProcessCounters{PID: viewer.PID, Created: viewer.Created, Name: viewer.Name})
			case "malformed":
				writeTestFile(t, m.windowRecordPath(i), "{")
			case "unreadable":
				if err := os.Mkdir(m.windowRecordPath(i), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tt.windowOpening {
				lock, ok, err := host.TryLock(m.lockPath(i, "window"))
				if err != nil || !ok {
					t.Fatalf("window lock: ok=%v err=%v", ok, err)
				}
				t.Cleanup(lock.Unlock)
			}
			if tt.unrecorded != "" && tt.unrecorded != "snapshot error" {
				processes = append(processes, host.ProcessCounters{PID: viewer.PID + 1, Created: viewer.Created, Name: viewer.Name})
			}
			f := &windowFakes{
				image: func(host.Process) (string, error) { return emuwindow.Exe(m.Root), nil },
				cmdline: func(p host.Process) ([]string, error) {
					if p.PID == viewer.PID {
						if tt.record == "unverified" {
							return nil, os.ErrPermission
						}
						return emuwindow.Args(root.AvdName(i), console, m.Root.AdbServerPort()), nil
					}
					switch tt.unrecorded {
					case "ownership error":
						return nil, os.ErrPermission
					case "unknown args":
						return []string{emuwindow.Exe(m.Root)}, nil
					case "other":
						return emuwindow.Args(root.AvdName(i+1), m.Root.Ports().Console(i+1), m.Root.AdbServerPort()), nil
					default:
						return emuwindow.Args(root.AvdName(i), console, m.Root.AdbServerPort()), nil
					}
				},
			}
			f.install(t)
			snapshot, windowState := smartMemoryProcessSnapshot, smartMemoryWindowState
			t.Cleanup(func() { smartMemoryProcessSnapshot, smartMemoryWindowState = snapshot, windowState })
			smartMemoryProcessSnapshot = func() ([]host.ProcessCounters, error) {
				if tt.unrecorded == "snapshot error" {
					return nil, os.ErrPermission
				}
				return processes, nil
			}
			smartMemoryWindowState = func(pid uint32) (host.WindowState, error) {
				if pid != viewer.PID {
					t.Fatalf("window state queried for unverified PID %d", pid)
				}
				return host.WindowState{Windows: 1, ForegroundKnown: tt.foregroundKnown, Foreground: tt.foreground}, nil
			}

			var probes, gc, trims int
			runSmartMemoryCycle(&smartMemorySchedule{}, false, smartMemoryOps{
				active:     func() bool { return true },
				background: w.smartMemoryBackground,
				shell: func(body string, _ time.Duration) string {
					if strings.Contains(body, "smart-idle") {
						probes++
						return "smart-idle"
					}
					gc++
					return "smart-gc 100"
				},
				trim: func(bool) { trims++ },
			})
			want := 0
			if tt.wantReclaim {
				want = 1
			}
			if probes != want || gc != want || trims != want {
				t.Fatalf("probes=%d GC=%d trims=%d, want %d each", probes, gc, trims, want)
			}
		})
	}
}
