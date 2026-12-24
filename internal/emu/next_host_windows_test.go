//go:build windows

package emu

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu/diag"
	"modavd/internal/emu/hostsched"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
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
// host, the persistent settings, the clock source recorded. A first boot, a later one, a take-over and a boot without
// root alike; without the process there is nothing to tune.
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
			var log []string
			m := New(r, logx.New(func(_ logx.Level, msg string) { log = append(log, msg) }))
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
			m.ADB.Exec = func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
				if strings.Contains(strings.Join(args, " "), "current_clocksource") {
					fmt.Fprint(stdout, "tsc\n---\ntsc hpet acpi_pm\n---\nx86_64\n")
				}
				return f.exec(ctx, args, stdout, stderr)
			}
			s := instsettings.Defaults()
			clock := diag.ClocksourceScript
			if tc.noRoot {
				s.NextKernelSU = "off"
				clock = diag.NextClocksourceScript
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
			if n := f.countExact(persistentSettingsCommand); n != 1 {
				t.Errorf("persistent settings written %d times, want 1: %q", n, f.cmds)
			}
			if n := f.countExact(nextADBAuthExpiryCommand); n != 1 {
				t.Errorf("adb authorization expiry disabled %d times, want 1: %q", n, f.cmds)
			} else if after, before := f.index(nextADBAuthExpiryCommand), f.index(persistentSettingsCommand); before < 0 || after <= before {
				t.Errorf("adb authorization expiry must be disabled after persistent settings: settings %d, auth %d", before, after)
			}
			if n := f.countExact(clock); n != 1 {
				t.Errorf("clock source read %d times, want 1: %q", n, f.cmds)
			}
			if b, err := os.ReadFile(m.clocksourcePath(i)); err != nil || !strings.Contains(string(b), `"clocksource":"tsc"`) {
				t.Errorf("clock source record: %s, %v", b, err)
			}
			if !slices.ContainsFunc(log, func(line string) bool { return strings.Contains(line, "客体时钟源: tsc") }) {
				t.Errorf("clock source not logged: %q", log)
			}
		})
	}
}

// A boot that ends in a KernelSU restart is not tuned and not recorded: the next one is.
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
	if len(*tuned) != 0 || f.count("clocksource") != 0 || f.countExact(persistentSettingsCommand) != 0 {
		t.Errorf("restart boot: tuned %q, commands %q", *tuned, f.cmds)
	}
}

// A failed settings write is a warning, as on classic.
func TestAfterBootNextPersistentSettingsFailure(t *testing.T) {
	r, _ := portPlanRoot(t)
	var warnings []string
	m := New(r, logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	}))
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fastDebloatWait(t)
	fakeNextQemu(t)
	recordNextTune(t)
	f := &nextBootFake{fail: []string{"network_watchlist_enabled"}}
	m.ADB.Exec = f.exec
	if _, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatalf("a failed settings write ended the boot: %v", err)
	}
	if !slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, "关闭 NetworkWatchlistService 失败") }) {
		t.Errorf("no warning: %q", warnings)
	}
}

// Expiry of the adb authorization is optional boot work: the boot continues and the next boot tries again.
func TestAfterBootNextADBAuthSettingFailure(t *testing.T) {
	r, _ := portPlanRoot(t)
	var warnings []string
	m := New(r, logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	}))
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fastDebloatWait(t)
	fakeNextQemu(t)
	recordNextTune(t)
	f := &nextBootFake{fail: []string{"adb_allowed_connection_time"}}
	m.ADB.Exec = f.exec
	if _, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatalf("a failed adb authorization setting ended the boot: %v", err)
	}
	if f.countExact(nextADBAuthExpiryCommand) != 1 || f.countExact(persistentSettingsCommand) != 1 {
		t.Errorf("after a failed optional setting the boot did not try each setting once: %q", f.cmds)
	}
	want := fmt.Sprintf("实例 %d 设置 adb 授权不过期失败（settings put global adb_allowed_connection_time 0，退出码 1）：无输出；下次开机会继续尝试", inst.Index)
	if !slices.Contains(warnings, want) {
		t.Errorf("warnings = %q, want %q", warnings, want)
	}
	if after := f.index("settings --user 0 get secure modavd_refresh_rate_backup"); after < 0 || after <= f.index(nextADBAuthExpiryCommand) {
		t.Errorf("later boot tuning did not run after the failed optional setting: index %d, commands %q", after, f.cmds)
	}
}

// Cancellation after the guest call is not a failed optional setting: no
// misleading warning may be emitted, and a later call with that ctx is a no-op.
func TestAfterBootNextADBAuthSettingCancellationDoesNotWarn(t *testing.T) {
	r, _ := portPlanRoot(t)
	var warnings []string
	m := New(r, logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	}))
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	f := &nextBootFake{fail: []string{"adb_allowed_connection_time"}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	m.ADB.Exec = func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
		calls++
		code := f.exec(ctx, args, stdout, stderr)
		cancel()
		return code
	}
	m.disableNextADBAuthExpiry(ctx, inst.Index)
	if calls != 1 || f.countExact(nextADBAuthExpiryCommand) != 1 || ctx.Err() == nil {
		t.Fatalf("first call = %d Execs, %d expiry commands, ctx err %v; want the one command canceled", calls, f.countExact(nextADBAuthExpiryCommand), ctx.Err())
	}
	if slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, "设置 adb 授权不过期失败") }) {
		t.Fatalf("cancellation emitted a misleading setting failure warning: %q", warnings)
	}
	m.disableNextADBAuthExpiry(ctx, inst.Index)
	if calls != 1 {
		t.Fatalf("an already canceled call still executed the guest setting: %d Execs", calls)
	}
}

// The real calls on a live process: the qemu of this boot ends up above normal, and a process that is not the one the
// boot saw (its start time differs) is left alone.
func TestNextHostTuneLiveProcess(t *testing.T) {
	const aboveNormal = 0x8000
	m, inst, q, _, getLog := liveNextCapture(t, false)
	// Not always normal: a child of a process below it starts below it too, as on the CI runners.
	before, err := host.GetPriorityClass(q)
	if err != nil || before == aboveNormal {
		t.Fatalf("at the start: priority 0x%x, %v", before, err)
	}
	stale := q
	stale.Created++
	m.tuneNextHost(inst, stale, true, "", instsettings.Defaults())
	if class, err := host.GetPriorityClass(q); err != nil || class != before {
		t.Fatalf("after a stale identity: priority 0x%x, %v", class, err)
	}
	m.tuneNextHost(inst, q, false, "", instsettings.Defaults())
	if class, err := host.GetPriorityClass(q); err != nil || class != before {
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
