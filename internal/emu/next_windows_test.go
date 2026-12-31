//go:build windows

// Next integration tests for per-instance options and the host services bound to each boot.
package emu

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/diag"
	"modavd/internal/emu/hostsched"
	emuwatch "modavd/internal/emu/watch"
	emuwindow "modavd/internal/emu/window"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/win"
	"modavd/internal/windowfps"
)

// ==================== next_host_windows_test.go ====================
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
			m := New(r, logx.New(lockedSink(func(_ logx.Level, msg string) { log = append(log, msg) })))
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

// A slow Wi-Fi query must neither block the local setup nor outlive it.
func TestAfterBootNextOverlapsNetwork(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if err := writeInitMetaFixture(m.Root, inst.Index, true, "pixel", "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	m.guestTune().RecordPreinstalledVersion(inst.Index)
	fakeNextQemu(t)
	recordNextTune(t)
	f := &nextBootFake{}
	network, local, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	m.ADB.Exec = func(c context.Context, args []string, stdout, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		switch {
		case strings.Contains(cmd, "cmd wifi list-networks"):
			close(network)
			select {
			case <-release:
			case <-c.Done():
				return 1
			}
			fmt.Fprintln(stdout, "saved")
			return 0
		case strings.Contains(cmd, nextADBAuthExpiryCommand):
			close(local)
		}
		return f.exec(c, args, stdout, stderr)
	}
	done := make(chan error, 1)
	capture := make(chan struct{})
	go func() {
		_, err := m.afterBootNext(ctx, inst, setupLaunched, "", "", &progressor{}, true, instsettings.Defaults(), func() {
			close(capture)
		})
		done <- err
	}()
	for _, started := range []chan struct{}{network, local, capture} {
		select {
		case <-started:
		case err := <-done:
			t.Fatalf("setup returned before both steps started: %v", err)
		case <-ctx.Done():
			<-done
			t.Fatal("network and local setup did not overlap")
		}
	}
	select {
	case err := <-done:
		t.Fatalf("setup returned with Wi-Fi pending: %v", err)
	default:
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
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
	m := New(r, logx.New(lockedSink(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	})))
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
	m := New(r, logx.New(lockedSink(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	})))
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
	m := New(r, logx.New(lockedSink(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	})))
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

// ==================== next_logcat_windows_test.go ====================
// Copyright 2026 ClozyA
func liveNextCapture(t *testing.T, rootOff bool) (*Manager, *avd.Instance, win.Process, string, func() string) {
	t.Helper()
	r, adbLog := portPlanRoot(t)
	var logMu sync.Mutex
	var managerLog strings.Builder
	m := New(r, logx.New(lockedSink(func(level logx.Level, msg string) {
		logMu.Lock()
		fmt.Fprintf(&managerLog, "%v %s\n", level, msg)
		logMu.Unlock()
	})))
	getLog := func() string {
		logMu.Lock()
		defer logMu.Unlock()
		return managerLog.String()
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("manager log:\n%s", getLog())
		}
	})
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if rootOff {
		writeTestFile(t, instsettings.Path(inst.Dir), "[guest]\nnext_kernelsu = \"off\"\n")
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	copyTestExe(t, filepath.Join(r.Dir, "tools", "modavd.exe"))
	q := fakeQemu(t, filepath.Join(r.Dir, "engine", "emulator", "bin"), inst.Index, r.Ports().Console(inst.Index), false, inst.Dir)
	writeNextRuntime(t, adb.NextDiscoveryDir(r), q.PID,
		fmt.Sprintf(nextRuntimeIni, r.Ports().Adb(inst.Index), r.Ports().Console(inst.Index), inst.Dir, r.Ports().Console(inst.Index)+2),
		time.Now().Add(time.Second))
	gate := filepath.Join(r.Dir, "stream-gate")
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeLogcatStreamEnv, gate)
	t.Cleanup(func() {
		q.Kill()
		q.Wait(time.Second)
		waitLogcatTest(t, func() bool { return !m.lockHeld(inst.Index, "logcat") })
	})
	return m, inst, q, adbLog, getLog
}

