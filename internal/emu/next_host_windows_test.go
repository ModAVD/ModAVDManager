//go:build windows

package emu

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu/hostsched"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/win"
)

// recordNextTune replaces the host scheduling and records what it was asked for.
func recordNextTune(t *testing.T) *[]string {
	t.Helper()
	var calls []string
	saved := nextHostTune
	nextHostTune = func(session hostsched.BootSession, p host.Process, cores int, settings instsettings.Settings) {
		calls = append(calls, fmt.Sprintf("mas_%d pid %d cores %d qos %v log %s", session.Index, p.PID, cores, settings.QoSBoost,
			filepath.Base(session.LogPath)))
	}
	t.Cleanup(func() { nextHostTune = saved })
	return &calls
}

// What every completed boot of the new engine gets as a classic one does (ModAVD/ModAVD#821): its qemu tuned on the
// host. A first boot, a later one, a take-over and a boot without root alike; without the process there is nothing to tune.
func TestAfterBootNextEveryBoot(t *testing.T) {
	for _, tc := range []struct {
		name        string
		initialized bool
		mode        bootSetup
		noRoot      bool
		noProcess   bool
	}{
		{name: "first boot", mode: setupLaunched},
		{name: "normal boot", initialized: true, mode: setupLaunched},
		{name: "taken over", initialized: true, mode: setupAdopted},
		{name: "no root", initialized: true, mode: setupLaunched, noRoot: true},
		{name: "no process", initialized: true, mode: setupAdopted, noProcess: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			noQemuProcesses(t)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			if tc.initialized {
				if err := writeInitMetaFixture(m.Root, i, true, "pixel", "", false, "host", nil); err != nil {
					t.Fatal(err)
				}
				m.guestTune().RecordPreinstalledVersion(i)
			}
			fastDebloatWait(t)
			fakeNextQemu(t)
			if tc.noProcess {
				afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return win.Process{}, false, nil }
			}
			tuned := recordNextTune(t)
			f := &nextBootFake{}
			m.ADB.Exec = f.exec
			s := instsettings.Defaults()
			if tc.noRoot {
				s.NextKernelSU = "off"
			}
			logPath := filepath.Join(r.LogsDir(), "mas_boot.log")
			if _, err := m.afterBoot(t.Context(), inst, s, tc.mode, "", time.Time{}, logPath, "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			cores, ok := inst.CPU()
			if !ok {
				t.Fatal("no core count")
			}
			want := []string{fmt.Sprintf("mas_%d pid 4242 cores %d qos true log mas_boot.log", i, cores)}
			if tc.noProcess {
				want = nil
			}
			if !slices.Equal(*tuned, want) {
				t.Errorf("host scheduling: %q, want %q", *tuned, want)
			}
		})
	}
}

// A boot that ends in a KernelSU restart is not tuned: the next one is.
func TestAfterBootNextRestartSkipsHostSteps(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fastDebloatWait(t)
	fakeNextQemu(t)
	tuned := recordNextTune(t)
	f := &nextBootFake{ksuRestart: true}
	m.ADB.Exec = f.exec
	ab, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{})
	if err != nil || !ab.nextRestart {
		t.Fatalf("%+v, %v", ab, err)
	}
	if len(*tuned) != 0 {
		t.Errorf("restart boot: tuned %q", *tuned)
	}
}

// The real calls on a live process: the qemu of this boot ends up above normal, and a process that is not the one the
// boot saw (its start time differs) is left alone.
func TestNextHostTuneLiveProcess(t *testing.T) {
	const normal, aboveNormal = 0x20, 0x8000
	m, inst, q, _, getLog := liveNextCapture(t, false)
	stale := q
	stale.Created++
	m.tuneNextHost(inst, stale, true, "", instsettings.Defaults())
	if class, err := host.GetPriorityClass(q); err != nil || class != normal {
		t.Fatalf("after a stale identity: priority 0x%x, %v", class, err)
	}
	m.tuneNextHost(inst, q, false, "", instsettings.Defaults())
	if class, err := host.GetPriorityClass(q); err != nil || class != normal {
		t.Fatalf("not running: priority 0x%x, %v", class, err)
	}
	m.tuneNextHost(inst, q, true, "", instsettings.Defaults())
	if class, err := host.GetPriorityClass(q); err != nil || class != aboveNormal {
		t.Fatalf("priority 0x%x, %v; log:\n%s", class, err, getLog())
	}
	if !strings.Contains(getLog(), "优先级高于正常") {
		t.Errorf("not logged:\n%s", getLog())
	}
}