func TestAfterBootNextStartsOrdinaryLogcat(t *testing.T) {
	for _, tc := range []struct {
		name        string
		rootOff     bool
		initialized bool
		failEarly   bool
	}{
		{name: "rooted", rootOff: false},
		{name: "rootless", rootOff: true},
		{name: "initialized", initialized: true},
		{name: "early helper unavailable", initialized: true, failEarly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fastDebloatWait(t)
			m, inst, q, _, _ := liveNextCapture(t, tc.rootOff)
			if tc.failEarly {
				// Make the helper available only after the first start failed.
				exe := filepath.Join(m.Root.Dir, "tools", "modavd.exe")
				if err := os.Rename(exe, exe+".pending"); err != nil {
					t.Fatal(err)
				}
				m.Log = logx.New(lockedSink(func(_ logx.Level, msg string) {
					if strings.Contains(msg, "客体日志落盘没起来") {
						if err := os.Rename(exe+".pending", exe); err != nil {
							t.Error(err)
						}
					}
				}))
			}
			if tc.initialized {
				if err := writeInitMetaFixture(m.Root, inst.Index, true, "pixel", "", false, "host", nil); err != nil {
					t.Fatal(err)
				}
				m.guestTune().RecordPreinstalledVersion(inst.Index)
			}
			writeNextLauncherAPK(t, m)
			writeMinimalAPK(t, m.Root.ImeAPK(), hostImePackage, nextHostImeMinVersion)
			f := &nextBootFake{}
			m.ADB.Exec = f.exec
			settings := instsettings.Defaults()
			if tc.rootOff {
				settings.NextKernelSU = "off"
			}
			ab, err := m.afterBoot(t.Context(), inst, settings, setupLaunched, avd.OrientationLandscape, time.Time{}, "", "", &progressor{})
			if err != nil {
				t.Fatalf("afterBoot: %v", err)
			}
			if ab.LogcatFile == "" || !strings.HasPrefix(filepath.Base(ab.LogcatFile), "logcat-mas_6-") {
				t.Fatalf("LogcatFile = %q, want active logcat file", ab.LogcatFile)
			}
			if tc.initialized && f.count("logcat -b all -G") != 1 {
				t.Fatal("the setup must configure the guest log buffer exactly once")
			}
			if tc.initialized {
				rotate := f.index("wm user-rotation lock")
				if rotate < 0 || rotate >= f.index("logcat -b all -G") {
					t.Fatal("log buffer setup must follow orientation")
				}
			}
			state, err := m.readCaptureState(inst.Index)
			if err != nil || state.Enabled || state.Since != "" {
				t.Fatalf("capture state = %+v / %v, want ordinary capture", state, err)
			}
			client, ok := m.ownedCapture(inst.Index, state)
			if !ok {
				t.Fatal("owned logcat client missing")
			}
			args, err := client.CommandLine()
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(args, " ")
			if !strings.Contains(joined, "main,system,crash,events") || strings.Contains(joined, "kernel") || strings.Contains(joined, "su 0") {
				t.Fatalf("unexpected ordinary capture args: %s", joined)
			}
			waitLogcatTest(t, func() bool {
				return logcatTestContains(m.Root.LogsDir(), inst.Index, "sequence=000014 payload=abcdefghijk\n", 3)
			})
			if err := q.Kill(); err != nil || !q.Wait(time.Second) {
				t.Fatalf("stop fake qemu: %v", err)
			}
			waitLogcatTest(t, func() bool { return !m.lockHeld(inst.Index, "logcat") })
			if busy, gone := fileInUse(ab.LogcatFile); busy || gone {
				t.Fatalf("logcat file after qemu exit: busy=%t gone=%t", busy, gone)
			}
		})
	}
}

func TestAfterBootNextSkipsLogcatOnRestart(t *testing.T) {
	fastDebloatWait(t)
	m, inst, _, _, _ := liveNextCapture(t, false)
	f := &nextBootFake{ksuRestart: true}
	m.ADB.Exec = f.exec
	ab, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape, time.Time{}, "", "", &progressor{})
	if err != nil {
		t.Fatalf("afterBoot: %v", err)
	}
	if !ab.nextRestart || ab.LogcatFile != "" || m.lockHeld(inst.Index, "logcat") {
		t.Fatalf("restart boot started logcat: nextRestart=%t logcat=%q lock=%t", ab.nextRestart, ab.LogcatFile, m.lockHeld(inst.Index, "logcat"))
	}
}

func TestNextDiagnosticSwitchKeepsOrdinaryCaptureAndReregister(t *testing.T) {
	m, inst, _, adbLog, _ := liveNextCapture(t, false)
	ctx := context.Background()
	i := inst.Index
	serial := m.Root.Ports().Serial(i)
	port := strconv.Itoa(m.Root.AdbServerPort())

	if path := m.ensureLogcat(ctx, i); path == "" {
		t.Fatal("ordinary capture did not start for Next")
	}
	assertMode := func(wantEnabled bool) {
		t.Helper()
		state, err := m.readCaptureState(i)
		if err != nil || state.Enabled != wantEnabled {
			t.Fatalf("capture state = %+v / %v, want enabled=%t", state, err, wantEnabled)
		}
		client, ok := m.ownedCapture(i, state)
		if !ok {
			t.Fatal("owned capture client missing")
		}
		args, err := client.CommandLine()
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Join(args, " ")
		if wantEnabled != strings.Contains(all, "main,system,crash,events,kernel") {
			t.Fatalf("wrong buffers for enabled=%t: %s", wantEnabled, all)
		}
		if wantEnabled != strings.Contains(all, "shell su 0 logcat") {
			t.Fatalf("wrong root logcat for enabled=%t: %s", wantEnabled, all)
		}
	}

	assertMode(false)
	if _, err := m.SetDiagnostics(ctx, i, true); err != nil {
		t.Fatalf("enable diagnostics: %v", err)
	}
	assertMode(true)
	if _, err := m.SetDiagnostics(ctx, i, false); err != nil {
		t.Fatalf("disable diagnostics: %v", err)
	}
	// Turning diagnostics off on Next must keep ordinary capture running instead of stopping it.
	assertMode(false)

	raw, err := os.ReadFile(adbLog)
	if err != nil {
		t.Fatal(err)
	}
	var last32M, last16MOnly int = -1, -1
	for idx, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var args []string
		if json.Unmarshal([]byte(line), &args) != nil {
			continue
		}
		cmd := strings.Join(args, " ")
		if strings.Contains(cmd, "logcat -b \"$b\" -G 32M") {
			last32M = idx
		}
		if strings.Contains(cmd, "logcat -b all -G 16M") && !strings.Contains(cmd, "32M") {
			last16MOnly = idx
		}
	}
	if last32M < 0 || last16MOnly <= last32M {
		t.Fatalf("guest buffers were not restored to 16M after 32M: last32M=%d last16MOnly=%d", last32M, last16MOnly)
	}

	// Restart private adb server while diagnostics is off and verify LogcatAfterReregister
	// reconnects ordinary capture to the new server.
	oldServer := m.privateServerProcess()
	if oldServer.PID == 0 || oldServer.Kill() != nil || !oldServer.Wait(time.Second) {
		t.Fatal("fake private adb server did not stop")
	}
	startFake(t, m.Root.AdbExe(), "server", m.Root.AdbServerPort())
	newServer := m.privateServerProcess()
	if newServer.PID == 0 || newServer.PID == oldServer.PID && newServer.Created == oldServer.Created {
		t.Fatalf("new private server did not replace old: old=%+v new=%+v", oldServer, newServer)
	}
	m.logcatAfterReregister(serial)
	state, err := m.readCaptureState(i)
	if err != nil || state.Enabled || state.ServerPID != newServer.PID || state.ServerCreated != newServer.Created {
		t.Fatalf("reregister did not reconnect ordinary capture: state=%+v err=%v server=%+v", state, err, newServer)
	}
	if _, ok := m.ownedCapture(i, state); !ok {
		t.Fatal("reregistered ordinary capture is not owned")
	}

	// An independent logcat client on the same server/serial must stay alive across reregister.
	foreign, err := win.StartDetached(m.Root.AdbExe(), []string{"-P", port, "-s", serial, "logcat", "-d", "-b", "all"}, win.StartOptions{Env: m.ADB.Env()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { endProcesses([]win.Process{foreign}, time.Second) })
	m.logcatAfterReregister(serial)
	if !foreign.Alive() {
		t.Fatal("reregister killed an independent logcat client")
	}
}

func TestNextRootlessStaleDiagnosticsUsesOrdinaryLogcat(t *testing.T) {
	m, inst, _, adbLog, getLog := liveNextCapture(t, true)
	ctx := context.Background()
	i := inst.Index
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
		"diagnostics":      jsonord.NewBool(true),
		"diagnosticsSince": jsonord.NewString("2026-12-22T00:00:00Z"),
	}); err != nil {
		t.Fatal(err)
	}
	if path := m.ensureLogcat(ctx, i); path == "" {
		t.Fatal("rootless Next with stale diagnostics did not start ordinary capture")
	}
	state, err := m.readCaptureState(i)
	if err != nil || state.Enabled || state.Since != "" {
		t.Fatalf("capture state = %+v / %v, want ordinary capture", state, err)
	}
	client, ok := m.ownedCapture(i, state)
	if !ok {
		t.Fatal("owned capture client missing")
	}
	args, err := client.CommandLine()
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(args, " ")
	if !strings.Contains(all, "main,system,crash,events") || strings.Contains(all, "kernel") || strings.Contains(all, "su 0") {
		t.Fatalf("rootless Next ran privileged logcat: %s", all)
	}
	if raw, err := os.ReadFile(adbLog); err == nil && (strings.Contains(string(raw), "dmesg") || strings.Contains(string(raw), "su 0")) {
		t.Fatalf("rootless Next ran privileged adb commands:\n%s", raw)
	}
	m.logcatAfterReregister(m.Root.Ports().Serial(i))
	if logs := getLog(); strings.Contains(logs, "恢复日志缓冲区失败") || strings.Contains(logs, "尚未恢复") {
		t.Fatalf("unexpected warnings on rootless reregister:\n%s", logs)
	}
	// Disabling stale diagnostics on a running rootless Next instance succeeds and keeps ordinary capture running.
	if _, err := m.SetDiagnostics(ctx, i, false); err != nil {
		t.Fatalf("disable stale diagnostics on rootless Next: %v", err)
	}
	afterOff, err := m.readCaptureState(i)
	if err != nil || afterOff.Enabled {
		t.Fatalf("after disable stale diagnostics: state=%+v err=%v", afterOff, err)
	}
	if _, ok := m.ownedCapture(i, afterOff); !ok {
		t.Fatal("ordinary capture stopped after disabling stale diagnostics on rootless Next")
	}
}

func TestNextBootRecordRootOffUsesOrdinaryLogcat(t *testing.T) {
	// modavd.toml has next_kernelsu = auto, but the running QEMU launched with NextRootOff=true.
	m, inst, q, adbLog, _ := liveNextCapture(t, false)
	ctx := context.Background()
	i := inst.Index
	m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA, NextRootOff: true})
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
		"diagnostics":      jsonord.NewBool(true),
		"diagnosticsSince": jsonord.NewString("2026-12-22T00:00:00Z"),
	}); err != nil {
		t.Fatal(err)
	}
	if path := m.ensureLogcat(ctx, i); path == "" {
		t.Fatal("boot-record rootless Next did not start ordinary capture")
	}
	state, err := m.readCaptureState(i)
	if err != nil || state.Enabled || state.Since != "" {
		t.Fatalf("capture state = %+v / %v, want ordinary capture", state, err)
	}
	client, ok := m.ownedCapture(i, state)
	if !ok {
		t.Fatal("owned capture client missing")
	}
	args, err := client.CommandLine()
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(args, " ")
	if !strings.Contains(all, "main,system,crash,events") || strings.Contains(all, "kernel") || strings.Contains(all, "su 0") {
		t.Fatalf("boot-record rootless Next ran privileged logcat: %s", all)
	}
	if raw, err := os.ReadFile(adbLog); err == nil && (strings.Contains(string(raw), "dmesg") || strings.Contains(string(raw), "su 0")) {
		t.Fatalf("boot-record rootless Next ran privileged adb commands:\n%s", raw)
	}
}

func TestNextExternalLogcatNotDuplicated(t *testing.T) {
	m, inst, _, _, getLog := liveNextCapture(t, false)
	i := inst.Index
	serial := m.Root.Ports().Serial(i)
	foreign, err := win.StartDetached(m.Root.AdbExe(), logcatArgs(m.Root.AdbServerPort(), serial), win.StartOptions{Env: m.ADB.Env()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { foreign.Kill(); foreign.Wait(time.Second) })
	if got := m.ensureLogcat(context.Background(), i); got != "" {
		t.Fatalf("ensureLogcat adopted unknown external capture: %q", got)
	}
	if !foreign.Alive() || m.lockHeld(i, "logcat") {
		t.Fatalf("external capture disturbed or helper started: alive=%t lock=%t", foreign.Alive(), m.lockHeld(i, "logcat"))
	}
	clients, err := m.findLogcatProcesses(serial)
	if err != nil || len(clients) != 1 || clients[0].PID != foreign.PID {
		t.Fatalf("clients = %v / %v, want only external %d", clients, err, foreign.PID)
	}
	if strings.Contains(getLog(), "未接管") {
		t.Fatalf("ordinary mode emitted diagnostic external-capture warning:\n%s", getLog())
	}
	// Turning diagnostics on while an external capture runs warns and leaves the external process untouched.
	on := true
	res, err := m.Update(context.Background(), i, UpdateRequest{Diagnostics: &on})
	if err != nil || !res.Instance.Diagnostics || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "未接管") {
		t.Fatalf("enable diagnostics with external capture = %+v / %v", res, err)
	}
	if !foreign.Alive() || m.lockHeld(i, "logcat") {
		t.Fatalf("enabling diagnostics disturbed external capture or started helper: alive=%t lock=%t", foreign.Alive(), m.lockHeld(i, "logcat"))
	}
}

// ==================== device_profiles_windows_test.go ====================
func TestNextDeviceProfileUpdate(t *testing.T) {
	m, _ := opsTestManager(t)
	inst := nextBootInstance(t, m, CreateRequest{})
	update := func(profile string) (*UpdateResult, error) {
		return m.Update(t.Context(), inst.Index, UpdateRequest{DeviceProfile: &profile})
	}
	res, err := update("xiaomi-18")
	if err != nil || res.Instance.Config.DeviceProfile != "xiaomi-18" || res.Applied["device_profile"] != "xiaomi-18" {
		t.Fatalf("update = %+v, %v", res, err)
	}
	if _, err := update("pixel-11-pro reboot"); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("invalid preset accepted: %v", err)
	}
	in, err := m.instance(inst.Index)
	if err != nil || in.DeviceProfile() != "xiaomi-18" {
		t.Fatalf("invalid update changed saved settings: %+v %v", in, err)
	}
	if err := os.WriteFile(instsettings.Path(inst.Dir), []byte("[guest]\nnext_kernelsu = 'off'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	opts, err := m.DeviceOptions(t.Context(), inst.Index)
	if err != nil || opts.ProfileAvailable {
		t.Fatalf("option allowed with KernelSU off: %+v, %v", opts, err)
	}
	if _, err := update("galaxy-a08"); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("changed preset with KernelSU off: %v", err)
	}
	res, err = update(avd.DefaultDeviceProfile)
	if err != nil || res.Instance.Config.DeviceProfile != avd.DefaultDeviceProfile {
		t.Fatalf("restore default: %+v, %v", res, err)
	}
}

func TestNextFrameGenerationUpdate(t *testing.T) {
	m, _ := opsTestManager(t)
	inst := nextBootInstance(t, m, CreateRequest{})
	str := func(s string) *string { return &s }
	three := 3
	if cfg := func() InstanceConfig {
		in, _ := m.instance(inst.Index)
		return instanceConfig(in, m.Root.InstanceMeta(inst.Index), instsettings.Defaults())
	}(); cfg.FrameGeneration != "off" || cfg.SuperResolution != "off" {
		t.Fatalf("a new instance: %+v", cfg)
	}
	res, err := m.Update(t.Context(), inst.Index, UpdateRequest{FrameGeneration: framegen.Change{Backend: str("xess"), Multiplier: &three, Upscale: str("1440p")}})
	if err != nil || res.AppliesNextBoot || res.Applied["frame_generation"] != "xess" || res.Applied["frame_multiplier"] != 3 || res.Applied["super_resolution"] != "1440p" {
		t.Fatalf("update: %+v, %v", res, err)
	}
	if cfg := res.Instance.Config; cfg.FrameGeneration != "xess" || cfg.FrameMultiplier != 3 || cfg.SuperResolution != "1440p" {
		t.Fatalf("config: %+v", cfg)
	}
	if _, err := m.Update(t.Context(), inst.Index, UpdateRequest{FrameGeneration: framegen.Change{Backend: str("auto")}}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("unknown backend: %v", err)
	}
	if got := framegen.FromMeta(m.Root.InstanceMeta(inst.Index)).Backend; got != "xess" {
		t.Fatalf("a refused change was saved: %s", got)
	}
}

// ==================== window_fps_windows_test.go ====================
func TestNextWindowFPSUpdate(t *testing.T) {
	m, _ := opsTestManager(t)
	inst := nextBootInstance(t, m, CreateRequest{})
	for _, on := range []bool{true, false} {
		res, err := m.Update(t.Context(), inst.Index, UpdateRequest{ShowWindowFPS: &on})
		if err != nil || res.Applied["show_window_fps"] != on || res.Instance.Config.ShowWindowFPS != on || res.AppliesNextBoot {
			t.Fatalf("update %t = %+v, %v", on, res, err)
		}
		if got := windowfps.Enabled(m.Root.InstanceMeta(inst.Index)); got != on {
			t.Fatalf("saved preference = %t, want %t", got, on)
		}
	}

	i := 4
	spec, ok := engine.For(engine.Classic)
	if !ok {
		t.Fatal("Classic fixture spec missing")
	}
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(t.Context(), CreateRequest{Engine: engine.Classic, Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := m.Update(t.Context(), i, UpdateRequest{ShowWindowFPS: &on}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("Classic accepted the FPS overlay: %v", err)
	}
	if windowfps.Enabled(m.Root.InstanceMeta(i)) {
		t.Fatal("refused update still saved the preference")
	}
}

// ==================== smart_memory_windows_test.go ====================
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
			active := false
			memory := emuwatch.SmartMemory{
				Active:     func() bool { return active },
				Background: w.smartMemoryBackground,
				Shell: func(body string, _ time.Duration) string {
					if strings.Contains(body, "smart-idle") {
						probes++
						return "smart-idle"
					}
					gc++
					return "smart-gc 100"
				},
				Trim: func(bool) { trims++ },
			}
			const bootID = "11111111-2222-3333-4444-555555555555"
			// Skip startup GC so only the periodic window checks are observed.
			memory.Tick(started, bootID)
			active = true
			memory.Tick(started.Add(2*time.Minute), bootID)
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

// TestUpdateClearsNamesOfAnEarlierVersion: the change goes to modavd.toml under the start lock, and the answer and the
// next query have it.
func TestUpdateClearsNamesOfAnEarlierVersion(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	inst.Config.Set("modavd.soc_model", "Old CPU")
	inst.Config.Set("modavd.gl_vendor", "Old vendor")
	if err := avd.WriteIni(avd.ConfigPath(r, i), inst.Config); err != nil {
		t.Fatal(err)
	}
	none := ""
	req := UpdateRequest{DeviceNames: avd.DeviceNames{SoCModel: &none}}
	lock, err := m.watchStartLock(i)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Update(t.Context(), i, req); errs.CodeOf(err) != errs.Busy {
		t.Errorf("while the instance starts: %v", err)
	}
	lock.Unlock()
	res, err := m.Update(t.Context(), i, req)
	if err != nil {
		t.Fatal(err)
	}
	if c := res.Instance.Config; c.SoCModel != nil || c.GLVendor == nil || *c.GLVendor != "Old vendor" || res.Applied["soc_model"] != "" {
		t.Errorf("%+v, applied %v", c.DeviceNames, res.Applied)
	}
	backend := engine.GraphicsVulkan
	if _, err := m.Update(t.Context(), i, UpdateRequest{GraphicsBackend: &backend}); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("a graphics backend on Windows: %v", err)
	}
}

func TestCCDNextUpdate(t *testing.T) {
	m, _ := opsTestManager(t)
	in := nextBootInstance(t, m, CreateRequest{})
	i := in.Index
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	before, err := m.Info(t.Context(), i)
	if err != nil {
		t.Fatal(err)
	}
	bad := "999"
	cpu := 2
	if _, err := m.Update(t.Context(), i, UpdateRequest{CCDAffinity: &bad, CPU: &cpu}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("accepted invalid CCD: %v", err)
	}
	fresh, err := m.Info(t.Context(), i)
	if err != nil || fresh.Config.CPU != before.Config.CPU || fresh.Config.CCDAffinity != before.Config.CCDAffinity {
		t.Fatal("partial change", err)
	}
	// A saved group can outlive its original host. Reset must remain possible.
	if err := instsettings.Save(in.Dir, engine.Next, [][2]string{{instsettings.KeyCCDAffinity, "12"}}); err != nil {
		t.Fatal(err)
	}
	fresh, err = m.Info(t.Context(), i)
	if err != nil || fresh.Config.CCDAffinity != "12" || fresh.CCD != nil {
		t.Fatal("missing offline preference", err)
	}
	reset, invalidCPU := "auto", 0
	if _, err := m.Update(t.Context(), i, UpdateRequest{CCDAffinity: &reset, CPU: &invalidCPU}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("accepted invalid CPU: %v", err)
	}
	if saved, _ := instsettings.Load(in.Dir, nil); saved.CCDAffinity != "12" {
		t.Fatal("failed hardware edit changed the saved CCD policy")
	}
	if res, err := m.Update(t.Context(), i, UpdateRequest{CCDAffinity: &reset, CPU: &cpu}); err != nil || res.Applied["ccd_affinity"] != reset || res.Instance.Config.CPU != cpu {
		t.Fatalf("combined CPU and CCD update: %+v, %v", res, err)
	}
	modes := []string{"auto"}
	if g := hostsched.CCDOptions(); len(g) > 1 {
		modes = append(modes, "off", "0", "balanced", "1", "auto")
	}
	for _, mode := range modes {
		res, err := m.Update(t.Context(), i, UpdateRequest{CCDAffinity: &mode})
		if err != nil || res.AppliesNextBoot || res.Applied["ccd_affinity"] != mode || len(res.Applied) != 1 || res.Instance.CCD != nil {
			t.Fatalf("set %s: %+v %v", mode, res, err)
		}
		settings, _ := instsettings.Load(in.Dir, nil)
		if settings.CCDAffinity != mode {
			t.Fatal("wrong saved mode", settings.CCDAffinity)
		}
	}
	t.Logf("verified offline choices: %v", modes)
	if err := os.WriteFile(instsettings.Path(in.Dir), []byte("[host\n"), 0600); err != nil {
		t.Fatal(err)
	}
	other := 3
	if _, err := m.Update(t.Context(), i, UpdateRequest{CCDAffinity: &reset, CPU: &other}); err == nil {
		t.Fatal("accepted an unreadable settings file")
	}
	if fresh, err := m.Info(t.Context(), i); err != nil || fresh.Config.CPU != cpu {
		t.Fatal("partial hardware edit on settings failure", err)
	}
}
