//go:build windows

// 合并自：afterboot_lanes_windows_test.go、afterboot_next_test.go、afterboot_test.go、boot_trace_windows_test.go、bootadb_windows_test.go、bootdiag_windows_test.go、bootprogress_windows_test.go、bootready_test.go、bootunauth_windows_test.go、bootwatch_share_test.go、bootwatch_test.go、bosskey_test.go、closing_test.go、e33_window_windows_test.go、early_windows_test.go、gpuenv_windows_test.go、hostwatch_stop_windows_test.go、launch_next_orientation_windows_test.go、launch_next_test.go、launch_test.go、window_next_test.go、window_test.go

package emu

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"modavd/internal/adb"
	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/guesthome"
	"modavd/internal/emu/guesttune"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/emu/hostsched"
	"modavd/internal/emu/precheck"
	emuwatch "modavd/internal/emu/watch"
	emuwindow "modavd/internal/emu/window"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestctl"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/keymap"
	"modavd/internal/lnkfix"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"modavd/internal/win"
	"modavd/internal/win/wintest"
	"modavd/internal/windowrec"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ==================== afterboot_lanes_windows_test.go ====================
// adbLogCommands is the fake adb log as one string per command (its args joined).
func adbLogCommands(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(os.Getenv(fakeAdbLogEnv))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var args []string
		if json.Unmarshal([]byte(line), &args) == nil {
			out = append(out, strings.Join(args, " "))
		}
	}
	return out
}

// adbPortArg is the private adb server port of a command (another root, another port).
var adbPortArg = regexp.MustCompile(`-P [0-9]+ `)

// firstIndex is the index of the first command containing sub, -1 when none.
func firstIndex(cmds []string, sub string) int {
	return slices.IndexFunc(cmds, func(c string) bool { return strings.Contains(c, sub) })
}

// The tuning of an initialized instance runs in lanes: the merged guest shells are sent, the clock source is still
// read after every other step, /sdcard is waited for alongside (and not once more after the setup), and the result is
// the serial one's.
func TestStartLanesKeepOrderAndWaitSDCardAlongside(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	res, err := s.start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	cmds := adbLogCommands(t)
	clock := firstIndex(cmds, "current_clocksource")
	if clock < 0 {
		t.Fatalf("clock source never read: %q", cmds)
	}
	for _, sub := range []string{"svc wifi enable", "hide_error_dialogs", "REQUEST_INSTALL_PACKAGES", "SurfaceFlinger 1004",
		"dirty_expire_centisecs", "page_reporting_order"} {
		if k := firstIndex(cmds, sub); k < 0 || k > clock {
			t.Errorf("%q at %d, clock source at %d", sub, k, clock)
		}
	}
	// the download disk after the data file system is grown (its first round judges the free space), before the
	// resource watch and the display mode preset
	dl := firstIndex(cmds, "modavd-dldisk.sh daemon")
	if grow := firstIndex(cmds, "stat -f -c"); grow < 0 || dl < grow {
		t.Errorf("download disk at %d, data space read at %d", dl, grow)
	}
	for _, sub := range []string{"modavd-reswatch.sh daemon", "modavd-vkmode.sh daemon"} {
		if k := firstIndex(cmds, sub); dl < 0 || k < dl {
			t.Errorf("%q at %d, download disk at %d", sub, k, dl)
		}
	}
	// merged shells
	net := firstIndex(cmds, "svc wifi enable")
	if net < 0 || !strings.Contains(cmds[net], " daemon") || !strings.Contains(cmds[net], statusMarker) {
		t.Errorf("network shell: %q", cmds[max(net, 0)])
	}
	if k := firstIndex(cmds, "hide_error_dialogs"); k < 0 || !strings.Contains(cmds[k], "network_watchlist_enabled 0") {
		t.Errorf("settings shell not merged: %q", cmds)
	}
	// /sdcard: probed before the clock source, never after it
	probes := 0
	for k, c := range cmds {
		if strings.Contains(c, sdcardProbeMarker) {
			probes++
			if k > clock {
				t.Errorf("/sdcard probed after the setup (%d > %d)", k, clock)
			}
		}
	}
	if probes == 0 {
		t.Error("/sdcard never probed")
	}
	if res.FirstBoot {
		t.Errorf("result: %+v", res)
	}
}

// The serial order (a new instance, or afterBootParallel off) sends the same guest commands as the lanes, /sdcard
// after the setup.
func TestStartSerialSendsTheSameCommands(t *testing.T) {
	run := func(parallel bool) (kept []string, res *StartResult) {
		// a subtest each: the fake qemu of one run is gone before the other (it would count against the host's spare)
		t.Run(fmt.Sprintf("parallel=%t", parallel), func(t *testing.T) { kept, res = startCommands(t, parallel) })
		return kept, res
	}
	serial, rs := run(false)
	lanes, rl := run(true)
	if rs == nil || rl == nil {
		t.FailNow()
	}
	if !slices.Equal(serial, lanes) {
		t.Errorf("serial and lanes differ:\nonly serial %q\nonly lanes  %q", minusAll(serial, lanes), minusAll(lanes, serial))
	}
	if rs.HostIME != rl.HostIME || rs.FirstBoot != rl.FirstBoot || (rs.LogcatFile == "") != (rl.LogcatFile == "") {
		t.Errorf("results differ: %+v / %+v", rs, rl)
	}
}

// startCommands runs a start with the lanes on or off and returns the guest commands it sent, sorted, without the
// /sdcard probes.
func startCommands(t *testing.T, parallel bool) ([]string, *StartResult) {
	withVar(t, &afterBootParallel, parallel)
	s := newStartRun(t)
	// Give this guest the whole CPU budget. A fake qemu starting or stopping in
	// another process must not change idlepoll's spare capacity between runs.
	path := avd.ConfigPath(s.m.Root, s.i)
	cfg, err := avd.ReadIni(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Set("hw.cpu.ncore", strconv.Itoa(hostsched.CPUCount(host.L3Groups())))
	if err := avd.WriteIni(path, cfg); err != nil {
		t.Fatal(err)
	}
	setCap(t, time.Hour)
	res, err := s.start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	cmds := adbLogCommands(t)
	if !parallel {
		clock := firstIndex(cmds, "current_clocksource")
		if probe := firstIndex(cmds, sdcardProbeMarker); probe < clock {
			t.Errorf("serial: /sdcard probed at %d, before the setup ended (%d)", probe, clock)
		}
	}
	var kept []string
	for _, c := range cmds {
		if !strings.Contains(c, sdcardProbeMarker) {
			kept = append(kept, adbPortArg.ReplaceAllString(c, "-P N "))
		}
	}
	slices.Sort(kept)
	return kept, res
}

// A stop seen by one lane ends the others at their next step, and the /sdcard wait with them.
func TestWaitSDCardUntilHalts(t *testing.T) {
	s := newStartRun(t)
	t.Setenv(fakeAdbSdcardFailEnv, "1")
	t0 := time.Now()
	calls := 0
	ok := s.m.waitSDCardUntil(context.Background(), s.i, func() bool { calls++; return calls > 2 })
	if ok || time.Since(t0) > 10*time.Second {
		t.Errorf("ok %t after %v", ok, time.Since(t0))
	}
	t.Setenv(fakeAdbSdcardFailEnv, "")
	if !s.m.waitSDCardUntil(context.Background(), s.i, func() bool { return false }) {
		t.Error("a writable /sdcard not seen")
	}
}

func TestCutStatus(t *testing.T) {
	before, status := cutStatus("started 12\n" + statusMarker + "\nwatchers: 34\n")
	if before != "started 12\n" || status != "watchers: 34\n" {
		t.Errorf("%q / %q", before, status)
	}
	if before, status := cutStatus("adb: device offline"); before != "adb: device offline" || status != "" {
		t.Errorf("no marker: %q / %q", before, status)
	}
	if got := withStatus("su 0 sh /x daemon 4", "/x"); got != "su 0 sh /x daemon 4; echo "+statusMarker+"; su 0 sh /x status" {
		t.Errorf("withStatus %q", got)
	}
}

func TestSleepUntilReported(t *testing.T) {
	withVar(t, &bootReportPoll, 10*time.Millisecond)
	t0 := time.Now()
	n := 0
	if !sleepUntilReported(context.Background(), 5*time.Second, func() bool { n++; return n >= 3 }) {
		t.Fatal("false")
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Errorf("not cut short: %v", d)
	}
	t0 = time.Now()
	if !sleepUntilReported(context.Background(), 200*time.Millisecond, func() bool { return false }) {
		t.Fatal("false")
	}
	if d := time.Since(t0); d < 180*time.Millisecond {
		t.Errorf("woke early: %v", d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepUntilReported(ctx, time.Second, func() bool { return false }) {
		t.Error("true after cancel")
	}
}

// The sdcard lane's yes is not taken on trust: /sdcard asked once more after the lanes; when that says no (Android
// restarted under the same QEMU meanwhile), start waits for it again.
func TestStartRechecksSDCardAfterLanes(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	var probes atomic.Int32
	s.m.ADB.Exec = func(c context.Context, args []string, stdout, stderr io.Writer) int {
		code := fakeAdbInProcess(c, args, stdout, stderr)
		if strings.Contains(strings.Join(args, " "), sdcardProbeMarker) && probes.Add(1) == 2 {
			return 1 // the lane's probe said yes, the one after the lanes says no
		}
		return code
	}
	if _, err := s.start(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	cmds := adbLogCommands(t)
	clock := firstIndex(cmds, "current_clocksource")
	last := -1
	for k, c := range cmds {
		if strings.Contains(c, sdcardProbeMarker) {
			last = k
		}
	}
	if n := probes.Load(); n < 3 || last < clock {
		t.Errorf("%d probes, the last at %d, clock source at %d: the stale yes was taken", n, last, clock)
	}
}

// A stop request one lane saw ends the setup even when it is taken back before the lanes are joined (a stop that
// was canceled, QEMU still alive): the skipped steps are not passed off as done.
func TestAfterBootLanesKeepAWithdrawnStop(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	withVar(t, &afterBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return s.q, true, nil })
	shotReady, unlocked := make(chan struct{}), make(chan struct{})
	s.m.ADB.Exec = func(c context.Context, args []string, stdout, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		switch {
		case strings.Contains(cmd, "hide_error_dialogs"):
			// Both callbacks must be running before the stop can make any lane skip a step.
			select {
			case <-shotReady:
			case <-time.After(15 * time.Second):
				t.Error("screenshot lane did not start")
				return 1
			}
			if !s.m.recordStoppedQemu(s.i, s.q) {
				t.Error("could not record the stop")
			}
			l, err := s.m.lock(c, s.i, "stop", time.Second, "正在关机")
			if err != nil {
				t.Error(err)
				close(unlocked)
				return 1
			}
			// The settings lane sees the stop at its next halt. Withdraw it
			// before the screenshot lane finishes this step.
			defer time.AfterFunc(30*time.Millisecond, func() { l.Unlock(); close(unlocked) })
		case strings.Contains(cmd, "SurfaceFlinger 1004"):
			close(shotReady)
			select {
			case <-unlocked:
			case <-time.After(15 * time.Second):
				t.Error("stop was not withdrawn")
				return 1
			}
		}
		return fakeAdbInProcess(c, args, stdout, stderr)
	}
	// an error, not online: the end of a start that writes the setup done is not reached
	if _, err := s.start(context.Background(), nil); err == nil {
		t.Fatal("started as if never stopped")
	}
	select {
	case <-unlocked:
	default:
		t.Fatal("start ended before the stop was withdrawn")
	}
	cmds := adbLogCommands(t)
	for _, sub := range []string{"current_clocksource", "write_cache"} {
		if k := firstIndex(cmds, sub); k >= 0 {
			t.Errorf("setup went on after the stop: %q sent (%d)", sub, k)
		}
	}
}

// minusAll is a with one occurrence of each item of b taken away.
func minusAll(a, b []string) []string {
	left := slices.Clone(a)
	for _, s := range b {
		if k := slices.Index(left, s); k >= 0 {
			left = slices.Delete(left, k, k+1)
		}
	}
	return left
}

// The boot wait asks again as soon as the emulator writes bootcompleted.ini, not a poll later; only once: should
// getprop still say no, the polls go on at their pace.
func TestWaitBootWakesOnBootReport(t *testing.T) {
	withVar(t, &bootPollInterval, 5*time.Second)
	withVar(t, &bootReportPoll, 20*time.Millisecond)
	m, _ := opsTestManager(t)
	q, _ := startSleeper(t)
	bootAdbFakes(t, q, false)
	var reportedAt atomic.Int64 // unix ms the emulator "wrote" the file; 0 before
	emulatorReportedBoot = func(*root.Root, int, host.Process) bool { return reportedAt.Load() != 0 }
	var probes atomic.Int32
	saved := waitBootProbe
	t.Cleanup(func() { waitBootProbe = saved })
	waitBootProbe = func(_ *Manager, _ context.Context, _ int, _ time.Duration, _ bool) (bool, bool) {
		probes.Add(1)
		return reportedAt.Load() != 0, true
	}
	time.AfterFunc(700*time.Millisecond, func() { reportedAt.Store(time.Now().UnixMilli()) })
	if _, err := m.waitBoot(context.Background(), 3, time.Minute, &q, nil, "", &progressor{}, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(time.UnixMilli(reportedAt.Load())); d > time.Second {
		t.Errorf("returned %v after the report", d)
	}
	if n := probes.Load(); n != 2 {
		t.Errorf("%d probes", n)
	}
}

// Once woken by the report, a getprop that still says no waits a whole poll: the file is not looked at again, and an
// adb that answers is not re-registered.
func TestWaitBootWakesOnBootReportOnce(t *testing.T) {
	withVar(t, &bootPollInterval, 600*time.Millisecond)
	withVar(t, &bootReportPoll, 20*time.Millisecond)
	m, _ := opsTestManager(t)
	q, _ := startSleeper(t)
	tries := bootAdbFakes(t, q, true)
	var probes atomic.Int32
	saved := waitBootProbe
	t.Cleanup(func() { waitBootProbe = saved })
	waitBootProbe = func(_ *Manager, _ context.Context, _ int, _ time.Duration, _ bool) (bool, bool) {
		return probes.Add(1) >= 4, true
	}
	t0 := time.Now()
	if _, err := m.waitBoot(context.Background(), 3, time.Minute, &q, nil, "", &progressor{}, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	// probe 1, woken after ~20 ms, probe 2, two whole polls (probes 3, 4): about 1.2 s
	if d := time.Since(t0); d < time.Second || d > 3*time.Second {
		t.Errorf("waited %v", d)
	}
	// adb answered all along: not the case of an Android up behind an adb that does not answer
	if n := tries.Load(); n != 0 {
		t.Errorf("%d register tries", n)
	}
}

// A cancel seen by a lane ends it at its next step, and the others with it; nothing after the lanes runs.
func TestAfterBootLanesStopOnCancel(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.m.ADB.Exec = func(c context.Context, args []string, stdout, stderr io.Writer) int {
		if strings.Contains(strings.Join(args, " "), "modavd-dldisk.sh daemon") {
			cancel()
		}
		return fakeAdbInProcess(c, args, stdout, stderr)
	}
	if _, err := s.start(ctx, nil); err == nil {
		t.Fatal("no error")
	}
	cmds := adbLogCommands(t)
	for _, sub := range []string{"modavd-reswatch.sh", "modavd-vkmode.sh daemon", "current_clocksource"} {
		if k := firstIndex(cmds, sub); k >= 0 {
			t.Errorf("%q sent after the cancel (%d)", sub, k)
		}
	}
	// a step run on the canceled context sends nothing (adb returns at once) but logs its failure
	for _, msg := range s.logs.Messages() {
		if strings.Contains(msg, "modavd-reswatch.sh") || strings.Contains(msg, "时钟源") {
			t.Errorf("a step ran after the cancel: %s", msg)
		}
	}
}

// ==================== afterboot_next_test.go ====================
// Bluetooth setup is once per instance. The first setup of an instance leaves
// the automatic trim out (a fresh disk has nothing to reclaim, and create's
// deadline covers that boot); later launches trim, but never a mere adopt.
func TestAfterBootNextInit(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	fakeNextQemu(t)
	fastDebloatWait(t)
	f := &nextBootFake{discard: 4096, uwbOn: true}
	m.ADB.Exec = f.exec
	mode := setupLaunched
	run := func() {
		t.Helper()
		if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), mode, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if meta := m.Root.InstanceMeta(i); meta == nil || !jsonTruthy(meta.Get("initialized")) {
		t.Fatalf("not initialized after the first boot: %v", m.Root.InstanceMeta(i))
	}
	if f.count("svc bluetooth disable") != 1 {
		t.Fatalf("guest commands = %q, want the Bluetooth disable", f.cmds)
	}
	if f.uwbOn || r.InstanceMeta(i).Has("uwbDisabled") {
		t.Fatalf("UWB was not configured during creation: %q", f.cmds)
	}

	// A later boot does not repeat Bluetooth setup (the linker step runs on every boot,
	// covered by TestAfterBootNextLinkerAlias).
	run()
	if f.count("svc bluetooth disable") != 1 {
		t.Errorf("the second boot ran the setup again: %q", f.cmds)
	}
	if !jsonTruthy(r.InstanceMeta(i).Get("uwbDisabled")) {
		t.Errorf("a later boot did not confirm the saved UWB setting: %q", f.cmds)
	}

	if f.countExact("su 0 sh -c 'sm idle-maint run'") != 1 || !r.InstanceMeta(i).Has(diskTrimAtKey) {
		t.Fatalf("want one trim across two launches: %q", f.cmds)
	}
	if err := m.writeDiskTrimAt(ctx, i, time.Now().Add(-autoTrimInterval).Unix()); err != nil {
		t.Fatal(err)
	}
	mode = setupAdopted
	run()
	if f.count("sm idle-maint run") != 1 {
		t.Fatal("trimmed an adopted boot")
	}
	mode = setupLaunched
	run()
	if f.count("sm idle-maint run") != 2 {
		t.Fatal("missed trim after the interval")
	}

	// A failed Bluetooth disable leaves it uninitialized, for the next boot.
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(false)}); err != nil {
		t.Fatal(err)
	}
	f.fail = append(f.fail, "svc bluetooth disable")
	run()
	if meta := m.Root.InstanceMeta(i); jsonTruthy(meta.Get("initialized")) {
		t.Error("initialized although the Bluetooth disable failed")
	}
}

// Both commands must be in flight on a fresh create. The package changes
// still follow both, and a failed Bluetooth command is not silently retried.
func TestCreateNextBluetoothAndAlerts(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	if err := m.creationAttempt().Set(i, creationCreating, "", ""); err != nil {
		t.Fatal(err)
	}
	fakeNextQemu(t)
	fastDebloatWait(t)
	f := &nextBootFake{packages: []string{"com.google.android.youtube"}}
	const bluetooth = "svc bluetooth disable"
	bt, alerts := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := args[len(args)-1]
		switch {
		case cmd == bluetooth:
			select {
			case <-bt:
				t.Error("repeated Bluetooth")
				return 1
			default:
				close(bt)
			}
			select {
			case <-alerts:
			case <-ctx.Done():
				t.Error("no alert setup alongside Bluetooth")
			}
			return 1
		case strings.Contains(cmd, "org.modavd.net.DataAlerts"):
			close(alerts)
			select {
			case <-bt:
			case <-ctx.Done():
				t.Error("no Bluetooth alongside alert setup")
			}
			fmt.Fprintln(out, "part data: ok\nresult: ok")
			return 0
		case strings.Contains(cmd, "pm disable-user"):
			if !jsonTruthy(r.InstanceMeta(i).Get("dataAlertsQuiet")) {
				t.Error("changed packages before recording data alerts")
			}
		}
		return f.exec(ctx, args, out, stderr)
	}
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta := r.InstanceMeta(i)
	if !jsonTruthy(meta.Get("dataAlertsQuiet")) || jsonTruthy(meta.Get("initialized")) || f.count("pm disable-user") != 1 {
		t.Fatal("unexpected creation state after Bluetooth failure")
	}
	items := meta.Get("initErrors").Items()
	if len(items) != 1 {
		t.Fatalf("failures=%v", items)
	}
	if msg, _ := items[0].Str(); !strings.Contains(msg, "关闭蓝牙") {
		t.Fatal(msg)
	}
}

// Without the running process there is no identity to record an app root
// revocation under: the pending record is kept and the boot goes on.
func TestAfterBootNextNoProcessKeepsAppRoot(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	fastDebloatWait(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if err := writeInitMetaFixture(m.Root, inst.Index, true, "pixel", "", false, "", nil); err != nil {
		t.Fatal(err)
	}
	m.guestTune().RecordPreinstalledVersion(inst.Index)
	if err := markAppRoot(inst, appRootPending); err != nil {
		t.Fatal(err)
	}
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return win.Process{}, false, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	f := &nextBootFake{}
	m.ADB.Exec = f.exec
	result, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupAdopted, "", time.Time{}, "", "", &progressor{})
	if err != nil || result.nextRestart {
		t.Fatalf("%+v, %v", result, err)
	}
	if state, _ := readAppRoot(inst); state != appRootPending {
		t.Fatalf("state = %q, want the pending record kept", state)
	}
	if f.count(managerPackage) != 0 || f.count(".allowlist") != 0 {
		t.Fatalf("app root touched without a process: %q", f.cmds)
	}
}

// A next_app_root value that was not understood is not a choice of "off": the boot keeps the recorded app root
// state instead of revoking grants and restarting on the fallback (instsettings.Settings.Invalid).
func TestAfterBootNextInvalidAppRootKeepsState(t *testing.T) {
	r, _ := portPlanRoot(t)
	var warnings []string
	m := New(r, logx.New(lockedSink(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	})))
	noQemuProcesses(t)
	fakeNextQemu(t)
	fastDebloatWait(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if err := writeInitMetaFixture(m.Root, inst.Index, true, "pixel", "", false, "", nil); err != nil {
		t.Fatal(err)
	}
	m.guestTune().RecordPreinstalledVersion(inst.Index)
	if err := markAppRoot(inst, appRootActive); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, instsettings.Path(inst.Dir), "[guest]\nnext_app_root = \"yes\"\n")
	f := &nextBootFake{}
	m.ADB.Exec = f.exec
	settings, _ := instsettings.Load(inst.Dir, nil)
	if !settings.Invalid(instsettings.KeyNextAppRoot) {
		t.Fatal("the test file's value is not invalid")
	}
	result, err := m.afterBoot(t.Context(), inst, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
	if err != nil || result.nextRestart {
		t.Fatalf("%+v, %v", result, err)
	}
	kept := false
	for _, w := range warnings {
		kept = kept || strings.Contains(w, "应用 root 设置这次不动")
	}
	if !kept {
		t.Fatalf("the invalid-value branch was not reached: %q", warnings)
	}
	if state, _ := readAppRoot(inst); state != appRootActive {
		t.Fatalf("state = %q, want the active record kept", state)
	}
	if f.count(managerPackage) != 0 || f.count(".allowlist") != 0 {
		t.Fatalf("app root touched on an invalid value: %q", f.cmds)
	}
}

// An active hook needs no printk command over ADB. A staged update, late hook
// or failed read uses the old best-effort command, not another installation.
func TestAfterBootNextConsole(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fakeNextQemu(t)
	fastDebloatWait(t)
	for _, tc := range []struct {
		name, level string
		mode        bootSetup
		wantWrites  int
	}{
		{"first setup", "3", setupLaunched, 0},
		{"normal", "3", setupLaunched, 0},
		{"adopt", "3", setupAdopted, 0},
		{"guest reboot", "3", setupNextRebooted, 0},
		{"not quiet", "7", setupLaunched, 1},
		{"unreadable", "", setupAdopted, 1},
		{"write failed", "4", setupNextRebooted, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &nextBootFake{}
			if tc.name == "write failed" {
				f.fail = []string{nextKernelConsoleQuiet}
			}
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				if strings.HasSuffix(strings.Join(args, " "), nextProbe) && tc.level != "" {
					fmt.Fprintln(out, "printk="+tc.level)
				}
				return f.exec(ctx, args, out, stderr)
			}
			got, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), tc.mode, "", time.Time{}, "", "", &progressor{})
			if err != nil || got.nextRestart || f.countExact(nextProbe) != 1 || f.count("MODAVD_MODULE_INSTALLED") != 0 ||
				f.countExact(nextKernelConsoleQuiet) != tc.wantWrites {
				t.Fatalf("boot = %+v, error = %v, commands = %q", got, err, f.cmds)
			}
		})
	}
}

// An existing instance gets the setting on a fresh boot. A guest already in
// use is left alone, and a failed command must not fail or restart the boot.
func TestAfterBootNextUWBUpgrade(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if err := writeInitMetaFixture(r, inst.Index, true, guesthome.Package, "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	fakeNextQemu(t)
	fastDebloatWait(t)
	settings := instsettings.Defaults()
	settings.NextKernelSU = "off"
	for _, tc := range []struct {
		mode      bootSetup
		on, fail  bool
		wantCalls int
		wantOn    bool
	}{
		{setupAdopted, true, false, 0, true},
		{setupOwed, true, false, 0, true},
		{setupLaunched, true, true, 1, true},
		{setupLaunched, true, false, 1, false},    // retry
		{setupNextRebooted, true, false, 0, true}, // a guest-only reboot can be reported twice
		{setupNextRebooted, false, false, 0, false},
		{setupLaunched, true, false, 1, false},  // the last change never reached disk
		{setupLaunched, false, false, 1, false}, // confirm
		{setupLaunched, true, false, 0, true},   // user turned UWB back on
	} {
		f := &nextBootFake{uwbOn: tc.on}
		if tc.fail {
			f.fail = []string{"cmd uwb disable-uwb"}
		}
		m.ADB.Exec = f.exec
		got, err := m.afterBoot(t.Context(), inst, settings, tc.mode, "", time.Time{}, "", "", &progressor{})
		if err != nil || got.nextRestart || got.FirstBoot || f.count("dumpsys uwb") != tc.wantCalls || f.uwbOn != tc.wantOn || f.count("su 0") != 0 {
			t.Fatalf("%+v: boot = %+v, err = %v, UWB on = %t, commands = %q", tc, got, err, f.uwbOn, f.cmds)
		}
	}
}

// A failed optional upgrade of the released module must not bypass the
// normal zygote check or the one-shot printk fallback for this boot.
func TestAfterBootNextModuleUpgrade(t *testing.T) {
	fakeNextQemu(t)
	noQemuProcesses(t)
	fastDebloatWait(t)
	orig := guestpatch.SHA256Hex([]byte("stock"))
	fix := guestpatch.SHA256Hex([]byte(fakeAliasData))
	for _, tc := range []struct {
		name, version, actual, fail string
		deferUpgrade                bool
	}{
		{"mkdir", "1", fix, "mkdir -m 700 ", true},
		{"push", "1", fix, "/modavd.zip", true},
		{"balloon", "8", fix, "/modavd.zip", true},
		{"balloon off", "8", fix, "", false},
		{"retire Google patch", "15", fix, "/modavd.zip", true},
		{"minitouch", "11", fix, "/modavd.zip", true},
		{"minitouch on v8", "8", fix, "/modavd.zip", true},
		{"wifi on v8", "8", fix, "/modavd.zip", true},
		{"profile v11 defer", "11", fix, "/modavd.zip", true},
		{"profile v11 stage", "11", fix, "", false},
		{"profile v8 upgrades", "8", fix, "", false},
		{"cancel", "1", fix, "/modavd.zip", false},
		{"no module", "", "", "/modavd.zip", false},
		{"invalid version", "bad", fix, "/modavd.zip", false},
		{"future version", "99", fix, "/modavd.zip", false},
		{"missing alias", "1", "", "/modavd.zip", false},
		{"damaged alias", "1", orig, "/modavd.zip", false},
		{"install started", "1", fix, "ksud module install", false},
		{"missing reply", "1", fix, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			warnings := 0
			m := New(r, logx.New(lockedSink(func(level logx.Level, msg string) {
				if level == logx.Warn && strings.Contains(msg, "模块更新暂存失败") {
					warnings++
				}
			})))
			in := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			if tc.name == "profile v11 defer" || tc.name == "profile v11 stage" || tc.name == "profile v8 upgrades" {
				in.Config.Set("modavd.deviceProfile", "xiaomi-18")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := &nextBootFake{}
			if tc.name == "balloon" || tc.name == "balloon off" || tc.name == "minitouch" || tc.name == "minitouch on v8" || tc.name == "wifi on v8" ||
				tc.name == "profile v11 defer" || tc.name == "profile v11 stage" || tc.name == "profile v8 upgrades" {
				markNextBalloonSupported(t, m)
			}
			if tc.fail != "" {
				f.fail = []string{tc.fail}
			}
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				cmd := strings.Join(args, " ")
				switch {
				case strings.HasSuffix(cmd, nextProbe):
					fmt.Fprintln(out, "installed\nprintk=7")
					if tc.name == "retire Google patch" {
						fakeModuleProbe(out, orig, fix, tc.version)
						fmt.Fprintln(out, oldGoogleTableSHA+"  libndk_translation.so")
					} else if tc.name == "balloon" || tc.name == "balloon off" || tc.name == "minitouch" || tc.name == "minitouch on v8" || tc.name == "wifi on v8" ||
						tc.name == "profile v11 defer" || tc.name == "profile v11 stage" || tc.name == "profile v8 upgrades" {
						fakeModuleProbe(out, orig, fix, tc.version)
					} else if tc.version != "" {
						fmt.Fprintf(out, "versionCode=%s\noriginal=%s\nalias=%s\n%s  linker64.alias\n", tc.version, orig, fix, tc.actual)
					}
					return 0
				case tc.version == "" && strings.HasSuffix(cmd, linkerStateScript):
					fmt.Fprintln(out, "orig="+orig)
					return 0
				case tc.name == "cancel" && strings.Contains(cmd, " push "):
					cancel()
				case tc.name == "missing reply" && strings.Contains(cmd, "ksud module install"):
					// The install command exits 0 but its completion marker never arrives.
					// nextBootFake answers the marker for a normal install, so drop its output.
					return f.exec(ctx, args, io.Discard, stderr)
				}
				return f.exec(ctx, args, out, stderr)
			}
			settings := instsettings.Defaults()
			if tc.name == "balloon off" || tc.name == "profile v8 upgrades" {
				settings.NextBalloon = "off"
				settings.NextMinitouch, settings.NextWiFi = "off", "off"
			} else if tc.name == "minitouch on v8" {
				settings.NextBalloon = "off"
				settings.NextMinitouch, settings.NextWiFi = "on", "off"
			} else if tc.name == "wifi on v8" {
				settings.NextBalloon, settings.NextMinitouch = "off", "off"
			}
			got, err := m.afterBoot(ctx, in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
			if tc.name == "balloon off" {
				// A supported QEMU alone must not replace a healthy v8 module when
				// balloon, minitouch and device-profile hooks are all off/unused:
				// nothing is sent, so nothing is left to fail the boot.
				if err != nil || got.nextRestart || warnings != 0 || f.count("/modavd.zip") != 0 || f.count("ksud module install") != 0 {
					t.Fatalf("balloon off still upgraded the module: %+v, %v, warnings=%d, %q", got, err, warnings, f.cmds)
				}
				return
			}
			if tc.name == "profile v11 stage" {
				// Live v11 already has the device-profile hook, so staging v12 for
				// minitouch must not trigger an extra device-profile cold restart.
				if err != nil || got.nextRestart || warnings != 0 || f.count("ksud module install") != 1 {
					t.Fatalf("profile v11 stage: %+v, %v, warnings=%d, %q", got, err, warnings, f.cmds)
				}
				return
			}
			if tc.name == "profile v8 upgrades" {
				// Live v8 lacks the device-profile hook, so even with balloon and
				// minitouch off it must stage v12 before requesting the cold restart.
				if err != nil || !got.nextRestart || got.bootTraceReason != "next-device-profile-module" ||
					warnings != 0 || f.count("ksud module install") != 1 {
					t.Fatalf("profile v8 upgrades: %+v, %v, warnings=%d, %q", got, err, warnings, f.cmds)
				}
				return
			}
			if tc.fail != "" && f.count(tc.fail) != 1 {
				t.Fatalf("did not exercise %q: %v, %q", tc.fail, err, f.cmds)
			}
			if tc.name == "missing reply" && f.count("ksud module install") != 1 {
				t.Fatalf("did not send the install: %v, %q", err, f.cmds)
			}
			if tc.deferUpgrade {
				if err != nil || got.nextRestart || !m.initialized(in.Index) || warnings != 1 ||
					f.count("ksud module install") != 0 || f.count("sha256sum /proc/$1/root") != 1 ||
					f.countExact(nextKernelConsoleQuiet) != 1 {
					t.Fatalf("upgrade fallback: %+v, %v, warnings=%d, %q", got, err, warnings, f.cmds)
				}
				return
			}
			if err == nil || warnings != 0 || f.countExact(nextKernelConsoleQuiet) != 0 ||
				(tc.name == "cancel") != (errs.CodeOf(err) == errs.Canceled) {
				t.Fatalf("expected strict failure, got %v, warnings=%d, %q", err, warnings, f.cmds)
			}
		})
	}
}

// The first setup of a new instance leaves the automatic trim out: its disk has
// nothing to reclaim, and create's final check shares that boot's deadline. A
// later boot trims as before, and a boot of a create that was set up already
// trims nothing either, including after a KernelSU restart.
func TestAfterBootNextAutoTrimSkipsFirstSetupAndCreate(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	fakeNextQemu(t)
	fastDebloatWait(t)
	f := &nextBootFake{discard: 4096}
	m.ADB.Exec = f.exec
	run := func() {
		t.Helper()
		if _, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}

	// The first setup does not even try. The trim is part of afterBoot, so an attempt would be counted by now.
	run()
	if f.count(nextDiscardProbe) != 0 || f.count("sm idle-maint run") != 0 {
		t.Fatalf("first setup attempted trim: %q", f.cmds)
	}

	// The next boot of the initialized instance trims.
	run()
	if n := f.count("sm idle-maint run"); n != 1 {
		t.Fatalf("the second boot trimmed %d times, want 1", n)
	}

	// A create's boot trims nothing, even after the first setup: the whole
	// create runs under one deadline.
	if err := m.writeDiskTrimAt(t.Context(), i, time.Now().Add(-autoTrimInterval).Unix()); err != nil {
		t.Fatal(err)
	}
	if err := m.creationAttempt().Set(i, creationCreating, "", ""); err != nil {
		t.Fatal(err)
	}
	prefetch := f.count("modavd-prefetch.sh")
	run()
	if f.count("modavd-prefetch.sh") != prefetch {
		t.Fatal("create started the app prefetch watcher")
	}
	if f.count(nextDiscardProbe) != 1 || f.count("sm idle-maint run") != 1 {
		t.Fatalf("create attempted another trim: %q", f.cmds)
	}
	if err := m.creationAttempt().Set(i, "", "", ""); err != nil {
		t.Fatal(err)
	}
	run()
	if n := f.count("sm idle-maint run"); n != 2 {
		t.Fatalf("a normal boot after create did not trim (total %d)", n)
	}
}

// TestAfterBootNextDownloadDisk: the download disk is set up after the new engine's boot
// setup, also on a first boot whose automatic trim is skipped, but only on a rooted boot
// that completed: without root (KernelSU off) the script's `su 0` cannot run, and a boot
// that asks for a KernelSU restart tunes after the restart. download_disk = false still
// runs the script, with `off`, to remove the disks of an earlier boot. A create's boot
// does neither: the instance is shut down right after its setup.
func TestAfterBootNextDownloadDisk(t *testing.T) {
	for _, tc := range []struct {
		name     string
		noRoot   bool
		restart  bool
		enabled  bool
		creating bool
		daemon   int
		off      int
	}{
		{"rooted", false, false, true, false, 1, 0},
		{"no root", true, false, true, false, 0, 0},
		{"KernelSU restart", false, true, true, false, 0, 0},
		{"turned off", false, false, false, false, 0, 1},
		{"create's boot", false, false, true, true, 0, 0},
		{"create's boot, turned off", false, false, false, true, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			fastDebloatWait(t)
			f := &nextBootFake{ksuRestart: tc.restart}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			s := instsettings.Defaults()
			s.DownloadDisk = tc.enabled
			if tc.noRoot {
				s.NextKernelSU = "off"
			}
			if tc.creating {
				if err := m.creationAttempt().Set(i, creationCreating, "", ""); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := m.afterBoot(t.Context(), inst, s, setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			if got := f.count("modavd-dldisk.sh daemon"); got != tc.daemon {
				t.Errorf("daemon ran %d times, want %d: %q", got, tc.daemon, f.cmds)
			}
			if got := f.count("modavd-dldisk.sh off"); got != tc.off {
				t.Errorf("off ran %d times, want %d: %q", got, tc.off, f.cmds)
			}
			// The disk's first round judges free space on the file system that the data space check grew.
			if tc.daemon == 1 {
				grown, disk, watch := f.index(nextDataMount), f.index("modavd-dldisk.sh daemon"), f.index("modavd-reswatch.sh daemon")
				if grown < 0 || grown > disk || disk > watch {
					t.Errorf("want data space check, download disk, resource watch: %d %d %d in %q", grown, disk, watch, f.cmds)
				}
			}
			// The first setup's trim is skipped; the download disk is not behind that check.
			if tc.daemon == 1 && f.count(nextDiscardProbe) != 0 {
				t.Errorf("the first setup probed for a trim: %q", f.cmds)
			}
		})
	}
}

// A cancel during the download disk step ends the start: the step is optional, but its cancellation is the
// caller's, and the boot must not go on as if it were complete.
func TestAfterBootNextDownloadDiskCancel(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fastDebloatWait(t)
	f := &nextBootFake{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.ADB.Exec = func(c context.Context, args []string, stdout, stderr io.Writer) int {
		if strings.Contains(strings.Join(args, " "), "modavd-dldisk.sh daemon") {
			cancel()
		}
		return f.exec(c, args, stdout, stderr)
	}
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("cancel in the download disk step: err = %v, want Canceled", err)
	}
}

// A download disk the script could not turn off (exit 1: an unreadable image, a kept disk) is a warning.
func TestAfterBootNextDownloadDiskOffFailure(t *testing.T) {
	r, _ := portPlanRoot(t)
	var warns []string
	m := New(r, logx.New(lockedSink(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warns = append(warns, msg)
		}
	})))
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fastDebloatWait(t)
	f := &nextBootFake{fail: []string{"modavd-dldisk.sh off"}}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	s := instsettings.Defaults()
	s.DownloadDisk = false
	if _, err := m.afterBoot(t.Context(), inst, s, setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	for _, w := range warns {
		if strings.Contains(w, "关闭没做完") {
			return
		}
	}
	t.Errorf("no warning that the download disk was not turned off: %q", warns)
}

// TestAfterBootNextResWatch: the resource file watch runs after the new engine's boot setup like
// the download disk: on a rooted boot that completed and is not a create's. Without root (KernelSU
// off) the script's `su 0` cannot run, a boot that asks for a KernelSU restart tunes after the
// restart, and a create's boot is shut down right after its setup. resource_watch = false still
// runs the script, with `off`, to stop the watchers of an earlier boot.
func TestAfterBootNextResWatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		noRoot   bool
		enabled  bool
		creating bool
		daemon   int
		off      int
	}{
		{"rooted", false, true, false, 1, 0},
		{"no root", true, true, false, 0, 0},
		{"turned off", false, false, false, 0, 1},
		{"create's boot", false, true, true, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			fastDebloatWait(t)
			f := &nextBootFake{}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			s := instsettings.Defaults()
			s.ResourceWatch = tc.enabled
			if tc.noRoot {
				s.NextKernelSU = "off"
			}
			if tc.creating {
				if err := m.creationAttempt().Set(i, creationCreating, "", ""); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := m.afterBoot(t.Context(), inst, s, setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			if got := f.count("modavd-reswatch.sh daemon"); got != tc.daemon {
				t.Errorf("daemon ran %d times, want %d: %q", got, tc.daemon, f.cmds)
			}
			if got := f.count("modavd-reswatch.sh off"); got != tc.off {
				t.Errorf("off ran %d times, want %d: %q", got, tc.off, f.cmds)
			}
			// After the download disk, as 12a after 12 on classic.
			if tc.daemon == 1 {
				disk, watch := f.index("modavd-dldisk.sh daemon"), f.index("modavd-reswatch.sh daemon")
				if disk < 0 || watch < disk {
					t.Errorf("resource watch not after the download disk (disk %d, watch %d): %q", disk, watch, f.cmds)
				}
			}
		})
	}
}

// A cancel during the resource watch step ends the start, as in the download disk step: the step is
// optional, but its cancellation is the caller's.
func TestAfterBootNextResWatchCancel(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fastDebloatWait(t)
	f := &nextBootFake{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.ADB.Exec = func(c context.Context, args []string, stdout, stderr io.Writer) int {
		if strings.Contains(strings.Join(args, " "), "modavd-reswatch.sh daemon") {
			cancel()
		}
		return f.exec(c, args, stdout, stderr)
	}
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("cancel in the resource watch step: err = %v, want Canceled", err)
	}
}

// linkerBootFake answers the linker64 alias step's guest commands through adb.Client.Exec: a synthetic API 37
// linker comes from "pull", the mount is accepted and its hash verifies. noRoot makes the probe say su is not root.
type linkerBootFake struct {
	orig   []byte
	fix    string
	noRoot bool
	// badCheck: after the mount, the hash check answers neither the original nor the copy, so the step cannot tell
	// whether the mount is in effect.
	badCheck bool
	// disabled tracks the packages `pm disable-user` turned off, for the debloat step's verification read.
	disabled []string
	cmds     []string
}

// count is how many recorded commands contain sub.
func (f *linkerBootFake) count(sub string) int {
	n := 0
	for _, c := range f.cmds {
		if strings.Contains(c, sub) {
			n++
		}
	}
	return n
}

func (f *linkerBootFake) exec(_ context.Context, args []string, stdout, _ io.Writer) int {
	f.cmds = append(f.cmds, strings.Join(args, " "))
	rest := args
	for len(rest) >= 2 && (rest[0] == "-P" || rest[0] == "-s") {
		rest = rest[2:]
	}
	if len(rest) == 0 {
		return 0
	}
	if rest[0] == "shell" && len(rest) > 1 {
		cmd := strings.Join(rest[1:], " ")
		switch {
		case cmd == "svc bluetooth disable":
		case cmd == nextProbe:
			fakeModuleProbe(stdout, guestpatch.SHA256Hex(f.orig), f.fix, fmt.Sprint(nextModuleVersion))
		case cmd == linkerProbeScript:
			uid := "0"
			if f.noRoot {
				uid = "2000"
			}
			fmt.Fprintf(stdout, "zygote=4321\nuid=%s\nnsenter=/system/bin/nsenter\n", uid)
		case cmd == linkerStateScript:
			fmt.Fprintf(stdout, "orig=%s\nalias=\n", guestpatch.SHA256Hex(f.orig))
		case cmd == linkerLabelCommand:
		case strings.Contains(cmd, " mount -o bind "):
		case strings.Contains(cmd, " -m -- sha256sum "):
			got := f.fix
			if f.badCheck {
				got = strings.Repeat("1", 64)
			}
			fmt.Fprintf(stdout, "%s  %s\n", got, linkerImagePath)
		case cmd == "pm list packages --user 0":
			// A ready package list: the debloat step waits for two identical complete reads.
			fmt.Fprintln(stdout, "package:"+guesttune.SettingsPackage)
			for k := 0; k < nextPreinstalledPolicy.MinLines; k++ {
				fmt.Fprintf(stdout, "package:com.modavd.filler%03d\n", k)
			}
		case cmd == "pm list packages -d --user 0":
			for _, pkg := range f.disabled {
				fmt.Fprintln(stdout, "package:"+pkg)
			}
		case strings.HasPrefix(cmd, "pm disable-user --user 0 "):
			pkg := strings.TrimPrefix(cmd, "pm disable-user --user 0 ")
			if !slices.Contains(f.disabled, pkg) {
				f.disabled = append(f.disabled, pkg)
			}
			fmt.Fprintf(stdout, "Package: %s new state: disabled-user\n", pkg)
		}
		return 0
	}
	switch rest[0] {
	case "pull":
		if len(rest) == 3 {
			if err := os.WriteFile(rest[2], f.orig, 0o644); err != nil {
				return 1
			}
		}
	case "push":
	}
	return 0
}

// TestAfterBootNextLinkerAlias: a next instance mounts the linker64 symbol-name alias on every boot, not only the
// first one (a mount does not survive a reboot), and a failing step is only logged: the boot and the init record go
// on. An unconfirmed mount is different: it is carried to the start's interception and is not recorded as a
// finished initial setup.
func TestAfterBootNextLinkerAlias(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(r.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, r, spec)
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next, Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	orig := buildLinkerELF(t, api37Names...).data
	want, _, err := lnkfix.Patch(orig)
	if err != nil {
		t.Fatal(err)
	}
	f := &linkerBootFake{orig: orig, fix: guestpatch.SHA256Hex(want)}
	m.ADB.Exec = f.exec
	fastDebloatWait(t)
	q := win.Process{PID: 4242, Created: 1234}
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return q, true, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	run := func() afterBootResult {
		t.Helper()
		r, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	run()
	if n := f.count(" mount -o bind "); n != 1 {
		t.Fatalf("first boot: %d mount commands, want 1: %q", n, f.cmds)
	}
	if n := f.count(" -m -- sha256sum "); n != 1 {
		t.Errorf("first boot did not verify the mounted linker: %q", f.cmds)
	}
	run()
	if n := f.count(" mount -o bind "); n != 2 {
		t.Errorf("second boot: %d mount commands, want 2 (mounted again): %q", n, f.cmds)
	}
	// No root: the step logs it and gives up, the boot is still no failure.
	f.noRoot = true
	run()
	if n := f.count(" mount -o bind "); n != 2 {
		t.Errorf("failed step mounted anyway: %q", f.cmds)
	}
	// The mount was sent but the check could not confirm it: the result says so, so the start's interception does
	// not report the instance as ready, and a first-boot setup is not recorded as finished.
	f.noRoot = false
	f.badCheck = true
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(false)}); err != nil {
		t.Fatal(err)
	}
	if r := run(); !r.LinkerAliasUnknown {
		t.Error("an unconfirmed linker mount was not passed to the start's interception")
	}
	if n := f.count(" mount -o bind "); n != 3 {
		t.Errorf("unconfirmed step did not send the mount: %q", f.cmds)
	}
	if meta := m.Root.InstanceMeta(i); meta == nil || jsonTruthy(meta.Get("initialized")) {
		t.Errorf("an unconfirmed linker mount wrote the init as finished: %v", m.Root.InstanceMeta(i))
	}
}

// TestClassicBootNoLinkerAlias: the classic engine's image is API 34, so the
// linker step its after-boot path runs in 0a+ does nothing: a classic boot
// issues no linker command at all.
func TestClassicBootNoLinkerAlias(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	f := &linkerBootFake{orig: buildLinkerELF(t, api37Names...).data, fix: strings.Repeat("0", 64)}
	m.ADB.Exec = f.exec
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	if linkerAliasApplies(inst) {
		t.Fatal("the classic image must not get the linker step")
	}
	m.EnsureLinkerAlias(context.Background(), inst)
	if len(f.cmds) != 0 {
		t.Errorf("classic issued linker commands: %q", f.cmds)
	}
	// The classic boot path runs the same step inside 0a+. Run it with a
	// deadline: the later waits are not what this test is about, and the step
	// in question is among the first.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	q := win.Process{PID: 4242, Created: 1234}
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return q, true, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	_, _ = m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{})
	if n := f.count("linker64.alias"); n != 0 {
		t.Errorf("classic boot issued linker commands: %q", f.cmds)
	}
}

// lockedSink makes a test's log collector a sink that the steps of a setup may write to side by side.
func lockedSink(s logx.Sink) logx.Sink {
	var mu sync.Mutex
	return func(level logx.Level, msg string) {
		mu.Lock()
		defer mu.Unlock()
		s(level, msg)
	}
}

// nextBootFake answers the guest commands of a new engine after-boot run and records them.
type nextBootFake struct {
	mu       sync.Mutex // cmds: the last steps run side by side
	discard  int64      // advertised discard limit for /data
	uwbOn    bool       // whether the saved UWB switch is on at boot
	cmds     []string
	packages []string // installed packages, for `pm list packages`
	// disabled are the packages the guest reports as disabled, for `pm list packages -d`.
	disabled []string
	fail     []string // a command containing one of these exits 1
	// ksuRestart: the module probe reports an installed module without a versionCode, so
	// the boot installs it again and asks for a KernelSU restart instead of tuning.
	ksuRestart bool
	// listShort: the first this many full-list reads answer a short list (a boot that just finished: pm exits 0
	// while the list has not arrived). servedShort counts the short answers that were given.
	listShort   int
	servedShort int
	// listFail makes the full-list reads exit 1.
	listFail bool
	// listCalls counts the full-list reads answered so far.
	listCalls int
	// attempts counts the `pm disable-user` commands per package.
	attempts map[string]int
	// disableAttempt, when set, is asked about each `pm disable-user --user 0 <pkg>`: ok=false makes the
	// command fail (exit 1) with the returned output; effect=false makes a successful command leave the
	// package enabled (the guest said disabled-user but did not do it). n is the package's attempt number
	// (1 for the first). Without it every command succeeds and takes effect.
	disableAttempt func(pkg string, n int) (ok, effect bool, out string)
	regionalID     string // the language request the regional helper acknowledges
	home           string // the current HOME component; empty means the list launcher
	// gles is the renderer string `dumpsys SurfaceFlinger` answers; empty answers the NVIDIA one.
	gles       string
	ime        hostImeProbe
	onImeProbe func() // called when the host IME probe runs
}

// fullPackageList is what a complete `pm list packages --user 0` answers: Settings plus the fake's packages and
// filler names, over the readiness threshold.
func (f *nextBootFake) fullPackageList() []string {
	list := []string{guesttune.SettingsPackage}
	list = append(list, f.packages...)
	for len(list) <= nextPreinstalledPolicy.MinLines {
		list = append(list, fmt.Sprintf("com.modavd.filler%03d", len(list)))
	}
	return list
}

func (f *nextBootFake) count(sub string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.cmds {
		if strings.Contains(c, sub) {
			n++
		}
	}
	return n
}

// countExact is how many recorded commands are exactly cmd.
func (f *nextBootFake) countExact(cmd string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.cmds {
		if c == cmd {
			n++
		}
	}
	return n
}

func (f *nextBootFake) index(sub string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, c := range f.cmds {
		if strings.Contains(c, sub) {
			return k
		}
	}
	return -1
}

func (f *nextBootFake) exec(_ context.Context, args []string, stdout, _ io.Writer) int {
	// The hook gets the whole adb command line: drop the private server and serial, and the leading "shell"
	// of guest commands, so the recorded command is what the guest runs.
	rest := args
	for len(rest) >= 2 && (rest[0] == "-P" || rest[0] == "-s") {
		rest = rest[2:]
	}
	if len(rest) > 0 && rest[0] == "shell" {
		rest = rest[1:]
	}
	cmd := strings.Join(rest, " ")
	f.mu.Lock()
	f.cmds = append(f.cmds, cmd)
	f.mu.Unlock()
	for _, bad := range f.fail {
		if strings.Contains(cmd, bad) {
			return 1
		}
	}
	switch {
	case strings.HasPrefix(cmd, "if dumpsys uwb | grep -qF settings_toggle=false;") && strings.Contains(cmd, "cmd uwb disable-uwb"):
		if f.uwbOn {
			f.uwbOn = false
			fmt.Fprintln(stdout, "requested")
		} else {
			fmt.Fprintln(stdout, "saved")
		}
	case cmd == "su 0 sh -c '"+nextDiscardProbe+"'":
		fmt.Fprintln(stdout, f.discard)
	case cmd == "su 0 sh -c '"+nextDataMount+nextDataSizeRead+"'":
		fmt.Fprintln(stdout, "dev: /dev/block/dm-8\ndevice: 274877906944\nBlock count: 67108864\nBlock size: 4096\nstatfs: 4096 66000000 65000000")
	case cmd == nextProbe:
		version := fmt.Sprint(nextModuleVersion)
		if f.ksuRestart {
			version = ""
		}
		fakeModuleProbe(stdout, guestpatch.SHA256Hex([]byte("stock")), guestpatch.SHA256Hex([]byte(fakeAliasData)), version)
	case strings.Contains(cmd, "MODAVD_MODULE_INSTALLED"):
		fmt.Fprintln(stdout, "MODAVD_MODULE_INSTALLED")
	case strings.Contains(cmd, "modavd-dldisk.sh daemon"):
		fmt.Fprintf(stdout, "modavd-dldisk: started\n%s\nwatchers: 4321\n", statusMarker)
	case strings.Contains(cmd, "modavd-dldisk.sh off"):
		fmt.Fprintln(stdout, "modavd-dldisk: stopped")
	case strings.Contains(cmd, "modavd-reswatch.sh daemon"):
		fmt.Fprintf(stdout, "modavd-reswatch: started\n%s\nwatchers: 4321\nerrwatch: 1234\n", statusMarker)
	case strings.Contains(cmd, "modavd-reswatch.sh off"):
		fmt.Fprintln(stdout, "modavd-reswatch: stopped")
	case cmd == linkerStateScript:
		fmt.Fprintln(stdout, "orig="+guestpatch.SHA256Hex([]byte(fakeAliasData)))
	case strings.Contains(cmd, "sha256sum /proc/$1/root"):
		fmt.Fprintln(stdout, guestpatch.SHA256Hex([]byte(fakeAliasData)))
	case cmd == hostImeProbeScript:
		if f.onImeProbe != nil {
			f.onImeProbe()
		}
		if f.ime.Installed > 0 {
			fmt.Fprintf(stdout, "package:%s versionCode:%d\n", hostImePackage, f.ime.Installed)
		}
		fmt.Fprintf(stdout, "pm_ok\ndef=%s\nmark=%d\nsha=%s\n", f.ime.Default, boolInt(f.ime.Marked), f.ime.SHA)
	case cmd == hostImeWaitScript:
		fmt.Fprintln(stdout, "ok")
	case strings.HasSuffix(cmd, hostImeReadDefault):
		if strings.Contains(cmd, "ime set "+hostImeID) {
			f.ime.Default = hostImeID
		}
		fmt.Fprintln(stdout, "def="+f.ime.Default)
	case strings.HasPrefix(cmd, "install -r "):
		fmt.Fprintln(stdout, "Success")
	case cmd == "pm list packages --user 0":
		f.listCalls++
		if f.listFail {
			fmt.Fprintln(stdout, "error: device not ready")
			return 1
		}
		if f.listCalls <= f.listShort {
			fmt.Fprintln(stdout, "package:com.android.contacts")
			fmt.Fprintln(stdout, "package:com.android.shell")
			f.servedShort++
			break
		}
		for _, pkg := range f.fullPackageList() {
			fmt.Fprintln(stdout, "package:"+pkg)
		}
	case cmd == "pm list packages -d --user 0":
		for _, pkg := range f.disabled {
			fmt.Fprintln(stdout, "package:"+pkg)
		}
	case strings.HasPrefix(cmd, "pm disable-user --user 0 "):
		if f.attempts == nil {
			f.attempts = map[string]int{}
		}
		code := 0
		for part := range strings.SplitSeq(cmd, " ; ") {
			pkg := strings.TrimPrefix(part, "pm disable-user --user 0 ")
			f.attempts[pkg]++
			ok, effect, out := true, true, ""
			if f.disableAttempt != nil {
				ok, effect, out = f.disableAttempt(pkg, f.attempts[pkg])
			}
			if !ok {
				fmt.Fprintln(stdout, out)
				code = 1
				continue
			}
			code = 0
			if effect && !slices.Contains(f.disabled, pkg) {
				f.disabled = append(f.disabled, pkg)
			}
			fmt.Fprintf(stdout, "Package: %s new state: disabled-user\n", pkg)
		}
		return code
	case strings.Contains(cmd, "pm list packages"):
		if strings.Contains(cmd, "--show-versioncode") {
			fmt.Fprintf(stdout, "package:%s versionCode:%d\n", guesthome.Package, testutil.LauncherFixtureCode)
			break
		}
		listed := f.packages
		if at := strings.Index(cmd, "--user 0 "); at >= 0 {
			if filter := strings.TrimSpace(cmd[at+len("--user 0 "):]); filter != "" {
				listed = nil
				for _, pkg := range f.packages {
					if pkg == filter {
						listed = append(listed, pkg)
					}
				}
			}
		}
		for _, pkg := range listed {
			fmt.Fprintln(stdout, "package:"+pkg)
		}
	case strings.Contains(cmd, "set-home-activity"):
		f.home = guesthome.HomeComponent
	case strings.Contains(cmd, "resolve-activity"):
		fmt.Fprintln(stdout, "priority=0")
		home := f.home
		if home == "" {
			home = guesthome.HomeComponent
		}
		fmt.Fprintln(stdout, home)
	case strings.Contains(cmd, "pm uninstall --user 0"):
		fmt.Fprintln(stdout, "SAVED")
	case strings.Contains(cmd, "dumpsys SurfaceFlinger"):
		gles := f.gles
		if gles == "" {
			gles = "GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0"
		}
		fmt.Fprintln(stdout, gles)
	case strings.Contains(cmd, "dumpsys window displays"):
		fmt.Fprintln(stdout, "mDisplayRotation=ROTATION_0")
	case strings.Contains(cmd, "org.modavd.regional.Regional"):
		fmt.Fprintf(stdout, "applied=%s\nlanguage=zh-CN\ntime_zone=Asia/Shanghai\n", f.regionalID)
	}
	return 0
}

// fastDebloatWait shortens the gap between the debloat package-list reads of a test (restored at cleanup), as this
// package's other boot waits are shortened in its tests (bootwatch_test.go, bootready_test.go). The deadline stays
// generous: even a faked adb command has real overhead, on a busy machine hundreds of milliseconds. A test whose list
// never gets ready sets its own short ListTimeout after this.
func fastDebloatWait(t *testing.T) {
	t.Helper()
	savedInterval, savedTimeout := nextPreinstalledPolicy.ListInterval, nextPreinstalledPolicy.ListTimeout
	nextPreinstalledPolicy.ListInterval, nextPreinstalledPolicy.ListTimeout = 5*time.Millisecond, 30*time.Second
	t.Cleanup(func() {
		nextPreinstalledPolicy.ListInterval, nextPreinstalledPolicy.ListTimeout = savedInterval, savedTimeout
	})
}

// Model a normal Play boot with an installed module and a verified host cache.
const fakeAliasData = "test alias"

func fakeInstalledPlayModule(t *testing.T, m *Manager, inst *avd.Instance) {
	t.Helper()
	fx := m.linkerIO(t.Context(), inst)
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("stock")), FixSHA256: guestpatch.SHA256Hex([]byte(fakeAliasData))}
	writeTestFile(t, playAliasCache(fx.cache, rec.OrigSHA256), fakeAliasData)
	if err := writeLinkerAliasRecord(fx.record, rec); err != nil {
		t.Fatal(err)
	}
}

func fakeModuleProbe(out io.Writer, orig, fix, version string) {
	fmt.Fprintf(out, "installed\noriginal=%s\nalias=%s\nversionCode=%s\n%s  linker64.alias\n", orig, fix, version, fix)
	if version == strconv.Itoa(nextModuleVersion) {
		fmt.Fprintln(out, nextSEPolicySHA256+"  "+nextSEPolicyFile)
	}
	fmt.Fprintln(out, guestpatch.SHA256Hex([]byte(nextBootCompleted))+"  boot-completed.sh")
}

// nextBootInstance creates the API 37 Play image used by the setup tests.
func nextBootInstance(t *testing.T, m *Manager, req CreateRequest) *avd.Instance {
	t.Helper()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, m.Root, spec)
	i := 6
	req.Engine, req.Index, req.filesOnly = engine.Next, &i, true
	if _, err := m.Create(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	fakeInstalledPlayModule(t, m, inst)
	return inst
}

// writeNextLauncherAPK puts the list launcher's APK where the setup expects it.
func writeNextLauncherAPK(t *testing.T, m *Manager) {
	t.Helper()
	testutil.WriteLauncherFixture(t, m.Root.Dir, []byte("apk"))
}

// writeRegionalReceipts writes the launch receipts the after-boot regional steps consume.
func writeRegionalReceipts(t *testing.T, m *Manager, i int) {
	t.Helper()
	s, err := m.readRegional(i)
	if err != nil || s == nil {
		t.Fatalf("regional settings: %+v, %v", s, err)
	}
	if s.LocaleRequest != nil {
		if err := os.WriteFile(m.localeBootPath(i), []byte(s.LocaleRequest.ID), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if s.TimeZoneRequest != "" {
		if err := os.WriteFile(m.zoneBootPath(i), []byte(s.TimeZoneRequest), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// fakeNextQemu makes afterBoot find a running qemu.
func fakeNextQemu(t *testing.T) {
	t.Helper()
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) {
		return win.Process{PID: 4242, Created: 1234}, true, nil
	}
	t.Cleanup(func() { afterBootFindQemu = saved })
}

func TestAfterBootNextHostIme(t *testing.T) {
	fakeNextQemu(t)
	fastDebloatWait(t)
	for _, tc := range []struct {
		name        string
		mode        bootSetup
		initialized bool
		apk         uint32
		guest       hostImeProbe
		fail        bool
		wantDefault string
	}{
		{"first boot", setupLaunched, false, 4901, hostImeProbe{Default: gboard}, false, hostImeID},
		{"catch up", setupLaunched, true, 4902, hostImeProbe{}, false, hostImeID},
		{"old APK", setupLaunched, false, 4900, hostImeProbe{Default: gboard}, false, gboard},
		{"missing APK", setupLaunched, false, 0, hostImeProbe{}, false, ""},
		{"user keyboard", setupLaunched, false, 4901, hostImeProbe{Default: sogouIME}, false, sogouIME},
		{"install fails", setupLaunched, false, 4901, hostImeProbe{Default: gboard}, true, gboard},
		{"upgrade fails", setupLaunched, true, 4901, hostImeProbe{Installed: 4900, Default: aospIME}, true, aospIME},
		{"take over", setupAdopted, true, 4901, hostImeProbe{Default: gboard}, false, hostImeID},
		{"take over unchanged", setupAdopted, true, 4901, hostImeProbe{Installed: 4901, Default: hostImeID, Marked: true}, false, hostImeID},
		{"upgrade after user choice", setupNextRebooted, true, 4901, hostImeProbe{Installed: 4900, Default: gboard, Marked: true}, false, gboard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			var logs []logLine
			m := New(r, logx.New(lockedSink(func(level logx.Level, msg string) {
				if strings.Contains(msg, "宿主输入法") {
					logs = append(logs, logLine{level, msg})
				}
			})))
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			if tc.initialized {
				if err := writeInitMetaFixture(m.Root, inst.Index, true, "pixel", "", false, "host", nil); err != nil {
					t.Fatal(err)
				}
				m.guestTune().RecordPreinstalledVersion(inst.Index)
			}
			if tc.apk != 0 {
				writeMinimalAPK(t, r.ImeAPK(), hostImePackage, tc.apk)
			}
			f := &nextBootFake{ime: tc.guest}
			install := "install -r " + r.ImeAPK()
			if tc.fail {
				f.fail = []string{install}
			}
			m.ADB.Exec = f.exec
			// The IME is optional: it runs only after the first-boot record is written,
			// so a slow install cannot use up a create's time budget before it.
			probed, initializedAtProbe := false, false
			f.onImeProbe = func() { probed, initializedAtProbe = true, m.initialized(inst.Index) }
			prog := &progressor{}
			ready := false
			if tc.mode == setupAdopted {
				prog.lazyReady = func() *readyTracker { ready = true; return nil }
			}
			got, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), tc.mode, "", time.Time{}, "", "", prog)
			if err != nil || got.FirstBoot == tc.initialized || !m.initialized(inst.Index) {
				t.Fatalf("boot = %+v, %v, meta = %v", got, err, r.InstanceMeta(inst.Index))
			}
			if probed && !initializedAtProbe {
				t.Errorf("host IME probed before the first-boot record was written: %q", f.cmds)
			}
			if tc.initialized && (f.count("svc bluetooth disable") != 0 || f.listCalls != 0) {
				t.Errorf("repeated first boot: %q", f.cmds)
			}
			if f.ime.Default != tc.wantDefault || got.HostIME != (tc.wantDefault == hostImeID) {
				t.Errorf("default = %q, HostIME = %v, want %q", f.ime.Default, got.HostIME, tc.wantDefault)
			}
			if tc.apk < 4901 {
				if f.countExact(install) != 0 || f.count(hostImePackage) != 0 {
					t.Errorf("touched guest IME: %q", f.cmds)
				}
				if tc.apk == 0 && len(logs) != 0 {
					t.Errorf("missing APK should be silent: %v", logs)
				}
				if tc.apk != 0 && (len(logs) != 1 || !strings.Contains(logs[0].msg, "4900") || !strings.Contains(logs[0].msg, "4901")) {
					t.Errorf("skip log = %v", logs)
				}
				return
			}
			wantInstall := tc.guest.Installed < int64(tc.apk)
			if f.countExact(hostImeProbeScript) != 1 || f.countExact(install) != boolInt(wantInstall) {
				t.Fatalf("expected one probe, install=%v: %q", wantInstall, f.cmds)
			}
			if tc.mode == setupAdopted && ready != wantInstall {
				t.Errorf("take-over started ready tracking = %v, want %v", ready, wantInstall)
			}
			if tc.fail && (len(logs) != 1 || logs[0].level != logx.Warn || !strings.Contains(logs[0].msg, "安装失败")) {
				t.Errorf("install warning = %v", logs)
			}
			if f.count("ime enable "+hostImeID) != boolInt(!tc.fail && tc.guest.Installed == 0) ||
				f.count("ime set "+hostImeID) != boolInt(tc.wantDefault != tc.guest.Default) ||
				f.count("touch "+hostImeMarker) != boolInt(!tc.fail && !tc.guest.Marked) {
				t.Errorf("unexpected IME selection: %q", f.cmds)
			}
		})
	}
}

// TestAfterBootNextAllowInstallSources (ModAVD/ModAVD#660): every completed boot of a next instance runs the
// install-sources step, the first boot, a normal boot and a boot without root (KernelSU off) alike, as classic
// does in 7c.
func TestAfterBootNextAllowInstallSources(t *testing.T) {
	for _, tc := range []struct {
		name        string
		initialized bool
		noRoot      bool
	}{
		{"first boot", false, false},
		{"normal boot", true, false},
		{"no root", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			if tc.initialized {
				if err := writeInitMetaFixture(m.Root, inst.Index, true, "pixel", "", false, "host", nil); err != nil {
					t.Fatal(err)
				}
				m.guestTune().RecordPreinstalledVersion(inst.Index)
			}
			fastDebloatWait(t)
			f := &nextBootFake{}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			s := instsettings.Defaults()
			if tc.noRoot {
				s.NextKernelSU = "off"
			}
			if _, err := m.afterBoot(t.Context(), inst, s, setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			if n := f.countExact(guesttune.AllowInstallSourcesScript); n != 1 {
				t.Errorf("the install-sources script ran %d times, want 1: %q", n, f.cmds)
			}
		})
	}
}

// A failed install-sources script is only a warning: the boot completes, as on classic.
func TestAfterBootNextAllowInstallSourcesFailure(t *testing.T) {
	r, _ := portPlanRoot(t)
	var warnings []string
	m := New(r, logx.New(lockedSink(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	})))
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if err := writeInitMetaFixture(m.Root, inst.Index, true, "pixel", "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	m.guestTune().RecordPreinstalledVersion(inst.Index)
	fastDebloatWait(t)
	f := &nextBootFake{fail: []string{"appops write-settings"}}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatalf("a failed install-sources step ended the boot: %v", err)
	}
	if n := f.countExact(guesttune.AllowInstallSourcesScript); n != 1 {
		t.Fatalf("the install-sources script ran %d times, want 1: %q", n, f.cmds)
	}
	found := false
	for _, w := range warnings {
		found = found || strings.Contains(w, "放开「安装未知应用」没做完")
	}
	if !found {
		t.Errorf("no warning for the failed step: %q", warnings)
	}
}

// TestAfterBootNextFirstBootSteps: the first boot of a next instance disables only the preinstalled
// apps the image has, installs and selects the list launcher, removes Pixel, records the renderer,
// locks the orientation and applies the pending language and time zone, in that order. The init
// record has the classic launcher/renderer fields and no error.
func TestAfterBootNextFirstBootSteps(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("zh-CN"), TimeZone: textPtr("Asia/Shanghai")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	writeRegionalReceipts(t, m, i)
	fastDebloatWait(t)
	s, err := m.readRegional(i)
	if err != nil || s == nil || s.LocaleRequest == nil {
		t.Fatalf("language request: %+v, %v", s, err)
	}
	f := &nextBootFake{
		packages:   []string{"com.google.android.youtube", "com.google.android.apps.maps", guesthome.ClassicStockPackage},
		regionalID: s.LocaleRequest.ID,
	}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta := m.Root.InstanceMeta(i)
	if meta == nil || !jsonTruthy(meta.Get("initialized")) {
		t.Fatalf("not initialized: %v", meta)
	}
	if got, _ := meta.Get("launcher").Str(); got != guesthome.Package {
		t.Errorf("launcher = %q", got)
	}
	if got, _ := meta.Get("renderer").Str(); !strings.Contains(got, "GLES:") {
		t.Errorf("renderer = %q", got)
	}
	if items := meta.Get("initErrors").Items(); len(items) != 0 {
		t.Errorf("initErrors = %v", items)
	}
	if s, _ := m.readRegional(i); s.LocaleRequest != nil || s.TimeZoneRequest != "" {
		t.Errorf("regional request not acknowledged: %+v", s)
	}

	order := []string{
		"svc bluetooth disable",
		"pm disable-user --user 0 com.google.android.youtube",
		"install -r ",
		"set-home-activity",
		"wm user-rotation lock",
		"org.modavd.regional.Regional",
	}
	last := -1
	for _, sub := range order {
		at := f.index(sub)
		if at < 0 {
			t.Fatalf("missing %q in %q", sub, f.cmds)
		}
		if at <= last {
			t.Fatalf("%q out of order in %q", sub, f.cmds)
		}
		last = at
	}
	if n := f.count("pm disable-user --user 0 com.google.android.googlequicksearchbox"); n != 0 {
		t.Errorf("a package the image does not have was disabled: %q", f.cmds)
	}
	if n := f.count("pm disable-user --user 0 com.google.android.apps.maps"); n != 1 {
		t.Errorf("an installed package was not disabled once: %q", f.cmds)
	}
}

// TestAfterBootNextSecondBootChecks: an initialized instance does no first-boot work again, but the
// launcher is checked and the orientation policy runs.
func TestAfterBootNextSecondBootChecks(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	if err := writeInitMetaFixture(m.Root, i, true, guesthome.Package, "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	fastDebloatWait(t)
	f := &nextBootFake{packages: []string{guesthome.ClassicStockPackage}}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	if f.count("svc bluetooth disable") != 0 || f.count("install -r ") != 0 {
		t.Errorf("the second boot repeated the first-boot setup: %q", f.cmds)
	}
	if f.count("pm list packages --user 0 "+guesthome.ClassicStockPackage) != 1 {
		t.Errorf("the launcher was not checked: %q", f.cmds)
	}
	if f.count("wm user-rotation lock") != 1 {
		t.Errorf("the orientation policy did not run: %q", f.cmds)
	}
}

// TestRecheckRenderer (ModAVD/ModAVD#612): the renderer is read again only when the boot's render setting differs
// from the one the record was made with, and the re-read updates the record. The lavapipe of the new engine's
// software rendering counts as a software implementation.
func TestRecheckRenderer(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	const nvidia = "GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0"
	const lavapipe = "GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (lavapipe (Mesa 24.2)), OpenGL ES 3.2"
	if err := writeInitMetaFixture(m.Root, i, true, "pixel", nvidia, false, "host", nil); err != nil {
		t.Fatal(err)
	}
	f := &nextBootFake{gles: lavapipe}
	m.ADB.Exec = f.exec

	// The record was made with the setting the instance starts with: nothing is read, the record stays.
	m.guestTune().RecheckRenderer(ctx, inst, instsettings.Defaults())
	if n := f.count("dumpsys SurfaceFlinger"); n != 0 {
		t.Fatalf("the renderer was read with the setting unchanged: %d reads", n)
	}
	if got, _ := r.InstanceMeta(i).Get("renderer").Str(); got != nvidia {
		t.Errorf("renderer = %q, want %q", got, nvidia)
	}

	// The user changes config.ini's hw.gpu.mode to software and boots again: the renderer is read once more, and
	// the record follows the setting and the lavapipe it now runs.
	cfgPath := filepath.Join(inst.Dir, "config.ini")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hw.gpu.mode=host") {
		t.Fatalf("config.ini has no hw.gpu.mode=host:\n%s", data)
	}
	if err := os.WriteFile(cfgPath, []byte(strings.Replace(string(data), "hw.gpu.mode=host", "hw.gpu.mode=software", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	m.guestTune().RecheckRenderer(ctx, changed, instsettings.Defaults())
	if f.count("dumpsys SurfaceFlinger") != 1 {
		t.Fatalf("the renderer was not read again after the setting changed: %q", f.cmds)
	}
	meta := r.InstanceMeta(i)
	if got, _ := meta.Get("renderer").Str(); got != lavapipe {
		t.Errorf("renderer = %q, want %q", got, lavapipe)
	}
	if sw, _ := meta.Get("softwareRenderer").BoolVal(); !sw {
		t.Error("the lavapipe was not recorded as a software renderer")
	}
	if mode, _ := meta.Get("gpuMode").Str(); mode != "software" {
		t.Errorf("gpuMode = %q, want software", mode)
	}

	// A read that gives nothing is not a detection: the record keeps the setting and the renderer it was made
	// with, and the next boot reads again instead of trusting a guess.
	if err := os.WriteFile(cfgPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	back, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	f.fail = []string{"dumpsys SurfaceFlinger"}
	m.guestTune().RecheckRenderer(ctx, back, instsettings.Defaults())
	if f.count("dumpsys SurfaceFlinger") != 2 {
		t.Fatalf("the changed setting was not read again: %q", f.cmds)
	}
	meta = r.InstanceMeta(i)
	if got, _ := meta.Get("renderer").Str(); got != lavapipe {
		t.Errorf("a failed read overwrote the renderer: %q", got)
	}
	if mode, _ := meta.Get("gpuMode").Str(); mode != "software" {
		t.Errorf("a failed read overwrote gpuMode: %q", mode)
	}

	// The read works again: the record follows the setting and what the guest now reports.
	f.fail = nil
	f.gles = nvidia
	m.guestTune().RecheckRenderer(ctx, back, instsettings.Defaults())
	meta = r.InstanceMeta(i)
	if got, _ := meta.Get("renderer").Str(); got != nvidia {
		t.Errorf("renderer = %q, want %q", got, nvidia)
	}
	if sw, _ := meta.Get("softwareRenderer").BoolVal(); sw {
		t.Error("the NVIDIA renderer was recorded as software")
	}
	if mode, _ := meta.Get("gpuMode").Str(); mode != "host" {
		t.Errorf("gpuMode = %q, want host", mode)
	}

	// A record without a render setting (an instance initialized before it was recorded, or a first boot whose
	// read failed) is read again even when config.ini's setting looks unchanged: there is nothing to compare it with.
	if err := r.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Delete("gpuMode")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reads := f.count("dumpsys SurfaceFlinger")
	m.guestTune().RecheckRenderer(ctx, back, instsettings.Defaults())
	if f.count("dumpsys SurfaceFlinger") != reads+1 {
		t.Errorf("a record without gpuMode was not read again: %q", f.cmds)
	}
	if mode, _ := r.InstanceMeta(i).Get("gpuMode").Str(); mode != "host" {
		t.Errorf("gpuMode = %q after the re-read, want host", mode)
	}
}

// TestRecheckRendererOnlyOnLaunchedBoot (ModAVD/ModAVD#612): the renderer is read again only on a boot this start
// launched. A taken-over qemu - a guest reboot inside the same one included - may run another render setting than
// config.ini has now, so its renderer must not be recorded under the current setting; the next real launch reads it.
func TestRecheckRendererOnlyOnLaunchedBoot(t *testing.T) {
	const nvidia = "GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0"
	const lavapipe = "GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (lavapipe (Mesa 24.2)), OpenGL ES 3.2"
	for _, tc := range []struct {
		name  string
		mode  bootSetup
		reads int
	}{
		{"launched", setupLaunched, 1},
		{"adopted", setupAdopted, 0},
		{"owed", setupOwed, 0},
		{"guest reboot", setupNextRebooted, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			ctx := context.Background()
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			if err := writeInitMetaFixture(m.Root, i, true, guesthome.Package, nvidia, false, "host", nil); err != nil {
				t.Fatal(err)
			}
			m.guestTune().RecordPreinstalledVersion(i)
			// config.ini now says software, while the qemu of every mode here was launched with host
			cfgPath := filepath.Join(inst.Dir, "config.ini")
			raw, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), "hw.gpu.mode=host") {
				t.Fatalf("config.ini has no hw.gpu.mode=host:\n%s", raw)
			}
			if err := os.WriteFile(cfgPath, []byte(strings.Replace(string(raw), "hw.gpu.mode=host", "hw.gpu.mode=software", 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			changed, err := m.instance(i)
			if err != nil {
				t.Fatal(err)
			}
			f := &nextBootFake{gles: lavapipe}
			m.ADB.Exec = f.exec
			m.afterBootNextChecks(ctx, changed, instsettings.Defaults(), tc.mode, "", false)
			if n := f.count("dumpsys SurfaceFlinger"); n != tc.reads {
				t.Errorf("dumpsys reads = %d, want %d: %q", n, tc.reads, f.cmds)
			}
			meta := r.InstanceMeta(i)
			if tc.reads == 1 {
				if mode, _ := meta.Get("gpuMode").Str(); mode != "software" {
					t.Errorf("gpuMode = %q after the launched boot, want software", mode)
				}
			} else if mode, _ := meta.Get("gpuMode").Str(); mode != "host" {
				t.Errorf("gpuMode = %q after a taken-over boot, want the record left at host", mode)
			}
		})
	}
}

// TestAfterBootNextFirstBootEmptyRendererRetried (ModAVD/ModAVD#612): a first boot whose renderer read gives
// nothing is still a finished initialization (the probe is optional), but it records no render setting: the next
// launch with the same setting reads again, since there is no setting to match. Otherwise the same-setting
// shortcut would keep the empty record forever.
func TestAfterBootNextFirstBootEmptyRendererRetried(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	fastDebloatWait(t)
	f := &nextBootFake{fail: []string{"dumpsys SurfaceFlinger"}}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta := r.InstanceMeta(i)
	if !jsonTruthy(meta.Get("initialized")) {
		t.Fatal("the failed optional renderer probe blocked the first boot")
	}
	for _, key := range []string{"renderer", "softwareRenderer", "gpuMode"} {
		if meta.Get(key) != nil {
			t.Errorf("a failed renderer read recorded %s: %v", key, meta.Get(key))
		}
	}

	// The next launch with the same setting: no setting was recorded to match, so it reads again and records both.
	f.fail = nil
	f.gles = "GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (lavapipe (Mesa 24.2)), OpenGL ES 3.2"
	next, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.afterBoot(ctx, next, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta = r.InstanceMeta(i)
	if got, _ := meta.Get("renderer").Str(); !strings.Contains(got, "lavapipe") {
		t.Errorf("renderer = %q after the retry", got)
	}
	if mode, _ := meta.Get("gpuMode").Str(); mode != next.Config.Value("hw.gpu.mode") {
		t.Errorf("gpuMode = %q, want the current setting %q", mode, next.Config.Value("hw.gpu.mode"))
	}
}

// TestAfterBootNextOldPreviewGetsLauncher: an instance initialized by the first new-engine version has no
// launcher record and still runs the stock launcher. The next launched boot installs the list launcher and
// keeps it initialized.
func TestAfterBootNextOldPreviewGetsLauncher(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	fastDebloatWait(t)
	f := &nextBootFake{packages: []string{guesthome.ClassicStockPackage}, home: guesthome.ClassicStockPackage + "/.Launcher"}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta := m.Root.InstanceMeta(i)
	if !jsonTruthy(meta.Get("initialized")) {
		t.Error("the catch-up unset initialized")
	}
	if got, _ := meta.Get("launcher").Str(); got != guesthome.Package {
		t.Errorf("launcher = %q after the catch-up", got)
	}
	for _, sub := range []string{"install -r ", "set-home-activity", "pm uninstall --user 0 " + guesthome.ClassicStockPackage} {
		if f.count(sub) == 0 {
			t.Errorf("missing %q in %q", sub, f.cmds)
		}
	}
}

// TestAfterBootNextOldPreviewKeepsChosenHome: an old preview instance has no launcher record, but an empty
// record does not mean the user still runs the stock launcher. A HOME the user chose, or one that cannot be
// read, is kept: only the stock launcher is migrated (as classic ensureListLauncher reads HOME first).
func TestAfterBootNextOldPreviewKeepsChosenHome(t *testing.T) {
	for _, tc := range []struct {
		name string
		home string
		fail []string
	}{
		{"user selected", "com.example.other/.Home", nil},
		{"unreadable", "", []string{"resolve-activity"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			ctx := context.Background()
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			writeNextLauncherAPK(t, m)
			if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
				t.Fatal(err)
			}
			fastDebloatWait(t)
			f := &nextBootFake{packages: []string{guesthome.ClassicStockPackage}, home: tc.home, fail: tc.fail}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			for _, sub := range []string{"install -r ", "set-home-activity", "pm uninstall --user 0 "} {
				if f.count(sub) != 0 {
					t.Errorf("the kept HOME was changed (%q): %q", sub, f.cmds)
				}
			}
			if got, _ := m.Root.InstanceMeta(i).Get("launcher").Str(); got != "" {
				t.Errorf("launcher = %q after keeping the user's HOME", got)
			}
		})
	}
}

// TestAfterBootNextPixelRecordChecksHome: a first boot without the launcher APK records launcher=pixel. When the
// APK arrives with a later version, that record is no more proof than an empty one that the user still runs the
// stock launcher: a HOME the user chose (or one that cannot be read) is kept and the record stays, while the
// stock launcher is migrated as before.
func TestAfterBootNextPixelRecordChecksHome(t *testing.T) {
	for _, tc := range []struct {
		name    string
		home    string
		fail    []string
		migrate bool
	}{
		{"user selected", "com.example.other/.Home", nil, false},
		{"unreadable", "", []string{"resolve-activity"}, false},
		{"stock launcher", guesthome.ClassicStockPackage + "/.Launcher", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			ctx := context.Background()
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			writeNextLauncherAPK(t, m)
			if err := writeInitMetaFixture(m.Root, i, true, "pixel", "", false, "host", nil); err != nil {
				t.Fatal(err)
			}
			fastDebloatWait(t)
			f := &nextBootFake{packages: []string{guesthome.ClassicStockPackage}, home: tc.home, fail: tc.fail}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			want := "pixel"
			if tc.migrate {
				want = guesthome.Package
			}
			for _, sub := range []string{"install -r ", "set-home-activity", "pm uninstall --user 0 " + guesthome.ClassicStockPackage} {
				if n := f.count(sub); (n != 0) != tc.migrate {
					t.Errorf("%q ran %d times, migrate=%v: %q", sub, n, tc.migrate, f.cmds)
				}
			}
			if got, _ := m.Root.InstanceMeta(i).Get("launcher").Str(); got != want {
				t.Errorf("launcher = %q, want %q", got, want)
			}
		})
	}
}

// TestAfterBootNextFailuresDoNotStopBoot: a failed orientation and language step are recorded in
// initErrors and the boot still succeeds; the later step runs after the earlier failure.
func TestAfterBootNextFailuresDoNotStopBoot(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("zh-CN"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	writeRegionalReceipts(t, m, i)
	fastDebloatWait(t)
	s, _ := m.readRegional(i)
	f := &nextBootFake{
		packages:   []string{guesthome.ClassicStockPackage},
		fail:       []string{"wm user-rotation lock", "org.modavd.regional.Regional"},
		regionalID: s.LocaleRequest.ID,
	}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatalf("a failed step stopped the boot: %v", err)
	}
	meta := m.Root.InstanceMeta(i)
	if jsonTruthy(meta.Get("initialized")) {
		t.Error("initialized although steps failed")
	}
	errorsText := ""
	for _, v := range meta.Get("initErrors").Items() {
		s, _ := v.Str()
		errorsText += s + "\n"
	}
	if !strings.Contains(errorsText, "方向") || !strings.Contains(errorsText, "语言") {
		t.Errorf("initErrors = %q", errorsText)
	}
	if f.index("wm user-rotation lock") > f.index("org.modavd.regional.Regional") {
		t.Errorf("the language step did not run after the failed orientation: %q", f.cmds)
	}
}

// TestAfterBootNextDebloatWaitsForFullList: right after boot `pm list packages --user 0` can exit 0 while
// answering with a short list; the step waits until two reads in a row give the complete list, then disables
// every manifest package the image has — Gemini and Personal Safety among them, the two only the new engine's
// manifest carries — and records the manifest version.
func TestAfterBootNextDebloatWaitsForFullList(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	fastDebloatWait(t)
	f := &nextBootFake{
		packages:  []string{"com.google.android.youtube", "com.google.android.apps.bard", "com.google.android.apps.safetyhub"},
		listShort: 2,
	}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta := m.Root.InstanceMeta(i)
	if meta == nil || !jsonTruthy(meta.Get("initialized")) {
		t.Fatalf("not initialized: %v", meta)
	}
	if items := meta.Get("initErrors").Items(); len(items) != 0 {
		t.Errorf("initErrors = %v", items)
	}
	for _, pkg := range []string{"com.google.android.youtube", "com.google.android.apps.bard", "com.google.android.apps.safetyhub"} {
		if n := f.count("pm disable-user --user 0 " + pkg); n != 1 {
			t.Errorf("%s was disabled %d times, want 1: %q", pkg, n, f.cmds)
		}
	}
	if n := f.count("pm disable-user"); n != 1 {
		t.Errorf("first pass used %d adb shell calls, want 1", n)
	}
	if first, bt := f.index("pm list packages --user 0"), f.index("svc bluetooth disable"); first < 0 || first >= bt || bt >= f.index("pm disable-user") {
		t.Errorf("Bluetooth setup did not overlap the package list wait: %q", f.cmds)
	}
	if v, _ := meta.Get(guesttune.PreinstalledVersionKey).Int(); v != guesttune.PreinstalledVersion {
		t.Errorf("%s = %d, want %d", guesttune.PreinstalledVersionKey, v, guesttune.PreinstalledVersion)
	}
	// Nothing was disabled while the list was short: the short answers really happened, and the first
	// disable-user comes only after the list reads.
	if f.servedShort != 2 {
		t.Errorf("the fake served %d short lists, want 2: %q", f.servedShort, f.cmds)
	}
	reads, first := 0, -1
	for k, c := range f.cmds {
		if strings.HasPrefix(c, "pm disable-user") {
			first = k
			break
		}
		if c == "pm list packages --user 0" {
			reads++
		}
	}
	if first < 0 {
		t.Fatalf("nothing was disabled: %q", f.cmds)
	}
	if reads < 2 {
		t.Errorf("only %d package-list reads before the first disable, want the list waited for", reads)
	}
}

// TestAfterBootNextDebloatListNeverReady: a package list that never becomes complete, or whose reads always
// fail, is a failure and never "nothing to disable": the first boot records it in initErrors, leaves the
// instance uninitialized and records no manifest version, and no app is disabled.
func TestAfterBootNextDebloatListNeverReady(t *testing.T) {
	for _, tc := range []struct {
		name      string
		listShort int
		listFail  bool
	}{
		{"list never complete", 1 << 30, false},
		{"reads always fail", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			writeNextLauncherAPK(t, m)
			fastDebloatWait(t)
			nextPreinstalledPolicy.ListTimeout = 300 * time.Millisecond // waited out in full; restored by fastDebloatWait
			f := &nextBootFake{listShort: tc.listShort, listFail: tc.listFail}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(context.Background(), inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			meta := m.Root.InstanceMeta(i)
			if jsonTruthy(meta.Get("initialized")) {
				t.Error("initialized although the package list never became ready")
			}
			errorsText := ""
			for _, v := range meta.Get("initErrors").Items() {
				s, _ := v.Str()
				errorsText += s + "\n"
			}
			if !strings.Contains(errorsText, "预装应用列表没就绪") {
				t.Errorf("initErrors = %q", errorsText)
			}
			if n := f.count("pm disable-user"); n != 0 {
				t.Errorf("apps were disabled although the list was never ready: %q", f.cmds)
			}
			if v, _ := meta.Get(guesttune.PreinstalledVersionKey).Int(); v == guesttune.PreinstalledVersion {
				t.Error("the manifest version was recorded although the debloat step failed")
			}
		})
	}
}

// TestAfterBootNextDebloatRetriesFailedPackages: one package's `pm disable-user` fails while another's
// succeeds. The failed one is retried on its own; it succeeds on the retry and nothing is recorded as a
// failure, or it keeps failing and is named in the failure (with the tail of its command output) while the
// other package is disabled anyway.
func TestAfterBootNextDebloatRetriesFailedPackages(t *testing.T) {
	const bad = "com.google.android.youtube"
	const good = "com.google.android.apps.bard"
	for _, tc := range []struct {
		name    string
		failAll bool
	}{
		{"succeeds on retry", false},
		{"keeps failing", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			writeNextLauncherAPK(t, m)
			fastDebloatWait(t)
			f := &nextBootFake{packages: []string{bad, good}}
			f.disableAttempt = func(pkg string, n int) (bool, bool, string) {
				if pkg == bad && (tc.failAll || n == 1) {
					return false, false, "Unknown package: " + pkg
				}
				return true, true, ""
			}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(context.Background(), inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			meta := m.Root.InstanceMeta(i)
			if n := f.attempts[good]; n != 1 {
				t.Errorf("%s was attempted %d times, want 1 (not redone once disabled): %q", good, n, f.cmds)
			}
			if !slices.Contains(f.disabled, good) {
				t.Errorf("%s was not disabled: %v", good, f.disabled)
			}
			if tc.failAll {
				if n := f.attempts[bad]; n != nextPreinstalledPolicy.Rounds {
					t.Errorf("%s was attempted %d times, want the %d rounds: %q", bad, n, nextPreinstalledPolicy.Rounds, f.cmds)
				}
				if jsonTruthy(meta.Get("initialized")) {
					t.Error("initialized although a package stayed enabled")
				}
				errorsText := ""
				for _, v := range meta.Get("initErrors").Items() {
					s, _ := v.Str()
					errorsText += s + "\n"
				}
				if !strings.Contains(errorsText, bad) || !strings.Contains(errorsText, "Unknown package") {
					t.Errorf("initErrors = %q, want the package and its command output", errorsText)
				}
				if v, _ := meta.Get(guesttune.PreinstalledVersionKey).Int(); v == guesttune.PreinstalledVersion {
					t.Error("the manifest version was recorded although the debloat step failed")
				}
				return
			}
			if n := f.attempts[bad]; n != 2 {
				t.Errorf("%s was attempted %d times, want the retry: %q", bad, n, f.cmds)
			}
			if !slices.Contains(f.disabled, bad) {
				t.Errorf("%s was not disabled after the retry: %v", bad, f.disabled)
			}
			if !jsonTruthy(meta.Get("initialized")) {
				t.Error("not initialized although the retry disabled the package")
			}
			if items := meta.Get("initErrors").Items(); len(items) != 0 {
				t.Errorf("initErrors = %v", items)
			}
			if v, _ := meta.Get(guesttune.PreinstalledVersionKey).Int(); v != guesttune.PreinstalledVersion {
				t.Errorf("%s = %d, want %d", guesttune.PreinstalledVersionKey, v, guesttune.PreinstalledVersion)
			}
		})
	}
}

// TestAfterBootNextDebloatVerifyRetries: a disable command can exit 0 and print disabled-user without the
// package being off. The verification read of the disabled list catches it and the package is retried.
func TestAfterBootNextDebloatVerifyRetries(t *testing.T) {
	const pkg = "com.google.android.youtube"
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	fastDebloatWait(t)
	f := &nextBootFake{packages: []string{pkg}}
	f.disableAttempt = func(p string, n int) (bool, bool, string) {
		if p == pkg && n == 1 {
			// exits 0 and prints disabled-user, but the package stays enabled
			return true, false, ""
		}
		return true, true, ""
	}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(context.Background(), inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	if n := f.attempts[pkg]; n != 2 {
		t.Errorf("%s was attempted %d times, want the verification's retry: %q", pkg, n, f.cmds)
	}
	if !slices.Contains(f.disabled, pkg) {
		t.Errorf("%s was not disabled: %v", pkg, f.disabled)
	}
	if n := f.count("pm list packages -d --user 0"); n < 2 {
		t.Errorf("the disabled list was read %d times, want the verification read: %q", n, f.cmds)
	}
	meta := m.Root.InstanceMeta(i)
	if !jsonTruthy(meta.Get("initialized")) {
		t.Error("not initialized although the retry disabled the package")
	}
	if items := meta.Get("initErrors").Items(); len(items) != 0 {
		t.Errorf("initErrors = %v", items)
	}
}

// TestAfterBootNextDebloatCatchUp: an initialized instance whose record has no manifest version (initialized by
// an older version) runs the disable step on its next boot and records the version; packages already disabled
// are not touched again. One whose record is already current does nothing. A failed catch-up leaves the record
// alone for the next boot and does not unset initialized. The catch-up runs the disable step and nothing else:
// no first-boot step runs with it.
func TestAfterBootNextDebloatCatchUp(t *testing.T) {
	for _, tc := range []struct {
		name       string
		recorded   int64 // the manifest version in the record; -1 means the key is absent
		failAll    bool
		wantRun    bool
		wantRecord bool
	}{
		{"missing record", -1, false, true, true},
		{"older record", 0, false, true, true},
		{"already current", guesttune.PreinstalledVersion, false, false, false},
		{"catch-up fails", -1, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			initial := map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}
			if tc.recorded >= 0 {
				initial[guesttune.PreinstalledVersionKey] = jsonord.NewInt(tc.recorded)
			}
			if err := m.Root.UpdateInstanceMeta(i, initial); err != nil {
				t.Fatal(err)
			}
			fastDebloatWait(t)
			f := &nextBootFake{packages: []string{"com.google.android.youtube", "com.google.android.apps.bard"}}
			// The YouTube package is already disabled on the guest: it must not be touched again.
			f.disabled = []string{"com.google.android.youtube"}
			if tc.failAll {
				f.disableAttempt = func(p string, _ int) (bool, bool, string) {
					return false, false, "Unknown package: " + p
				}
			}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(context.Background(), inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			if tc.wantRun {
				want := 1
				if tc.failAll {
					want = nextPreinstalledPolicy.Rounds // retried on its own until the rounds run out
				}
				if n := f.count("pm disable-user --user 0 com.google.android.apps.bard"); n != want {
					t.Errorf("bard was disabled %d times, want %d: %q", n, want, f.cmds)
				}
				if n := f.count("pm disable-user --user 0 com.google.android.youtube"); n != 0 {
					t.Errorf("an already-disabled package was processed again: %q", f.cmds)
				}
			} else if n := f.count("pm disable-user"); n != 0 {
				t.Errorf("the current record still ran the disable step: %q", f.cmds)
			}
			if n := f.count("svc bluetooth disable"); n != 0 {
				t.Errorf("the catch-up ran a first-boot step: %q", f.cmds)
			}
			if n := f.count("install -r "); n != 0 {
				t.Errorf("the catch-up ran a first-boot step: %q", f.cmds)
			}
			meta := m.Root.InstanceMeta(i)
			if !jsonTruthy(meta.Get("initialized")) {
				t.Error("the catch-up unset initialized")
			}
			v, ok := meta.Get(guesttune.PreinstalledVersionKey).Int()
			switch {
			case tc.wantRecord:
				if !ok || v != guesttune.PreinstalledVersion {
					t.Errorf("%s = %d (%v), want %d", guesttune.PreinstalledVersionKey, v, ok, guesttune.PreinstalledVersion)
				}
			case tc.recorded >= 0:
				if !ok || v != tc.recorded {
					t.Errorf("%s = %d (%v), want it kept at %d", guesttune.PreinstalledVersionKey, v, ok, tc.recorded)
				}
			default:
				if ok {
					t.Errorf("%s was recorded although the catch-up did not finish: %d", guesttune.PreinstalledVersionKey, v)
				}
			}
		})
	}
}

// TestClassicFirstBootNoNextDebloatPackages: the classic first boot disables exactly guesttune.ClassicPreinstalled(): the two
// packages only the new engine's manifest carries (Gemini, Personal Safety) are not among its commands.
func TestClassicFirstBootNoNextDebloatPackages(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	var commands []string
	m.ADB.Exec = func(_ context.Context, args []string, _, _ io.Writer) int {
		commands = append(commands, strings.Join(args, " "))
		return 0
	}
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	m.firstBootInit(context.Background(), inst, instsettings.Defaults(), "", "")
	joined := strings.Join(commands, "\n")
	for _, pkg := range []string{"com.google.android.apps.bard", "com.google.android.apps.safetyhub"} {
		if strings.Contains(joined, pkg) {
			t.Errorf("the classic first boot disabled %s: %q", pkg, commands)
		}
	}
	if !strings.Contains(joined, "pm disable-user --user 0 com.google.android.youtube") {
		t.Errorf("the classic first boot did not disable its own list: %q", commands)
	}
}

func TestNextLaunchKeepsControlPortsWithArguments(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	settings := instsettings.Defaults()
	settings.NextKernelSU = "off"
	ports, private, script := r.Ports(), r.AdbServerPort(), r.ScriptAdbServerPort()
	plan, err := m.launchPlanFor(t.Context(), in, settings, 3072, false)
	if errs.CodeOf(err) == errs.Busy {
		t.Skipf("test ports in use: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, r.MetadataPath(), "{")
	_, err = m.startEmulator(t.Context(), in.Index, plan, nil, func(_ string, args []string, options host.StartOptions) (host.Process, error) {
		pair := fmt.Sprintf("%d,%d", ports.Console(in.Index), ports.Adb(in.Index))
		adbPort, _ := lastEnv(options.Env, "ANDROID_ADB_SERVER_PORT")
		if !slices.Contains(args, pair) || adbPort != strconv.Itoa(private) {
			t.Fatalf("arguments %v, private ADB port %s", args, adbPort)
		}
		policy, _ := lastEnv(options.Env, "ANDROID_EMU_SLIRP_DENY_HOST_PORTS")
		for _, port := range []int{ports.Console(in.Index), ports.Adb(in.Index), ports.Grpc(in.Index), ports.Grpc(9), private, script} {
			if !slices.Contains(strings.Split(policy, ","), strconv.Itoa(port)) {
				t.Errorf("missing control port %d in %s", port, policy)
			}
		}
		return host.Process{PID: 42}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.launchPlanFor(t.Context(), in, settings, 3072, false); errs.CodeOf(err) != errs.MetadataUnreadable {
		t.Fatalf("new plan accepted unreadable metadata: %v", err)
	}
}

func TestGuestADBKeyScope(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	old := signingKey
	defer func() { signingKey = old }()
	signingKey = func() string { return "key" }
	encrypted, plain := map[string]*jsonord.Value{}, map[string]*jsonord.Value{avd.DataEncryptionKey: jsonord.NewString(avd.DataEncryptionNone)}
	for _, c := range []struct {
		name    string
		meta    map[string]*jsonord.Value
		process engine.ProcessModel
		control string
		ksu     string
		want    string
	}{
		{"unencrypted", plain, engine.WindowsNextProcess, "on", "on", "key"},
		{"encrypted", encrypted, engine.WindowsNextProcess, "on", "on", ""},
		{"next_control off", plain, engine.WindowsNextProcess, "off", "on", ""},
		{"next_kernelsu off", plain, engine.WindowsNextProcess, "on", "off", ""},
		{"Linux", plain, engine.LinuxNextProcess, "on", "on", ""},
		{"macOS", plain, engine.DarwinNextProcess, "on", "on", ""},
	} {
		if err := r.RemoveInstanceMeta(3); err != nil {
			t.Fatal(err)
		}
		if err := r.UpdateInstanceMeta(3, c.meta); err != nil {
			t.Fatal(err)
		}
		settings := instsettings.Defaults()
		settings.NextControl = c.control
		settings.NextKernelSU = c.ksu
		if got := m.guestADBKey(t.Context(), 3, c.process, settings); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The launch puts the key into the ramdisk that the engine gets, also when adb has yet to make its key pair.
func TestLaunchRamdiskHasADBKey(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	if err := r.UpdateInstanceMeta(in.Index, map[string]*jsonord.Value{avd.DataEncryptionKey: jsonord.NewString(avd.DataEncryptionNone)}); err != nil {
		t.Fatal(err)
	}
	var onDisk string
	withVar(t, &signingKey, func() string { return onDisk })
	withVar(t, &ensurePrivateAdb, func(context.Context, *Manager) (bool, error) {
		if onDisk == "" {
			onDisk = "made by adb"
		}
		return true, nil
	})
	image := filepath.Join(r.Dir, "ksu.img")
	withVar(t, &launchRamdisk, func(_ *Manager, key string) (string, error) {
		return image, os.WriteFile(image, []byte(key), 0o600)
	})
	for _, c := range []struct{ before, want string }{{"", "made by adb"}, {"an old key", "an old key"}} {
		onDisk = c.before
		plan, err := m.launchPlanFor(t.Context(), in, instsettings.Defaults(), 3072, false)
		if errs.CodeOf(err) == errs.Busy {
			t.Skipf("test ports in use: %v", err)
		}
		if err != nil {
			t.Fatal(err)
		}
		if at := slices.Index(plan.args, "-ramdisk"); at < 0 || plan.args[at+1] != image {
			t.Fatalf("the engine gets another ramdisk: %v", plan.args)
		}
		if got, _ := os.ReadFile(image); string(got) != c.want {
			t.Errorf("key on disk %q: the ramdisk has %q, want %q", c.before, got, c.want)
		}
	}
}

// Test the production spawn hook with an already used second-stamped log and
// a fixture that writes the engine report before the spawn call returns.
func TestNextLaunchBootReportStartsBeforeSpawn(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	settings := instsettings.Defaults()
	settings.NextKernelSU = "off"
	plan, err := m.launchPlanFor(t.Context(), in, settings, 3072, false)
	if errs.CodeOf(err) == errs.Busy {
		t.Skipf("test ports in use: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, plan.logPath, "WARNING | Boot completed in 7000 ms\n")
	_, err = m.startEmulator(t.Context(), in.Index, plan, nil, func(_ string, _ []string, opt host.StartOptions) (host.Process, error) {
		if opt.OutputPath != plan.logPath || plan.bootReport == nil || plan.bootReport.Reported() {
			t.Fatal("pre-spawn log boundary was not captured")
		}
		f, err := os.OpenFile(opt.OutputPath, os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString("WARNING | Boot completed in 8000 ms\n")
		if closeErr := f.Close(); err != nil || closeErr != nil {
			t.Fatalf("report write %v / %v", err, closeErr)
		}
		return host.Process{PID: 42, Created: 77}, nil
	})
	if err != nil || plan.bootReport == nil || !plan.bootReport.Reported() {
		t.Fatalf("current launch report missing: %v", err)
	}
}

// TestRegionalLaunchPlanNext: a next launch carries -timezone and writes the language/time-zone
// receipts the after-boot steps consume; after the zone was applied, later launches keep the
// guest's zone (KeepGuestTimeZoneEnv).
func TestRegionalLaunchPlanNext(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	m.hostTimeZone = func() (string, error) { return "Asia/Shanghai", nil }
	inst := nextBootInstance(t, m, CreateRequest{})
	i := inst.Index
	plan := func() *launchPlan {
		t.Helper()
		in, err := m.instance(i)
		if err != nil {
			t.Fatal(err)
		}
		settings := instsettings.Defaults()
		settings.NextKernelSU = "off"
		p, err := m.launchPlanFor(context.Background(), in, settings, 3072, false)
		if errs.CodeOf(err) == errs.Busy {
			t.Skipf("ports of instance %d in use on this machine: %v", i, err)
		}
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := plan()
	if !strings.Contains(" "+strings.Join(first.args, " ")+" ", " -timezone Asia/Shanghai ") {
		t.Fatalf("first launch arguments: %v", first.args)
	}
	for _, path := range []string{m.localeBootPath(i), m.zoneBootPath(i)} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("missing boot receipt %s: %v", path, err)
		}
	}
	if v, ok := lastEnv(mustEmulatorEnv(t, m, engine.Next, i, r.ShaderCacheDir(), first.env...), KeepGuestTimeZoneEnv); ok {
		t.Fatalf("the launch that sets the zone kept the guest's: %q", v)
	}
	if err := m.applyZoneOnce(i, setupLaunched); err != nil {
		t.Fatal(err)
	}
	second := plan()
	if !strings.Contains(" "+strings.Join(second.args, " ")+" ", " -timezone Asia/Shanghai ") {
		t.Fatalf("later launch arguments: %v", second.args)
	}
	if v, ok := lastEnv(mustEmulatorEnv(t, m, engine.Next, i, r.ShaderCacheDir(), second.env...), KeepGuestTimeZoneEnv); !ok || v != "1" {
		t.Fatalf("a later launch does not keep the guest's zone: %q %v", v, ok)
	}
}

// TestParseGuestRegionalUnsetValues: getprop prints "" and settings prints "null" for unset values;
// neither is a language, and an unset time zone keeps the language that was read.
func TestParseGuestRegionalUnsetValues(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		want      *RegionalGuest
	}{
		{"empty language fails", "language=\ntime_zone=Asia/Tokyo\n", nil},
		{"null language fails", "language=null\ntime_zone=Asia/Tokyo\n", nil},
		{"null time zone keeps language", "language=ja-JP\ntime_zone=null\n", &RegionalGuest{Language: "ja-JP"}},
		{"empty time zone keeps language", "language=ja-JP\ntime_zone=\n", &RegionalGuest{Language: "ja-JP"}},
		{"locale list takes the first", "language=zh-CN,en-US\ntime_zone=Asia/Shanghai\n", &RegionalGuest{Language: "zh-CN", TimeZone: "Asia/Shanghai"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, msg := parseGuestRegional(tc.out)
			if tc.want == nil {
				if got != nil || msg == "" {
					t.Fatalf("accepted as %+v (%q)", got, msg)
				}
				return
			}
			if got == nil || *got != *tc.want || msg != "" {
				t.Fatalf("got %+v (%q), want %+v", got, msg, tc.want)
			}
		})
	}
}

// TestLaunchPlanNextSavedFPS: what the emulator is given for hw.lcd.vsync (config.ini, written before the start): an
// unusable saved rate is 60, a historical 173 stays 173, and the boot does not refuse either.
func TestLaunchPlanNextSavedFPS(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	m.hostTimeZone = func() (string, error) { return "Asia/Shanghai", nil }
	inst := nextBootInstance(t, m, CreateRequest{})
	i := inst.Index
	path := avd.ConfigPath(r, i)
	for _, tt := range []struct{ raw, want string }{{"1001", "60"}, {"-1", "60"}, {"173", "173"}} {
		cfg, err := avd.ReadIni(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Set("hw.lcd.vsync", tt.raw)
		if err := avd.WriteIni(path, cfg); err != nil {
			t.Fatal(err)
		}
		in, err := m.instance(i)
		if err != nil {
			t.Fatal(err)
		}
		settings := instsettings.Defaults()
		settings.NextKernelSU = "off"
		if _, err := m.launchPlanFor(context.Background(), in, settings, 3072, false); errs.CodeOf(err) == errs.Busy {
			t.Skipf("ports of instance %d in use on this machine: %v", i, err)
		} else if err != nil {
			t.Fatalf("saved %q: %v", tt.raw, err)
		}
		after, err := avd.ReadIni(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := after.Value("hw.lcd.vsync"); got != tt.want {
			t.Fatalf("saved %q: the emulator gets %q, want %q", tt.raw, got, tt.want)
		}
	}
}

// ==================== afterboot_test.go ====================
func TestSetupOrientationPolicy(t *testing.T) {
	m, i := opsTestInstance(t)
	startFakePrivateServer(t, m)
	t.Setenv(fakeAdbEnv, "client")
	for _, tc := range []struct {
		orientation, rotation, fixed string
	}{
		{avd.OrientationPortrait, "3", "disabled"},
		{avd.OrientationLandscape, "0", "enabled"},
	} {
		if _, err := avd.Update(m.Root, i, avd.UpdateOptions{Orientation: &tc.orientation}); err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(t.TempDir(), "adb.log")
		t.Setenv(fakeAdbLogEnv, logPath)
		inst, err := avd.Get(m.Root, i)
		if err != nil {
			t.Fatal(err)
		}
		m.setupOrientation(t.Context(), inst, tc.orientation)
		log, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"wm user-rotation lock " + tc.rotation, "wm fixed-to-user-rotation " + tc.fixed} {
			if !strings.Contains(string(log), want) {
				t.Errorf("%s: missing %q in %s", tc.orientation, want, log)
			}
		}
	}
}

func TestLineHelpers(t *testing.T) {
	if got := lastNonEmptyLine("NEED_UPLOAD\r\n\r\n  "); got != "NEED_UPLOAD" {
		t.Errorf("lastNonEmptyLine = %q", got)
	}
	if got := lastNonEmptyLine(""); got != "" {
		t.Errorf("lastNonEmptyLine empty = %q", got)
	}
	if got := joinNonEmptyLines(" 0\r\n\r\n1 \n", " / "); got != "0 / 1" {
		t.Errorf("joinNonEmptyLines = %q", got)
	}
	if orText("", "x") != "x" || orText("y", "x") != "y" {
		t.Error("orText")
	}
}

// ==================== boot_trace_windows_test.go ====================
func TestBootTimingRegistrationSummary(t *testing.T) {
	for _, outcome := range []string{"answered", "canceled", "adopted"} {
		t.Run(outcome, func(t *testing.T) {
			m, _ := opsTestManager(t)
			const i = 1
			if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{root.InstanceEngineKey: jsonord.NewString(root.NextEngineName)}); err != nil {
				t.Fatal(err)
			}
			// Disable the ADB tracker and all subprocess calls for this fixture.
			m.ADB.Exec = func(context.Context, []string, io.Writer, io.Writer) int {
				t.Fatal("unexpected ADB request")
				return 1
			}
			q := host.Process{PID: 42, Created: 73}
			withVar(t, &waitBootUnauthorized, func(context.Context, *Manager, int) bool { return false })
			withVar(t, &waitBootFindQemu, func(*Manager, int) (host.Process, bool, error) {
				return q, true, nil
			})
			trace := newBootTrace(time.Now(), "fixture", i)
			trace.EnterRound()
			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), bootTraceKey{}, trace))
			defer cancel()
			probes := 0
			withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
				probes++
				if outcome == "canceled" {
					cancel()
					return false, false
				}
				return true, true
			})
			var launched, adopted *host.Process
			if outcome == "adopted" {
				adopted = &q
			} else {
				launched = &q
			}
			_, err := m.waitBoot(ctx, i, time.Minute, launched, adopted, "", nil, nil, nil, nil, nil)
			if (err != nil) != (outcome == "canceled") || probes != 1 {
				t.Fatalf("probes=%d err=%v", probes, err)
			}
			log := trace.Text()
			expect := 1
			if outcome == "adopted" {
				expect = 0
			}
			if strings.Count(log, "round=1 phase=adb-transport observed ") != expect || strings.Contains(log, "registration-sent") ||
				outcome == "answered" && strings.Index(log, "phase=adb-first-answer") < strings.Index(log, "phase=adb-transport") {
				t.Fatalf("unexpected timing log: %s", log)
			}
		})
	}
}

func TestBootTimingNextStart(t *testing.T) {
	for _, tc := range []struct {
		name             string
		rounds           int
		fail             bool
		stopBeforeLaunch bool
	}{
		{"single", 1, false, false}, {"two cold rounds", 2, false, false}, {"after-boot failure", 1, true, false}, {"second launch canceled", 2, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			// The copied fixture server is already running on its own port;
			// the inert sleepers must not inherit the fake client mode.
			t.Setenv(fakeAdbEnv, "")
			m := New(r, nil)
			noQemuProcesses(t)
			i := nextInstance(t, m)
			writeTestFile(t, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd", "modavd.toml"), "[guest]\nnext_kernelsu = \"off\"\n")
			if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
				t.Fatal(err)
			}
			m.guestTune().RecordPreinstalledVersion(i)
			var standins []host.Process
			for n := 0; n < tc.rounds; n++ {
				q, _ := startSleeper(t)
				standins = append(standins, q)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			const private = "fixture-private-guest-output"
			m.ADB.Exec = func(ctx context.Context, args []string, out, errOut io.Writer) int {
				if tc.fail && strings.Contains(strings.Join(args, " "), "REQUEST_INSTALL_PACKAGES") {
					fmt.Fprintln(out, private)
					cancel()
					return 1
				}
				return fakeAdbInProcess(ctx, args, out, errOut)
			}
			current := host.Process{}
			find := func(*Manager, int) (host.Process, bool, error) { return current, current.PID != 0, nil }
			withVar(t, &startFindQemu, find)
			withVar(t, &waitBootFindQemu, find)
			withVar(t, &qemuScan, func([]int) map[int]host.Process {
				if current.PID == 0 {
					return nil
				}
				return map[int]host.Process{i: current}
			})
			withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
				return true, true
			})
			withVar(t, &guestBootRead, func(int, bool) (bool, string, bool) { return true, testBootA, false })
			spawns, stopped := 0, 0
			withVar(t, &startPrepareLaunch, func(_ *Manager, ctx context.Context, _ *avd.Instance, _ instsettings.Settings, _ bool, _ ...string) (*launchPlan, error) {
				if tc.stopBeforeLaunch && spawns == 1 {
					cancel()
					return nil, ctxErr(ctx)
				}
				return &launchPlan{engine: engine.Next, args: []string{"-no-window"}, logPath: filepath.Join(m.Root.LogsDir(), "offline-launch.log")}, nil
			})
			watched := map[string]bool{} // by the PID of the emulator
			withVar(t, &spawnBootProcess, func(exe string, args []string, _ host.StartOptions) (host.Process, error) {
				if len(args) == 6 && args[0] == BootWatchArg {
					watched[args[3]] = true
					return host.Process{}, nil
				}
				if exe != launcherExe(m.Root, engine.Next) || spawns >= len(standins) {
					t.Fatal("unexpected boot process")
				}
				current = standins[spawns]
				spawns++
				return current, nil
			})
			withVar(t, &stopOpsOf, func(_ *Manager, _ context.Context, idx int, got host.Process) stopOps {
				if idx != i || got != standins[0] || tc.rounds != 2 {
					t.Fatalf("unexpected stop for instance %d", idx)
				}
				stopped++
				return (&stopFake{syncOK: true, onGraceful: func() { current = host.Process{} }}).ops()
			})
			withVar(t, &startInstanceStep, func(mm *Manager, ctx context.Context, inst *avd.Instance, opt StartOptions, t0 time.Time) (*StartResult, error) {
				res, err := mm.start(ctx, inst, opt, t0)
				if tc.rounds == 2 && spawns == 1 && err == nil && res != nil {
					// Stand in for a staged module that requests a restart; the
					// real Start, coldRestart and both launch/wait paths run.
					res.bootTraceReason = "next-service-payload"
					res.nextRestart = true
				}
				return res, err
			})
			res, err := m.Start(ctx, i, StartOptions{NoBridge: true, Timeout: time.Minute})
			if tc.fail || tc.stopBeforeLaunch {
				if errs.CodeOf(err) != errs.Canceled {
					t.Fatalf("after-boot error = %v", err)
				}
			} else if err != nil || res == nil || !res.Launched {
				t.Fatalf("start result: %+v, %v", res, err)
			}
			wantSpawns := tc.rounds
			if tc.stopBeforeLaunch {
				wantSpawns--
			}
			if spawns != wantSpawns || stopped != tc.rounds-1 {
				t.Fatalf("runtime behavior differs: spawns %d stops %d", spawns, stopped)
			}
			for _, q := range standins[:wantSpawns] {
				if !watched[strconv.FormatUint(uint64(q.PID), 10)] {
					t.Errorf("no watch for emulator %d: %v", q.PID, watched)
				}
			}
			logPath := filepath.Join(m.Root.LogsDir(), root.AvdName(i)+"-boot-timing.log")
			data, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			log := string(data)
			want := []string{"round=0 phase=request start"}
			for round := 1; round <= wantSpawns; round++ {
				n := "round=" + strconv.Itoa(round) + " "
				reason := "initial"
				if round == 2 {
					reason = "next-service-payload"
				}
				appops := "ok"
				if tc.fail {
					appops = "error"
				}
				want = append(want, n+"phase=round start", n+"phase=launch start", n+"phase=launch return status=ok")
				if reason != "initial" {
					want = append(want, n+"phase=round launched reason="+reason)
				}
				want = append(want, n+"phase=wait-boot start", n+"phase=adb-first-answer observed",
					n+"phase=wait-boot return status=ok", n+"phase=after-boot start", n+"phase=appops-install-sources start", n+"phase=appops-install-sources return status="+appops)
			}
			if tc.fail {
				want = append(want, "phase=after-boot return status=error", "phase=request return ok=false")
			} else if tc.stopBeforeLaunch {
				want = append(want, "round=2 phase=round start", "round=2 phase=launch-prepare return status=error", "phase=request return ok=false")
				if strings.Contains(log, "reason=next-service-payload") {
					t.Fatal("canceled launch recorded a restart reason")
				}
			} else {
				want = append(want, "phase=request return ok=true")
			}
			remaining := log
			for _, token := range want {
				_, tail, ok := strings.Cut(remaining, token)
				if !ok {
					t.Fatalf("missing or out of order %q in %s", token, log)
				}
				remaining = tail
			}
			request := ""
			for _, line := range strings.Split(strings.TrimSpace(log), "\n") {
				fields := strings.Fields(line)
				if len(fields) < 6 {
					t.Fatalf("short trace event %q", line)
				}
				if _, err := time.Parse(time.RFC3339Nano, fields[0]); err != nil {
					t.Fatal(err)
				}
				if request == "" {
					request = fields[2]
				}
				if fields[2] != request {
					t.Fatal("nested cold boot lost its request correlation")
				}
			}
			for _, forbidden := range []string{private, "pid=", "port=", "-no-window", "phase=kernel-su", "phase=download-disk"} {
				if strings.Contains(log, forbidden) {
					t.Fatalf("trace records private data or skipped work: %q", forbidden)
				}
			}
		})
	}
}

func TestBootTimingClassicRejectsForeignTrace(t *testing.T) {
	m, _ := opsTestManager(t)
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
	foreign := newBootTrace(time.Now(), "parent", 6)
	ctx := context.WithValue(t.Context(), bootTraceKey{}, foreign)
	called := false
	withVar(t, &startInstanceStep, func(_ *Manager, ctx context.Context, inst *avd.Instance, _ StartOptions, _ time.Time) (*StartResult, error) {
		called = true
		if inst.Engine != engine.Classic || bootTiming(ctx) != nil {
			t.Fatalf("Classic boot inherited another instance's trace")
		}
		bootTiming(ctx).Event("fixture", "observed")
		return &StartResult{}, nil
	})
	if _, err := m.Start(ctx, i, StartOptions{NoBridge: true}); err != nil || !called {
		t.Fatalf("Classic start did not reach fixture: called=%t err=%v", called, err)
	}
	if foreign.Text() != "" {
		t.Fatal("Classic polluted parent trace")
	}
	entries, err := filepath.Glob(filepath.Join(m.Root.LogsDir(), "*boot-timing*"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("Classic created timing artifacts: %v (%v)", entries, err)
	}
}

// ==================== bootadb_windows_test.go ====================
// bootAdbFakes makes instance 3's qemu q, the emulator report Android booted when booted says so, and counts the
// RegisterBooted tries (none succeeds); adb itself fails (the test root has no adb.exe).
func bootAdbFakes(t *testing.T, q win.Process, booted bool) *atomic.Int32 {
	t.Helper()
	savedFind, savedReported, savedRegister := waitBootFindQemu, emulatorReportedBoot, registerBooted
	savedWait, savedEvery := adbAfterBootWait, bootRegisterEvery
	t.Cleanup(func() {
		waitBootFindQemu, emulatorReportedBoot, registerBooted = savedFind, savedReported, savedRegister
		adbAfterBootWait, bootRegisterEvery = savedWait, savedEvery
	})
	waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	emulatorReportedBoot = func(*root.Root, int, host.Process) bool { return booted }
	var tries atomic.Int32
	registerBooted = func(context.Context, *Manager, int) bool { tries.Add(1); return false }
	return &tries
}

// Android booted but adb never answers: the wait tries to register the instance, stops adbAfterBootWait after the
// emulator reported the boot (not at the far timeout), and says Android is up; at the timeout, it says the same.
func TestWaitBootAdbUnusableAfterBoot(t *testing.T) {
	withVar(t, &bootPollInterval, 100*time.Millisecond) // what is waited here is the timeout, not the polls
	m, _ := opsTestManager(t)
	q, _ := startSleeper(t)
	tries := bootAdbFakes(t, q, true)
	adbAfterBootWait, bootRegisterEvery = 1500*time.Millisecond, 500*time.Millisecond
	t0 := time.Now()
	_, err := m.waitBoot(context.Background(), 3, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil, nil)
	if errs.CodeOf(err) != errs.Timeout || !strings.Contains(err.Error(), "实例 3 的安卓已开机") ||
		!strings.Contains(err.Error(), "管理器等待") || !strings.Contains(errs.OutputOf(err), "20391") {
		t.Fatalf("err %v", err)
	}
	if d := time.Since(t0); d > time.Minute {
		t.Errorf("waited %v", d)
	}
	if n := tries.Load(); n < 2 {
		t.Errorf("%d register tries", n)
	}

	// the last line of the adb server's log goes into the message
	if err := os.MkdirAll(m.Root.LogsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.Root.LogsDir(), "adb-server.log"), []byte("--- adb starting (pid 9) ---\nfatal: boom\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	adbAfterBootWait = time.Hour
	_, err = m.waitBoot(context.Background(), 3, 1500*time.Millisecond, &q, nil, "", &progressor{}, nil, nil, nil, nil)
	if errs.CodeOf(err) != errs.Timeout || !strings.Contains(err.Error(), "安卓已开机") || strings.Contains(err.Error(), "fatal: boom") ||
		!strings.Contains(errs.OutputOf(err), "fatal: boom") {
		t.Fatalf("at the timeout: %v", err)
	}
}

// Without a boot report from the emulator nothing changes: no register tries, the plain timeout.
func TestWaitBootNoBootReport(t *testing.T) {
	withVar(t, &bootPollInterval, 100*time.Millisecond) // what is waited here is the timeout, not the polls
	m, _ := opsTestManager(t)
	q, _ := startSleeper(t)
	tries := bootAdbFakes(t, q, false)
	_, err := m.waitBoot(context.Background(), 3, 1500*time.Millisecond, &q, nil, "", &progressor{}, nil, nil, nil, nil)
	if errs.CodeOf(err) != errs.Timeout || !strings.Contains(err.Error(), "启动超时：等待 2 秒后安卓仍未开机完成") {
		t.Fatalf("err %v", err)
	}
	if n := tries.Load(); n != 0 {
		t.Errorf("%d register tries", n)
	}
}

// A boot wait that times out on a boot whose emulator log says Windows refused the virtual machine (ModAVD/ModAVD#301)
// says so: timeout with the reason hypervisor_access_denied.
func TestWaitBootTimeoutHypervisorDenied(t *testing.T) {
	withVar(t, &bootPollInterval, 100*time.Millisecond) // what is waited here is the timeout, not the polls
	m, _ := opsTestManager(t)
	q, _ := startSleeper(t)
	bootAdbFakes(t, q, false)
	log := filepath.Join(t.TempDir(), "mas_3-20261129-012000.log")
	if err := os.WriteFile(log, []byte("INFO    | Android emulator version 36.1.9.0\nWHPX: Failed to setup partition, hr=80070005\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := m.waitBoot(context.Background(), 3, 1500*time.Millisecond, &q, nil, log, &progressor{}, nil, nil, nil, nil)
	if errs.CodeOf(err) != errs.Timeout || errs.DetailsOf(err)[errs.Reason] != errs.HypervisorAccessDenied ||
		!strings.Contains(err.Error(), "Windows 拒绝了创建虚拟机") || !strings.Contains(err.Error(), "请退出带反作弊的游戏") {
		t.Fatalf("err %v %v", err, errs.DetailsOf(err))
	}
}

// bootcompleted.ini counts only when it is no older than qemu (the emulator deletes it when it launches).
func TestEmulatorReportedBoot(t *testing.T) {
	m, _ := opsTestManager(t)
	q, _ := startSleeper(t)
	ini := filepath.Join(avd.Dir(m.Root, 3), "bootcompleted.ini")
	if emulatorReportedBoot(m.Root, 3, q) {
		t.Fatal("no file: booted")
	}
	if err := os.MkdirAll(filepath.Dir(ini), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ini, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !emulatorReportedBoot(m.Root, 3, q) {
		t.Error("a file written after qemu started: not booted")
	}
	old := q.StartedAt().Add(-time.Minute)
	if err := os.Chtimes(ini, old, old); err != nil {
		t.Fatal(err)
	}
	if emulatorReportedBoot(m.Root, 3, q) {
		t.Error("a file older than qemu: booted")
	}
	if emulatorReportedBoot(m.Root, 3, win.Process{PID: q.PID}) {
		t.Error("qemu without a start time: booted")
	}
}

// ==================== bootdiag_windows_test.go ====================
// TestSaveBootFailure: through the fake adb of a root with portBase 21000, a failed boot of instance 6 leaves
// logs\mas_6-<time>-bootfail with what the guest gave, named in the error's details; a cancel, a stop of the instance
// and a qemu that is gone leave nothing and send nothing to adb. Create's own deadline running out counts as failed.
func TestSaveBootFailure(t *testing.T) {
	r, adbLog := portPlanRoot(t)
	ctx := context.Background()
	m := New(r, logx.Nop())
	six := 6
	if _, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	running := true
	saveFailure := func(ctx context.Context, i int, err error) error {
		return m.saveBootFailure(ctx, i, err, running)
	}

	failure := errs.New(errs.Timeout, "ModAVD 实例 6 启动超时")
	diagDirs := func() []string {
		matches, _ := filepath.Glob(filepath.Join(r.LogsDir(), "mas_6-*-bootfail"))
		return matches
	}
	clean := func() {
		for _, d := range diagDirs() {
			os.RemoveAll(d)
		}
		os.Remove(adbLog)
	}
	diagCalls := func() int {
		b, _ := os.ReadFile(adbLog)
		return strings.Count(string(b), "logcat")
	}
	untouched := func(name string, got error) {
		t.Helper()
		if got != error(failure) || errs.DetailsOf(got) != nil || len(diagDirs()) != 0 || diagCalls() != 0 {
			t.Errorf("%s: %v, details %v, dirs %v, adb calls %d", name, got, errs.DetailsOf(got), diagDirs(), diagCalls())
		}
		clean()
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	untouched("canceled", saveFailure(canceled, 6, failure))

	stop, err := m.lock(ctx, 6, "stop", time.Second, "正在关机")
	if err != nil {
		t.Fatal(err)
	}
	untouched("being stopped", saveFailure(ctx, 6, failure))
	stop.Unlock()

	running = false
	untouched("qemu gone", saveFailure(ctx, 6, failure))
	running = true

	got := saveFailure(ctx, 6, failure)
	dir := errs.DetailsOf(got)[errs.BootDiagDir]
	if errs.CodeOf(got) != errs.Timeout || dir == "" || failure.Details != nil {
		t.Fatalf("failed boot: %v, details %v (original %v)", got, errs.DetailsOf(got), failure.Details)
	}
	if dirs := diagDirs(); len(dirs) != 1 || dirs[0] != dir {
		t.Fatalf("directories %v, details name %s", dirs, dir)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "logcat.txt")); !strings.Contains(string(b), "zygote: fake") {
		t.Errorf("logcat.txt = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "summary.txt")); !strings.Contains(string(b), "emulator-21060") ||
		!strings.Contains(string(b), "启动超时") {
		t.Errorf("summary.txt = %s", b)
	}
	// every command went to this root's instance 6, the dumpsys pipe as one argument
	b, _ := os.ReadFile(adbLog)
	var sawDumpsys bool
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var args []string
		if json.Unmarshal([]byte(line), &args) != nil {
			continue
		}
		if !slices.Contains(args, "emulator-21060") {
			t.Errorf("adb call for another serial: %q", args)
		}
		sawDumpsys = sawDumpsys || slices.Contains(args, "dumpsys activity processes | head -n 300")
	}
	if !sawDumpsys {
		t.Errorf("no dumpsys call as one argument:\n%s", b)
	}
	clean()

	expired, cancel2 := context.WithTimeout(ctx, -time.Second)
	defer cancel2()
	got = saveFailure(expired, 6, errs.Wrap(errs.Canceled, context.DeadlineExceeded, "已取消"))
	if errs.DetailsOf(got)[errs.BootDiagDir] == "" || len(diagDirs()) != 1 {
		t.Errorf("create's deadline: %v, dirs %v", errs.DetailsOf(got), diagDirs())
	}
}

// TestStartTimeoutSavesBootDiag: a start that adopts this root's (fake) qemu of instance 6, whose guest never finishes
// booting, times out with the guest state saved and named in the error; the same start canceled during the wait
// saves nothing.
func TestStartTimeoutSavesBootDiag(t *testing.T) {
	for _, base := range []int{21000, 5500, 49100} {
		t.Run(fmt.Sprint(base), func(t *testing.T) {
			t.Setenv("LOCALAPPDATA", testutil.TempDir(t)) // the fake's emulator runtime file
			r, adbLog := portPlanRoot(t)
			m := New(r, logx.Nop())
			six := 6
			if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
				t.Fatal(err)
			}
			if err := r.UpdateMetadata(func(meta *jsonord.Obj) error {
				meta.Set("portBase", jsonord.NewInt(int64(base)))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			// This is a test-process copy with a qemu command line, never an emulator boot. Legacy guests need no listener.
			fakeQemu(t, testutil.TempDir(t), 6, base+60, base == 21000, filepath.Join(r.AvdHome(), "mas_6.avd"))
			t.Setenv(fakeAdbNoBootEnv, "1")
			diagDirs := func() []string {
				matches, _ := filepath.Glob(filepath.Join(r.LogsDir(), "mas_6-*-bootfail"))
				return matches
			}

			// The first start is canceled as soon as its boot wait has found the qemu, not after a fixed time: the wait
			// is reached for sure and none of its 30 s is waited out. The waits poll every 100 ms; the second start
			// times out after 500 ms.
			withVar(t, &bootPollInterval, 100*time.Millisecond)
			var cancelWait atomic.Pointer[context.CancelFunc]
			find := waitBootFindQemu
			withVar(t, &waitBootFindQemu, func(m *Manager, i int) (host.Process, bool, error) {
				p, found, err := find(m, i)
				if c := cancelWait.Load(); found && c != nil {
					(*c)()
				}
				return p, found, err
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cancelWait.Store(&cancel)
			if _, err := m.Start(ctx, 6, StartOptions{Timeout: 30 * time.Second}); errs.CodeOf(err) != errs.Canceled ||
				errs.DetailsOf(err)[errs.BootDiagDir] != "" || len(diagDirs()) != 0 {
				t.Fatalf("canceled start: %v, details %v, dirs %v", err, errs.DetailsOf(err), diagDirs())
			}
			cancelWait.Store(nil)

			_, err := m.Start(context.Background(), 6, StartOptions{Timeout: 500 * time.Millisecond})
			dir := errs.DetailsOf(err)[errs.BootDiagDir]
			if errs.CodeOf(err) != errs.Timeout || dir == "" {
				t.Fatalf("timed-out start: %v (%s), details %v", err, errs.CodeOf(err), errs.DetailsOf(err))
			}
			wantErrorDetails(t, err, map[string]string{errs.InstanceStatus: "starting", errs.QemuRunning: "true"})
			if b, _ := os.ReadFile(filepath.Join(dir, "logcat.txt")); !strings.Contains(string(b), "zygote: fake") {
				t.Errorf("logcat.txt = %q", b)
			}
			commands, err := os.ReadFile(adbLog)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(strings.TrimSpace(string(commands)), "\n") {
				var args []string
				if err := json.Unmarshal([]byte(line), &args); err != nil {
					t.Fatal(err)
				}
				if len(args) < 4 || args[0] != "-P" || args[1] != fmt.Sprint(r.AdbServerPort()) || args[2] != "-s" || args[3] != fmt.Sprintf("emulator-%d", base+60) {
					t.Fatalf("boot/diagnostic adb escaped the root's private server and legacy plan: %q", args)
				}
			}
		})
	}
}

// TestCreateKeepsBootDiagDir: when create's setup runs out of time, the error it returns (wrapped as timeout) still
// names the guest state the failed start saved.
func TestCreateKeepsBootDiagDir(t *testing.T) {
	m, _ := opsTestManager(t)
	var h createHooks
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		<-ctx.Done()
		return nil, errs.WithDetail(ctxErr(ctx), errs.BootDiagDir, `D:\r\logs\mas_6-x-bootfail`)
	}
	h.install(t)
	i := 6
	_, err := m.Create(context.Background(), CreateRequest{Index: &i, NoBridge: true, Timeout: 200 * time.Millisecond})
	opsSkipIfNotImplemented(t, err)
	if errs.CodeOf(err) != errs.Timeout || errs.DetailsOf(err)[errs.BootDiagDir] != `D:\r\logs\mas_6-x-bootfail` {
		t.Fatalf("create: %v (%s), details %v", err, errs.CodeOf(err), errs.DetailsOf(err))
	}
}

// ==================== bootprogress_windows_test.go ====================
// ModAVD/ModAVD#383, through the real Start (fake adb, fake qemu, temporary root): what status shows of a start (the
// viewer's boot screen, a card whose start this page did not run) is the very bar the caller gets, and nothing is left
// of it once the start is over.
func TestStartPublishesItsBar(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.owedMarker()
	type look struct {
		step       string
		done, info int
		round      string
	}
	var seen []look
	_, err := s.m.Start(context.Background(), s.i, StartOptions{NoBridge: true, Timeout: time.Minute, Progress: func(p Progress) {
		l := look{step: p.Step, done: p.Done, info: -1}
		if bar, ok := s.m.bootProgressStore().Read(s.i); ok {
			l.round = bar.Round
			if bar.Done != p.Done || bar.Step != p.Step {
				t.Errorf("%s: published %+v, sent %d", p.Step, bar, p.Done)
			}
		} else {
			t.Errorf("%s: nothing published", p.Step)
		}
		if p.Step == "vulkan_fix" || p.Step == "tune" {
			if in, err := s.m.Info(context.Background(), s.i); err == nil {
				l.info = in.BootProgress
			}
		}
		seen = append(seen, l)
	}})
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, l := range seen {
		if l.info >= 0 {
			checked++
			if l.info != l.done {
				t.Errorf("status at %s: bar %d, the caller's %d", l.step, l.info, l.done)
			}
		}
		if l.round == "" || l.round != seen[0].round {
			t.Errorf("%s published under round %q (first %q)", l.step, l.round, seen[0].round)
		}
	}
	if checked == 0 {
		t.Fatalf("no setup step seen: %+v", seen)
	}
	if _, err := os.Stat(s.m.bootProgressStore().ProgressPath(s.i)); !os.IsNotExist(err) {
		t.Errorf("the bar is left after the start: %v", err)
	}
	if in := infoOf(t, s.m, s.i, &s.q); in.Status != StatusOnline || in.BootProgress != 0 {
		t.Errorf("after the start: %s %d", in.Status, in.BootProgress)
	}
}

// The execution bridge's task speaks for the instance while its start holds it (its bar, not the boot's); a task nobody
// holds is not believed.
func TestStartBarOfTheBridgeTask(t *testing.T) {
	m := markerTestManager(t)
	m.publishBootProgress(2, "r1", "boot", 345)
	task := m.newBridgeBoot(2, bridgeBootState{Round: "task", Step: "bridge-restart", Done: 700, Restarting: true}, nil)
	task.Publish()
	if bar := m.startBar(2, true); bar != 345 {
		t.Errorf("a task nobody holds: %d, want the start's 345", bar)
	}
	_, release := holdBridgeTask(t, m, 2, task.State())
	if bar := m.startBar(2, false); bar != 700 {
		t.Errorf("task: %d, want 700", bar)
	}
	release()
	if bar := m.startBar(2, true); bar != 345 {
		t.Errorf("after the task: %d, want 345", bar)
	}
}

// The boot wait moves the bar by the instance's recent boot times, not by the timeout: with an estimate of a few seconds
// it is well on after a few seconds (by the timeout of a minute it would barely have moved), every value is published,
// and the bar stays in the boot wait's span.
func TestWaitBootBarFollowsTheEstimate(t *testing.T) {
	m, _ := opsTestManager(t)
	q, _ := startSleeper(t)
	bootAdbFakes(t, q, false)
	n := 0
	withVar(t, &waitBootProbe, func(_ *Manager, _ context.Context, _ int, _ time.Duration, _ bool) (bool, bool) {
		n++
		return n > 4, true
	})
	var sent []Progress
	var pub []int
	prog := &progressor{fn: func(p Progress) { sent = append(sent, p) }, pub: func(_ string, done int) { pub = append(pub, done) },
		bootExpect: 4 * time.Second}
	if _, err := m.waitBoot(context.Background(), 3, time.Minute, &q, nil, "", prog, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(sent) < 2 || len(pub) != len(sent) {
		t.Fatalf("sent %+v, published %v", sent, pub)
	}
	for k, p := range sent {
		if p.Step != "boot" || p.Done < bootProgressFrom || p.Done >= bootProgressTo || k > 0 && p.Done <= sent[k-1].Done ||
			pub[k] != p.Done {
			t.Errorf("event %d %+v of %+v (published %v)", k, p, sent, pub)
		}
	}
	// about 3 s of a 4 s estimate; by the old rule (3 s of the 60 s timeout) it would be near 125
	if last := sent[len(sent)-1].Done; last < emuboot.WaitDone(2*time.Second, 4*time.Second) {
		t.Errorf("the bar after the wait: %d, want at least %d", last, emuboot.WaitDone(2*time.Second, 4*time.Second))
	}
}

// ==================== bootready_test.go ====================
func lockStart(t *testing.T, m *Manager, i int) (unlock func()) {
	t.Helper()
	l, ok, err := win.TryLock(m.lockPath(i, "start"))
	if err != nil || !ok {
		t.Fatalf("start lock: %v %v", ok, err)
	}
	released := false
	unlock = func() {
		if !released {
			released = true
			l.Unlock()
		}
	}
	t.Cleanup(unlock)
	return unlock
}

// infoOf is Info of instance i with the qemu scan finding q and the guest reporting Android booted, as status does.
func infoOf(t *testing.T, m *Manager, i int, q *win.Process) InstanceInfo {
	t.Helper()
	savedScan, savedBooted := qemuScan, statusBooted
	t.Cleanup(func() { qemuScan, statusBooted = savedScan, savedBooted })
	qemuScan = func([]int) map[int]win.Process {
		if q == nil {
			return map[int]win.Process{}
		}
		return map[int]win.Process{i: *q}
	}
	statusBooted = func(*Manager, context.Context, int) (bool, bool) { return true, true }
	info, err := m.Info(context.Background(), i)
	if err != nil {
		t.Fatal(err)
	}
	return *info
}

func setCap(t *testing.T, d time.Duration) {
	t.Helper()
	saved := bootSetupCap
	bootSetupCap = d
	t.Cleanup(func() { bootSetupCap = saved })
}

// fakeClock replaces the counter the deadlines are on; the returned pointer is its value in milliseconds.
func fakeClock(t *testing.T, start int64) *atomic.Int64 {
	t.Helper()
	var now atomic.Int64
	now.Store(start)
	saved := readyClockMS
	readyClockMS = now.Load
	t.Cleanup(func() { readyClockMS = saved })
	return &now
}

// ownerOfTests is this process as the record names its writer.
func ownerOfTests(t *testing.T) (uint32, uint64) {
	t.Helper()
	me, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("cannot read self")
	}
	return me.PID, me.Created
}

// putRecord writes a record naming q, written by this process, with the deadline cap from the counter now unless mut
// changes it.
func putRecord(t *testing.T, m *Manager, i int, q win.Process, mut func(*readyRecord)) readyRecord {
	t.Helper()
	pid, created := ownerOfTests(t)
	rec := readyRecord{QemuPID: q.PID, QemuCreated: q.Created, OwnerPID: pid, OwnerCreated: created,
		DeadlineMS: readyClockMS() + bootSetupCap.Milliseconds(), Step: "tune", Percent: 40}
	if mut != nil {
		mut(&rec)
	}
	data, err := json.Marshal(rec)
	if err == nil {
		err = writeFileReplace(m.readiness().Path(i), data, "test")
	}
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// TestBootSetupOf: what the readers (status, list, info) make of the record, the start lock and the setup marker.
func TestBootSetupOf(t *testing.T) {
	setCap(t, time.Minute)
	clock := fakeClock(t, 5_000_000)
	m := markerTestManager(t)
	const i = 3
	q := win.Process{PID: 4242, PPID: 3000, Created: 1_000_500}
	other := win.Process{PID: 4243, Created: 1_000_900}
	now := time.Now()
	deadAt := func() win.Process { // a process that is gone
		dead, kill := startSleeper(t)
		kill()
		return dead
	}
	marker := func(until time.Time, alive int64) {
		t.Helper()
		m.writeSetupMarker(i, setupMarker{QemuPID: q.PID, QemuCreated: q.Created, ValidUntil: until.Unix(), AliveMS: alive})
	}
	reset := func() {
		m.readiness().Remove(i)
		m.removeSetupMarker(i)
		clock.Store(5_000_000)
	}
	left := func(d time.Duration) func(*readyRecord) {
		return func(r *readyRecord) { r.DeadlineMS = clock.Load() + d.Milliseconds() }
	}
	var idReads int
	sameBoot := func() string { idReads++; return testBootA }
	otherBoot := func() string { idReads++; return testBootB }

	for _, c := range []struct {
		name  string
		setup func()
		held  bool
		boot  func() string
		want  bootSetupState
	}{
		{"qemu no modavd start works on: nothing to wait for", func() {}, false, nil, bootSetupState{Ready: true}},
		{"adopt of a qemu from another tool: no marker, no record", func() {}, true, nil, bootSetupState{Ready: true}},
		{"launched, record not written yet: marker, heartbeat and the start running", func() { marker(now.Add(time.Hour), clock.Load()-3000) },
			true, nil, bootSetupState{Step: readyStepBoot}},
		{"launched, the heartbeat is older than the cap: not waited for (not the marker's own deadline)",
			func() { marker(now.Add(time.Hour), clock.Load()-60_000) }, true, nil, bootSetupState{Ready: true}},
		{"launched, marker without a heartbeat", func() { marker(now.Add(time.Hour), 0) }, true, nil, bootSetupState{Ready: true}},
		{"launched, but the start is gone: nobody finishes it", func() { marker(now.Add(time.Hour), clock.Load()) }, false, nil,
			bootSetupState{Ready: true}},
		{"marker past its deadline", func() { marker(now.Add(-time.Minute), clock.Load()) }, true, nil, bootSetupState{Ready: true}},
		{"setup running", func() { putRecord(t, m, i, q, nil) }, true, sameBoot, bootSetupState{Step: "tune", Progress: 40}},
		{"setup running, the start was cancelled or killed", func() { putRecord(t, m, i, q, nil) }, false, sameBoot,
			bootSetupState{Ready: true}},
		{"setup running, the process that wrote the record is gone", func() {
			dead := deadAt()
			putRecord(t, m, i, q, func(r *readyRecord) { r.OwnerPID, r.OwnerCreated = dead.PID, dead.Created })
		}, true, sameBoot, bootSetupState{Ready: true}},
		{"setup running past the cap", func() { putRecord(t, m, i, q, left(-time.Second)) }, true, sameBoot,
			bootSetupState{Ready: true, Unfinished: "tune"}},
		{"setup running, the deadline is on the dot", func() { putRecord(t, m, i, q, left(0)) }, true, sameBoot,
			bootSetupState{Ready: true, Unfinished: "tune"}},
		{"setup done", func() { putRecord(t, m, i, q, func(r *readyRecord) { r.Done = true }) }, true, otherBoot, bootSetupState{Ready: true}},
		{"record of another qemu", func() { putRecord(t, m, i, other, nil) }, true, nil, bootSetupState{Ready: true}},
		{"record of another qemu, marker of this one", func() {
			putRecord(t, m, i, other, nil)
			marker(now.Add(time.Hour), clock.Load())
		}, true, nil, bootSetupState{Step: readyStepBoot}},
		{"record of this qemu's earlier PID reuse", func() {
			putRecord(t, m, i, win.Process{PID: q.PID, Created: q.Created + 1}, nil)
		}, true, nil, bootSetupState{Ready: true}},
		{"the guest restarted during the setup: the record is of the boot before", func() {
			putRecord(t, m, i, q, func(r *readyRecord) { r.BootID = testBootA })
		}, true, otherBoot, bootSetupState{Ready: true}},
		{"same boot_id", func() { putRecord(t, m, i, q, func(r *readyRecord) { r.BootID = testBootA }) }, true, sameBoot,
			bootSetupState{Step: "tune", Progress: 40}},
		{"boot_id unreadable: the record holds", func() { putRecord(t, m, i, q, func(r *readyRecord) { r.BootID = testBootA }) }, true,
			func() string { return "" }, bootSetupState{Step: "tune", Progress: 40}},
	} {
		reset()
		c.setup()
		idReads = 0
		got := m.readiness().State(i, q, c.held, now, c.boot, "")
		if got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
		if strings.Contains(c.name, "setup done") || c.name == "qemu no modavd start works on: nothing to wait for" {
			if idReads != 0 {
				t.Errorf("%s: the guest was asked for its boot_id", c.name)
			}
		}
	}
	reset()
	if err := os.WriteFile(m.readiness().Path(i), []byte(`{"qemu_pid":4242,"qemu_cre`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := m.readiness().State(i, q, true, now, nil, ""); !got.Ready {
		t.Errorf("a torn record held the instance back: %+v", got)
	}
}

// The deadline is on the machine's counter, set once: a wall clock set back or forward (the counter is not the wall
// clock) cannot lengthen the wait, release it early or turn an "online" back into "starting"; a counter that is not
// the one the deadline was set on (restarted machine, damaged record) is no wait either.
func TestReadyDeadlineIsOnTheCounter(t *testing.T) {
	setCap(t, time.Minute)
	clock := fakeClock(t, 9_000_000)
	m := markerTestManager(t)
	const i = 3
	q := win.Process{PID: 4242, Created: 1_000_500}
	tr := m.readiness().Begin(i, q, testBootA, "")
	defer tr.Close()
	rec, ok := m.readiness().Read(i)
	if !ok || rec.DeadlineMS != 9_000_000+60_000 {
		t.Fatalf("deadline %d, want the counter + the cap", rec.DeadlineMS)
	}
	state := func() bootSetupState { return m.readiness().State(i, q, true, time.Now(), nil, "") }
	if s := state(); s.Ready || s.Step != readyStepBoot {
		t.Fatalf("at the start: %+v", s)
	}
	clock.Store(9_000_000 + 59_999)
	if s := state(); s.Ready {
		t.Fatalf("1 ms before the deadline: %+v", s)
	}
	// the wall clock changes do not touch the counter: nothing to do here but read the same number
	clock.Store(9_000_000 + 60_000)
	if s := state(); !s.Ready || s.Unfinished != readyStepBoot {
		t.Fatalf("at the deadline: %+v", s)
	}
	// a reading that is not on this record's timeline (the machine restarted: the counter is small again; a damaged
	// record) does not bring "starting" back
	for _, at := range []int64{9_000_000 - 3_600_000, 1_000, 9_000_000 + 3_600_000} {
		clock.Store(at)
		if s := state(); !s.Ready {
			t.Errorf("counter at %d: %+v, want released", at, s)
		}
	}
}

// The cap's log line goes by the same deadline: a timer that fires before the counter reached it waits again.
func TestReadyCapLogFollowsTheDeadline(t *testing.T) {
	setCap(t, 120*time.Millisecond)
	clock := fakeClock(t, 700_000)
	logs := &logx.Collector{}
	m := markerTestManager(t)
	m.Log = logx.New(logs.Sink())
	q := win.Process{PID: 4242, Created: 1_000_500}
	tr := m.readiness().Begin(3, q, "", "")
	defer tr.Close()
	tr.Step("ime")
	time.Sleep(400 * time.Millisecond) // the real timer has fired; the counter has not moved
	if msgs := logs.Messages(); len(msgs) != 0 {
		t.Fatalf("logged before the counter reached the deadline: %q", msgs)
	}
	clock.Store(700_000 + 120)
	deadline := time.Now().Add(5 * time.Second)
	for len(logs.Messages()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if msgs := logs.Messages(); len(msgs) != 1 || !strings.Contains(msgs[0], "宿主输入法") {
		t.Fatalf("after the deadline: %q", msgs)
	}
}

// TestReadyTrackerFile: the record names the qemu and its writer, only moves forward, ends Done, and a tracker that is
// closed without finishing leaves the setup not done. A new tracker deletes the earlier boot's record first.
func TestReadyTrackerFile(t *testing.T) {
	setCap(t, time.Hour)
	m := markerTestManager(t)
	const i = 3
	q := win.Process{PID: 4242, Created: 1_000_500}
	pid, created := ownerOfTests(t)
	tr := m.readiness().Begin(i, q, testBootA, "")
	rec, ok := m.readiness().Read(i)
	if !ok || !rec.Names(q) || rec.BootID != testBootA || rec.Step != readyStepBoot || rec.Percent != 0 || rec.Done ||
		rec.OwnerPID != pid || rec.OwnerCreated != created || rec.OwnerGone() {
		t.Fatalf("after begin: %+v", rec)
	}
	tr.Step("vulkan_fix")
	tr.Percent(10, 40)
	tr.Percent(5, 40)
	tr.Step("")
	rec, _ = m.readiness().Read(i)
	if rec.Step != "vulkan_fix" || rec.Percent != 10*readyAfterBootMax/40 {
		t.Fatalf("after steps: %+v", rec)
	}
	tr.Step(readyStepTune)
	if rec, _ = m.readiness().Read(i); rec.Step != readyStepTune {
		t.Fatalf("back to tune: %+v", rec)
	}
	tr.Percent(40, 40)
	tr.Sdcard()
	rec, _ = m.readiness().Read(i)
	if rec.Step != readyStepSDCard || rec.Percent != readySDCardFrom || rec.Done {
		t.Fatalf("sdcard: %+v", rec)
	}
	tr.Finish()
	tr.Step("tune")
	tr.Percent(1, 40)
	rec, _ = m.readiness().Read(i)
	if !rec.Done || rec.Percent != 100 || rec.Step != readyStepSDCard {
		t.Fatalf("after finish: %+v", rec)
	}

	// the next round: the earlier "done" is gone before the new record is written, and reads as this round's activity
	tr2 := m.readiness().Begin(i, q, testBootB, "")
	if rec, _ = m.readiness().Read(i); rec.Done || rec.BootID != testBootB || rec.Step != readyStepBoot {
		t.Fatalf("new round: %+v", rec)
	}
	if s := m.readiness().State(i, q, true, time.Now(), nil, ""); s.Ready {
		t.Fatalf("an old done record overruled the new round: %+v", s)
	}
	tr2.Step("tune")
	tr2.Close()
	tr2.Step("ime")
	tr2.Finish()
	if rec, _ = m.readiness().Read(i); rec.Done || rec.Step != "tune" || rec.BootID != testBootB {
		t.Fatalf("closed without finish: %+v", rec)
	}
	var nilTracker *readyTracker
	nilTracker.Step("tune")
	nilTracker.Percent(1, 2)
	nilTracker.Sdcard()
	nilTracker.Finish()
	nilTracker.Close()
	var nilProg *progressor
	nilProg.needReady()
	nilProg.readyStep("tune")
	nilProg.readyPercent(1, 2)
}

// A record that cannot be written is warned about, nothing is tracked, and the marker's heartbeat stops: status does
// not wait for a setup it cannot see.
func TestBeginReadyWriteFailure(t *testing.T) {
	shortReplaceRetry(t)
	logs := &logx.Collector{}
	m := markerTestManager(t)
	m.Log = logx.New(logs.Sink())
	const i = 3
	q := win.Process{PID: 4242, Created: 1_000_500}
	m.writeSetupMarker(i, setupMarker{QemuPID: q.PID, QemuCreated: q.Created, ValidUntil: time.Now().Add(time.Hour).Unix(),
		AliveMS: readyClockMS()})
	// a folder with a file in it where the record goes: it can be neither deleted nor replaced
	if err := os.MkdirAll(m.readiness().Path(i), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.readiness().Path(i), "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if tr := m.readiness().Begin(i, q, testBootA, ""); tr != nil {
		t.Fatal("a tracker for a record that cannot be written")
	}
	var warned bool
	for _, msg := range logs.Messages() {
		warned = warned || strings.Contains(msg, "记不下开机调优进度") && strings.Contains(msg, "安卓一开完就报在线")
	}
	if !warned {
		t.Errorf("no warning in %q", logs.Messages())
	}
	if mk, ok := m.readSetupMarker(i); !ok || mk.AliveMS != 0 {
		t.Errorf("marker after the failure: %+v %v", mk, ok)
	}
	if s := m.readiness().State(i, q, true, time.Now(), nil, ""); !s.Ready {
		t.Errorf("held back with no record: %+v", s)
	}
}

// The take-over's one real step: the host input method is installed or replaced (not when it is up to date), and only
// then does the record start.
func TestProgressorNeedReadyIsLazyAndOnce(t *testing.T) {
	var made int
	var prog *progressor
	m := markerTestManager(t)
	prog = &progressor{lazyReady: func() *readyTracker { made++; return m.readiness().Begin(3, win.Process{PID: 42, Created: 1}, "", "") }}
	defer func() { prog.ready.Close() }()
	prog.emit("ime", "m", 700)
	if prog.ready != nil || made != 0 {
		t.Fatal("tracking began before there was real work")
	}
	prog.needReady()
	prog.needReady()
	if prog.ready == nil || made != 1 || prog.lazyReady != nil {
		t.Fatalf("tracker after needReady: %v made %d", prog.ready, made)
	}
	rec, _ := m.readiness().Read(3)
	if rec.Step != "ime" {
		t.Errorf("the step already emitted was lost: %q", rec.Step)
	}
}

// Concurrent queries do not take each other for a start: with no start running, any number of them at once never see
// the instance held back or busy.
func TestConcurrentInfoNeverSeesAStart(t *testing.T) {
	setCap(t, time.Hour)
	m, i := opsTestInstance(t)
	q := win.Process{PID: 4242, Created: 1_000_500}
	putRecord(t, m, i, q, nil) // not done: only a start running would hold the instance back
	savedScan, savedBooted := qemuScan, statusBooted
	t.Cleanup(func() { qemuScan, statusBooted = savedScan, savedBooted })
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{i: q} }
	statusBooted = func(*Manager, context.Context, int) (bool, bool) { return true, true }
	var wg sync.WaitGroup
	var bad atomic.Int32
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 25; k++ {
				in, err := m.Info(context.Background(), i)
				if err != nil || in.Status != StatusOnline || in.Busy != "" {
					bad.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	if n := bad.Load(); n != 0 {
		t.Fatalf("%d of 200 concurrent queries saw a start that was not there", n)
	}
	// and a real one is seen by all of them
	unlock := lockStart(t, m, i)
	defer unlock()
	for g := 0; g < 4; g++ {
		if in, err := m.Info(context.Background(), i); err != nil || in.Status != StatusStarting || in.Busy != "starting" {
			t.Fatalf("with the start lock held: %+v %v", in, err)
		}
	}
}

// A creating or failed creation shows no setup fields, whatever the boots of that setup left.
func TestCreationClearsSetupFields(t *testing.T) {
	setCap(t, time.Hour)
	m, i := opsTestInstance(t)
	q := win.Process{PID: 4242, Created: 1_000_500}
	putRecord(t, m, i, q, nil)
	unlock := lockStart(t, m, i)
	defer unlock()
	if in := infoOf(t, m, i, &q); in.Status != StatusStarting || in.SetupStep != "tune" {
		t.Fatalf("before: %s %q", in.Status, in.SetupStep)
	}
	if err := m.creationAttempt().Set(i, creationFailed, "boom", ""); err != nil {
		t.Fatal(err)
	}
	if in := infoOf(t, m, i, &q); in.Status != StatusCreateFailed || in.SetupStep != "" || in.SetupProgress != 0 || in.SetupUnfinished != "" {
		t.Errorf("failed creation: %s %q %d %q", in.Status, in.SetupStep, in.SetupProgress, in.SetupUnfinished)
	}
	if err := m.creationAttempt().Set(i, creationCreating, "", ""); err != nil {
		t.Fatal(err)
	}
	cl, ok, err := win.TryLock(m.lockPath(i, "create"))
	if err != nil || !ok {
		t.Fatalf("create lock: %v %v", ok, err)
	}
	defer cl.Unlock()
	if in := infoOf(t, m, i, &q); in.Status != StatusCreating || in.SetupStep != "" || in.SetupProgress != 0 || in.SetupUnfinished != "" {
		t.Errorf("creating: %s %q %d %q", in.Status, in.SetupStep, in.SetupProgress, in.SetupUnfinished)
	}
}

// The four ways status must not stay "starting" for good, through Info (what status, list and the manager read), with a
// start lock held by this process standing for the start that works on the boot.
func TestInfoNeverStuckStarting(t *testing.T) {
	setCap(t, time.Minute)
	clock := fakeClock(t, 8_000_000)
	m, i := opsTestInstance(t)
	q := win.Process{PID: 4242, Created: 1_000_500}
	now := time.Now()
	check := func(label string, held bool, want Status, wantStep string) InstanceInfo {
		t.Helper()
		var unlock func()
		if held {
			unlock = lockStart(t, m, i)
		}
		in := infoOf(t, m, i, &q)
		if unlock != nil {
			unlock()
		}
		if in.Status != want || in.SetupStep != wantStep || !in.Booted || !in.Running {
			t.Errorf("%s: status %s step %q booted %v, want %s %q", label, in.Status, in.SetupStep, in.Booted, want, wantStep)
		}
		return in
	}

	// 1. not started by modavd: no record, no marker; also while an ordinary adopt runs on it
	check("foreign qemu", false, StatusOnline, "")
	check("foreign qemu, adopt running", true, StatusOnline, "")

	// 2. the start that was doing the setup is gone: marker and record are still there, the lock is not
	m.writeSetupMarker(i, setupMarker{QemuPID: q.PID, QemuCreated: q.Created, ValidUntil: now.Add(time.Hour).Unix(), AliveMS: clock.Load()})
	putRecord(t, m, i, q, func(r *readyRecord) { r.Step, r.Percent = "tune", 35 })
	in := check("setup being done", true, StatusStarting, "tune")
	if in.SetupProgress != 35 || in.Busy != "starting" || in.SetupUnfinished != "" {
		t.Errorf("progress %d busy %q unfinished %q", in.SetupProgress, in.Busy, in.SetupUnfinished)
	}
	in = check("the start was killed", false, StatusOnline, "")
	if in.Busy != "" {
		t.Errorf("busy %q with no start", in.Busy)
	}

	// 3. the cap
	clock.Add(bootSetupCap.Milliseconds())
	putRecord(t, m, i, q, func(r *readyRecord) { r.Step, r.Percent, r.DeadlineMS = "ime", 60, clock.Load()-1 })
	in = check("past the cap", true, StatusOnline, "")
	if in.SetupUnfinished != "ime" || in.Busy != "starting" {
		t.Errorf("unfinished %q busy %q", in.SetupUnfinished, in.Busy)
	}

	// 4. the guest restarted by itself: the boot watch's start sets the new boot up (record of that boot, lock held),
	// then it is done; and a retune whose start died is not waited for either
	m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA})
	putRecord(t, m, i, q, func(r *readyRecord) { r.Step, r.Percent, r.Done = "sdcard", 100, true })
	check("before the guest restarted", true, StatusOnline, "")
	putRecord(t, m, i, q, func(r *readyRecord) { r.Step, r.Percent = readyStepBoot, 0 })
	check("guest restarted, retune running", true, StatusStarting, readyStepBoot)
	putRecord(t, m, i, q, func(r *readyRecord) { r.Step, r.Percent = "first_boot", 50 })
	check("guest restarted, retune further", true, StatusStarting, "first_boot")
	check("guest restarted, retune start died", false, StatusOnline, "")
	putRecord(t, m, i, q, func(r *readyRecord) { r.Step, r.Percent, r.Done = "sdcard", 100, true })
	check("retune done", true, StatusOnline, "")

	// Android not booted is starting whatever the record says, and a qemu that is gone is offline
	savedScan, savedBooted := qemuScan, statusBooted
	t.Cleanup(func() { qemuScan, statusBooted = savedScan, savedBooted })
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{i: q} }
	statusBooted = func(*Manager, context.Context, int) (bool, bool) { return false, true }
	if info, err := m.Info(context.Background(), i); err != nil || info.Status != StatusStarting || info.Booted || info.SetupStep != "" {
		t.Errorf("not booted: %+v %v", info, err)
	}
	if off := infoOf(t, m, i, nil); off.Status != StatusOffline || off.SetupStep != "" {
		t.Errorf("no qemu: %+v", off)
	}
}

// The guest restarting again during the setup: the new boot does not inherit the step and the deadline of the one
// before. The guest is asked for its boot_id only while a record that is not done would hold the instance.
func TestInfoGuestRestartedDuringSetup(t *testing.T) {
	setCap(t, time.Minute)
	fakeClock(t, 3_000_000)
	m, i := opsTestInstance(t)
	q := win.Process{PID: 4242, Created: 1_000_500}
	var reads atomic.Int32
	id := testBootA
	saved := guestBootRead
	t.Cleanup(func() { guestBootRead = saved })
	guestBootRead = func(int, bool) (bool, string, bool) { reads.Add(1); return true, id, false }

	putRecord(t, m, i, q, func(r *readyRecord) { r.BootID = testBootA })
	unlock := lockStart(t, m, i)
	defer unlock()
	if in := infoOf(t, m, i, &q); in.Status != StatusStarting || in.SetupStep != "tune" || reads.Load() == 0 {
		t.Fatalf("same boot: %s %q (boot_id read %d times)", in.Status, in.SetupStep, reads.Load())
	}
	id = testBootB
	if in := infoOf(t, m, i, &q); in.Status != StatusOnline || in.SetupStep != "" || in.SetupProgress != 0 || in.SetupUnfinished != "" {
		t.Errorf("the guest restarted: %s %q %d %q", in.Status, in.SetupStep, in.SetupProgress, in.SetupUnfinished)
	}
	// not asked when there is nothing to decide: done, or no record
	putRecord(t, m, i, q, func(r *readyRecord) { r.BootID, r.Done = testBootA, true })
	reads.Store(0)
	if in := infoOf(t, m, i, &q); in.Status != StatusOnline || reads.Load() != 0 {
		t.Errorf("done record: %s, boot_id read %d times", in.Status, reads.Load())
	}
	m.readiness().Remove(i)
	if in := infoOf(t, m, i, &q); in.Status != StatusOnline || reads.Load() != 0 {
		t.Errorf("no record: %s, boot_id read %d times", in.Status, reads.Load())
	}
}

// The start of an instance on a root with the fake adb: its status while the setup runs, what is on disk, and what the
// cases of "stuck at starting" look like through the real Start.
type startRun struct {
	t    *testing.T
	m    *Manager
	i    int
	q    win.Process
	logs *logx.Collector
}

func newStartRun(t *testing.T) *startRun {
	t.Helper()
	r, _ := portPlanRoot(t)
	logs := &logx.Collector{}
	m := New(r, logx.New(logs.Sink()))
	// The fake guest answers inside this process: a start runs some 45 adb commands, and a copy of the test binary per
	// command was most of each test's time on Windows. The adb process path itself is covered by the port plan tests.
	m.ADB.Exec = fakeAdbInProcess
	const i = 6
	six := i
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	if err := r.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set("initialized", jsonord.NewBool(true))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, 21060, false, "")
	run := &startRun{t: t, m: m, i: i, q: q, logs: logs}

	savedFind, savedWaitFind, savedScan, savedGuest, savedArgv :=
		startFindQemu, waitBootFindQemu, qemuScan, guestBootRead, bootWatchArgv
	t.Cleanup(func() {
		startFindQemu, waitBootFindQemu, qemuScan, guestBootRead, bootWatchArgv =
			savedFind, savedWaitFind, savedScan, savedGuest, savedArgv
	})
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{i: q} }
	bootWatchArgv = func(string, int, host.Process) ([]string, error) {
		return nil, errors.New("no boot watch in this test")
	}
	run.guestBoot(testBootA)
	return run
}

func (s *startRun) checkOrientationSetup(want bool) {
	s.t.Helper()
	log, err := os.ReadFile(os.Getenv(fakeAdbLogEnv))
	if err != nil {
		s.t.Fatal(err)
	}
	for _, cmd := range []string{"wm user-rotation lock ", "wm fixed-to-user-rotation "} {
		if got := strings.Contains(string(log), cmd); got != want {
			s.t.Errorf("sent %q = %t, want %t", cmd, got, want)
		}
	}
}

func (s *startRun) guestBoot(id string) {
	guestBootRead = func(int, bool) (bool, string, bool) { return true, id, false }
}

func (s *startRun) owedMarker() {
	s.m.writeSetupMarker(s.i, setupMarker{QemuPID: s.q.PID, QemuCreated: s.q.Created, ValidUntil: time.Now().Add(time.Hour).Unix(),
		AliveMS: readyClockMS()})
}

// start runs Start; at each progress step (vulkan_fix, tune, done) at, it records the status the manager would show.
func (s *startRun) start(ctx context.Context, at func(step string, in InstanceInfo)) (*StartResult, error) {
	s.t.Helper()
	return s.m.Start(ctx, s.i, StartOptions{NoBridge: true, Timeout: time.Minute, Progress: func(p Progress) {
		switch p.Step {
		case "vulkan_fix", "tune", "done":
			if at != nil {
				in, err := s.m.Info(context.Background(), s.i)
				if err != nil {
					s.t.Errorf("Info at %s: %v", p.Step, err)
					return
				}
				at(p.Step, *in)
			}
		}
	}})
}

// A start that sets a boot up (the marker of an interrupted start is there: an owed boot) keeps status at starting
// with the step and percentage until the setup is done, and the boot record that makes the boot watch register the
// instance with the default adb server (5037) is only written by then. The record of the boot before, "done", does not
// count as this round's.
func TestStartOwedBootIsStartingUntilSetupDone(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.owedMarker()
	marker, _ := s.m.readSetupMarker(s.i)
	marker.Orientation = avd.OrientationPortrait // the next-boot config already requests landscape
	if err := s.m.writeSetupMarker(s.i, marker); err != nil {
		t.Fatal(err)
	}
	putRecord(t, s.m, s.i, s.q, func(r *readyRecord) { r.Done, r.Step, r.Percent = true, "sdcard", 100 })
	seen := map[string]InstanceInfo{}
	var recordAtTune bool
	res, err := s.start(context.Background(), func(step string, in InstanceInfo) {
		seen[step] = in
		if step == "tune" {
			_, recordAtTune = s.m.readBootRecord(s.i)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"vulkan_fix", "tune"} {
		in, ok := seen[step]
		if !ok || in.Status != StatusStarting || in.Busy != "starting" || in.SetupStep != step || !in.Booted {
			t.Errorf("at %s: %+v", step, in)
		}
	}
	if seen["tune"].SetupProgress <= 0 || seen["tune"].SetupProgress > readyAfterBootMax {
		t.Errorf("progress at tune: %d", seen["tune"].SetupProgress)
	}
	if recordAtTune {
		t.Error("the boot record (default adb server registration) exists before the setup is done")
	}
	if in := seen["done"]; in.Status != StatusOnline || in.SetupStep != "" || in.SetupProgress != 0 || in.SetupUnfinished != "" {
		t.Errorf("at done (start lock still held): %+v", in)
	}
	if res.Instance.Status != StatusOnline || res.Instance.Busy != "" {
		t.Errorf("result: %s busy %q", res.Instance.Status, res.Instance.Busy)
	}
	if rec, ok := s.m.readiness().Read(s.i); !ok || !rec.Done || rec.Percent != 100 || !rec.Names(s.q) || rec.BootID != testBootA {
		t.Errorf("record after start: %+v %v", rec, ok)
	}
	log, err := os.ReadFile(os.Getenv(fakeAdbLogEnv))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "wm user-rotation lock 3") || !strings.Contains(string(log), "wm fixed-to-user-rotation disabled") {
		t.Error("interrupted cold boot did not apply the portrait launch setting")
	}
	if rec, ok := s.m.readBootRecord(s.i); !ok {
		t.Errorf("boot record after start: %+v", rec)
	}
	if in := infoOf(t, s.m, s.i, &s.q); in.Status != StatusOnline || in.Busy != "" {
		t.Errorf("after the start: %s busy %q", in.Status, in.Busy)
	}
}

// A rejected wm command is tried once more and then only a warning: the start
// finishes and records the boot, as before the orientation policy changed.
func TestFailedOrientationOnlyWarns(t *testing.T) {
	s := newStartRun(t)
	s.owedMarker()
	t.Setenv("MODAVD_EMU_FAKE_ORIENTATION_FAIL", "1")
	if _, err := s.start(t.Context(), nil); err != nil {
		t.Fatalf("a failed rotation command failed the start: %v", err)
	}
	if _, ok := s.m.readBootRecord(s.i); !ok {
		t.Error("boot not recorded after a failed rotation command")
	}
	log, err := os.ReadFile(os.Getenv(fakeAdbLogEnv))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), "wm user-rotation lock "); n != 2 {
		t.Errorf("rotation tried %d times, want 2", n)
	}
}

func TestTitleBarTurnDuringSetup(t *testing.T) {
	s := newStartRun(t)
	s.owedMarker()
	// ROTATION_90 is the other portrait quarter-turn on a wide canvas.
	t.Setenv("MODAVD_USER_ROTATION", "1")
	if _, err := s.start(t.Context(), func(step string, _ InstanceInfo) {
		if step == "tune" {
			if err := s.m.saveUserOrientation(s.i, s.q, avd.OrientationPortrait); err != nil {
				t.Fatal(err)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(os.Getenv(fakeAdbLogEnv))
	if err != nil || strings.Count(string(log), "wm user-rotation lock 1") != 2 || strings.Contains(string(log), "wm fixed-to-user-rotation enabled") {
		t.Fatalf("startup overwrote the title-bar quarter-turn: %v", err)
	}
}

func TestStaleTitleBarTurn(t *testing.T) {
	s := newStartRun(t)
	t.Setenv("MODAVD_USER_ROTATION", "3")
	stale := s.q
	stale.Created--
	if err := s.m.saveUserOrientation(s.i, stale, avd.OrientationPortrait); err == nil {
		t.Fatal("accepted a rotation from the previous QEMU")
	}
	inst, err := avd.Get(s.m.Root, s.i)
	if err != nil || inst.Orientation() != avd.OrientationLandscape {
		t.Fatalf("stale rotation changed the configuration: %v", err)
	}
}

// An ordinary adopt of a boot that is up and was set up (no marker, record of the same boot, initialized) only checks:
// nothing is held back, no record is written; likewise for a qemu modavd never set up.
func TestStartPlainAdoptStaysOnline(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.m.writeBootRecord(s.i, bootRecord{QemuPID: s.q.PID, QemuCreated: s.q.Created, BootID: testBootA})
	seen := map[string]InstanceInfo{}
	if _, err := s.start(context.Background(), func(step string, in InstanceInfo) { seen[step] = in }); err != nil {
		t.Fatal(err)
	}
	s.checkOrientationSetup(false)
	if len(seen) == 0 {
		t.Fatal("no progress step seen")
	}
	for step, in := range seen {
		if in.Status != StatusOnline || in.SetupStep != "" {
			t.Errorf("at %s: %s step %q", step, in.Status, in.SetupStep)
		}
	}
	if _, ok := s.m.readiness().Read(s.i); ok {
		t.Error("an adopt that owes nothing wrote a setup record")
	}
}

// A take-over that has real work to do is tracked: the instance is not initialized (the first-boot setup runs).
func TestStartAdoptOfUninitializedInstanceIsTracked(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	if err := s.m.Root.EditInstanceMeta(s.i, func(meta *jsonord.Obj) error {
		meta.Set("initialized", jsonord.NewBool(false))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	seen := map[string]InstanceInfo{}
	if _, err := s.m.Start(context.Background(), s.i, StartOptions{NoBridge: true, Timeout: time.Minute, Progress: func(p Progress) {
		if p.Step == "first_boot" || p.Step == "done" {
			in, err := s.m.Info(context.Background(), s.i)
			if err == nil {
				seen[p.Step] = *in
			}
		}
	}}); err != nil {
		t.Fatal(err)
	}
	if in, ok := seen["first_boot"]; !ok || in.Status != StatusStarting || in.SetupStep != "first_boot" {
		t.Errorf("at first_boot: %+v", seen["first_boot"])
	}
	s.checkOrientationSetup(true)
	if in := seen["done"]; in.Status != StatusOnline {
		t.Errorf("at done: %s", in.Status)
	}
}

// The guest restarted by itself under the same qemu: the start (the boot watch's, or any) finds another boot_id in the
// record, sets the new boot up as an owed one: starting with the step, then online, and the record names the new boot.
func TestStartAfterGuestRebootIsStartingToo(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.m.writeBootRecord(s.i, bootRecord{QemuPID: s.q.PID, QemuCreated: s.q.Created, BootID: testBootA})
	if err := avd.SaveUserOrientation(s.m.Root, s.i, avd.OrientationPortrait); err != nil {
		t.Fatal(err)
	}
	landscape := avd.OrientationLandscape // API change for the next cold boot
	if _, err := avd.Update(s.m.Root, s.i, avd.UpdateOptions{Orientation: &landscape}); err != nil {
		t.Fatal(err)
	}
	s.guestBoot(testBootB)
	seen := map[string]InstanceInfo{}
	if _, err := s.start(context.Background(), func(step string, in InstanceInfo) { seen[step] = in }); err != nil {
		t.Fatal(err)
	}
	if in := seen["tune"]; in.Status != StatusStarting || in.SetupStep != "tune" {
		t.Errorf("at tune: %s step %q", in.Status, in.SetupStep)
	}
	if in := seen["done"]; in.Status != StatusOnline {
		t.Errorf("at done: %s", in.Status)
	}
	if rec, _ := s.m.readiness().Read(s.i); !rec.Done || rec.BootID != testBootB {
		t.Errorf("record: %+v", rec)
	}
	s.checkOrientationSetup(false)
	if rec, _ := s.m.readBootRecord(s.i); rec.BootID != testBootB {
		t.Errorf("boot record: %+v", rec)
	}
}

// A setup that runs past the cap: status is online with the step still running named, the start goes on to the end,
// and its log names the step.
func TestStartPastTheCapReportsOnline(t *testing.T) {
	s := newStartRun(t)
	const capFor = 2 * time.Second
	setCap(t, capFor)
	s.owedMarker()
	seen := map[string]InstanceInfo{}
	if _, err := s.start(context.Background(), func(step string, in InstanceInfo) {
		seen[step] = in
		if step == "tune" {
			// the setup takes longer than the cap: wait until it has passed (counted from the record's deadline)
			rec, _ := s.m.readiness().Read(s.i)
			time.Sleep(time.Duration(rec.DeadlineMS-readyClockMS())*time.Millisecond + 200*time.Millisecond)
			late, err := s.m.Info(context.Background(), s.i)
			if err != nil {
				t.Error(err)
				return
			}
			seen["tune+"] = *late
		}
	}); err != nil {
		t.Fatal(err)
	}
	if in := seen["vulkan_fix"]; in.Status != StatusStarting {
		t.Errorf("within the cap: %s", in.Status)
	}
	if in := seen["tune+"]; in.Status != StatusOnline || in.SetupUnfinished != "tune" || in.SetupStep != "" || in.Busy != "starting" {
		t.Errorf("past the cap: %s unfinished %q step %q busy %q", in.Status, in.SetupUnfinished, in.SetupStep, in.Busy)
	}
	var warned bool
	for _, msg := range s.logs.Messages() {
		warned = warned || strings.Contains(msg, "开机后调优超过") && strings.Contains(msg, "开机后调优") && strings.Contains(msg, "状态已经先报在线")
	}
	if !warned {
		t.Errorf("no cap warning in %q", s.logs.Messages())
	}
}

// A record that cannot be written: the start warns, goes on, and status never waits for it.
func TestStartWithoutARecordIsNotWaitedFor(t *testing.T) {
	shortReplaceRetry(t)
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.owedMarker()
	if err := os.MkdirAll(s.m.readiness().Path(s.i), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.m.readiness().Path(s.i), "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	seen := map[string]InstanceInfo{}
	if _, err := s.start(context.Background(), func(step string, in InstanceInfo) { seen[step] = in }); err != nil {
		t.Fatal(err)
	}
	for step, in := range seen {
		if in.Status != StatusOnline || in.SetupStep != "" {
			t.Errorf("at %s: %s step %q", step, in.Status, in.SetupStep)
		}
	}
	var warned bool
	for _, msg := range s.logs.Messages() {
		warned = warned || strings.Contains(msg, "记不下开机调优进度")
	}
	if !warned {
		t.Errorf("no warning in %q", s.logs.Messages())
	}
}

// A start that is cancelled in the middle of the setup leaves a record that is not done and releases the lock: status
// does not wait for a setup nobody does, and the next start of that boot sets it up again.
func TestStartCancelledMidSetupDoesNotStickAtStarting(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.owedMarker()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var during InstanceInfo
	if _, err := s.start(ctx, func(step string, in InstanceInfo) {
		if step == "tune" {
			during = in
			cancel()
		}
	}); err == nil {
		t.Fatal("the cancelled start returned no error")
	}
	if during.Status != StatusStarting {
		t.Errorf("during: %s", during.Status)
	}
	if rec, ok := s.m.readiness().Read(s.i); !ok || rec.Done {
		t.Errorf("record after the cancel: %+v %v", rec, ok)
	}
	if in := infoOf(t, s.m, s.i, &s.q); in.Status != StatusOnline || in.Busy != "" || in.SetupStep != "" {
		t.Errorf("after the cancel: %s busy %q step %q", in.Status, in.Busy, in.SetupStep)
	}
	// the next start finishes it
	if _, err := s.start(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if rec, _ := s.m.readiness().Read(s.i); !rec.Done {
		t.Errorf("record after the second start: %+v", rec)
	}
}

// If cleanup won the race, a start can publish its lock but must not
// adopt or launch against the server which is about to go away.
func TestStartWaitsForPrivateADBCleanup(t *testing.T) {
	s := newStartRun(t)
	gate, err := s.m.adbIdleLock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(gate.Unlock)
	defer release()
	var advanced atomic.Bool
	find := startFindQemu
	withVar(t, &startFindQemu, func(m *Manager, i int) (host.Process, bool, error) {
		advanced.Store(true)
		return find(m, i)
	})
	done := make(chan error, 1)
	go func() {
		_, err := s.start(t.Context(), nil)
		done <- err
	}()
	eventually(t, "start waiting for private adb cleanup", 2*time.Second, func() bool {
		return s.m.lockHeld(s.i, "start") || advanced.Load()
	})
	time.Sleep(150 * time.Millisecond)
	early := advanced.Load()
	release()
	if err := <-done; err != nil || early || !advanced.Load() {
		t.Fatalf("start crossed cleanup: early=%v advanced=%v err=%v", early, advanced.Load(), err)
	}
}

func TestCanceledCreateRechecksPrivateADB(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		lateStop, stopFailed, busy bool
		wantScans                  int
	}{
		{name: "caller canceled", wantScans: 1},
		{name: "stop during final shutdown", lateStop: true, wantScans: 1},
		{name: "shutdown unconfirmed", stopFailed: true},
		{name: "another instance starting", busy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := 6
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			h := &createHooks{}
			if tc.lateStop {
				h.onStop = func(m *Manager, i int) {
					res, err := New(m.Root, nil).Stop(t.Context(), i, StopOptions{CancelCreate: true})
					if err != nil || !res.InterruptedCreate {
						t.Fatalf("stop during create: %+v %v", res, err)
					}
				}
			} else {
				h.start = func(_ *Manager, ctx context.Context, _ int, _ StartOptions) (*StartResult, error) {
					cancel()
					return nil, ctxErr(ctx)
				}
			}
			if tc.stopFailed {
				h.stopErr = errs.New(errs.Timeout, "关机超时")
			}
			if tc.busy {
				lock, err := m.tryInstanceLock(1, "start", "正在开机")
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Unlock()
			}
			h.install(t)
			// Only the idle check runs after the creator releases its slot.
			// Fail the scan there: cleanup must never mask the cancellation.
			scans := 0
			withVar(t, &listQemuProcesses, func() ([]host.Process, error) {
				if h.stopped != 0 && !m.lockHeld(i, "create") {
					scans++
					return nil, errors.New("process snapshot unavailable")
				}
				return nil, nil
			})
			_, err := m.Create(ctx, CreateRequest{Index: &i, NoBridge: true})
			if errs.CodeOf(err) != errs.Canceled || h.stopped != 1 || scans != tc.wantScans {
				t.Fatalf("create: %v, shutdowns %d, idle scans %d, want %d", err, h.stopped, scans, tc.wantScans)
			}
		})
	}
}

func TestStartInterruptedByStop(t *testing.T) {
	t.Run("manager stop during boot probe", func(t *testing.T) {
		s := newStartRun(t)
		s.owedMarker()
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
			CancelStartForStop(cancel)
			return false, false
		})
		res, err := s.start(ctx, nil)
		if res != nil || errs.CodeOf(err) != errs.Canceled || errs.DetailsOf(err)[errs.Reason] != "stopped" || errs.As(err).Advice != "" {
			t.Fatalf("manager stop returned result=%v error=%+v", res != nil, errs.As(err))
		}
	})

	t.Run("graceful during setup", func(t *testing.T) {
		s := newStartRun(t)
		s.owedMarker()
		stopping := make(chan struct{})
		release := make(chan struct{})
		stopDone := make(chan error, 1)
		f := &stopFake{syncOK: true, onGraceful: func() {
			close(stopping)
			<-release
		}}
		withVar(t, &stopOpsOf, func(*Manager, context.Context, int, win.Process) stopOps { return f.ops() })
		var started, ready bool
		defer func() {
			if started {
				close(release)
				if err := <-stopDone; err != nil {
					t.Errorf("stop: %v", err)
				}
			}
		}()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		res, err := s.start(ctx, func(step string, _ InstanceInfo) {
			switch step {
			case "tune":
				started = true
				go func() {
					_, err := s.m.Stop(t.Context(), s.i, StopOptions{})
					stopDone <- err
				}()
				select {
				case <-stopping:
				case <-ctx.Done():
					t.Fatal("stop did not enter graceful shutdown")
				}
			case "done":
				ready = true
			}
		})
		if !started || ready || res != nil || errs.CodeOf(err) != errs.Canceled || errs.DetailsOf(err)[errs.Reason] != "stopped" {
			t.Fatalf("stopped start: started=%v ready=%v returned result=%v err=%v", started, ready, res != nil, err)
		}
	})

	t.Run("force during boot probe", func(t *testing.T) {
		s := newStartRun(t)
		withVar(t, &waitBootFindQemu, func(*Manager, int) (win.Process, bool, error) {
			return s.q, s.q.Alive(), nil
		})
		withVar(t, &stopOpsOf, func(*Manager, context.Context, int, win.Process) stopOps {
			f := &stopFake{syncOK: true}
			ops := f.ops()
			// Like the real one, it returns once the process is gone: until then the start sees a qemu that still runs.
			ops.ForceKill = func(time.Duration) error {
				if err := s.q.Kill(); err != nil {
					return err
				}
				if !s.q.Wait(30 * time.Second) {
					return errors.New("the test qemu still runs after it was killed")
				}
				return nil
			}
			return ops
		})
		withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
			if _, err := s.m.Stop(t.Context(), s.i, StopOptions{Force: true}); err != nil {
				t.Fatalf("force stop: %v", err)
			}
			// A boot-completed reply can arrive after the stopping process has released its lock.
			return true, true
		})
		res, err := s.start(t.Context(), nil)
		if res != nil || errs.CodeOf(err) != errs.Canceled || errs.DetailsOf(err)[errs.Reason] != "stopped" {
			t.Fatalf("force-stopped start: returned result=%v err=%v", res != nil, err)
		}
	})

	t.Run("failed stop clears its request", func(t *testing.T) {
		s := newStartRun(t)
		denied := errors.New("test terminate failure")
		withVar(t, &stopOpsOf, func(*Manager, context.Context, int, win.Process) stopOps {
			f := &stopFake{syncOK: true, forceKillErr: denied}
			return f.ops()
		})
		if _, err := s.m.Stop(t.Context(), s.i, StopOptions{Force: true}); !errors.Is(err, denied) {
			t.Fatalf("stop: %v", err)
		}
		if s.m.readStoppedQemu(s.i).Names(s.q) || !s.q.Alive() {
			t.Fatal("failed stop left a request for the live QEMU")
		}
	})

	t.Run("released stop request for live QEMU does not cancel startup", func(t *testing.T) {
		s := newStartRun(t)
		s.owedMarker()
		withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
			// Simulate observing the record of a failed stop after its lock is released.
			if !s.m.recordStoppedQemu(s.i, s.q) {
				t.Fatal("could not publish stop record")
			}
			return true, true
		})
		res, err := s.start(t.Context(), nil)
		if err != nil || res == nil {
			t.Fatalf("start with a live QEMU and no active stop: result=%+v err=%v", res, err)
		}
		if rec, ok := s.m.readiness().Read(s.i); !ok || !rec.Done || !s.q.Alive() {
			t.Fatalf("startup did not finish: ready=%+v found=%v alive=%v", rec, ok, s.q.Alive())
		}
	})
}

// Cancelled during the wait for /sdcard (the last part of the setup): that is no completed setup: no "done" record, no
// boot record (so the default adb server is not told), and Start returns the cancellation.
func TestStartCancelledDuringSdcardWaitIsNotDone(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.owedMarker()
	t.Setenv(fakeAdbSdcardFailEnv, "1") // /sdcard never accepts a file: the wait runs until cancelled
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var cancelAt atomic.Int64
	go func() {
		for ctx.Err() == nil {
			if rec, ok := s.m.readiness().Read(s.i); ok && rec.Step == readyStepSDCard {
				time.AfterFunc(700*time.Millisecond, cancel)
				cancelAt.Store(time.Now().UnixMilli())
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	_, err := s.start(ctx, nil)
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("Start returned %v (%s), want a cancellation", err, errs.CodeOf(err))
	}
	if cancelAt.Load() == 0 {
		t.Fatal("never reached the /sdcard wait")
	}
	if rec, ok := s.m.readiness().Read(s.i); !ok || rec.Done || rec.Step != readyStepSDCard {
		t.Errorf("record: %+v %v", rec, ok)
	}
	if _, ok := s.m.readBootRecord(s.i); ok {
		t.Error("a boot record was written for a setup that was cancelled")
	}
	if in := infoOf(t, s.m, s.i, &s.q); in.Status != StatusOnline || in.Busy != "" {
		t.Errorf("after: %s busy %q", in.Status, in.Busy)
	}
}

// ==================== bootunauth_windows_test.go ====================
// unauthFakes makes q the qemu of every boot wait, adb never answers the boot probe until authorized is set, and
// counts the unauthorized asks, the private server restarts and the RegisterBooted tries (registered says what the
// latter returns, and may authorize). The timings are short.
type unauthFakes struct {
	authorized atomic.Bool
	asks       atomic.Int32
	restarts   atomic.Int32
	registers  atomic.Int32
	onRegister func() bool
	allows     []bool // the "first" of every press of Allow
	onAllow    func() error
}

func newUnauthFakes(t *testing.T, q win.Process) *unauthFakes {
	t.Helper()
	f := &unauthFakes{}
	withVar(t, &bootPollInterval, 50*time.Millisecond)
	withVar(t, &adbUnauthorizedEvery, 50*time.Millisecond)
	withVar(t, &adbUnauthorizedFor, 300*time.Millisecond)
	withVar(t, &adbUnauthorizedAfterRestart, 800*time.Millisecond)
	withVar(t, &bootRegisterEvery, 100*time.Millisecond)
	withVar(t, &waitBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
		ok := f.authorized.Load()
		return ok, ok
	})
	withVar(t, &waitBootUnauthorized, func(context.Context, *Manager, int) bool {
		f.asks.Add(1)
		return !f.authorized.Load()
	})
	withVar(t, &allowUSBDebugging, func(_ context.Context, _ *Manager, _ int, first bool) error {
		if f.restarts.Load() != 0 {
			t.Error("pressed Allow after the restart: that dialog belongs to a connection that is gone")
		}
		f.allows = append(f.allows, first)
		if f.onAllow != nil {
			return f.onAllow()
		}
		return nil
	})
	withVar(t, &restartPrivateAdb, func(context.Context, *Manager) (bool, error) {
		f.restarts.Add(1)
		return true, nil
	})
	withVar(t, &registerBooted, func(context.Context, *Manager, int) bool {
		f.registers.Add(1)
		if f.onRegister != nil {
			return f.onRegister()
		}
		return false
	})
	return f
}

// A new-engine instance whose adb answers "unauthorized" (a private server started by another program with another
// key, or an authorization that needs renewing): after adbUnauthorizedFor the server is restarted once, the instance
// is registered with the new one, and the boot wait goes on and succeeds (ModAVD/ModAVD#662).
func TestWaitBootNextRestartsAdbOnUnauthorized(t *testing.T) {
	m, logs := opsTestManager(t)
	i := nextInstance(t, m)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	f.onRegister = func() bool { f.authorized.Store(true); return true }
	t0 := time.Now()
	p, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil, nil)
	if err != nil || p.PID != q.PID {
		t.Fatalf("waitBoot = %+v, %v", p, err)
	}
	if time.Since(t0) < 250*time.Millisecond {
		t.Errorf("restarted after %v, before adbUnauthorizedFor", time.Since(t0))
	}
	if f.restarts.Load() != 1 || f.registers.Load() != 1 {
		t.Errorf("%d restarts, %d registrations, want one each", f.restarts.Load(), f.registers.Load())
	}
	if !strings.Contains(strings.Join(logs.Messages(), "\n"), "拒绝了私有 adb server（unauthorized）") {
		t.Errorf("no warning in the log: %s", strings.Join(logs.Messages(), "\n"))
	}
}

// Still unauthorized after the one restart: the wait ends with the explanation, long before the boot timeout, and the
// server was restarted once only. Authorization expiry comes first; the environment variables are a later check.
func TestWaitBootNextUnauthorizedAfterRestart(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	t.Setenv("ANDROID_EMULATOR_HOME", `Z:\elsewhere\emu`)
	t.Setenv("ANDROID_PREFS_ROOT", "")
	t0 := time.Now()
	_, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil, nil)
	if errs.CodeOf(err) != errs.Timeout {
		t.Fatalf("err %v", err)
	}
	for _, detail := range []string{"unauthorized", "7 days", "adbkey", "ANDROID_EMULATOR_HOME=Z:\\elsewhere\\emu", m.Root.LogsDir()} {
		if !strings.Contains(errs.OutputOf(err), detail) || strings.Contains(err.Error(), detail) {
			t.Errorf("misplaced or missing detail %q: %v / %q", detail, err, errs.OutputOf(err))
		}
	}
	for _, want := range []string{"安卓已开机", "拒绝管理器连接", "实例还开着", "允许 USB 调试", "再启动一次"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "。。") || strings.Contains(err.Error(), "。；") {
		t.Errorf("error has doubled or mixed punctuation at its join: %v", err)
	}
	if !errors.Is(err, contract.ErrADBRefused) || strings.Contains(err.Error(), "多半是环境变量") {
		t.Errorf("error must carry the expiry cause without claiming the environment is the likely culprit: %v", err)
	}
	if strings.Contains(errs.OutputOf(err), "ANDROID_PREFS_ROOT=") {
		t.Errorf("names a variable that is not set: %v", err)
	}
	if d := time.Since(t0); d > time.Minute {
		t.Errorf("waited %v", d)
	}
	if f.restarts.Load() != 1 || len(f.allows) != 2 {
		t.Errorf("%d restarts and %d presses of Allow, want one and two", f.restarts.Load(), len(f.allows))
	}
	if f.registers.Load() < 1 {
		t.Error("the instance was never registered with the restarted server")
	}
}

// An instance whose authorization expired (ModAVD/ModAVD#866) asks on its screen: the boot wait presses Allow, and the
// private server is not restarted, which would make the answer worthless.
func TestWaitBootNextAllowsUSBDebugging(t *testing.T) {
	for _, c := range []struct {
		name string
		on   int // the press that helps
		err  error
		want []bool
	}{
		{"the first press", 1, nil, []bool{true}},
		{"the second press", 2, nil, []bool{true, false}},
		{"after a console error", 2, errs.New(errs.Internal, "控制台 20020 没有就绪"), []bool{true, false}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, logs := opsTestManager(t)
			i := nextInstance(t, m)
			q, _ := startSleeper(t)
			f := newUnauthFakes(t, q)
			f.onAllow = func() error {
				if len(f.allows) == c.on {
					f.authorized.Store(true)
					return nil
				}
				return c.err
			}
			if _, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil, nil); err != nil {
				t.Fatalf("waitBoot: %v", err)
			}
			if !slices.Equal(f.allows, c.want) || f.restarts.Load() != 0 {
				t.Errorf("pressed %v, %d restarts; want %v and none", f.allows, f.restarts.Load(), c.want)
			}
			if got := strings.Contains(strings.Join(logs.Messages(), "\n"), "没能自动点"); got != (c.err != nil) {
				t.Errorf("console error in the log: %v", got)
			}
		})
	}
}

// Somebody may be using an instance that was already running: no keys are sent to it.
func TestWaitBootNextDoesNotPressKeysOnAdopted(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	f.onRegister = func() bool { f.authorized.Store(true); return true }
	if _, err := m.waitBoot(context.Background(), i, time.Hour, nil, &q, "", &progressor{}, nil, nil, nil, nil); err != nil {
		t.Fatalf("waitBoot: %v", err)
	}
	if len(f.allows) != 0 || f.restarts.Load() != 1 {
		t.Errorf("pressed %v, %d restarts; want none and one", f.allows, f.restarts.Load())
	}
}

// The classic engine's images never ask for a key: its boot wait does not ask about "unauthorized" and never restarts
// the private server, whatever the probe sees.
func TestWaitBootClassicNeverRestartsAdb(t *testing.T) {
	m, _ := opsTestManager(t)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	_, err := m.waitBoot(context.Background(), 3, 1500*time.Millisecond, &q, nil, "", &progressor{}, nil, nil, nil, nil)
	if errs.CodeOf(err) != errs.Timeout || !strings.Contains(err.Error(), "启动超时") {
		t.Fatalf("err %v", err)
	}
	if f.asks.Load() != 0 || f.restarts.Load() != 0 || f.registers.Load() != 0 {
		t.Errorf("classic: %d asks, %d restarts, %d registrations", f.asks.Load(), f.restarts.Load(), f.registers.Load())
	}
}

// An unauthorized that goes away by itself (adbd settling) is no reason to restart anything.
func TestWaitBootNextShortUnauthorizedIsLeftAlone(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	go func() { time.Sleep(150 * time.Millisecond); f.authorized.Store(true) }()
	if _, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil, nil); err != nil {
		t.Fatalf("waitBoot: %v", err)
	}
	if f.restarts.Load() != 0 {
		t.Errorf("restarted %d times for a short unauthorized", f.restarts.Load())
	}
}

// An "unauthorized" that adb answered in between is not one continuous streak: an answer starts the count again, so
// a later short one does not add up to adbUnauthorizedFor and the shared server is not restarted.
func TestWaitBootNextAnsweredResetsUnauthorizedTimer(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	// the boot probe answers while the boot is not complete yet (Android still starting): adb is reachable
	var booted atomic.Bool
	withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
		if f.authorized.Load() {
			return booted.Load(), true
		}
		return false, false
	})
	go func() {
		// unauthorized 200 ms, answered 150 ms, unauthorized 150 ms: 350 ms in all, no 300 ms in a row
		time.Sleep(200 * time.Millisecond)
		f.authorized.Store(true)
		time.Sleep(150 * time.Millisecond)
		f.authorized.Store(false)
		time.Sleep(150 * time.Millisecond)
		booted.Store(true)
		f.authorized.Store(true)
	}()
	if _, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil, nil); err != nil {
		t.Fatalf("waitBoot: %v", err)
	}
	if f.restarts.Load() != 0 {
		t.Errorf("restarted %d times: the unauthorized was not continuous", f.restarts.Load())
	}
}

// A restart that fails ends the wait with a restart error: the keys are not blamed ("still unauthorized") for a
// restart that never happened.
func TestWaitBootNextRestartFailed(t *testing.T) {
	for _, c := range []struct {
		name string
		up   bool
		err  error
		want string
	}{
		{"the old server stays", false, errs.New(errs.Internal, "端口 20391 上的 adb server 在 kill-server 之后仍在监听，没有重启"), "kill-server"},
		{"the new server does not listen", false, nil, "没有监听上"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := nextInstance(t, m)
			q, _ := startSleeper(t)
			f := newUnauthFakes(t, q)
			withVar(t, &restartPrivateAdb, func(context.Context, *Manager) (bool, error) {
				f.restarts.Add(1)
				return c.up, c.err
			})
			_, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil, nil)
			if err == nil {
				t.Fatal("waitBoot went on after a failed restart")
			}
			if !strings.Contains(err.Error(), "未能重新启动") || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error does not report the restart failure: %v", err)
			}
			for _, avoid := range []string{"安卓已经开好了", "仍然连续"} {
				if strings.Contains(err.Error(), avoid) {
					t.Errorf("error blames the keys (%q): %v", avoid, err)
				}
			}
			if f.restarts.Load() != 1 {
				t.Errorf("%d restarts, want one", f.restarts.Load())
			}
		})
	}
}

// Another instance on the same private server is online: restarting the server would interrupt it, so the wait does
// not restart it and says so. It does not claim that the key is fine or that a restart cannot help.
func TestWaitBootNextUnauthorizedOtherInstanceOnline(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	withVar(t, &otherInstanceOnline, func(context.Context, *Manager, int) bool { return true })
	_, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil, nil)
	if errs.CodeOf(err) != errs.Timeout {
		t.Fatalf("err %v", err)
	}
	if !errors.Is(err, contract.ErrADBRefused) {
		t.Errorf("with another instance online the error must still say that adb was refused: %v", err)
	}
	for _, want := range []string{"拒绝管理器连接", "其他在线实例", "未重启连接服务"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	for _, avoid := range []string{"密钥没问题", "换不到"} {
		if strings.Contains(err.Error(), avoid) {
			t.Errorf("error claims %q: %v", avoid, err)
		}
	}
	if f.restarts.Load() != 0 {
		t.Errorf("%d restarts with another instance online", f.restarts.Load())
	}
}

// ==================== bootwatch_share_test.go ====================
func stubShareDefaultAdb(t *testing.T, fn func(console int) (bool, error)) {
	t.Helper()
	old := shareDefaultAdbServer
	shareDefaultAdbServer = func(_ context.Context, console int) (bool, error) { return fn(console) }
	t.Cleanup(func() { shareDefaultAdbServer = old })
}

// The boot watch registers the instance with the default adb server only once a start has finished on its qemu, not
// while a stop runs, and not when mas-avd.json turns it off (ModAVD/ModAVD#196). A failure is warned once until a
// look works again.
func TestBootWatchShareDefaultAdbOnce(t *testing.T) {
	m, logs := opsTestManager(t)
	created, err := m.Create(context.Background(), CreateRequest{filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	q := host.Process{PID: 4242, Created: 1_000_500}
	console := m.Root.Ports().Console(i)
	var calls atomic.Int32
	var fail atomic.Bool
	var got atomic.Int32
	stubShareDefaultAdb(t, func(c int) (bool, error) {
		calls.Add(1)
		got.Store(int32(c))
		if fail.Load() {
			return false, errors.New("boom")
		}
		return true, nil
	})
	ctx := context.Background()
	w := &bootWatch{m: m, i: i, q: q}

	if w.shareDefaultAdbOnce(ctx) {
		t.Fatal("asked without a boot record")
	}
	m.writeBootRecord(i, bootRecord{QemuPID: 4100, QemuCreated: q.Created, BootID: testBootA})
	if w.shareDefaultAdbOnce(ctx) {
		t.Fatal("asked with the record of another qemu")
	}
	m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA})
	if !w.shareDefaultAdbOnce(ctx) || calls.Load() != 1 || int(got.Load()) != console {
		t.Fatalf("asked=%d console=%d, want 1 call for console %d", calls.Load(), got.Load(), console)
	}

	l, ok, err := host.TryLock(m.lockPath(i, "stop"))
	if err != nil || !ok {
		t.Fatalf("stop lock: %v %v", ok, err)
	}
	if w.shareDefaultAdbOnce(ctx) {
		t.Error("asked while a stop runs")
	}
	l.Unlock()

	fail.Store(true)
	before := len(logs.Messages())
	for k := 0; k < 3; k++ {
		if !w.shareDefaultAdbOnce(ctx) {
			t.Fatal("a failing look should still ask")
		}
	}
	if warned := logs.Messages()[before:]; len(warned) != 1 || !strings.Contains(warned[0], "没能登记到默认的 adb server") {
		t.Fatalf("warnings after three failures: %q, want one", warned)
	}
	fail.Store(false)
	w.shareDefaultAdbOnce(ctx)
	fail.Store(true)
	w.shareDefaultAdbOnce(ctx)
	if n := len(logs.Messages()) - before; n != 2 {
		t.Fatalf("a failure after a success should warn again: %d warnings", n)
	}

	if err := m.Root.UpdateMetadata(func(o *jsonord.Obj) error {
		o.Set("shareDefaultAdbServer", jsonord.NewBool(false))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if w.shareDefaultAdbOnce(ctx) {
		t.Error("asked although mas-avd.json turned it off")
	}
}

// The loop looks right away, again at every tick, and returns once ctx ends.
func TestBootWatchShareDefaultAdbLoop(t *testing.T) {
	m := markerTestManager(t)
	const i = 2
	q := host.Process{PID: 4242, Created: 1_000_500}
	m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA})
	looks := make(chan struct{}, 8)
	stubShareDefaultAdb(t, func(int) (bool, error) { looks <- struct{}{}; return false, nil })
	ctx, cancel := context.WithCancel(context.Background())
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() { defer close(done); (&bootWatch{m: m, i: i, q: q}).shareDefaultAdb(ctx, ticks) }()
	wait := func(what string) {
		select {
		case <-looks:
		case <-time.After(3 * time.Second):
			t.Fatalf("no look %s", what)
		}
	}
	wait("right away")
	ticks <- time.Now()
	wait("after a tick")
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the loop did not return after cancel")
	}
}

// ==================== bootwatch_test.go ====================
const (
	testBootA = "6f1c2d3e-4a5b-4c6d-8e7f-0123456789ab"
	testBootB = "0a9b8c7d-6e5f-4a3b-9c2d-1e0f2a3b4c5d"
)

func TestParseGuestBoot(t *testing.T) {
	cases := []struct {
		name, out string
		booted    bool
		id        string
	}{
		{"booted", "1\n" + testBootA + "\n", true, testBootA},
		{"crlf", "1\r\n" + testBootA + "\r\n", true, testBootA},
		{"still booting", "\n" + testBootB, false, testBootB},
		{"upper case", "1\n" + strings.ToUpper(testBootA), true, testBootA},
		{"boot_id unreadable", "1\ncat: /proc/sys/kernel/random/boot_id: Permission denied", true, ""},
		{"adb error", "error: device offline", false, ""},
		{"device missing", "adb: device 'emulator-20030' not found", false, ""},
		{"nothing", "", false, ""},
		// the property is the first line only: a "1" further down is no boot
		{"one later", testBootA + "\n1", false, testBootA},
		{"dashes elsewhere", "1\n6f1c2d3e4-a5b-4c6d-8e7f-0123456789ab", true, ""},
		{"not hex", "1\n6f1c2d3e-4a5b-4c6d-8e7f-0123456789xz", true, ""},
	}
	for _, c := range cases {
		if booted, id := parseGuestBoot(c.out); booted != c.booted || id != c.id {
			t.Errorf("%s: parseGuestBoot = %v %q, want %v %q", c.name, booted, id, c.booted, c.id)
		}
	}
	if !strings.Contains(guestBootScript, "/proc/sys/kernel/random/boot_id") || strings.Contains(guestBootScript, "'") {
		t.Errorf("guestBootScript = %q", guestBootScript)
	}
}

// A guest-only reboot is the recorded qemu process (PID and creation time) running another kernel boot. An unknown
// boot_id on either side is no reboot: nothing is done on a guess.
func TestBootRecordGuestRebooted(t *testing.T) {
	q := win.Process{PID: 4000, Created: 1_000_500}
	rec := bootRecord{QemuPID: 4000, QemuCreated: 1_000_500, BootID: testBootA}
	cases := []struct {
		name   string
		rec    bootRecord
		q      win.Process
		bootID string
		names  bool
		reboot bool
	}{
		{"same boot", rec, q, testBootA, true, false},
		{"guest rebooted", rec, q, testBootB, true, true},
		{"boot_id unknown now", rec, q, "", true, false},
		{"boot_id not recorded", bootRecord{QemuPID: 4000, QemuCreated: 1_000_500}, q, testBootB, true, false},
		{"another qemu", rec, win.Process{PID: 4100, Created: 1_000_500}, testBootB, false, false},
		{"reused pid", rec, win.Process{PID: 4000, Created: 2_000_000}, testBootB, false, false},
		{"creation time unknown", rec, win.Process{PID: 4000}, testBootB, false, false},
		{"empty record", bootRecord{}, win.Process{}, testBootB, false, false},
	}
	for _, c := range cases {
		if got := c.rec.Names(c.q); got != c.names {
			t.Errorf("%s: names = %v, want %v", c.name, got, c.names)
		}
		if got := c.rec.GuestRebooted(c.q, c.bootID); got != c.reboot {
			t.Errorf("%s: guestRebooted = %v, want %v", c.name, got, c.reboot)
		}
	}
	if shortBootID(testBootA) != "6f1c2d3e" || shortBootID("") != "?" {
		t.Errorf("shortBootID = %q %q", shortBootID(testBootA), shortBootID(""))
	}
}

func TestBootRecordFile(t *testing.T) {
	m := markerTestManager(t)
	path := m.bootRecordPath(3)
	if filepath.Dir(path) != m.Root.AvdHome() || filepath.Base(path) != ".mas_3.boot" {
		t.Fatalf("record path = %s", path)
	}
	if _, ok := m.readBootRecord(3); ok {
		t.Fatal("a missing record was read")
	}
	rec := bootRecord{QemuPID: 4000, QemuCreated: 1_000_500, BootID: testBootA}
	m.writeBootRecord(3, rec)
	if got, ok := m.readBootRecord(3); !ok || got != rec {
		t.Fatalf("read back %+v %v, want %+v", got, ok, rec)
	}
	rec.BootID = testBootB
	m.writeBootRecord(3, rec)
	if got, ok := m.readBootRecord(3); !ok || got != rec {
		t.Fatalf("after the update %+v %v, want %+v", got, ok, rec)
	}
	if _, ok := m.readBootRecord(4); ok {
		t.Error("another instance's record was read")
	}
	entries, _ := os.ReadDir(m.Root.AvdHome())
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}
	for _, text := range []string{`{"qemu_pid": 40`, `{}`, `[1]`, ``} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, ok := m.readBootRecord(3); ok {
			t.Errorf("%q read as %+v", text, got)
		}
	}

	// removeLockFiles (after Delete) takes the record and the watch lock along
	m.writeBootRecord(3, rec)
	if err := os.WriteFile(m.lockPath(3, "watch"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m.removeLockFiles(3)
	for _, p := range []string{path, m.lockPath(3, "watch")} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("removeLockFiles left %s: %v", filepath.Base(p), err)
		}
	}
	m.removeBootRecord(3) // already gone: nothing to report
}

// The watch's start never waits: a start or a stop of the instance running makes it Busy at once, and a stop found
// running does not leave the start lock held.
func TestWatchStartLock(t *testing.T) {
	m := markerTestManager(t)
	l, err := m.watchStartLock(3)
	if err != nil {
		t.Fatal(err)
	}
	if !m.lockHeld(3, "start") {
		t.Error("start lock not held")
	}
	started := time.Now()
	if _, err := m.watchStartLock(3); errs.CodeOf(err) != errs.Busy {
		t.Errorf("second start: %v", err)
	} else {
		wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: "start"})
	}
	if d := time.Since(started); d > time.Second {
		t.Errorf("waited %v for the start lock", d)
	}
	l.Unlock()

	stop, ok, err := win.TryLock(m.lockPath(3, "stop"))
	if err != nil || !ok {
		t.Fatalf("stop lock: %v %v", ok, err)
	}
	if _, err := m.watchStartLock(3); errs.CodeOf(err) != errs.Busy || !strings.Contains(err.Error(), "正在关机") {
		t.Errorf("while stopping: %v", err)
	} else {
		wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: "stop"})
	}
	if m.lockHeld(3, "start") {
		t.Error("start lock left held after a stop was found")
	}
	stop.Unlock()
}

// guestStub is what the stubbed guest read answers, and what it was asked; also the private server's identity the
// watch sees (privateServerIdentity: starts, pid).
type guestStub struct {
	booted, missing bool
	bootID          string
	reads           atomic.Int32
	reregisters     []bool // the reregister argument of each read
	onRead          func() // runs in each read (a read that restarts the server)
	starts          uint64
	pid             uint32
}

// stubGuestBoot replaces the guest read and the private server's identity for the test (no adb, no listener table).
func stubGuestBoot(t *testing.T) *guestStub {
	t.Helper()
	g := &guestStub{}
	saved, savedIdentity := guestBootRead, privateServerIdentity
	guestBootRead = func(_ int, reregister bool) (bool, string, bool) {
		g.reads.Add(1)
		g.reregisters = append(g.reregisters, reregister)
		if g.onRead != nil {
			g.onRead()
		}
		return g.booted, g.bootID, g.missing
	}
	privateServerIdentity = func(*Manager) (uint64, uint32) { return g.starts, g.pid }
	t.Cleanup(func() { guestBootRead, privateServerIdentity = saved, savedIdentity })
	return g
}

// One look of the watch: no guest read while a start or a stop runs or while the record does not name its qemu; a
// start only for a booted guest with another boot_id. That start adopts exactly the watched qemu, so with the qemu
// gone it fails without launching anything.
func TestBootWatchTick(t *testing.T) {
	m, logs := opsTestManager(t)
	created, err := m.Create(context.Background(), CreateRequest{filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	ctx := context.Background()
	q := win.Process{PID: 4242, Created: 1_000_500}
	g := stubGuestBoot(t)
	g.booted, g.bootID = true, testBootA
	warnings := logs.Messages
	bw := &bootWatch{m: m, i: i, q: q}
	tick := func() { bw.tick(ctx, time.Now()) }

	tick() // no record
	m.writeBootRecord(i, bootRecord{QemuPID: 4100, QemuCreated: 1_000_500, BootID: testBootA})
	tick() // record of another qemu
	m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA})
	for _, kind := range []string{"start", "stop"} {
		l, ok, err := win.TryLock(m.lockPath(i, kind))
		if err != nil || !ok {
			t.Fatalf("%s lock: %v %v", kind, ok, err)
		}
		tick()
		l.Unlock()
	}
	if n := g.reads.Load(); n != 0 {
		t.Fatalf("%d guest reads before the record named the qemu or while locked", n)
	}

	tick() // same boot
	g.booted, g.bootID = false, testBootB
	tick() // rebooting, not booted yet
	g.booted, g.bootID = true, ""
	tick() // boot_id unreadable
	if n := g.reads.Load(); n != 3 {
		t.Fatalf("guest reads = %d, want 3", n)
	}
	if w := warnings(); len(w) != 0 {
		t.Fatalf("started without a reboot: %q", w)
	}

	g.booted, g.bootID = true, testBootB
	tick()
	w := warnings()
	if len(w) != 1 || !strings.Contains(w[0], "补做开机后调优没做完") || !strings.Contains(w[0], "已不在运行") {
		t.Fatalf("after the reboot: %q", w)
	}
	if _, ok := m.readSetupMarker(i); ok {
		t.Error("the failed start left a setup marker")
	}
	if rec, _ := m.readBootRecord(i); rec.BootID != testBootA {
		t.Errorf("record = %+v, want the old boot kept", rec)
	}
	if m.lockHeld(i, "start") {
		t.Error("start lock still held")
	}
}

// The watch reads without re-registering: during a guest reboot the instance is off the private server for about a
// second and the emulator registers it again itself. Only an instance missing for bootWatchReregisterAfter (a
// restarted server) is registered again, and then at most that often.
func TestBootWatchReregisterSchedule(t *testing.T) {
	m := markerTestManager(t)
	q := win.Process{PID: 4242, Created: 1_000_500}
	m.writeBootRecord(3, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA})
	g := stubGuestBoot(t)
	g.bootID = testBootA
	bw := &bootWatch{m: m, i: 3, q: q}
	t0 := time.Date(2026, 10, 29, 1, 0, 0, 0, time.UTC)
	at := func(d time.Duration) { bw.tick(context.Background(), t0.Add(d)) }

	g.missing = true
	at(0)                                      // gone: noted
	at(5 * time.Second)                        // a reboot's second off the server: left to the emulator
	at(bootWatchReregisterAfter)               // missing that long: registered again
	at(bootWatchReregisterAfter + time.Second) // that did not help: not again at once
	at(2 * bootWatchReregisterAfter)           // only after another period
	g.missing = false
	at(2*bootWatchReregisterAfter + 5*time.Second) // back
	g.missing = true
	at(2*bootWatchReregisterAfter + 10*time.Second) // gone again: the period starts over
	at(2*bootWatchReregisterAfter + 15*time.Second)
	want := []bool{false, false, true, false, true, false, false, false}
	if len(g.reregisters) != len(want) {
		t.Fatalf("reads %v, want %v", g.reregisters, want)
	}
	for k := range want {
		if g.reregisters[k] != want[k] {
			t.Fatalf("reregister per read = %v, want %v", g.reregisters, want)
		}
	}
}

// ModAVD/ModAVD#292: a program ended every adb.exe by name. The watch's own read started the private server again, or
// another PID listens on its port than at the last look: the server has lost the instance for good, so the watch
// registers it at once instead of after bootWatchReregisterAfter. Neither (a guest-only reboot, or a PID the table
// does not show) keeps the wait.
func TestBootWatchReregistersAfterServerRestart(t *testing.T) {
	m := markerTestManager(t)
	q := win.Process{PID: 4242, Created: 1_000_500}
	m.writeBootRecord(3, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA})
	g := stubGuestBoot(t)
	g.bootID, g.starts, g.pid = testBootA, 7, 100
	bw := &bootWatch{m: m, i: 3, q: q}
	t0 := time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)
	at := func(d time.Duration) { bw.tick(context.Background(), t0.Add(d)) }
	want := []bool{}
	check := func(step string, reads ...bool) {
		t.Helper()
		want = append(want, reads...)
		if !slices.Equal(g.reregisters, want) {
			t.Fatalf("%s: reregister per read = %v, want %v", step, g.reregisters, want)
		}
	}

	at(0)
	check("known", false)
	g.missing = true
	g.onRead = func() { g.starts++; g.onRead = nil } // this read starts the server again
	at(5 * time.Second)
	check("our read restarted it", false, true)
	at(10 * time.Second)
	check("still missing, nothing restarted", false)
	g.pid = 200 // another process restarted it
	at(15 * time.Second)
	check("another PID", false, true)
	g.pid = 0 // the table does not show it
	at(20 * time.Second)
	check("PID unknown", false)
	g.pid = 250 // compared with the last PID the table showed
	at(25 * time.Second)
	check("another PID after an unknown look", false, true)
	g.missing = false
	g.pid = 300
	at(30 * time.Second)
	check("restarted, but the instance is known", false)
	g.missing = true
	at(35 * time.Second)
	check("guest-only reboot: same server", false)
	g.pid = 400
	at(35*time.Second + bootWatchReregisterAfter)
	check("restarted when the wait is over anyway: one read", true)
}

// stubScriptServer replaces the script server's side effects of the watch: up answers whether it listens (err a port
// conflict); ensure whether starting it worked; shares records the registrations.
type scriptStub struct {
	up        bool
	upErr     error
	ensureOK  bool
	looks     int
	ensures   int
	shares    []int
	shareSays bool
}

func stubScriptServer(t *testing.T) *scriptStub {
	t.Helper()
	s := &scriptStub{shareSays: true}
	savedUp, savedEnsure, savedShare := scriptServerUp, ensureScriptServer, shareScriptServer
	scriptServerUp = func(*Manager) (bool, error) { s.looks++; return s.up, s.upErr }
	ensureScriptServer = func(context.Context, *Manager) (bool, error) {
		s.ensures++
		if s.ensureOK {
			s.up = true
		}
		return s.ensureOK, nil
	}
	shareScriptServer = func(_ context.Context, _ *Manager, console int) (bool, error) {
		s.shares = append(s.shares, console)
		return s.shareSays, nil
	}
	t.Cleanup(func() { scriptServerUp, ensureScriptServer, shareScriptServer = savedUp, savedEnsure, savedShare })
	return s
}

// ModAVD/ModAVD#292: nobody else brings the script server back. One that listened at the last look and is gone now
// is started again and the instance registered with it; one that never listened is left alone (no server nobody
// uses), and a start that fails is tried once per disappearance. Nothing before a start has finished on the qemu,
// nor while a stop runs.
func TestBootWatchScriptServer(t *testing.T) {
	m, logs := opsTestManager(t)
	created, err := m.Create(context.Background(), CreateRequest{filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	ctx := context.Background()
	q := win.Process{PID: 4242, Created: 1_000_500}
	s := stubScriptServer(t)
	bw := &bootWatch{m: m, i: i, q: q}

	bw.scriptServerOnce(ctx) // no record
	if s.looks != 0 {
		t.Fatal("looked before a start had finished on the qemu")
	}
	m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA})
	bw.scriptServerOnce(ctx)
	bw.scriptServerOnce(ctx)
	if s.looks != 2 || s.ensures != 0 {
		t.Fatalf("never listened: %d looks, %d starts", s.looks, s.ensures)
	}

	s.up = true
	bw.scriptServerOnce(ctx) // listens
	s.up, s.ensureOK = false, true
	bw.scriptServerOnce(ctx) // gone: started again, instance registered
	console := m.Root.Ports().Console(i)
	if s.ensures != 1 || !slices.Equal(s.shares, []int{console}) {
		t.Fatalf("gone: %d starts, registrations %v", s.ensures, s.shares)
	}
	if w := logs.Messages(); len(w) != 1 || !strings.Contains(w[0], "脚本专用 adb server") || !strings.Contains(w[0], "重新起来") {
		t.Fatalf("warnings %q", w)
	}
	bw.scriptServerOnce(ctx) // up again: nothing more
	if s.ensures != 1 || len(s.shares) != 1 {
		t.Fatalf("listening again: %d starts, registrations %v", s.ensures, s.shares)
	}

	s.up, s.ensureOK = false, false
	bw.scriptServerOnce(ctx) // gone, and does not come up
	bw.scriptServerOnce(ctx) // not tried again
	if s.ensures != 2 || len(s.shares) != 1 {
		t.Fatalf("failed start: %d starts, registrations %v", s.ensures, s.shares)
	}

	s.up = true
	bw.scriptServerOnce(ctx)
	s.up, s.upErr = false, errs.New(errs.PortConflict, "端口被别的程序占用")
	bw.scriptServerOnce(ctx) // a conflict is not the watch's to mend
	if s.ensures != 2 {
		t.Fatalf("started on a conflict: %d", s.ensures)
	}
	s.upErr = nil
	l, ok, err := win.TryLock(m.lockPath(i, "stop"))
	if err != nil || !ok {
		t.Fatalf("stop lock: %v %v", ok, err)
	}
	looks := s.looks
	bw.scriptServerOnce(ctx)
	l.Unlock()
	if s.looks != looks || s.ensures != 2 {
		t.Fatalf("looked while a stop ran")
	}
	bw.scriptServerOnce(ctx) // the stop is over; it listened at the last look before the conflict
	if s.ensures != 3 {
		t.Fatalf("after the stop: %d starts", s.ensures)
	}
}

// A start for the boot watch never launches: the watched qemu not running (or another one running) is LaunchFailed
// before anything else, and nothing is written.
func TestStartForWatchNeverLaunches(t *testing.T) {
	m, i := opsTestInstance(t)
	q := win.Process{PID: 4242, Created: 1_000_500}
	_, err := m.Start(context.Background(), i, StartOptions{watchQemu: &q})
	if errs.CodeOf(err) != errs.LaunchFailed || !strings.Contains(errs.OutputOf(err), "pid 4242") {
		t.Fatalf("start: %v (%s)", err, errs.CodeOf(err))
	}
	if _, ok := m.readSetupMarker(i); ok {
		t.Error("setup marker written")
	}
	if entries, _ := os.ReadDir(m.Root.LogsDir()); len(entries) != 0 {
		t.Errorf("logs written: %v", entries)
	}
}

func TestBootWatchArgvAndLog(t *testing.T) {
	q := win.Process{PID: 4242, Created: 133_000_000_000_000_000}
	argv, err := bootWatchArgv(`D:\r`, 3, q)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{BootWatchArg, `D:\r`, "3", "4242", "133000000000000000"}
	if len(argv) != 6 || strings.Join(argv[1:], "|") != strings.Join(want, "|") {
		t.Fatalf("argv = %q", argv)
	}

	m := markerTestManager(t)
	path := filepath.Join(m.Root.Dir, "w.log")
	if err := os.WriteFile(path, make([]byte, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	rotateLog(path, 101)
	if _, err := os.Stat(path); err != nil {
		t.Errorf("small log moved: %v", err)
	}
	rotateLog(path, 100)
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Errorf("full log not moved: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("full log still there: %v", err)
	}

	// a watch of this instance running already (its lock held): no second one, no warning
	saved := bootWatchArgv
	t.Cleanup(func() { bootWatchArgv = saved })
	called := false
	bootWatchArgv = func(string, int, win.Process) ([]string, error) {
		called = true
		return nil, errors.New("no executable")
	}
	l, ok, err := win.TryLock(m.lockPath(3, "watch"))
	if err != nil || !ok {
		t.Fatalf("watch lock: %v %v", ok, err)
	}
	m.startBootWatch(3, q, engine.Classic)
	l.Unlock()
	if called {
		t.Error("started a second watch")
	}
	m2, logs := opsTestManager(t)
	m2.startBootWatch(3, q, engine.Classic)
	if w := logs.Messages(); !called || len(w) != 1 || !strings.Contains(w[0], "开机守护没起来") {
		t.Errorf("failed watch start: called %v, %q", called, w)
	}
}

// TestBootWatchHelperSleeper is the stand-in qemu TestRunBootWatch watches, not a test of its own.
func TestBootWatchHelperSleeper(t *testing.T) {
	if os.Getenv("MODAVD_TEST_BOOTWATCH_SLEEPER") != "1" {
		t.Skip("helper process")
	}
	time.Sleep(time.Minute)
}

// RunBootWatch: bad arguments are 2; a watch of the instance already running, or a qemu already gone, end it at
// once; otherwise it holds the watch lock until the watched process exits.
func TestRunBootWatch(t *testing.T) {
	savedHelper, savedInterval := win.OrphanHelper, emuwatch.Interval
	t.Cleanup(func() { win.OrphanHelper, emuwatch.Interval = savedHelper, savedInterval })
	emuwatch.Interval = 20 * time.Millisecond
	m, _ := opsTestManager(t)
	dir := m.Root.Dir

	for _, args := range [][]string{nil, {dir, "3", "4242"}, {dir, "5", "4242", "1"}, {dir, "x", "4242", "1"},
		{dir, "3", "4242", "1", "unknown"}, {dir, "3", "4242", "1", overlayOnlyArg, "extra"},
		{dir, "3", "0", "1"}, {dir, "3", "4242", "0"}, {dir, "3", "-1", "1"}} {
		if code := RunBootWatch(args, io.Discard); code != 2 {
			t.Errorf("RunBootWatch(%q) = %d, want 2", args, code)
		}
	}
	if code := RunBootWatch([]string{filepath.Join(dir, "missing"), "3", "4242", "1"}, io.Discard); code == 0 {
		t.Error("a missing root was accepted")
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestBootWatchHelperSleeper$")
	cmd.Env = append(os.Environ(), "MODAVD_TEST_BOOTWATCH_SLEEPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-exited })
	q, ok := win.FindProcess(uint32(cmd.Process.Pid))
	if !ok {
		t.Fatal("child not found")
	}
	args := func(p win.Process) []string {
		argv, err := bootWatchArgv(dir, 3, p)
		if err != nil {
			t.Fatal(err)
		}
		return argv[2:]
	}

	// another watch holds the lock: this one ends at once
	l, ok, err := win.TryLock(m.lockPath(3, "watch"))
	if err != nil || !ok {
		t.Fatalf("watch lock: %v %v", ok, err)
	}
	if code := runBootWatchWithin(t, args(q), 2*time.Second); code != 0 {
		t.Errorf("second watch = %d", code)
	}
	l.Unlock()
	// the same PID with another creation time is not the watched process
	if code := runBootWatchWithin(t, args(win.Process{PID: q.PID, Created: q.Created + 1}), 2*time.Second); code != 0 {
		t.Errorf("gone qemu = %d", code)
	}
	if m.lockHeld(3, "watch") {
		t.Fatal("watch lock left held")
	}

	done := make(chan int, 1)
	go func() { done <- RunBootWatch(args(q), io.Discard) }()
	// Wait for what the watch writes once it holds the lock, not by probing the lock: a probe takes a shared lock for
	// a moment, and the watch, which tries only once, would take it for another watch and end.
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if w, ok := m.readWatchInfo(3); ok && w.QemuPID == q.PID && w.QemuCreated == q.Created {
			break
		}
		select {
		case code := <-done:
			t.Fatalf("watch ended before it wrote who it is: %d", code)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the watch never wrote who it is")
		}
	}
	if !m.lockHeld(3, "watch") {
		t.Fatal("the watch runs without its lock")
	}
	select {
	case code := <-done:
		t.Fatalf("watch ended while its process runs: %d", code)
	case <-time.After(100 * time.Millisecond):
	}
	cmd.Process.Kill()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("watch = %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch still running after its process exited")
	}
	if m.lockHeld(3, "watch") {
		t.Error("watch lock still held after the watch ended")
	}
	if want, _ := os.Executable(); win.OrphanHelper != want {
		t.Errorf("OrphanHelper = %q", win.OrphanHelper)
	}
}

// runBootWatchWithin runs RunBootWatch and fails the test when it takes longer than d.
func runBootWatchWithin(t *testing.T, args []string, d time.Duration) int {
	t.Helper()
	done := make(chan int, 1)
	go func() { done <- RunBootWatch(args, io.Discard) }()
	select {
	case code := <-done:
		return code
	case <-time.After(d):
		t.Fatalf("RunBootWatch(%q) still running after %v", args, d)
		return -1
	}
}

// ==================== bosskey_test.go ====================
// fakeWindows stands for the emulator windows of the boss key tests: qemu processes by instance (pid 1000+i), which of
// them run with a window, and whether that window shows now. Setting visibility goes to the window state.
type fakeWindows struct {
	mu       sync.Mutex
	running  map[int]bool // instance -> windowed
	shown    map[uint32]bool
	setCalls []string
}

func installFakeWindows(t *testing.T, running map[int]bool, shown map[int]bool) *fakeWindows {
	t.Helper()
	f := &fakeWindows{running: running, shown: map[uint32]bool{}}
	for i, s := range shown {
		f.shown[uint32(1000+i)] = s
	}
	scan, target, isShown, set := qemuScan, windowTargetOf, emulatorWindowsShown, setEmulatorWindowsVisible
	t.Cleanup(func() {
		qemuScan, windowTargetOf, emulatorWindowsShown, setEmulatorWindowsVisible = scan, target, isShown, set
	})
	qemuScan = func(indexes []int) map[int]win.Process {
		out := map[int]win.Process{}
		for _, i := range indexes {
			if _, ok := f.running[i]; ok {
				out[i] = win.Process{PID: uint32(1000 + i)}
			}
		}
		return out
	}
	windowTargetOf = func(_ *Manager, i int, p host.Process) (uint32, bool, bool) {
		return p.PID, f.running[i], true
	}
	emulatorWindowsShown = func(pid uint32) (bool, int, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.running[int(pid)-1000] {
			return false, 0, nil
		}
		return f.shown[pid], 2, nil
	}
	setEmulatorWindowsVisible = func(pid uint32, visible bool) (int, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.running[int(pid)-1000] {
			return 0, nil
		}
		f.shown[pid] = visible
		f.setCalls = append(f.setCalls, map[bool]string{true: "show", false: "hide"}[visible]+" "+string(rune('0'+pid-1000)))
		return 2, nil
	}
	return f
}

func (f *fakeWindows) isShown(i int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shown[uint32(1000+i)]
}

func setKey(t *testing.T, m *Manager, i int, key string) {
	t.Helper()
	if _, err := m.Update(context.Background(), i, UpdateRequest{BossKey: &key}); err != nil {
		t.Fatalf("set boss key %d %q: %v", i, key, err)
	}
}

// Default keys, the key stored and read back, cleared, and a bad key refused without writing anything.
func TestBossKeySetting(t *testing.T) {
	m := New(managerTestRoot(t, 1, 3), nil)
	installFakeWindows(t, map[int]bool{}, nil)
	info := func(i int) *InstanceInfo {
		t.Helper()
		in, err := m.Info(context.Background(), i)
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	if k := info(1).BossKey; k != "Ctrl+Alt+Shift+1" {
		t.Fatalf("default of 1: %q", k)
	}
	key := "alt+shift+F5"
	res, err := m.Update(context.Background(), 1, UpdateRequest{BossKey: &key})
	if err != nil {
		t.Fatal(err)
	}
	if res.Applied["boss_key"] != "Alt+Shift+F5" || res.Instance.BossKey != "Alt+Shift+F5" || res.AppliesNextBoot {
		t.Fatalf("update result %+v", res)
	}
	if v, _ := m.Root.InstanceMeta(1).Get("bossKey").Str(); v != "Alt+Shift+F5" {
		t.Fatalf("stored %q", v)
	}
	setKey(t, m, 1, "none")
	if k := info(1).BossKey; k != "" {
		t.Fatalf("cleared: %q", k)
	}
	if v, ok := m.Root.InstanceMeta(1).Get("bossKey").Str(); !ok || v != "" {
		t.Fatalf("cleared is stored as \"\": %q %v", v, ok)
	}
	// a bad key changes nothing, not even the other settings of the same request
	bad, title := "Win+3", "改了"
	if _, err := m.Update(context.Background(), 3, UpdateRequest{BossKey: &bad, Title: &title}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("Win+3: %v", err)
	}
	if in := info(3); in.BossKey != "Ctrl+Alt+Shift+3" || in.Title == title {
		t.Fatalf("after a refused key: %+v", in)
	}
	// the delete takes the key with instances.<i>
	if _, err := m.Delete(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if m.Root.InstanceMeta(1).Has("bossKey") {
		t.Fatal("bossKey left behind by delete")
	}
}

// One press: any shown window among the key's windowed instances hides them all, else all come back; headless and
// stopped instances and other keys are left alone, whoever hid a window.
func TestToggleBossKey(t *testing.T) {
	r := managerTestRoot(t, 0, 1, 2, 3, 4)
	m := New(r, nil)
	// 1, 2 and 3 share a key; 3 runs headless, 4 has its own key, 0 is stopped
	f := installFakeWindows(t, map[int]bool{1: true, 2: true, 3: false, 4: true}, map[int]bool{1: true, 2: false, 4: true})
	const shared = "Ctrl+Alt+Shift+9"
	for _, i := range []int{0, 1, 2, 3} {
		setKey(t, m, i, shared)
	}
	press := func(want bool, wantInstances ...int) {
		t.Helper()
		res, err := m.ToggleBossKey(context.Background(), shared)
		if err != nil {
			t.Fatal(err)
		}
		if res.Visible != want || !slices.Equal(res.Instances, wantInstances) {
			t.Fatalf("press: %+v, want visible %v on %v", res, want, wantInstances)
		}
		for _, i := range wantInstances {
			if f.isShown(i) != want {
				t.Fatalf("instance %d shown %v, want %v", i, f.isShown(i), want)
			}
		}
		if !f.isShown(4) {
			t.Fatal("another key's instance was touched")
		}
	}
	press(false, 1, 2) // 1 shows: hide both
	press(true, 1, 2)  // all hidden: show both
	press(false, 1, 2)
	// hidden by someone else (AUTO-MAS, modavd window): the key brings it back
	f.shown[1001], f.shown[1002] = false, false
	press(true, 1, 2)

	// a key of one instance just flips it
	res, err := m.ToggleBossKey(context.Background(), "Ctrl+Alt+Shift+4")
	if err != nil || !slices.Equal(res.Instances, []int{4}) || res.Visible || f.isShown(4) {
		t.Fatalf("own key: %+v %v", res, err)
	}
	// a key nobody uses, or no key: nothing
	for _, k := range []string{"Ctrl+Alt+Shift+7", ""} {
		if res, err := m.ToggleBossKey(context.Background(), k); err != nil || len(res.Instances) != 0 {
			t.Fatalf("key %q: %+v %v", k, res, err)
		}
	}

	// the tray icon / exit: every hidden windowed instance comes back, the shown ones are left as they are
	f.setCalls = nil
	f.shown[1001] = false
	shown, err := m.ShowHiddenWindows(context.Background())
	if err != nil || !slices.Equal(shown, []int{1, 4}) || !f.isShown(1) || !f.isShown(4) {
		t.Fatalf("show hidden: %v %v (calls %v)", shown, err, f.setCalls)
	}
	if !slices.Equal(f.setCalls, []string{"show 1", "show 4"}) {
		t.Fatalf("calls %v", f.setCalls)
	}

	targets, err := m.BossKeyTargets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []BossKeyTarget{
		{Index: 0, Title: root.AvdName(0), BossKey: shared},
		{Index: 1, Title: root.AvdName(1), BossKey: shared, Running: true, Windowed: true, PID: 1001, CanOpenWindow: true,
			WindowVisible: true, WindowVisibleKnown: true},
		{Index: 2, Title: root.AvdName(2), BossKey: shared, Running: true, Windowed: true, PID: 1002, CanOpenWindow: true,
			WindowVisible: true, WindowVisibleKnown: true},
		{Index: 3, Title: root.AvdName(3), BossKey: shared, Running: true, PID: 1003},
		{Index: 4, Title: root.AvdName(4), BossKey: "Ctrl+Alt+Shift+4", Running: true, Windowed: true, PID: 1004,
			CanOpenWindow: true, WindowVisible: true, WindowVisibleKnown: true},
	}
	if !slices.Equal(targets, want) {
		t.Fatalf("targets %+v", targets)
	}
}

const sharedBossKey = "Ctrl+Alt+Shift+9"

// The engine scan and fishtank launch identities are synthetic. Each window record,
// process lifetime, Qt-shaped window and ShowWindowAsync call is real.
func bossKeyWindows(t testing.TB, windowed []int, headless ...int) (*Manager, map[int]*wintest.Emulator) {
	t.Helper()
	indexes := append(slices.Clone(windowed), headless...)
	r := managerTestRoot(t, indexes...)
	m := New(r, nil)
	procs := make(map[int]host.Process)
	windows := make(map[int]*wintest.Emulator)
	owners := make(map[uint32]int)
	for _, i := range indexes {
		if err := r.UpdateInstanceMeta(i, map[string]*jsonord.Value{
			root.InstanceEngineKey: jsonord.NewString(string(engine.Next)),
			"bossKey":              jsonord.NewString(sharedBossKey),
		}); err != nil {
			t.Fatal(err)
		}
		q := fakeProcessAt(uint32(10000+i), time.Now().Add(-time.Minute))
		procs[i] = q
		if !slices.Contains(windowed, i) {
			continue
		}
		w := wintest.Start(t)
		wp, ok := host.FindProcess(w.PID)
		if !ok {
			t.Fatalf("missing window process for instance %d", i)
		}
		windows[i], owners[w.PID] = w, i
		if err := m.writeWindowRecord(i, windowRecord{PID: wp.PID, Created: wp.Created,
			Engine: string(engine.Next), QemuPID: q.PID, QemuCreated: q.Created}); err != nil {
			t.Fatal(err)
		}
	}
	withVar(t, &qemuScan, func(ids []int) map[int]host.Process {
		found := make(map[int]host.Process, len(ids))
		for _, i := range ids {
			if p, ok := procs[i]; ok {
				found[i] = p
			}
		}
		return found
	})
	withVar(t, &windowProgramImagePath, func(p host.Process) (string, error) {
		if _, ok := owners[p.PID]; !ok {
			return "", fmt.Errorf("unexpected window process %d", p.PID)
		}
		return emuwindow.Exe(r), nil
	})
	withVar(t, &windowProgramCommandLine, func(p host.Process) ([]string, error) {
		i, ok := owners[p.PID]
		if !ok {
			return nil, fmt.Errorf("unexpected window process %d", p.PID)
		}
		return []string{"@" + root.AvdName(i), "-fishtank", strconv.Itoa(r.Ports().Console(i))}, nil
	})
	return m, windows
}

// Observe the original HWNDs instead of inferring success from ToggleBossKey's result:
// ShowWindowAsync can return before the owning thread has processed the request.
func waitBossKeyWindows(t testing.TB, windows map[int]*wintest.Emulator, indexes []int, visible bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for _, i := range indexes {
		w := windows[i]
		for {
			g := win.GeometryOf(w.Main)
			if !g.Exists || win.WindowProcessID(w.Main) != w.PID {
				t.Fatalf("instance %d lost its original window", i)
			}
			if g.Visible == visible {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("instance %d did not reach visible=%v", i, visible)
			}
			time.Sleep(time.Millisecond)
		}
	}
}

func TestToggleBossKeyWindows(t *testing.T) {
	shared := []int{1, 2}
	m, windows := bossKeyWindows(t, []int{1, 2, 4}, 3) // 3 runs without a window
	if err := m.setBossKey(4, "Ctrl+Alt+Shift+4"); err != nil {
		t.Fatal(err)
	}
	windows[1].Hide() // mixed state: the second window still makes this a hide
	waitBossKeyWindows(t, windows, []int{1}, false)
	for _, visible := range []bool{false, true, false, true} {
		res, err := m.ToggleBossKey(t.Context(), sharedBossKey)
		if err != nil || res.Visible != visible || !slices.Equal(res.Instances, shared) {
			t.Fatalf("toggle: %+v %v, want visible=%v on %v", res, err, visible, shared)
		}
		waitBossKeyWindows(t, windows, shared, visible)
		for i, w := range windows {
			helper := win.GeometryOf(w.Helper)
			if !win.GeometryOf(w.Tool).Visible || !helper.Exists || helper.Visible {
				t.Fatalf("instance %d changed a tool or helper window", i)
			}
		}
		if !win.GeometryOf(windows[4].Main).Visible {
			t.Fatal("hid another key's window")
		}
	}
}

// Polls take only a verified window target. A live PID with another creation
// time must not be accepted as the recorded window.
func TestBossKeyTargetsWindowsIdentity(t *testing.T) {
	m, windows := bossKeyWindows(t, []int{1, 2}, 3)
	rec, ok := m.readWindowRecord(1)
	if !ok {
		t.Fatal("missing window record")
	}
	check := func(first bool) {
		t.Helper()
		targets, err := m.BossKeyTargets(t.Context())
		if err != nil || len(targets) != 3 {
			t.Fatalf("targets: %+v, %v", targets, err)
		}
		want := []BossKeyTarget{
			{Index: 1, Title: root.AvdName(1), BossKey: sharedBossKey, Running: true, CanOpenWindow: true},
			{Index: 2, Title: root.AvdName(2), BossKey: sharedBossKey, Running: true, Windowed: true, PID: windows[2].PID,
				CanOpenWindow: true, WindowVisible: true, WindowVisibleKnown: true},
			{Index: 3, Title: root.AvdName(3), BossKey: sharedBossKey, Running: true, CanOpenWindow: true},
		}
		if first {
			want[0].Windowed, want[0].PID = true, windows[1].PID
			want[0].WindowVisible, want[0].WindowVisibleKnown = true, true
		}
		if !slices.Equal(targets, want) {
			t.Fatalf("targets: %+v, want %+v", targets, want)
		}
	}
	check(true)
	stale := rec
	stale.Created++
	if err := m.writeWindowRecord(1, stale); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := m.writeWindowRecord(1, rec); err != nil {
		t.Fatal(err)
	}
	check(true)
}

// One operation is the background tray's poll, using the same real-process
// fixture as the boss-key benchmark but without dispatching window operations.
func BenchmarkBossKeyTargetsWindows(b *testing.B) {
	for _, n := range []int{1, 5, 9} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			indexes := []int{0, 1, 2, 3, 4, 6, 7, 8, 9}[:n]
			m, windows := bossKeyWindows(b, indexes)
			synthetic := qemuScan
			withVar(b, &qemuScan, func(ids []int) map[int]host.Process {
				if _, err := listQemuProcesses(); err != nil {
					b.Fatal(err)
				}
				return synthetic(ids)
			})
			b.ReportAllocs()
			for b.Loop() {
				targets, err := m.BossKeyTargets(b.Context())
				if err != nil || len(targets) != n {
					b.Fatalf("targets: %+v, %v", targets, err)
				}
				for _, target := range targets {
					w := windows[target.Index]
					if w == nil || !target.Windowed || target.PID != w.PID || target.BossKey != sharedBossKey {
						b.Fatalf("target: %+v", target)
					}
				}
			}
		})
	}
}

// One operation is one press, alternating hide and show. Discard the QEMU
// snapshot's results, and time the window process lookups separately.
func BenchmarkToggleBossKeyWindows(b *testing.B) {
	for _, n := range []int{1, 5, 9} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			indexes := []int{0, 1, 2, 3, 4, 6, 7, 8, 9}[:n]
			m, windows := bossKeyWindows(b, indexes)
			synthetic := qemuScan
			var scans, finds int
			var scanTime, findTime, dispatch, settled time.Duration
			withVar(b, &qemuScan, func(ids []int) map[int]host.Process {
				start := time.Now()
				if _, err := listQemuProcesses(); err != nil {
					b.Fatal(err)
				}
				scans++
				scanTime += time.Since(start)
				return synthetic(ids)
			})
			find := windowProgramFind
			withVar(b, &windowProgramFind, func(pid uint32) (host.Process, bool) {
				start := time.Now()
				p, ok := find(pid)
				finds++
				findTime += time.Since(start)
				return p, ok
			})
			visible := true
			for b.Loop() {
				visible = !visible
				start := time.Now()
				res, err := m.ToggleBossKey(b.Context(), sharedBossKey)
				dispatch += time.Since(start)
				if err != nil || res.Visible != visible || !slices.Equal(res.Instances, indexes) {
					b.Fatalf("toggle: %+v %v, want visible=%v on %v", res, err, visible, indexes)
				}
				waitBossKeyWindows(b, windows, indexes, visible)
				settled += time.Since(start)
			}
			b.ReportMetric(float64(scans)/float64(b.N), "qemu-scans/op")
			b.ReportMetric(float64(scanTime)/float64(b.N), "qemu-scan-ns/op")
			b.ReportMetric(float64(finds)/float64(b.N), "window-finds/op")
			b.ReportMetric(float64(findTime)/float64(b.N), "window-find-ns/op")
			b.ReportMetric(float64(dispatch)/float64(b.N), "dispatch-ns/op")
			b.ReportMetric(float64(settled)/float64(b.N), "settled-ns/op")
		})
	}
}

// ==================== closing_test.go ====================
// TestClosingItself: a running, not booted instance reads as going down by itself only when adb no longer reaches
// the guest and no unfinished modavd boot of this qemu is recorded (setup marker).
func TestClosingItself(t *testing.T) {
	m := markerTestManager(t)
	now := time.Now()
	qemuAt := func(age time.Duration) win.Process {
		return win.Process{PID: 4000, PPID: 3000, Name: "qemu-system-x86_64.exe", Created: filetimeOf(now.Add(-age))}
	}
	old, young := qemuAt(10*time.Minute), qemuAt(20*time.Second)

	if !m.closingItself(3, old, false, now) {
		t.Error("old qemu, adb gone, no marker: want closing")
	}
	if m.closingItself(3, old, true, now) {
		t.Error("adb still answers (guest reboot, booting): want not closing")
	}
	if !m.closingItself(3, young, false, now) {
		t.Error("window closed right after the boot: want closing")
	}

	// an interrupted modavd boot of this qemu (marker before its deadline): still booting
	mk := setupMarker{QemuPID: old.PID, QemuCreated: old.Created, ValidUntil: now.Add(time.Hour).Unix()}
	m.writeSetupMarker(3, mk)
	if got, ok := m.readSetupMarker(3); !ok || got != mk {
		t.Fatalf("marker not written: %+v %v", got, ok)
	}
	if m.closingItself(3, old, false, now) {
		t.Error("unfinished modavd boot of this qemu: want not closing")
	}
	// the marker of another qemu (an earlier boot) does not count
	mk.QemuPID = 4001
	m.writeSetupMarker(3, mk)
	if !m.closingItself(3, old, false, now) {
		t.Error("marker of another qemu: want closing")
	}
	// a marker past its deadline: that boot has long been in use
	mk.QemuPID, mk.ValidUntil = old.PID, now.Add(-time.Minute).Unix()
	m.writeSetupMarker(3, mk)
	if !m.closingItself(3, old, false, now) {
		t.Error("stale marker: want closing")
	}
}

// TestInfoClosingItself (ModAVD/ModAVD#352): an instance whose guest no longer answers and that nobody stops reads
// busy "stopping" with closing_itself, so the manager keeps 强制关机 open; a stop that holds the stop lock reads
// busy "stopping" without it.
func TestInfoClosingItself(t *testing.T) {
	m, i := opsTestInstance(t)
	q := win.Process{PID: 4242, Created: filetimeOf(time.Now().Add(-10 * time.Minute))}
	savedScan, savedBooted := qemuScan, statusBooted
	t.Cleanup(func() { qemuScan, statusBooted = savedScan, savedBooted })
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{i: q} }
	answered := false
	statusBooted = func(*Manager, context.Context, int) (bool, bool) { return false, answered }
	info := func() *InstanceInfo {
		t.Helper()
		in, err := m.Info(context.Background(), i)
		if err != nil {
			t.Fatal(err)
		}
		return in
	}

	if in := info(); in.Busy != "stopping" || !in.ClosingItself {
		t.Errorf("guest gone, nobody stopping: busy %q closing_itself %v", in.Busy, in.ClosingItself)
	}
	if b, _ := json.Marshal(info()); !strings.Contains(string(b), `"closing_itself":true`) {
		t.Errorf("JSON without closing_itself: %s", b)
	}
	answered = true
	if in := info(); in.Busy != "" || in.ClosingItself {
		t.Errorf("guest answers (booting): busy %q closing_itself %v", in.Busy, in.ClosingItself)
	}
	if b, _ := json.Marshal(info()); strings.Contains(string(b), "closing_itself") {
		t.Errorf("closing_itself false is not omitted: %s", b)
	}
	answered = false
	l, ok, err := win.TryLock(m.lockPath(i, "stop"))
	if err != nil || !ok {
		t.Fatalf("stop lock: %v %v", ok, err)
	}
	defer l.Unlock()
	if in := info(); in.Busy != "stopping" || in.ClosingItself {
		t.Errorf("a modavd stop holds the lock: busy %q closing_itself %v", in.Busy, in.ClosingItself)
	}
}

// channelInstance is a new-engine instance with the Google Play image and unencrypted data, and something at the place of
// its control socket.
func channelInstance(t *testing.T) (m *Manager, i int, socket string) {
	t.Helper()
	local, err := os.MkdirTemp("", "la") // t.TempDir is too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(local) })
	t.Setenv("LOCALAPPDATA", local)
	m, _ = opsTestManager(t)
	i = nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	if !answersWithoutADB(in, m.Root.InstanceMeta(i)) {
		t.Fatal("a new instance must have the channel")
	}
	if socket = guestctl.Expect(m.Root.Dir, i); socket == "" {
		t.Skip("no socket path is short enough here")
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, socket, "")
	return m, i, socket
}

// An instance that adb does not reach is what its Android says it is.
func TestInfoWithoutADB(t *testing.T) {
	const boot = "3f1c1a52-0c0f-4e58-9a63-0d6a4a1f7d11"
	up := guestctl.State{Booted: true, Framework: true, Known: true, BootID: boot}
	type want struct {
		status           Status
		busy             string
		booted, noADB    bool
		closing, isAsked bool
	}
	today := want{status: StatusStarting, busy: "stopping", closing: true}
	todayAsked := today
	todayAsked.isAsked = true
	q := win.Process{PID: 4242, Created: filetimeOf(time.Now().Add(-10 * time.Minute))}
	for _, c := range []struct {
		name  string
		state guestctl.State
		err   error
		setup func(t *testing.T, m *Manager, i int, socket string)
		want  want
	}{
		{"runs", up, nil, nil, want{status: StatusOnline, booted: true, noADB: true, isAsked: true}},
		{"shuts down", guestctl.State{Booted: true, Framework: true, Down: true, Known: true}, nil, nil, todayAsked},
		{"still boots", guestctl.State{Known: true}, nil, nil, want{status: StatusStarting, isAsked: true}},
		{"an older guest", guestctl.State{Booted: true}, nil, nil, todayAsked},
		{"no answer", guestctl.State{}, errors.New("i/o timeout"), nil, todayAsked},
		{"its framework crashed", guestctl.State{Booted: true, Known: true}, nil, nil, todayAsked},
		{"its window was closed", up, nil, func(t *testing.T, m *Manager, i int, _ string) {
			p := windowProgramFor(i, time.Now().Add(-5*time.Minute))
			validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
			f := &windowFakes{
				find:  func(uint32) (host.Process, bool) { return p, true },
				alive: func(host.Process) bool { return true },
				shown: func(uint32) (bool, int, error) { return false, 0, nil },
			}
			f.install(t)
		}, today},
		{"no channel", up, nil, func(t *testing.T, _ *Manager, _ int, socket string) { os.Remove(socket) }, today},
		{"encrypted", up, nil, func(t *testing.T, m *Manager, i int, _ string) {
			if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{avd.DataEncryptionKey: jsonord.NewString(avd.DataEncryptionEncrypted)}); err != nil {
				t.Fatal(err)
			}
		}, today},
		{"a start runs", up, nil, func(t *testing.T, m *Manager, i int, _ string) { holdLock(t, m, i, "start") },
			want{status: StatusStarting, busy: "starting"}},
		{"a stop runs", up, nil, func(t *testing.T, m *Manager, i int, _ string) { holdLock(t, m, i, "stop") },
			want{status: StatusStarting, busy: "stopping"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, i, socket := channelInstance(t)
			if c.setup != nil {
				c.setup(t, m, i, socket)
			}
			withVar(t, &qemuScan, func([]int) map[int]win.Process { return map[int]win.Process{i: q} })
			withVar(t, &statusBooted, func(*Manager, context.Context, int) (bool, bool) { return false, false })
			asked := 0
			withVar(t, &askGuest, func(context.Context, string) (guestctl.State, error) { asked++; return c.state, c.err })
			for range 2 { // the second poll goes by the first answer
				in, err := m.Info(context.Background(), i)
				if err != nil {
					t.Fatal(err)
				}
				got := want{in.Status, in.Busy, in.Booted, in.AdbUnavailable, in.ClosingItself, asked > 0}
				if got != c.want || asked > 1 {
					t.Errorf("got %+v, want %+v; asked %d times", got, c.want, asked)
				}
			}
		})
	}
}

func holdLock(t *testing.T, m *Manager, i int, kind string) {
	t.Helper()
	l, ok, err := win.TryLock(m.lockPath(i, kind))
	if err != nil || !ok {
		t.Fatalf("%s lock: %v %v", kind, ok, err)
	}
	t.Cleanup(func() { l.Unlock() })
}

// A start that found adb refused leaves its setup marker behind. The instance still reads as running after that, also when
// the per-app proxy it was started with could not be confirmed: only adb can do that.
func TestInfoWithoutADBAfterFailedStart(t *testing.T) {
	for _, proxy := range []bool{false, true} {
		t.Run(fmt.Sprint("proxy=", proxy), func(t *testing.T) { infoWithoutADBAfterFailedStart(t, proxy) })
	}
}

func infoWithoutADBAfterFailedStart(t *testing.T, proxy bool) {
	unfinished, later := "", StatusOnline
	if proxy {
		unfinished, later = readyStepTune, StatusStarting
	}
	m, i, _ := channelInstance(t)
	q := win.Process{PID: 4242, Created: filetimeOf(time.Now().Add(-time.Minute))}
	withVar(t, &qemuScan, func([]int) map[int]win.Process { return map[int]win.Process{i: q} })
	withVar(t, &statusBooted, func(*Manager, context.Context, int) (bool, bool) { return false, false })
	asked := 0
	withVar(t, &askGuest, func(context.Context, string) (guestctl.State, error) {
		asked++
		return guestctl.State{Booted: true, Framework: true, Known: true}, nil
	})
	log := filepath.Join(t.TempDir(), "engine.log")
	writeTestFile(t, log, "INFO | starting\n")
	if err := m.writeSetupMarker(i, setupMarker{QemuPID: q.PID, QemuCreated: q.Created, LogFile: log,
		ValidUntil: time.Now().Add(time.Hour).Unix(), NextServices: &emuboot.ServiceExpectation{Proxy: proxy}}); err != nil {
		t.Fatal(err)
	}
	info := func() InstanceInfo {
		t.Helper()
		in, err := m.Info(context.Background(), i)
		if err != nil {
			t.Fatal(err)
		}
		return *in
	}
	if in := info(); in.Status != StatusStarting || in.Busy != "" || asked != 0 {
		t.Errorf("the log does not say booted: %s %q, asked %d times", in.Status, in.Busy, asked)
	}
	writeTestFile(t, log, "INFO | starting\nWARNING | Boot completed in 7000 ms\n")
	if in := info(); in.Status != StatusOnline || in.Busy != "" || !in.AdbUnavailable || in.AdbReady() || in.SetupUnfinished != unfinished || asked != 1 {
		t.Errorf("booted: %s %q, unfinished %q, asked %d times", in.Status, in.Busy, in.SetupUnfinished, asked)
	}
	statusBooted = func(*Manager, context.Context, int) (bool, bool) { return true, true }
	if in := info(); in.Status != later || in.AdbUnavailable || !in.AdbReady() || asked != 1 {
		t.Errorf("adb answers again: %s, asked %d times", in.Status, asked)
	}
}

// A stop waits for the answer to a question about the state that the guest is still busy with. Without the channel, and
// with adb offline, it would cut the power.
func TestStopWaitsForAStateQuestion(t *testing.T) {
	m, i, socket := channelInstance(t)
	os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Skipf("no Unix sockets here: %v", err)
	}
	defer l.Close()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			for in := bufio.NewScanner(conn); in.Scan(); {
				if id, ok := strings.CutPrefix(in.Text(), guestctl.Status+" "); ok {
					time.Sleep(directProbe + 300*time.Millisecond) // the other question, then this one
					fmt.Fprintf(conn, "OK %s boot=1 ss=7 down=0\n", id)
				}
			}
			conn.Close()
		}
	}()
	d := m.directStop(t.Context(), i, nil)
	if d == nil {
		t.Fatal("the channel was given up")
	}
	d.Close()
	// Nobody asks an encrypted instance about its state: nothing can be ahead of the stop.
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{avd.DataEncryptionKey: jsonord.NewString(avd.DataEncryptionEncrypted)}); err != nil {
		t.Fatal(err)
	}
	if d := m.directStop(t.Context(), i, nil); d != nil {
		d.Close()
		t.Error("an encrypted instance waited longer than before")
	}
}

// askGuest over a real socket, with a guest that answers and one that does not.
func TestAskGuest(t *testing.T) {
	_, _, socket := channelInstance(t)
	os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Skipf("no Unix sockets here: %v", err)
	}
	defer l.Close()
	var silent atomic.Bool
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			for in := bufio.NewScanner(conn); in.Scan(); {
				if id, ok := strings.CutPrefix(in.Text(), guestctl.Status+" "); ok && !silent.Load() {
					fmt.Fprintf(conn, "OK %s boot=1 ss=7 down=0 bootid=x\n", id)
				}
			}
			conn.Close()
		}
	}()
	if s, err := askGuest(context.Background(), socket); err != nil || !s.Up() || s.BootID != "x" {
		t.Errorf("%+v %v", s, err)
	}
	silent.Store(true)
	t0 := time.Now()
	if s, err := askGuest(context.Background(), socket); err == nil || s != (guestctl.State{}) || time.Since(t0) > directProbe {
		t.Errorf("a silent guest: %+v %v after %v", s, err, time.Since(t0))
	}
}

// adb that never connects ends the wait with an error that says what works, long before the boot timeout. An instance
// without the channel waits as it always did.
func TestWaitBootWithoutADB(t *testing.T) {
	for _, c := range []struct {
		name     string
		adopted  bool
		channel  bool
		state    guestctl.State
		refused  bool
		timeout  time.Duration
		want     string
		wantAsks bool
	}{
		{"launched", false, true, guestctl.State{Booted: true, Framework: true, Known: true}, false, time.Hour, "无法通过 adb 连接", true},
		{"launched, the guest does not answer", false, true, guestctl.State{}, false, time.Hour, "无法通过 adb 连接", true},
		{"adopted", true, true, guestctl.State{Booted: true, Framework: true, Known: true}, false, time.Hour, "无法通过 adb 连接", true},
		{"adopted, shutting down", true, true, guestctl.State{Booted: true, Framework: true, Down: true, Known: true}, false, 1500 * time.Millisecond, "启动超时", true},
		{"adopted, an older guest", true, true, guestctl.State{Booted: true}, false, 1500 * time.Millisecond, "启动超时", true},
		{"no channel", false, false, guestctl.State{Booted: true, Framework: true, Known: true}, false, 1500 * time.Millisecond, "启动超时", false},
		{"adopted, its framework crashed", true, true, guestctl.State{Booted: true, Known: true}, false, 1500 * time.Millisecond, "启动超时", true},
		{"adb refused", false, true, guestctl.State{Booted: true, Framework: true, Known: true}, true, time.Hour, "拒绝管理器连接", true},
		{"adb refused, no channel", false, false, guestctl.State{}, true, time.Hour, "拒绝管理器连接", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, i, socket := channelInstance(t)
			if !c.channel {
				os.Remove(socket)
			}
			q, _ := startSleeper(t)
			newUnauthFakes(t, q)
			withVar(t, &nextADBAfterBootWait, 400*time.Millisecond)
			withVar(t, &waitBootUnauthorized, func(context.Context, *Manager, int) bool { return c.refused })
			asked := 0
			withVar(t, &askGuest, func(context.Context, string) (guestctl.State, error) { asked++; return c.state, nil })
			log := filepath.Join(t.TempDir(), "engine.log")
			report := emuboot.NewPackagedBootReport(log)
			writeTestFile(t, log, "WARNING | Boot completed in 7000 ms\n")
			launched, adopted := &q, (*host.Process)(nil)
			if c.adopted {
				launched, adopted, report = nil, &q, nil
			}
			t0 := time.Now()
			_, err := m.waitBoot(context.Background(), i, c.timeout, launched, adopted, log, &progressor{}, nil, nil, nil, report)
			if errs.CodeOf(err) != errs.Timeout || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
			reason := ""
			if c.channel && c.want != "启动超时" {
				reason = errs.AdbUnavailable
			}
			if got := errs.DetailsOf(err)[errs.Reason]; got != reason {
				t.Errorf("reason %q, want %q", got, reason)
			}
			if time.Since(t0) > 30*time.Second || (asked > 0) != c.wantAsks {
				t.Errorf("took %v, asked %d times", time.Since(t0), asked)
			}
		})
	}
}

// ==================== e33_window_windows_test.go ====================
func e33LayoutDeclaration(t *testing.T, r *root.Root, classic bool) {
	t.Helper()
	files := map[string]any{
		"sdk/emulator/engine-next/emulator.exe": map[string]any{"size": 1},
	}
	if classic {
		files["sdk/emulator/emulator.exe"] = map[string]any{"size": 1}
	}
	m := map[string]any{
		"schema": 1, "window": map[string]string{"file": root.StandaloneWindowExe},
		"version": "1.0.0", "engine_next": map[string]string{"version": "0.50.1", "base_commit": "0123456789abcdef"}, "files": files,
	}
	if classic {
		m["build"] = 99
	}
	manifest, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, r.ManifestPath(), string(manifest))
}

func e33FakeWindow(t *testing.T, dir string, standalone bool) {
	t.Helper()
	for _, name := range (root.WindowLayout{Standalone: standalone}).RequiredFiles() {
		writeTestFile(t, filepath.Join(dir, filepath.FromSlash(name)), "fixture file")
	}
}

func e33RemoveClassicFixture(t *testing.T, r *root.Root) {
	t.Helper()
	p := root.CurrentPlatform()
	for _, rel := range []string{p.Emulator, "source.properties", filepath.Join("qemu", p.QemuDir, p.QEMU), filepath.Join("qemu", p.QemuDir, p.QEMUHeadless)} {
		if err := os.Remove(filepath.Join(r.RuntimeSDK(), "emulator", rel)); err != nil {
			t.Fatal(err)
		}
	}
}

func e33ReportComponents(t *testing.T, items []ComponentStatus, image string, window bool) {
	t.Helper()
	got := map[string]ComponentStatus{}
	for _, c := range items {
		got[c.ID] = c
	}
	if c := got["system-image"]; !c.Installed || c.Name != image {
		t.Errorf("installed system image: %+v", c)
	}
	if c, ok := got["window"]; window && (!ok || !c.Optional || !c.Installed) {
		t.Errorf("optional installed window: %+v", c)
	}
}

func TestE33RootCheckWindowLayouts(t *testing.T) {
	t.Run("classic system image and legacy window", func(t *testing.T) {
		m := imageChoiceManager(t, true, true, true)
		r := m.Root
		legacy := filepath.Join(r.RuntimeSDK(), "emulator")
		e33FakeWindow(t, legacy, false)
		c := runImageCheck(t, m)
		e33ReportComponents(t, c.res.Components, root.NextSystemImageName, false)
		e33ReportComponents(t, ComponentStatuses(r.EngineComponents(root.NextEngineName)), root.NextSystemImageName, true)
		if it := c.byID["emulator"]; it.OK == nil || !*it.OK {
			t.Fatalf("classic engine check: %+v", it)
		}
		if w := windowrec.Exe(r); w != filepath.Join(legacy, root.WindowProgramName) || emuwindow.Problem(r) != nil {
			t.Fatalf("legacy window selection: %q, %v", w, emuwindow.Problem(r))
		}
	})
	t.Run("Next only with standalone window", func(t *testing.T) {
		m := imageChoiceManager(t, false, true, true)
		r := m.Root
		e33RemoveClassicFixture(t, r)
		e33LayoutDeclaration(t, r, false)
		dir := filepath.Join(r.RuntimeSDK(), "emulator", root.StandaloneWindowDir)
		e33FakeWindow(t, dir, true)
		c := runImageCheck(t, m)
		e33ReportComponents(t, c.res.Components, root.NextSystemImageName, true)
		for _, id := range []string{"components", "emulator", "acceleration"} {
			if it := c.byID[id]; it.OK == nil || !*it.OK {
				t.Errorf("Next only check %s: %+v", id, it)
			}
		}
		if si := c.res.SystemImage; si == nil || si.Choice || len(si.Images) != 1 || !si.Images[0].Installed || si.Images[0].Kind != root.NextEngineName {
			t.Errorf("Next only system image: %+v", si)
		}
		if e := c.byKind[root.ClassicEngineName]; e.Ready {
			t.Errorf("classic should still be unavailable: %+v", e)
		}
		for _, k := range []engine.Kind{engine.Next, engine.Classic} {
			// Same required-component preflight used by prepareLaunch (the
			// create setup boot), without host-dependent probes or any boot.
			it := precheck.ComponentsItem(precheck.ComponentsFor(r, k), func(missing []string) string { return m.prechecker().MissingAdviceFor(k, missing) })
			if it.OK == nil || *it.OK != (k == engine.Next) {
				t.Errorf("create setup preflight %s: %+v", k, it)
			}
		}
		l, err := m.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if c.res.Version != "1.0.0" || l.Version != c.res.Version || c.res.BuildID != "" ||
			c.res.NextBuildID != "0.50.1" || l.NextBuildID != c.res.NextBuildID {
			t.Fatalf("pure Next root metadata: check=%+v list=%+v", c.res.RootInfo, l.RootInfo)
		}
		if w := windowrec.Exe(r); w != filepath.Join(dir, root.WindowProgramName) || emuwindow.Problem(r) != nil {
			t.Fatalf("standalone window selection: %q, %v", w, emuwindow.Problem(r))
		}
		env := strings.Join(emuwindow.RuntimeEnv(r, []string{"PATH=C:\\Windows"}), "\n")
		if !strings.Contains(env, "PATH="+dir+";") || !strings.Contains(env, "QT_PLUGIN_PATH="+filepath.Join(dir, "lib64", "qt", "plugins")) {
			t.Fatalf("window environment does not use its runtime: %s", env)
		}
		plugin := "lib64/qt/plugins/platforms/qwindowsAndroidEmu.dll"
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(plugin))); err != nil {
			t.Fatal(err)
		}
		c = runImageCheck(t, m)
		it := c.byID["components"]
		if err := emuwindow.Problem(r); it.OK == nil || !*it.OK || err == nil || !strings.Contains(errs.OutputOf(err), "qwindowsAndroidEmu.dll") {
			t.Fatalf("missing window must not block headless but must be diagnosed: %+v", c.res)
		}
		for _, item := range c.res.Components {
			if item.ID == "window" && item.Installed {
				t.Errorf("incomplete window shown as installed: %+v", item)
			}
		}
	})
	t.Run("leftover classic image cannot satisfy Next only", func(t *testing.T) {
		m := imageChoiceManager(t, true, false, true)
		e33RemoveClassicFixture(t, m.Root)
		e33LayoutDeclaration(t, m.Root, false)
		c := runImageCheck(t, m)
		it := c.byID["components"]
		if it.OK == nil || *it.OK || !strings.Contains(it.Reason, root.NextSystemImageName) || !strings.Contains(it.Advice, "--engine next") {
			t.Errorf("missing Next image: %+v", it)
		}
	})
	t.Run("dual package preserves the Classic-backed version", func(t *testing.T) {
		r := imageChoiceManager(t, true, true, true).Root
		writeTestFile(t, r.ManifestPath(), "{\"version\":\"1.0.0\",\"build\":99}")
		before := r.VersionText()
		version, ok := r.InstalledVersion()
		if before != "1.0.0" || version.Display() != before || !ok {
			t.Fatalf("invalid baseline: %q, %v, %t", before, version, ok)
		}
		e33LayoutDeclaration(t, r, true)
		now, ok := r.InstalledVersion()
		if r.NextOnlyPackage() || r.VersionText() != before || !ok || now != version {
			t.Fatalf("dual package changed version: %q / %v (%t)", r.VersionText(), now, ok)
		}
	})
	t.Run("declared but entirely missing standalone window never borrows legacy", func(t *testing.T) {
		m := imageChoiceManager(t, true, false, true)
		r := m.Root
		legacy := filepath.Join(r.RuntimeSDK(), "emulator")
		e33FakeWindow(t, legacy, false)
		e33LayoutDeclaration(t, r, true)
		want := filepath.Join(legacy, root.StandaloneWindowDir, root.WindowProgramName)
		if got, err := windowrec.Exe(r), emuwindow.Problem(r); got != want || err == nil || !strings.Contains(errs.OutputOf(err), want) {
			t.Fatalf("missing new layout must not fall through: %q, %v", got, err)
		}
		c := runImageCheck(t, m)
		if it := c.byID["emulator"]; it.OK == nil || !*it.OK {
			t.Fatalf("a dual package still checks the classic engine normally: %+v", it)
		}
	})
}

// A reused earlier engine is valid; an incomplete engine or contradictory
// declaration cannot report the package as already installed to the updater.
func TestNextOnlyInstalledVersion(t *testing.T) {
	for _, tc := range []struct {
		name, version, engineVersion, baseCommit string
		badEngine                                string
		want                                     string
	}{
		{"older verified engine", "1.0.0", "0.50.1", "0123456789ABCDEF", "", "1.0.0"},
		{"preview with the engine of its release", "0.50.1-beta.2", "0.50.1", "0123456789abcdef", "", "0.50.1-beta.2"},
		{"preview with a later engine", "0.50.0-beta.2", "0.50.1", "0123456789abcdef", "", ""},
		{"engine called a preview", "0.50.1", "0.50.1-beta.2", "0123456789abcdef", "", ""},
		{"changed launcher", "1.0.0", "0.50.1", "0123456789abcdef", "changed", ""},
		{"declared but missing engine check", "1.0.0", "0.50.1", "0123456789abcdef", "missing", ""},
		{"nonmatching base", "1.0.0", "0.50.1", "fdeeddccbb009988", "", ""},
		{"nonmatching build", "1.0.0", "0.50.2", "0123456789abcdef", "", ""},
		{"engine newer than package", "0.50.0", "0.50.1", "0123456789abcdef", "", ""},
		{"invalid package version", "latest", "0.50.1", "0123456789abcdef", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := imageChoiceManager(t, false, true, true)
			r := m.Root
			e33RemoveClassicFixture(t, r)
			e33LayoutDeclaration(t, r, false)
			var manifest map[string]any
			b, err := os.ReadFile(r.ManifestPath())
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(b, &manifest); err != nil {
				t.Fatal(err)
			}
			manifest["version"] = tc.version
			manifest["engine_next"] = map[string]string{"version": tc.engineVersion, "base_commit": tc.baseCommit}
			b, err = json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, r.ManifestPath(), string(b))
			switch tc.badEngine {
			case "missing":
				if err := os.Remove(filepath.Join(r.EngineEmulatorDir(), root.NextEngineCheck)); err != nil {
					t.Fatal(err)
				}
			case "changed":
				writeTestFile(t, filepath.Join(r.EngineEmulatorDir(), root.NextEngineLauncher), "mismatching fixture launcher")
			}
			if !r.NextOnlyPackage() {
				t.Fatal("the layout / declared package type should not depend on its health")
			}
			if got := r.VersionText(); got != tc.want {
				t.Errorf("VersionText = %q, want %q", got, tc.want)
			}
			if v, ok := r.InstalledVersion(); ok != (tc.want != "") || ok && v.Display() != tc.want {
				t.Errorf("InstalledVersion = %v, %t, want %q", v, ok, tc.want)
			}
		})
	}
}

// ==================== early_windows_test.go ====================
// TestWaitBootEarly: the boot wait hands each poll where adb answers before the boot has completed to early, until
// early says done; a poll where adb does not answer does not call it; the boot completing ends the wait.
func TestWaitBootEarly(t *testing.T) {
	withVar(t, &bootPollInterval, 100*time.Millisecond)
	m, _ := opsTestManager(t)
	q, _ := startSleeper(t)
	bootAdbFakes(t, q, false)
	saved := waitBootProbe
	t.Cleanup(func() { waitBootProbe = saved })
	// polls: adb not up, up (not done), up (done), up, booted
	probes := []struct{ booted, answered bool }{{false, false}, {false, true}, {false, true}, {false, true}, {true, true}}
	n := 0
	waitBootProbe = func(_ *Manager, _ context.Context, _ int, _ time.Duration, _ bool) (bool, bool) {
		p := probes[min(n, len(probes)-1)]
		n++
		return p.booted, p.answered
	}
	var calls []int // the probe number each early call followed
	early := func() bool {
		calls = append(calls, n)
		return len(calls) == 2
	}
	got, err := m.waitBoot(context.Background(), 3, time.Minute, &q, nil, "", &progressor{}, nil, nil, early, nil)
	if err != nil || got.PID != q.PID {
		t.Fatalf("waitBoot: %v %+v", err, got)
	}
	if len(calls) != 2 || calls[0] != 2 || calls[1] != 3 {
		t.Errorf("early after probes %v, want [2 3]", calls)
	}
	if n != 5 {
		t.Errorf("%d probes, want 5", n)
	}

	// booted at once: early never runs
	n, calls = len(probes)-1, nil
	if _, err := m.waitBoot(context.Background(), 3, time.Minute, &q, nil, "", &progressor{}, nil, nil, early, nil); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Errorf("early ran on a booted guest: %v", calls)
	}
}

// ==================== gpuenv_windows_test.go ====================
func TestEmulatorEnvVulkanOverlays(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := New(r, logx.Nop())
	launch := func() []string { return mustEmulatorEnv(t, m, engine.Classic, 0, r.ShaderCacheDir()) }
	disable := []string{
		"DISABLE_VULKAN_OBS_CAPTURE", "DISABLE_RTSS_LAYER", "HEYBOX_OVERLAY_VK_DISABLE",
		"DISABLE_VK_LAYER_TENCENT_wegame_cross_overlay_1",
		"EOS_OVERLAY_DISABLE_VULKAN_WIN64", "DISABLE_VK_LAYER_VALVE_steam_overlay_1",
	}
	custom := []string{"ANDROID_EMU_RENDERDOC", "VK_INSTANCE_LAYERS", "VK_LOADER_LAYERS_ENABLE",
		"VK_LOADER_LAYERS_ALLOW", "VK_LOADER_LAYERS_DISABLE"}
	for _, key := range slices.Concat(disable, custom, []string{"MODAVD_DISABLE_VULKAN_OVERLAYS",
		"EOS_OVERLAY_ENABLE_VULKAN_WIN64", "ENABLE_VK_LAYER_VALVE_steam_overlay_1"}) {
		t.Setenv(key, "") // restore the original value at cleanup, even if it was empty
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}

	env := launch()
	for _, key := range disable {
		if got, ok := lastEnv(env, key); !ok || got != "1" {
			t.Errorf("emulator missing %s=1", key)
		}
		if _, ok := lastEnv(m.ADB.Env(), key); ok {
			t.Errorf("%s leaked to adb", key)
		}
		if _, ok := os.LookupEnv(key); ok {
			t.Errorf("%s leaked to manager", key)
		}
	}
	// Next uses the same narrowly scoped default, before its extra environment is added.
	next := mustEmulatorEnv(t, m, engine.Next, 0, r.ShaderCacheDir())
	if got, ok := lastEnv(next, "DISABLE_RTSS_LAYER"); !ok || got != "1" {
		t.Errorf("Next emulator missing DISABLE_RTSS_LAYER=1: %q (%v)", got, ok)
	}
	if _, ok := lastEnv(env, "VK_LOADER_LAYERS_DISABLE"); ok {
		t.Error("GPU selection must still see driver layers")
	}

	for _, key := range append(custom, "MODAVD_DISABLE_VULKAN_OVERLAYS") {
		t.Run(key, func(t *testing.T) {
			value := "VK_LAYER_KHRONOS_validation"
			if key == "MODAVD_DISABLE_VULKAN_OVERLAYS" {
				value = "0"
			}
			t.Setenv(strings.ToLower(key), value)
			env := launch()
			if got, ok := lastEnv(env, key); !ok || got != value {
				t.Errorf("%s was overridden", key)
			}
			for _, k := range disable {
				if _, ok := lastEnv(env, k); ok {
					t.Errorf("%s set despite %s", k, key)
				}
			}
		})
	}

	t.Setenv("disable_vulkan_obs_capture", "custom")
	t.Setenv("disable_rtss_layer", "0")
	t.Setenv("heybox_overlay_vk_disable", "")
	t.Setenv("EOS_OVERLAY_ENABLE_VULKAN_WIN64", "1")
	t.Setenv("ENABLE_VK_LAYER_VALVE_steam_overlay_1", "1")
	env = launch()
	for key, want := range map[string]string{
		"DISABLE_VULKAN_OBS_CAPTURE": "custom", "DISABLE_RTSS_LAYER": "0", "HEYBOX_OVERLAY_VK_DISABLE": "",
		"DISABLE_VK_LAYER_TENCENT_wegame_cross_overlay_1": "1",
	} {
		if got, ok := lastEnv(env, key); !ok || got != want {
			t.Errorf("%s = %q (%v), want %q", key, got, ok, want)
		}
	}
	for _, key := range []string{"EOS_OVERLAY_DISABLE_VULKAN_WIN64", "DISABLE_VK_LAYER_VALVE_steam_overlay_1"} {
		if _, ok := lastEnv(env, key); ok {
			t.Errorf("%s overrides an explicit enable", key)
		}
	}
}

// ==================== hostwatch_stop_windows_test.go ====================
func TestHostWatchManagedStopMatchesProcess(t *testing.T) {
	m, _ := opsTestManager(t)
	w := bootWatch{m: m, i: 3, q: host.Process{PID: 999999, Created: 123}}
	if err := os.MkdirAll(m.Root.AvdHome(), 0755); err != nil {
		t.Fatal(err)
	}
	if !w.unexpectedQemuExit() {
		t.Fatal("unrequested exit suppressed")
	}
	m.recordStoppedQemu(3, w.q)
	if w.unexpectedQemuExit() {
		t.Fatal("completed stop labelled as unexpected")
	}
	w.q.Created++
	if !w.unexpectedQemuExit() {
		t.Fatal("stale stop marker suppressed exit")
	}
}

func TestDeleteClearsLastStop(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	m.recordStoppedQemu(3, host.Process{PID: 100, Created: 200})
	path := m.stoppedQemuPath(3)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Delete(context.Background(), 3); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stop marker after delete: %v", err)
	}
}

// ==================== launch_next_orientation_windows_test.go ====================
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
	angle := (guesttune.BootUserRotation(inst, want) + 2) % 4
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
			want: "未能确认窗口程序属于这套 ModAVD",
		},
		{
			name: "another instance",
			edit: func(m *Manager, i int, _ *host.Process, _ *host.Process, _ *windowRecord, f *windowFakes) {
				f.cmdline = func(host.Process) ([]string, error) {
					return emuwindow.Args(root.AvdName(i+1), m.Root.Ports().Console(i), 20391), nil
				}
			},
			want: "不是为实例",
		},
		{
			name: "another console",
			edit: func(m *Manager, i int, _ *host.Process, _ *host.Process, _ *windowRecord, f *windowFakes) {
				f.cmdline = func(host.Process) ([]string, error) {
					return emuwindow.Args(root.AvdName(i), m.Root.Ports().Console(i)+1, 20391), nil
				}
			},
			want: "不是为实例",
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
			want: "不是由当前实例窗口发出的",
		},
		{
			name: "record creation time is not the process's",
			edit: func(_ *Manager, _ int, _ *host.Process, _ *host.Process, rec *windowRecord, _ *windowFakes) {
				rec.Created++
			},
			want: "与启动记录不符",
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
			want: "当前启动程序不符",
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

// ==================== launch_next_test.go ====================
func TestNextBalloonLaunchArgs(t *testing.T) {
	for _, c := range []struct {
		name                     string
		patched, play, ksu, want bool
		value                    string
	}{
		{"old QEMU auto", false, true, true, false, "auto"},
		{"old QEMU on", false, true, true, false, "on"},
		{"old QEMU off", false, true, true, false, "off"},
		{"patched auto", true, true, true, true, "auto"},
		{"patched on", true, true, true, true, "on"},
		{"patched off", true, true, true, false, "off"},
		{"KernelSU off", true, true, false, false, "on"},
		{"not Play", true, false, true, false, "on"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := New(managerTestRoot(t), nil)
			spec, _ := engine.For(engine.Next)
			writeNextEngine(t, m.Root, spec)
			if c.patched {
				markNextBalloonSupported(t, m)
			}
			dir := t.TempDir()
			writeTestFile(t, instsettings.Path(dir), "[guest]\nnext_balloon = \""+c.value+"\"\n")
			settings, warnings := instsettings.Load(dir, func(string) string { return "" })
			if len(warnings) != 0 {
				t.Fatal(warnings)
			}
			o := hostlaunch.ArgsOptions{GPUMode: "host", NextPlay: c.play}
			if c.ksu {
				o.NextRamdisk = "rd.img"
			}
			o.NextBalloon = m.nextBalloonEnabled(settings, o.NextRamdisk)
			got, err := hostlaunch.NextArgs("mas_3", 20030, 6144, o, "-global", "unrelated")
			if err != nil {
				t.Fatal(err)
			}
			got = hostlaunch.InsertLauncherArgs(got, "-timezone", "Asia/Shanghai")
			tail := []string{"-timezone", "Asia/Shanghai"}
			if c.want {
				tail = append(tail, "-qemu", "-device virtio-balloon-pci,free-page-reporting=on,ioeventfd=off")
			}
			if len(got) < len(tail) || !slices.Equal(got[len(got)-len(tail):], tail) || !slices.Contains(got, "-QuickbootFileBacked") {
				t.Fatalf("unexpected launcher arguments: %q", got)
			}
			for _, a := range []string{"-qemu", "-device", "virtio-balloon-pci,free-page-reporting=on", "-device " + "virtio-balloon-pci,free-page-reporting=on" + ",ioeventfd=off", "-global", "unrelated"} {
				if slices.Contains(got[:len(got)-len(tail)], a) {
					t.Fatalf("unexpected %q before tail: %q", a, got)
				}
			}
		})
	}
}

func TestNextMinitouchLaunchArgs(t *testing.T) {
	for _, c := range []struct {
		name                            string
		modules, play, ksu, hasRd, want bool
		value                           string
	}{
		{"auto", true, true, true, true, true, "auto"},
		{"on", true, true, true, true, true, "on"},
		{"off", true, true, true, true, false, "off"},
		{"KernelSU off", true, true, false, false, false, "on"},
		{"stock profile ramdisk", false, true, true, true, false, "on"},
		{"not Play", false, false, true, true, false, "on"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := New(managerTestRoot(t), nil)
			dir := t.TempDir()
			ksuVal := "on"
			if !c.ksu {
				ksuVal = "off"
			}
			writeTestFile(t, instsettings.Path(dir), "[guest]\nnext_kernelsu = \""+ksuVal+"\"\nnext_minitouch = \""+c.value+"\"\n")
			settings, warnings := instsettings.Load(dir, func(string) string { return "" })
			if len(warnings) != 0 {
				t.Fatal(warnings)
			}
			o := hostlaunch.ArgsOptions{GPUMode: "host", NextPlay: c.play}
			if c.hasRd {
				o.NextRamdisk = "rd.img"
			}
			o.NextMinitouch = m.nextMinitouchEnabled(c.modules, settings, o.NextRamdisk)
			got, err := hostlaunch.NextArgs("mas_3", 20030, 6144, o)
			if err != nil {
				t.Fatal(err)
			}
			appendIdx := slices.Index(got, "-append")
			var appendVal string
			if appendIdx >= 0 && appendIdx+1 < len(got) {
				appendVal = got[appendIdx+1]
			}
			has := strings.Contains(" "+appendVal+" ", " "+contract.NextMinitouchBootArg+" ")
			if has != c.want {
				t.Fatalf("has %q = %t, want %t (args=%q)", contract.NextMinitouchBootArg, has, c.want, got)
			}
		})
	}
}

// TestNextLaunchArgsRules: the individual rules behind the golden lists.
func TestNextEmulatorEnv(t *testing.T) {
	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Root: r, Log: logx.Nop(), ADB: adb.New(r, logx.Nop())}
	userLocal := testutil.TempDir(t)
	userTemp := testutil.TempDir(t)
	t.Setenv("LOCALAPPDATA", userLocal)
	t.Setenv("TEMP", userTemp)
	t.Setenv("TMP", userTemp)
	if err := os.Unsetenv("ANDROID_TMP"); err != nil {
		t.Fatal(err)
	}
	cache := r.ShaderCacheDir()
	spec, _ := engine.For(engine.Next)
	local := filepath.Join(dir, spec.LocalAppDataRel)
	tmp := filepath.Join(dir, spec.AndroidTmpRel)

	classic := mustEmulatorEnv(t, m, engine.Classic, 3, cache)
	if got, _ := lastEnv(classic, "LOCALAPPDATA"); got != userLocal {
		t.Errorf("classic LOCALAPPDATA = %q, want the user's %q", got, userLocal)
	}
	if _, ok := lastEnv(classic, "ANDROID_TMP"); ok {
		t.Error("classic got an ANDROID_TMP")
	}
	if _, ok := lastEnv(classic, "ANDROID_EMU_ENABLE_CRASH_REPORTING"); ok {
		t.Error("classic got the new engine's crash reporting switch")
	}
	if got, _ := lastEnv(classic, "TEMP"); got != userTemp {
		t.Errorf("classic TEMP = %q, want %q", got, userTemp)
	}
	for _, p := range []string{local, tmp} {
		if fileOrDirExists(p) {
			t.Errorf("a classic env made %s", p)
		}
	}

	next := mustEmulatorEnv(t, m, engine.Next, 3, cache)
	for key, want := range map[string]string{"LOCALAPPDATA": local, "ANDROID_TMP": tmp, "TEMP": userTemp, "TMP": userTemp,
		"ANDROID_EMU_ENABLE_CRASH_REPORTING": "1", "ANDROID_EMU_CRASH_REPORTING_DATABASE": "", "AEMU_UPLOAD_CONSENT": "never"} {
		if got, ok := lastEnv(next, key); !ok || got != want {
			t.Errorf("next %s = %q (%v), want %q", key, got, ok, want)
		}
	}
	for _, p := range []string{local, tmp} {
		fi, err := os.Stat(p)
		if err != nil || !fi.IsDir() {
			t.Errorf("next env directory %s: %v", p, err)
		}
	}
	// the same root's instances share the pair.
	again := mustEmulatorEnv(t, m, engine.Next, 4, cache)
	for key, want := range map[string]string{"LOCALAPPDATA": local, "ANDROID_TMP": tmp} {
		if got, _ := lastEnv(again, key); got != want {
			t.Errorf("instance 4 %s = %q, want %q", key, got, want)
		}
	}
}

func TestNextPlayLaunchArgs(t *testing.T) {
	inst := &avd.Instance{Engine: engine.Next, Name: "mas_3", Config: avd.NewIni(), Dir: t.TempDir()}
	o := hostlaunch.ArgsOptions{GPUMode: "host", Sound: true}
	baseline, err := hostlaunch.NextArgs(inst.Name, 20030, 6144, o)
	if err != nil {
		t.Fatal(err)
	}
	inst.Config.Set("tag.id", "google_apis")
	inst.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64/")
	for _, path := range []string{"", `C:\test folder\rd.img`} {
		o.NextRamdisk = path
		got, err := launchArgsFor(engine.Next, inst, 20030, 6144, o)
		want := slices.Clone(baseline)
		if want[10] != "-append" {
			t.Fatalf("baseline: %q", want)
		}
		want[11] = "sysctl.vm.dirty_expire_centisecs=200 sysctl.vm.dirty_writeback_centisecs=100 " + want[11]
		if path != "" {
			want = slices.Insert(want, 12, "-ramdisk", path)
		}
		if err != nil || !inst.NextPlay() || !slices.Equal(got, want) {
			t.Fatalf("Play: %q, want %q, %v", got, want, err)
		}
	}
	inst.Engine = engine.Classic
	if inst.NextPlay() {
		t.Fatal("classic took Play path")
	}
}

// ==================== launch_test.go ====================
// Reference lists printed by AUTO-MAS build_launch_args("mas_3", 20030, memory_mb=4096, headless=...), plus the three
// netsim switches before -qemu (ModAVDManager #32).
var (
	masArgsHeadless = []string{"-avd", "mas_3", "-no-snapshot", "-gpu", "host", "-ports", "20030,20031", "-grpc", "20032",
		"-grpc-use-token", "-audio", "none", "-memory", "4096", "-no-window", "-no-boot-anim",
		"-feature", "-QuickbootFileBacked", "-feature", "-VirtioSndCard", "-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream", "-feature", "-BluetoothEmulation", "-feature", "-Uwb",
		"-qemu", "-global", "virtio-blk-device.write-cache=off", "-global", "virtio-blk-device.config-wce=off",
		"-device", "virtio-balloon-pci,free-page-reporting=on", "-append", "tsc=nowatchdog"}
	masArgsWindow = []string{"-avd", "mas_3", "-no-snapshot", "-gpu", "host", "-ports", "20030,20031", "-grpc", "20032",
		"-grpc-use-token", "-audio", "none", "-memory", "4096", "-no-boot-anim",
		"-feature", "-QuickbootFileBacked", "-feature", "-VirtioSndCard", "-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream", "-feature", "-BluetoothEmulation", "-feature", "-Uwb",
		"-qemu", "-global", "virtio-blk-device.write-cache=off", "-global", "virtio-blk-device.config-wce=off",
		"-device", "virtio-balloon-pci,free-page-reporting=on", "-append", "tsc=nowatchdog"}
)

func TestBuildLaunchArgs(t *testing.T) {
	if got := hostlaunch.SDKArgs("mas_3", 20030, 4096, hostlaunch.ArgsOptions{Headless: true}); !reflect.DeepEqual(got, masArgsHeadless) {
		t.Errorf("headless:\n got %q\nwant %q", got, masArgsHeadless)
	}
	if got := hostlaunch.SDKArgs("mas_3", 20030, 4096, hostlaunch.ArgsOptions{}); !reflect.DeepEqual(got, masArgsWindow) {
		t.Errorf("window:\n got %q\nwant %q", got, masArgsWindow)
	}
	// another instance: only the name, ports and memory move
	got := hostlaunch.SDKArgs("mas_0", 20000, 6144, hostlaunch.ArgsOptions{Headless: true})
	if got[1] != "mas_0" || got[6] != "20000,20001" || got[8] != "20002" || got[13] != "6144" {
		t.Errorf("mas_0: %q", got)
	}
}

// without drops every item of the pairs from args, each pair once.
func without(args []string, pairs ...[2]string) []string {
	out := append([]string(nil), args...)
	for _, p := range pairs {
		for k := 0; k+1 < len(out); k++ {
			if out[k] == p[0] && out[k+1] == p[1] {
				out = append(out[:k], out[k+2:]...)
				break
			}
		}
	}
	return out
}

// TestBuildLaunchArgsSound: the sound switch (ModAVD/ModAVD#226) takes out exactly -audio none and
// -feature -VirtioSndCard, windowed and headless; everything else stays as it is.
func TestBuildLaunchArgsSound(t *testing.T) {
	soundless := [][2]string{{"-audio", "none"}, {"-feature", "-VirtioSndCard"}}
	for _, c := range []struct {
		name string
		o    hostlaunch.ArgsOptions
		base []string
	}{
		{"headless", hostlaunch.ArgsOptions{Headless: true, Sound: true}, masArgsHeadless},
		{"window", hostlaunch.ArgsOptions{Sound: true}, masArgsWindow},
	} {
		got := hostlaunch.SDKArgs("mas_3", 20030, 4096, c.o)
		if want := without(c.base, soundless...); !reflect.DeepEqual(got, want) {
			t.Errorf("%s with sound:\n got %q\nwant %q", c.name, got, want)
		}
		for _, a := range got {
			if a == "none" || a == "-VirtioSndCard" {
				t.Errorf("%s with sound still has %q: %q", c.name, a, got)
			}
		}
	}
}

// TestBuildLaunchArgsSavePath: -save-path <dir> right after -memory (ModAVD/ModAVD#231); nothing when "".
func TestBuildLaunchArgsSavePath(t *testing.T) {
	dir := `X:\Pictures\ModAVD`
	got := hostlaunch.SDKArgs("mas_3", 20030, 4096, hostlaunch.ArgsOptions{Headless: true, SavePath: dir})
	want := append(append(append([]string(nil), masArgsHeadless[:14]...), "-save-path", dir), masArgsHeadless[14:]...)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("save path:\n got %q\nwant %q", got, want)
	}
	got = hostlaunch.SDKArgs("mas_3", 20030, 4096, hostlaunch.ArgsOptions{Sound: true, SavePath: dir})
	if k := slices.Index(got, "-save-path"); k < 0 || got[k+1] != dir {
		t.Errorf("save path with sound: %q", got)
	}
}

// lastEnv is the value the child sees for key: the last entry of that name, compared case-insensitively (what
// win.StartOrphan / StartDetached hand to the child).
func lastEnv(env []string, key string) (string, bool) {
	for k := len(env) - 1; k >= 0; k-- {
		name, value, _ := strings.Cut(env[k], "=")
		if strings.EqualFold(name, key) {
			return value, true
		}
	}
	return "", false
}

// mustEmulatorEnv is emulatorEnv for a test that expects no error.
func mustEmulatorEnv(t *testing.T, m *Manager, k engine.Kind, i int, shaderCache string, extra ...string) []string {
	t.Helper()
	env, err := m.emulatorEnv(k, i, shaderCache, extra...)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// TestOtherRootInstanceFreshRoot runs the real listener / process scan for a root nothing on this machine belongs to:
// whatever it reports has to be a qemu on that instance's ports by name and ports (production instances, if any, are
// exactly that), and it never fails.
func TestOtherRootInstanceFreshRoot(t *testing.T) {
	// Looks at the emulators running on this machine (their lock / runtime files, a real adb server): opt in.
	if os.Getenv("MODAVD_TEST_LIVE") == "" {
		t.Skip("set MODAVD_TEST_LIVE=1 to run tests that look at live emulators or start a real adb server")
	}
	m := markerTestManager(t)
	plan := m.Root.Ports()
	for _, i := range []int{0, 1, 2, 3, 4, 6, 7, 8, 9} {
		p, where, found := m.otherRootInstance(plan, i)
		if !found {
			continue
		}
		cmdline, err := p.CommandLine()
		if !emuboot.IsQemu(p.Name) || where == "" || (err == nil && !emuboot.CommandNamesInstance(cmdline, root.AvdName(i), plan.Console(i))) {
			t.Errorf("instance %d: reported %+v (%s)", i, p, where)
		}
		t.Logf("instance %d: another root's qemu pid %d at %s", i, p.PID, where)
	}
}

func TestJoinInts(t *testing.T) {
	if got := joinInts([]int{20030, 20032}, ", "); got != "20030, 20032" {
		t.Errorf("joinInts = %q", got)
	}
}

func TestKeymapWindowEnv(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Root: r, ADB: adb.New(r, logx.Nop())}
	t.Setenv("modavd_keymap_document", "unrelated")
	t.Setenv("modavd_keymap_managed_context", "unrelated")
	if got := hostlaunch.KeymapEnv(r, 3, false); len(got) != 0 {
		t.Fatalf("headless launch has keymap environment: %v", got)
	}
	if env := mustEmulatorEnv(t, m, engine.Classic, 3, r.ShaderCacheDir()); slices.ContainsFunc(env, func(kv string) bool {
		return strings.HasPrefix(strings.ToUpper(kv), "MODAVD_KEYMAP_")
	}) {
		t.Fatalf("emulator inherited a stale keymap")
	}
	window := hostlaunch.KeymapEnv(r, 3, true)
	if !root.CurrentPlatform().Windows() {
		if len(window) != 0 {
			t.Fatalf("non-Windows launch has keymap environment: %v", window)
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(r.Dir, "tools", "modavd.exe"), "old root-local CLI")
	env := mustEmulatorEnv(t, m, engine.Classic, 3, r.ShaderCacheDir(), window...)
	for key, want := range map[string]string{
		"MODAVD_KEYMAP_DOCUMENT":          keymap.Path(r, 3),
		"MODAVD_KEYMAP_MANAGER_PROTOCOL":  "1",
		"MODAVD_KEYMAP_CAPABILITY_REPORT": keymap.Path(r, 3) + ".capabilities.json",
		"MODAVD_KEYMAP_CLI":               exe,
		"MODAVD_KEYMAP_INSTANCE":          "3",
		"MODAVD_KEYMAP_ROOT":              r.Dir,
	} {
		if got, ok := lastEnv(env, key); !ok || got != want {
			t.Errorf("%s = %q (%v), want %q", key, got, ok, want)
		}
	}
	raw, _ := lastEnv(env, "MODAVD_KEYMAP_MANAGED_CONTEXT")
	var owner map[string]any
	if err := json.Unmarshal([]byte(raw), &owner); err != nil || owner["root"] != r.Dir ||
		owner["instance"] != float64(3) || owner["document"] != keymap.Path(r, 3) {
		t.Errorf("invalid managed keymap context %q: %v", raw, err)
	}
}

const selectedGuestKeyDocument = `{"schemaVersion":1,"revision":1,"activeProfileId":"guest","enabled":true,"profiles":[{
        "id":"guest","name":"Guest","viewport":{"width":640,"height":480},"bindings":[{
            "id":"esc","trigger":{"type":"button","device":"keyboard","code":"KeyR"},
            "action":{"type":"guestKey","key":"ESCAPE","mode":"hold"}}]}]}`

func TestStartWindowChecksSelectedKeymapBeforeSpawning(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, keymap.Path(r, 3), selectedGuestKeyDocument)
	plan := &launchPlan{logPath: filepath.Join(r.LogsDir(), "launch.log"), args: masArgsWindow}
	m := New(r, nil)
	if _, err := m.startEmulator(t.Context(), 3, plan, nil, win.StartOrphan); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("window launch: %v", err)
	}
	// This root has no emulator.exe. Reaching the ordinary launch error
	// confirms that a headless boot did not try to load the keymap.
	plan.args = masArgsHeadless
	if _, err := m.startEmulator(t.Context(), 3, plan, nil, win.StartOrphan); errs.CodeOf(err) != errs.LaunchFailed {
		t.Fatalf("headless launch: %v", err)
	}
}

func TestWindowLaunchOmitsDisabledIncompatibleKeymap(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MODAVD_KEYMAP_DOCUMENT", keymap.Path(r, 3))
	plan := &launchPlan{logPath: filepath.Join(r.LogsDir(), "launch.log"), args: masArgsWindow, env: []string{"TEST_SETTING=1"}}
	m := New(r, nil)
	disabled := strings.Replace(selectedGuestKeyDocument, `"enabled":true`, `"enabled":false`, 1)
	for _, tc := range []struct {
		doc    string
		attach bool
	}{
		{disabled, false},
		{strings.Replace(disabled, `"activeProfileId":"guest"`, `"activeProfileId":""`, 1), true},
	} {
		writeTestFile(t, keymap.Path(r, 3), tc.doc)
		spawn := func(_ string, _ []string, opts win.StartOptions) (win.Process, error) {
			if value, _ := lastEnv(opts.Env, "TEST_SETTING"); value != "1" {
				t.Fatal("lost launch settings")
			}
			path, present := lastEnv(opts.Env, "MODAVD_KEYMAP_DOCUMENT")
			if present != tc.attach || present && path != keymap.Path(r, 3) {
				t.Fatalf("document=%q present=%t want attached=%t", path, present, tc.attach)
			}
			return win.Process{PID: 42}, nil
		}
		if p, err := m.startEmulator(t.Context(), 3, plan, nil, spawn); err != nil || p.PID != 42 {
			t.Fatalf("launch: %+v %v", p, err)
		}
	}
}

func TestWindowLaunchCanceledWhileWaitingForConfigLock(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	lock, err := r.LockInstanceConfig(3)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	m := New(r, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	spawned := false
	spawn := func(string, []string, win.StartOptions) (win.Process, error) {
		spawned = true
		return win.Process{}, nil
	}
	logDir := filepath.Join(r.LogsDir(), "waiting")
	plan := &launchPlan{logPath: filepath.Join(logDir, "launch.log"), args: masArgsWindow}
	done := make(chan error, 1)
	go func() {
		_, err := m.startEmulator(ctx, 3, plan, nil, spawn)
		done <- err
	}()
	// The log directory is created just before attempting the config lock.
	eventually(t, "launcher waiting for config", 2*time.Second, func() bool {
		_, err := os.Stat(logDir)
		return err == nil
	})
	cancel()
	lock.Unlock()
	if err := <-done; errs.CodeOf(err) != errs.Canceled || spawned {
		t.Fatalf("canceled launch: spawned=%t err=%v", spawned, err)
	}
	if _, err := m.startEmulator(t.Context(), 3, plan, func() bool { return true }, spawn); err != errBootStopped || spawned {
		t.Fatalf("stop before spawn: spawned=%t err=%v", spawned, err)
	}
	late, cancelLate := context.WithCancel(t.Context())
	defer cancelLate()
	if _, err := m.startEmulator(late, 3, plan, func() bool { cancelLate(); return false }, spawn); errs.CodeOf(err) != errs.Canceled || spawned {
		t.Fatalf("cancel before spawn: spawned=%t err=%v", spawned, err)
	}
	if _, err := m.startEmulator(t.Context(), 3, plan, nil, spawn); err != nil || !spawned {
		t.Fatalf("next launch could not take the lock: spawned=%t err=%v", spawned, err)
	}
}

func TestWindowLauncherSerializesKeymapSave(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, avd.IniPath(r, 3), "avd.ini.encoding=UTF-8")
	writeTestFile(t, avd.ConfigPath(r, 3), "avd.ini.encoding=UTF-8")
	oldSDK, oldExe := r.RuntimeSDK(), r.EmulatorExe()
	copyTestExe(t, oldExe)
	t.Setenv(fakeAdbEnv, "qemu")
	t.Setenv(fakeAdbPortEnv, "")
	draft, err := keymap.DecodeDraft(strings.NewReader(selectedGuestKeyDocument))
	if err != nil {
		t.Fatal(err)
	}
	draft.Revision = 0
	save := make(chan error, 1)
	spawn := func(exe string, args []string, options win.StartOptions) (win.Process, error) {
		lock, free, err := win.TryLock(r.ConfigLockPath(3))
		if err != nil {
			t.Fatal(err)
		}
		if free {
			lock.Unlock()
			t.Fatal("keymap writer could enter between preflight and launch")
		}
		writeTestFile(t, r.MetadataPath(), `{"sdkRoot":"replacement-sdk"}`)
		if sdk, _ := lastEnv(options.Env, "ANDROID_SDK_ROOT"); sdk != oldSDK || exe != oldExe {
			t.Fatalf("launch target changed: %s, %s", exe, sdk)
		}
		started := make(chan struct{})
		go func() {
			close(started)
			_, err := keymap.Save(context.Background(), r, 3, 0, draft)
			save <- err
		}()
		<-started
		return win.StartOrphan(exe, args, options)
	}
	m := New(r, nil)
	p, err := m.startEmulator(t.Context(), 3, &launchPlan{logPath: filepath.Join(r.LogsDir(), "launch.log"), args: masArgsWindow}, nil, spawn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Kill(); p.Wait(5 * time.Second) })
	if err := <-save; errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("selection during launch: %v", err)
	}
	c, err := keymap.CapabilitiesFor(r, 3)
	if err != nil || c.Source != "unknown" {
		t.Fatalf("launcher before QEMU window: %+v, %v", c, err)
	}
	d, err := keymap.Load(r, 3)
	if err != nil || d.Revision != 0 || d.ActiveProfileID != "" {
		t.Fatalf("keymap changed: %+v, %v", d, err)
	}
}

// ==================== window_next_test.go ====================
// windowFakes replaces the process / window side of the window program for one test.
type windowFakes struct {
	find      func(uint32) (host.Process, bool)
	image     func(host.Process) (string, error)
	cmdline   func(host.Process) ([]string, error)
	waited    func(host.Process, time.Duration) bool
	kill      func(host.Process) error
	exited    func(host.Process, time.Duration) bool
	exitCode  func(host.Process) (uint32, bool)
	alive     func(host.Process) bool
	spawn     func(string, []string, host.StartOptions) (host.Process, error)
	shown     func(uint32) (bool, int, error)
	setWindow func(uint32, bool) (int, error)
}

func (f *windowFakes) install(t *testing.T) {
	t.Helper()
	saved := []any{windowProgramFind, windowProgramImagePath, windowProgramCommandLine, windowProgramWaited,
		windowProgramKill, windowProgramExited, windowProgramExitCode, windowProgramAlive, windowProgramSpawn,
		windowProgramWindowsShown, setWindowProgramWindowsVisible}
	t.Cleanup(func() {
		windowProgramFind, windowProgramImagePath, windowProgramCommandLine, windowProgramWaited =
			saved[0].(func(uint32) (host.Process, bool)), saved[1].(func(host.Process) (string, error)),
			saved[2].(func(host.Process) ([]string, error)), saved[3].(func(host.Process, time.Duration) bool)
		windowProgramKill, windowProgramExited, windowProgramExitCode, windowProgramAlive =
			saved[4].(func(host.Process) error), saved[5].(func(host.Process, time.Duration) bool),
			saved[6].(func(host.Process) (uint32, bool)), saved[7].(func(host.Process) bool)
		windowProgramSpawn = saved[8].(func(string, []string, host.StartOptions) (host.Process, error))
		windowProgramWindowsShown = saved[9].(func(uint32) (bool, int, error))
		setWindowProgramWindowsVisible = saved[10].(func(uint32, bool) (int, error))
	})
	if f.find != nil {
		windowProgramFind = f.find
	}
	if f.image != nil {
		windowProgramImagePath = f.image
	}
	if f.cmdline != nil {
		windowProgramCommandLine = f.cmdline
	}
	if f.waited != nil {
		windowProgramWaited = f.waited
	}
	if f.kill != nil {
		windowProgramKill = f.kill
	}
	if f.exited != nil {
		windowProgramExited = f.exited
	}
	if f.exitCode != nil {
		windowProgramExitCode = f.exitCode
	}
	if f.alive != nil {
		windowProgramAlive = f.alive
	}
	if f.spawn != nil {
		windowProgramSpawn = f.spawn
	}
	if f.shown != nil {
		windowProgramWindowsShown = f.shown
	}
	if f.setWindow != nil {
		setWindowProgramWindowsVisible = f.setWindow
	}
}

// windowProgramFor is a fake window program process of instance i, started at.
func windowProgramFor(i int, started time.Time) host.Process {
	p := fakeProcessAt(4242, started)
	p.Name = windowProgramName
	return p
}

// validWindowRecord writes the record of p, belonging to the boot of engine process q, and makes
// the fakes answer for a real window program of instance i on console.
func validWindowRecord(t *testing.T, m *Manager, i int, p host.Process, console int, q host.Process) {
	t.Helper()
	if err := m.writeWindowRecord(i, windowRecord{PID: p.PID, Created: p.Created, Engine: string(engine.Next),
		QemuPID: q.PID, QemuCreated: q.Created}); err != nil {
		t.Fatal(err)
	}
	exe := emuwindow.Exe(m.Root)
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := emuwindow.Args(root.AvdName(i), console, 20391)
	f := &windowFakes{
		find:    func(pid uint32) (host.Process, bool) { return p, pid == p.PID },
		image:   func(host.Process) (string, error) { return exe, nil },
		cmdline: func(host.Process) ([]string, error) { return args, nil },
	}
	f.install(t)
}

// TestWindowProgramVerification: a record counts only when the process behind it is still our
// window program of this instance: PID and creation time, path, @mas_<i>, -fishtank <console>, and
// a start not before the engine's.
func TestWindowProgramVerification(t *testing.T) {
	base := time.Now().Add(-time.Minute)
	engineProc := fakeProcessAt(900, base)
	for _, tc := range []struct {
		name  string
		edit  func(m *Manager, i int, p host.Process, rec *windowRecord, f *windowFakes)
		found bool
	}{
		{name: "valid", found: true},
		{name: "record of another engine", edit: func(_ *Manager, _ int, _ host.Process, rec *windowRecord, _ *windowFakes) {
			rec.Engine = string(engine.Classic)
		}},
		{name: "no creation time", edit: func(_ *Manager, _ int, _ host.Process, rec *windowRecord, _ *windowFakes) {
			rec.Created = 0
		}},
		{name: "PID reused", edit: func(_ *Manager, _ int, _ host.Process, rec *windowRecord, _ *windowFakes) {
			rec.Created++
		}},
		{name: "process gone", edit: func(_ *Manager, _ int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.find = func(uint32) (host.Process, bool) { return host.Process{}, false }
		}},
		{name: "another executable", edit: func(m *Manager, _ int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.image = func(host.Process) (string, error) {
				return filepath.Join(m.Root.RuntimeSDK(), "emulator", "other.exe"), nil
			}
		}},
		{name: "unreadable executable path", edit: func(_ *Manager, _ int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.image = func(host.Process) (string, error) { return "", os.ErrPermission }
		}},
		{name: "another avd", edit: func(_ *Manager, i int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.cmdline = func(host.Process) ([]string, error) {
				return emuwindow.Args(root.AvdName(i+1), 21060, 20391), nil
			}
		}},
		{name: "another console", edit: func(_ *Manager, i int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.cmdline = func(host.Process) ([]string, error) {
				return emuwindow.Args(root.AvdName(i), 21099, 20391), nil
			}
		}},
		{name: "unreadable command line", edit: func(_ *Manager, _ int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.cmdline = func(host.Process) ([]string, error) { return nil, os.ErrPermission }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := nextInstance(t, m)
			console := m.Root.Ports().Console(i)
			p := windowProgramFor(i, base.Add(time.Second))
			validWindowRecord(t, m, i, p, console, engineProc)
			rec, _ := m.readWindowRecord(i)
			f := &windowFakes{
				find:    func(uint32) (host.Process, bool) { return p, true },
				image:   func(host.Process) (string, error) { return emuwindow.Exe(m.Root), nil },
				cmdline: func(host.Process) ([]string, error) { return emuwindow.Args(root.AvdName(i), console, 20391), nil },
			}
			if tc.edit != nil {
				tc.edit(m, i, p, &rec, f)
				if err := m.writeWindowRecord(i, rec); err != nil {
					t.Fatal(err)
				}
			}
			f.install(t)
			q := engineProc
			if _, ok := m.windowProgramOf(i, &q); ok != tc.found {
				t.Fatalf("windowProgramOf = %v, want %v", ok, tc.found)
			}
		})
	}
}

// TestWindowProgramStartedBeforeEngineRejected: a PID that names a process clearly older than
// the engine is not this instance's window program (PID reuse).
func TestWindowProgramStartedBeforeEngineRejected(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	base := time.Now().Add(-time.Minute)
	p := windowProgramFor(i, base)
	q := fakeProcessAt(900, base.Add(3*time.Second))
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	if _, ok := m.windowProgramOf(i, &q); ok {
		t.Fatal("a process older than the engine was taken for its window program")
	}
}

// TestWindowedBootStartsWindowProgram: a windowed boot of the new engine starts the window
// program with the verified arguments and environment, records it, and never starts a second one.
func TestWindowedBootStartsWindowProgram(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	p := windowProgramFor(i, time.Now())
	writeWindowProgramExe(t, m)
	writeWindowProgramLibs(t, m)
	exe := emuwindow.Exe(m.Root)
	want := []string{"@mas_6", "-fishtank", strconv.Itoa(m.Root.Ports().Console(i)), "-adb-server-port", "20391", "-verbose"}
	f := &windowFakes{
		find:    func(uint32) (host.Process, bool) { return host.Process{}, false },
		exited:  func(host.Process, time.Duration) bool { return false },
		image:   func(host.Process) (string, error) { return exe, nil },
		cmdline: func(host.Process) ([]string, error) { return want, nil },
	}
	var spawns int
	var gotExe string
	var gotArgs []string
	var gotOpts host.StartOptions
	f.spawn = func(exe string, args []string, opt host.StartOptions) (host.Process, error) {
		spawns++
		gotExe, gotArgs, gotOpts = exe, args, opt
		return p, nil
	}
	f.install(t)

	if _, ok := m.startWindowProgram(context.Background(), inst, q); !ok {
		t.Fatal("the window program was not started")
	}
	if spawns != 1 {
		t.Fatalf("spawns = %d", spawns)
	}
	if gotExe != exe {
		t.Errorf("exe = %s, want %s", gotExe, exe)
	}
	if !slices.Equal(gotArgs, want) {
		t.Errorf("args = %q, want %q", gotArgs, want)
	}
	if gotOpts.Dir != emuwindow.Dir(m.Root) {
		t.Errorf("working directory = %q, want the engine directory %q", gotOpts.Dir, emuwindow.Dir(m.Root))
	}
	if !gotOpts.NoErrorDialogs {
		t.Error("the window program was started without NoErrorDialogs")
	}
	local, tmp := hostlaunch.NextRuntimeDirs(m.Root)
	for key, want := range map[string]string{
		"LOCALAPPDATA": local, "ANDROID_TMP": tmp, "ANDROID_ADB_SERVER_PORT": "20391",
	} {
		if v, ok := lastEnv(gotOpts.Env, key); !ok || v != want {
			t.Errorf("%s = %q %v, want %q", key, v, ok, want)
		}
	}
	rec, ok := m.readWindowRecord(i)
	if !ok || rec.PID != p.PID || rec.Created != p.Created || rec.Engine != string(engine.Next) {
		t.Errorf("record = %+v %v", rec, ok)
	}
	if rec.QemuPID != q.PID || rec.QemuCreated != q.Created {
		t.Errorf("record does not name the boot of %d/%d: %+v", q.PID, q.Created, rec)
	}

	// The recorded process verifies: a second request starts nothing.
	savedFind := windowProgramFind
	windowProgramFind = func(uint32) (host.Process, bool) { return p, true }
	defer func() { windowProgramFind = savedFind }()
	if _, ok := m.startWindowProgram(context.Background(), inst, q); !ok || spawns != 1 {
		t.Fatalf("started again: ok=%v spawns=%d", ok, spawns)
	}
}

// TestWindowProgramFailuresOnlyWarn: a missing program, a spawn error and one that exits at once are
// warnings; the boot goes on.
func TestWindowProgramFailuresOnlyWarn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, m *Manager, f *windowFakes)
		want  string
	}{
		{name: "missing executable", setup: func(*testing.T, *Manager, *windowFakes) {}, want: "缺少窗口程序"},
		{name: "spawn fails", setup: func(t *testing.T, m *Manager, f *windowFakes) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			f.spawn = func(string, []string, host.StartOptions) (host.Process, error) {
				return host.Process{}, os.ErrPermission
			}
		}, want: "未能打开"},
		{name: "exits at once", setup: func(t *testing.T, m *Manager, f *windowFakes) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			f.spawn = func(string, []string, host.StartOptions) (host.Process, error) {
				return windowProgramFor(6, time.Now()), nil
			}
			f.exited = func(host.Process, time.Duration) bool { return true }
			f.exitCode = func(host.Process) (uint32, bool) { return 3, true }
		}, want: "立即退出"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := opsTestManager(t)
			i := nextInstance(t, m)
			inst, _ := m.instance(i)
			f := &windowFakes{}
			tc.setup(t, m, f)
			f.install(t)
			if _, ok := m.startWindowProgram(context.Background(), inst, fakeProcessAt(900, time.Now().Add(-time.Minute))); ok {
				t.Fatal("reported a running window program")
			}
			msgs := strings.Join(logs.Messages(), "\n")
			if !strings.Contains(msgs, tc.want) {
				t.Fatalf("warnings %q do not contain %q", msgs, tc.want)
			}
			if _, ok := m.readWindowRecord(i); ok {
				t.Error("a failed window program was recorded")
			}
		})
	}
}

// TestWindowProgramEarlyExitQuotesOnlyThisLaunch: the warning after a window
// program exits at once quotes only what this launch wrote. An old log is not
// this failure's; with no new output it says so (and the exit code) instead.
func TestWindowProgramEarlyExitQuotesOnlyThisLaunch(t *testing.T) {
	for _, tc := range []struct {
		name, old, added, want, notWant string
	}{
		{name: "no new output", old: "old failure\n", want: "(no output from this launch)", notWant: "old failure"},
		{name: "new output", old: "old failure\n", added: "new failure\n", want: "new failure", notWant: "old failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := opsTestManager(t)
			i := nextInstance(t, m)
			inst, _ := m.instance(i)
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			var details strings.Builder
			m.Log = m.Log.Tee(logx.TextSink(&details, logx.Info))
			if tc.old != "" {
				writeTestFile(t, m.windowLogPath(i), tc.old)
			}
			f := &windowFakes{
				spawn: func(string, []string, host.StartOptions) (host.Process, error) {
					if tc.added != "" {
						fh, err := os.OpenFile(m.windowLogPath(i), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
						if err != nil {
							t.Fatal(err)
						}
						if _, err := fh.WriteString(tc.added); err != nil {
							t.Fatal(err)
						}
						if err := fh.Close(); err != nil {
							t.Fatal(err)
						}
					}
					return windowProgramFor(i, time.Now()), nil
				},
				exited:   func(host.Process, time.Duration) bool { return true },
				exitCode: func(host.Process) (uint32, bool) { return 7, true },
			}
			f.install(t)
			if _, ok := m.startWindowProgram(context.Background(), inst, fakeProcessAt(900, time.Now().Add(-time.Minute))); ok {
				t.Fatal("reported a running window program")
			}
			msgs := strings.Join(logs.Messages(), "\n")
			if !strings.Contains(msgs, "立即退出") || strings.Contains(msgs, tc.want) || strings.Contains(msgs, "exit 7") {
				t.Errorf("unclear warning or diagnostic leaked: %q", msgs)
			}
			raw := details.String()
			if !strings.Contains(raw, "window exit 7: "+tc.want) || strings.Contains(raw, tc.notWant) {
				t.Errorf("wrong code, missing current log or quoted old log: %q", raw)
			}
		})
	}
}

func writeWindowProgramExe(t *testing.T, m *Manager) {
	t.Helper()
	writeTestFile(t, emuwindow.Exe(m.Root), "fake")
}

// writeWindowProgramLibs creates every DLL the window program imports directly at the place the
// classic engine keeps it.
func writeWindowProgramLibs(t *testing.T, m *Manager) {
	t.Helper()
	for _, rel := range m.Root.WindowProgramLayout().RequiredFiles()[1:] {
		writeTestFile(t, filepath.Join(emuwindow.Dir(m.Root), filepath.FromSlash(rel)), "fake")
	}
}

// dropWindowProgramLib removes one DLL, to see the check refuse the start.
func dropWindowProgramLib(t *testing.T, m *Manager, name string) {
	t.Helper()
	for _, rel := range m.Root.WindowProgramLayout().RequiredFiles()[1:] {
		if filepath.Base(rel) == name {
			if err := os.Remove(filepath.Join(emuwindow.Dir(m.Root), filepath.FromSlash(rel))); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("%s is not in the window runtime", name)
}

// TestAttachWindowToRunningNext: window show on a running headless new instance starts the window
// program, and a second show reuses it.
func TestAttachWindowToRunningNext(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	savedScan := qemuScan
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	defer func() { qemuScan = savedScan }()

	p := windowProgramFor(i, time.Now())
	console := m.Root.Ports().Console(i)
	exe := emuwindow.Exe(m.Root)
	wantArgs := emuwindow.Args(root.AvdName(i), console, 20391)
	var spawns int
	f := &windowFakes{
		find:    func(uint32) (host.Process, bool) { return p, spawns > 0 },
		exited:  func(host.Process, time.Duration) bool { return false },
		image:   func(host.Process) (string, error) { return exe, nil },
		cmdline: func(host.Process) ([]string, error) { return wantArgs, nil },
		spawn:   func(string, []string, host.StartOptions) (host.Process, error) { spawns++; return p, nil },
		shown:   func(uint32) (bool, int, error) { return true, 2, nil },
		setWindow: func(pid uint32, visible bool) (int, error) {
			if pid != p.PID || !visible {
				t.Fatalf("set window pid=%d visible=%v", pid, visible)
			}
			return 2, nil
		},
	}
	f.install(t)
	writeWindowProgramExe(t, m)
	writeWindowProgramLibs(t, m)

	var raised []uint32
	withVar(t, &raiseWindow, func(pid uint32, program bool) (bool, error) {
		if pid != p.PID || !program {
			t.Fatalf("raise target pid=%d managed=%v, want pid=%d managed=true", pid, program, p.PID)
		}
		raised = append(raised, pid)
		return true, nil
	})
	res, err := m.RaiseWindow(context.Background(), i)
	if err != nil || res.Windows != 2 || spawns != 1 || !slices.Equal(raised, []uint32{p.PID}) {
		t.Fatalf("raise headless Next: %+v %v, spawns %d, raised %v", res, err, spawns, raised)
	}
	// The record now verifies: show again does not spawn.
	savedFind := windowProgramFind
	windowProgramFind = func(uint32) (host.Process, bool) { return p, true }
	defer func() { windowProgramFind = savedFind }()
	if res, err := m.RaiseWindow(context.Background(), i); err != nil || res.Windows != 2 || spawns != 1 || len(raised) != 2 {
		t.Fatalf("raise again: %+v %v, spawns %d, raises %d", res, err, spawns, len(raised))
	}
}

// TestDetachWindowNext: detach ends the window program and nothing else, and the instance does not count as closing.
func TestDetachWindowNext(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	savedScan := qemuScan
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	defer func() { qemuScan = savedScan }()
	p := windowProgramFor(i, time.Now().Add(-30*time.Second))
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	var killed []uint32
	killErr := errors.New("denied")
	(&windowFakes{
		find:   func(pid uint32) (host.Process, bool) { return p, pid == p.PID && len(killed) == 0 },
		waited: func(host.Process, time.Duration) bool { return true },
		kill: func(x host.Process) error {
			if killErr == nil {
				killed = append(killed, x.PID)
			}
			return killErr
		},
	}).install(t)

	if _, err := m.Detach(context.Background(), i); err == nil {
		t.Fatal("a window that could not be ended was reported as closed")
	}
	if _, ok := m.windowProcess().Read(i); !ok {
		t.Fatal("the record of a window that still runs is gone")
	}
	killErr = nil
	if res, err := m.Detach(context.Background(), i); err != nil || !res.Detached || !slices.Equal(killed, []uint32{p.PID}) {
		t.Fatalf("detach: %+v %v, killed %v", res, err, killed)
	}
	if _, ok := m.windowProcess().Read(i); ok || m.bootWindowClosingFor(i, q) {
		t.Fatalf("record left: %v, or the instance counts as closing", ok)
	}
	if res, err := m.Detach(context.Background(), i); err != nil || res.Detached || len(killed) != 1 {
		t.Fatalf("again, without a window: %+v %v, killed %v", res, err, killed)
	}
	classic := New(managerTestRoot(t, 1), nil)
	if _, err := classic.Detach(context.Background(), 1); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("Android 14: %v", err)
	}
	if err := classic.Root.EditInstanceMeta(1, func(meta *jsonord.Obj) error {
		meta.Set("engine", jsonord.NewString("future"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if res, err := classic.Detach(context.Background(), 1); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("an engine this version does not know: %+v %v", res, err)
	}
}

// TestBootWindowClosingNext: a closed window program window during a boot counts as the instance
// closing itself, not as a crashed emulator.
func TestBootWindowClosingNext(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	p := windowProgramFor(i, time.Now().Add(-time.Minute))
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	f := &windowFakes{
		find:  func(uint32) (host.Process, bool) { return p, true },
		alive: func(host.Process) bool { return true },
		shown: func(uint32) (bool, int, error) { return false, 0, nil },
	}
	f.install(t)
	if !m.bootWindowClosingFor(i, q) {
		t.Error("a window program without its window is not seen as closing")
	}
	windowProgramWindowsShown = func(uint32) (bool, int, error) { return true, 1, nil }
	if m.bootWindowClosingFor(i, q) {
		t.Error("a window program with its window is seen as closing")
	}
	// No record: nothing is claimed.
	os.Remove(m.windowRecordPath(i))
	if m.bootWindowClosingFor(i, q) {
		t.Error("closing claimed without a window program")
	}
	// The classic engine keeps going through its own event: no close event, not closing.
	classic := New(managerTestRoot(t, 1), nil)
	if classic.bootWindowClosingFor(1, q) {
		t.Error("classic boot reported closing without its event")
	}
}

// TestWindowRecordOfAnotherBootIsNotClosing: a record left by another boot (same window
// program PID, another engine creation time) is not this round's close; nothing is claimed and
// the record is dropped.
func TestWindowRecordOfAnotherBootIsNotClosing(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	p := windowProgramFor(i, time.Now().Add(-time.Minute))
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	rec, ok := m.readWindowRecord(i)
	if !ok {
		t.Fatal("no record")
	}
	rec.QemuCreated++ // the same PID, a later boot
	if err := m.writeWindowRecord(i, rec); err != nil {
		t.Fatal(err)
	}
	f := &windowFakes{
		find:  func(uint32) (host.Process, bool) { return p, true },
		alive: func(host.Process) bool { return true },
		shown: func(uint32) (bool, int, error) { return false, 0, nil },
	}
	f.install(t)
	if m.bootWindowClosingFor(i, q) {
		t.Error("a record of another boot was taken for this round's close")
	}
	if _, ok := m.readWindowRecord(i); ok {
		t.Error("the record of another boot was left behind")
	}
}

// TestStartNextWindowCloseIsCanceled: a window closed during the boot of a new-engine
// instance is a normal shutdown: the start is canceled, not reported as a failed launch.
func TestStartNextWindowCloseIsCanceled(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.ADB.Exec = fakeAdbInProcess
	i := nextInstance(t, m)
	writeTestFile(t, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd", "modavd.toml"), "[guest]\nnext_kernelsu = \"off\"\n")
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, 21060, false, "")

	savedFind, savedWaitFind, savedScan, savedGuest := startFindQemu, waitBootFindQemu, qemuScan, guestBootRead
	t.Cleanup(func() {
		startFindQemu, waitBootFindQemu, qemuScan, guestBootRead = savedFind, savedWaitFind, savedScan, savedGuest
	})
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	guestBootRead = func(int, bool) (bool, string, bool) { return true, "", false }

	p := windowProgramFor(i, time.Now())
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	f := &windowFakes{
		find:  func(uint32) (host.Process, bool) { return p, true },
		alive: func(host.Process) bool { return true },
		shown: func(uint32) (bool, int, error) { return false, 0, nil },
	}
	f.install(t)
	savedGrace := windowProgramWindowGrace
	windowProgramWindowGrace = 0
	defer func() { windowProgramWindowGrace = savedGrace }()

	_, err := m.Start(context.Background(), i, StartOptions{Window: true, NoBridge: true, Timeout: time.Minute})
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("start after the window closed: %v, want canceled", err)
	}
}

// TestWindowProgramLateExitIsNotAClose: a window program that exits after the start probe with
// a failure code is not a user close: nothing is claimed, the warning names it, and its record is
// dropped. A normal exit (code 0) is the safe shutdown a close starts.
func TestWindowProgramLateExitIsNotAClose(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    uint32
		read    bool
		closing bool
	}{
		{name: "crashed", code: 3, read: true},
		{name: "normal exit", code: 0, read: true, closing: true},
		{name: "exit code unreadable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := opsTestManager(t)
			i := nextInstance(t, m)
			q := fakeProcessAt(900, time.Now().Add(-time.Minute))
			p := windowProgramFor(i, time.Now().Add(-time.Minute))
			validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
			f := &windowFakes{
				find:     func(uint32) (host.Process, bool) { return host.Process{}, false },
				exitCode: func(host.Process) (uint32, bool) { return tc.code, tc.read },
			}
			f.install(t)
			if got := m.bootWindowClosingFor(i, q); got != tc.closing {
				t.Fatalf("bootWindowClosingFor = %v, want %v", got, tc.closing)
			}
			_, left := m.readWindowRecord(i)
			if left != tc.closing {
				// A close keeps the record for the shutdown to settle; a failure drops it.
				t.Errorf("record left = %v after closing = %v", left, tc.closing)
			}
			warned := strings.Contains(strings.Join(logs.Messages(), "\n"), "窗口程序")
			if warned != !tc.closing {
				t.Errorf("warned = %v (closing = %v): %q", warned, tc.closing, logs.Messages())
			}
		})
	}
}

// TestStartNextWindowProgramLateExitKeepsBoot: the window program exits (with a failure) after
// the start probe while qemu runs on. The boot is not canceled: the start succeeds with a
// warning, the setup marker was still there when the exit was seen, and the instance is headless.
func TestStartNextWindowProgramLateExitKeepsBoot(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.ADB.Exec = fakeAdbInProcess
	i := nextInstance(t, m)
	writeTestFile(t, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd", "modavd.toml"), "[guest]\nnext_kernelsu = \"off\"\n")
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, 21060, false, "")

	savedFind, savedWaitFind, savedScan, savedGuest := startFindQemu, waitBootFindQemu, qemuScan, guestBootRead
	t.Cleanup(func() {
		startFindQemu, waitBootFindQemu, qemuScan, guestBootRead = savedFind, savedWaitFind, savedScan, savedGuest
	})
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }

	gone := false
	probes := 0
	markerAtProbe := false
	guestBootRead = func(int, bool) (bool, string, bool) {
		probes++
		if probes == 1 {
			// The window program exits during the boot, after the launch probe.
			_, markerAtProbe = m.readSetupMarker(i)
			gone = true
			return false, "", false
		}
		return true, "", false
	}

	p := windowProgramFor(i, time.Now())
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	f := &windowFakes{
		find: func(pid uint32) (host.Process, bool) {
			if gone {
				return host.Process{}, false
			}
			return p, pid == p.PID
		},
		alive:    func(host.Process) bool { return true },
		shown:    func(uint32) (bool, int, error) { return false, 0, nil },
		exitCode: func(host.Process) (uint32, bool) { return 3, true },
	}
	f.install(t)

	// This round's setup marker, naming q: the late window exit must not clear it.
	if err := m.writeSetupMarker(i, setupMarker{QemuPID: q.PID, QemuCreated: q.Created,
		ValidUntil: time.Now().Add(time.Hour).Unix(), AliveMS: readyClockMS(), Round: "round-late-window"}); err != nil {
		t.Fatal(err)
	}

	res, err := m.Start(context.Background(), i, StartOptions{Window: true, NoBridge: true, Timeout: time.Minute})
	if errs.CodeOf(err) == errs.Busy {
		t.Skipf("ports of instance %d are in use on this machine: %v", i, err)
	}
	if err != nil {
		t.Fatalf("start after the window program exited: %v", err)
	}
	if !markerAtProbe {
		t.Error("the setup marker was gone when the window program's exit was seen")
	}
	warned := false
	for _, w := range res.Warnings {
		warned = warned || strings.Contains(w, "窗口程序")
	}
	if !warned {
		t.Errorf("no warning that the window program did not run: %q", res.Warnings)
	}
	if res.Instance.Window {
		t.Error("the instance is marked windowed although the window program exited")
	}
	if _, ok := m.readWindowRecord(i); ok {
		t.Error("the record of the dead window program was left behind")
	}
}

// TestStartNextHeadlessIgnoresOldWindowRecord: the last boot's window finished its shutdown
// itself and left its record. The next headless boot must not take that record for this round's
// close: it boots on, keeps its setup marker and drops the record.
func TestStartNextHeadlessIgnoresOldWindowRecord(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.ADB.Exec = fakeAdbInProcess
	i := nextInstance(t, m)
	writeTestFile(t, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd", "modavd.toml"), "[guest]\nnext_kernelsu = \"off\"\n")
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, 21060, false, "")

	savedFind, savedWaitFind, savedScan, savedGuest := startFindQemu, waitBootFindQemu, qemuScan, guestBootRead
	t.Cleanup(func() {
		startFindQemu, waitBootFindQemu, qemuScan, guestBootRead = savedFind, savedWaitFind, savedScan, savedGuest
	})
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	markerAtProbe := false
	guestBootRead = func(int, bool) (bool, string, bool) {
		_, markerAtProbe = m.readSetupMarker(i)
		return true, "", false
	}

	// The record of the last boot: its window program has exited.
	old := windowProgramFor(i, time.Now().Add(-time.Hour))
	if err := m.writeWindowRecord(i, windowRecord{PID: old.PID, Created: old.Created,
		Engine: string(engine.Next), QemuPID: 4321, QemuCreated: old.Created}); err != nil {
		t.Fatal(err)
	}
	f := &windowFakes{find: func(uint32) (host.Process, bool) { return host.Process{}, false }}
	f.install(t)

	// This round's setup marker, naming q: the boot poll must leave it alone.
	if err := m.writeSetupMarker(i, setupMarker{QemuPID: q.PID, QemuCreated: q.Created,
		ValidUntil: time.Now().Add(time.Hour).Unix(), AliveMS: readyClockMS(), Round: "round-old-window"}); err != nil {
		t.Fatal(err)
	}

	_, err := m.Start(context.Background(), i, StartOptions{Window: false, NoBridge: true, Timeout: time.Minute})
	if errs.CodeOf(err) == errs.Busy {
		t.Skipf("ports of instance %d are in use on this machine: %v", i, err)
	}
	if err != nil {
		t.Fatalf("headless start after an old window record: %v", err)
	}
	if !markerAtProbe {
		t.Error("the setup marker was gone before the boot was read")
	}
	if _, ok := m.readWindowRecord(i); ok {
		t.Error("the old window record was left behind")
	}
}

// TestSettleWindowProgramKillsOnlyRecordedPID: after the engine, the window program gets a wait to
// exit by itself; one that does not is ended by the recorded PID (and nothing is scanned for).
func TestSettleWindowProgramKillsOnlyRecordedPID(t *testing.T) {
	for _, tc := range []struct {
		name        string
		waited      bool
		createdSame bool
		kill        bool
	}{
		{name: "exits by itself", waited: true},
		{name: "does not exit", waited: false, createdSame: true, kill: true},
		{name: "record names another process", waited: false, createdSame: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := nextInstance(t, m)
			q := fakeProcessAt(900, time.Now().Add(-time.Minute))
			p := windowProgramFor(i, time.Now())
			validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
			if !tc.createdSame {
				p.Created++
			}
			var killed []host.Process
			f := &windowFakes{
				find:   func(uint32) (host.Process, bool) { return p, true },
				waited: func(host.Process, time.Duration) bool { return tc.waited },
				kill: func(got host.Process) error {
					killed = append(killed, got)
					return nil
				},
			}
			f.install(t)
			m.settleWindowProgram(i, q, time.Second, nil)
			if tc.kill {
				if len(killed) != 1 || killed[0].PID != p.PID {
					t.Fatalf("killed %v, want only pid %d", killed, p.PID)
				}
			} else if len(killed) != 0 {
				t.Fatalf("killed %v", killed)
			}
			if _, ok := m.readWindowRecord(i); ok {
				t.Error("the record was left behind")
			}
		})
	}
}

// TestWindowTargetClassicIsQemuPID: the classic engine's window target stays its qemu process.
func TestWindowTargetClassicIsQemuPID(t *testing.T) {
	m := New(managerTestRoot(t, 1), nil)
	p := host.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe"}
	pid, windowed, known := m.windowTargetOf(1, p)
	if pid != p.PID || windowed || !known {
		t.Fatalf("windowTargetOf = %d %v %v", pid, windowed, known)
	}
}

// TestWindowProgramCheck: the start check needs fishtank.exe and every DLL it imports directly, each
// where the classic engine keeps it.
func TestWindowProgramCheck(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, m *Manager)
		want  string
	}{
		{name: "missing executable", setup: func(*testing.T, *Manager) {}, want: "这套 ModAVD 缺少窗口程序"},
		{name: "missing root library", setup: func(t *testing.T, m *Manager) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			dropWindowProgramLib(t, m, "MSVCP140.dll")
		}, want: "窗口程序缺少运行所需的文件"},
		{name: "missing Qt library", setup: func(t *testing.T, m *Manager) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			dropWindowProgramLib(t, m, "Qt6WebEngineCoreAndroidEmu.dll")
		}, want: filepath.Join("lib64", "qt", "lib", "Qt6WebEngineCoreAndroidEmu.dll")},
		{name: "all there", setup: func(t *testing.T, m *Manager) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := opsTestManager(t)
			tc.setup(t, m)
			err := emuwindow.Problem(m.Root)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(errs.LogText(err), tc.want) || strings.Contains(err.Error(), ".dll") {
				t.Fatalf("problem = %v / %q, want %q", err, errs.OutputOf(err), tc.want)
			}
			if errs.CodeOf(err) != errs.NotReady {
				t.Errorf("code = %s, want not_ready", errs.CodeOf(err))
			}
		})
	}
}

// TestWindowProgramNotStartedWhenIncomplete: without fishtank.exe or with one DLL missing nothing is
// started, and the warning names what is missing.
func TestWindowProgramNotStartedWhenIncomplete(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, m *Manager)
		want  string
	}{
		{name: "missing executable", setup: func(*testing.T, *Manager) {}, want: "这套 ModAVD 缺少窗口程序"},
		{name: "missing library", setup: func(t *testing.T, m *Manager) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			dropWindowProgramLib(t, m, "VCRUNTIME140.dll")
		}, want: "窗口程序缺少运行所需的文件"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := opsTestManager(t)
			i := nextInstance(t, m)
			inst, err := m.instance(i)
			if err != nil {
				t.Fatal(err)
			}
			tc.setup(t, m)
			spawned := false
			f := &windowFakes{spawn: func(string, []string, host.StartOptions) (host.Process, error) {
				spawned = true
				return windowProgramFor(i, time.Now()), nil
			}}
			f.install(t)
			if _, ok := m.startWindowProgram(context.Background(), inst, fakeProcessAt(900, time.Now().Add(-time.Minute))); ok {
				t.Fatal("reported a running window program")
			}
			if spawned {
				t.Fatal("started the window program although it cannot run")
			}
			if msgs := strings.Join(logs.Messages(), "\n"); !strings.Contains(msgs, tc.want) {
				t.Fatalf("warnings %q do not contain %q", msgs, tc.want)
			}
		})
	}
}

// TestWindowProgramEnv: the child gets the classic engine's Qt directories in front of PATH and the
// plugin / WebEngine lookups of its layout; the manager's own environment is not changed.
func TestWindowProgramEnv(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	origPath := `C:\Windows\system32;C:\Windows`
	t.Setenv("PATH", origPath)
	env, err := m.windowProgramEnv(i)
	if err != nil {
		t.Fatal(err)
	}
	dir := emuwindow.Dir(m.Root)
	wantPath := strings.Join([]string{dir, filepath.Join(dir, "lib64"), filepath.Join(dir, "lib64", "qt", "lib")}, ";") +
		";" + origPath
	if got, ok := lastEnv(env, "PATH"); !ok || got != wantPath {
		t.Errorf("PATH = %q %v, want %q", got, ok, wantPath)
	}
	for key, want := range map[string]string{
		"QT_PLUGIN_PATH":              filepath.Join(dir, "lib64", "qt", "plugins"),
		"QT_QPA_PLATFORM_PLUGIN_PATH": filepath.Join(dir, "lib64", "qt", "plugins", "platforms"),
		"QTWEBENGINEPROCESS_PATH":     filepath.Join(dir, "lib64", "qt", "bin", "QtWebEngineProcess.exe"),
		"QTWEBENGINE_RESOURCES_PATH":  filepath.Join(dir, "lib64", "qt", "resources"),
		"QTWEBENGINE_LOCALES_PATH":    filepath.Join(dir, "lib64", "qt", "translations", "qtwebengine_locales"),
	} {
		if got, ok := lastEnv(env, key); !ok || got != want {
			t.Errorf("%s = %q %v, want %q", key, got, ok, want)
		}
	}
	// The title-bar rotation callback of the window program needs the same context the
	// classic engine gets: which executable handles it, the root and the instance.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"MODAVD_CLI":            exe,
		"MODAVD_ROOT":           m.Root.Dir,
		"MODAVD_INSTANCE_INDEX": strconv.Itoa(i),
	} {
		if got, ok := lastEnv(env, key); !ok || got != want {
			t.Errorf("%s = %q %v, want %q", key, got, ok, want)
		}
	}
	// The manager's own process keeps its environment: only the child's env list was changed.
	for _, key := range []string{"QT_PLUGIN_PATH", "QTWEBENGINE_RESOURCES_PATH", "QTWEBENGINEPROCESS_PATH"} {
		if got := os.Getenv(key); got != "" {
			t.Errorf("%s leaked into the manager's own environment: %q", key, got)
		}
	}
	if got := os.Getenv("PATH"); got != origPath {
		t.Errorf("the manager's PATH changed: %q", got)
	}
}

func TestNextWindowProgramKeymapGate(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	path := keymap.Path(m.Root, i)
	t.Setenv("MODAVD_KEYMAP_DOCUMENT", "unrelated-inherited-document")
	t.Setenv("MODAVD_KEYMAP_MANAGER_PROTOCOL", "9")
	t.Setenv("MODAVD_KEYMAP_CAPABILITY_REPORT", "unrelated-inherited-report")
	t.Setenv("MODAVD_KEYMAP_NEXT", "unrelated-inherited-context")
	for _, tc := range []struct {
		name, action    string
		enabled, attach bool
	}{
		{"ordinary map handshakes", `{"type":"tap","point":[0.25,0.75],"durationMs":60}`, true, true},
		{"cursor swipe requires pairing", `{"type":"swipeToCursor","from":[0.25,0.75],"durationMs":60}`, true, false},
		{"disabled cursor swipe not passed", `{"type":"swipeToCursor","from":[0.25,0.75],"durationMs":60}`, false, false},
		{"escaping needs proof", `{"type":"guestKey","key":"ESCAPE","mode":"pulse"}`, true, false},
		{"disabled selected Escape not passed", `{"type":"guestKey","key":"ESCAPE","mode":"pulse"}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := `{"schemaVersion":1,"revision":0,"activeProfileId":"fixture","enabled":` + strconv.FormatBool(tc.enabled) +
				`,"hintOpacity":0.75,"profiles":[{"id":"fixture","name":"Fixture","viewport":{"width":1280,"height":720,"rotation":0,"displayId":0},
				"bindings":[{"id":"tap","trigger":{"type":"button","device":"keyboard","code":"KeyF"},"action":` + tc.action + `}]}]}`
			if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
				t.Fatal(err)
			}
			env, session, err := m.windowProcess().Environment(i)
			if err != nil {
				t.Fatal(err)
			}
			var next struct {
				Protocol, Instance           int
				Session, Document, Root, CLI string
				MaxSchemaVersion             int
				Features                     []string
			}
			raw, ok := lastEnv(env, "MODAVD_KEYMAP_NEXT")
			if !ok || json.Unmarshal([]byte(raw), &next) != nil || next.Protocol != 1 || session == "" ||
				next.MaxSchemaVersion != keymap.MacroVersion || !slices.Contains(next.Features, keymap.PressReleaseFeature) ||
				!slices.Contains(next.Features, keymap.MacroControlsFeature) ||
				!slices.Contains(next.Features, keymap.SwipeToCursorFeature) ||
				!slices.Contains(next.Features, keymap.ExtendedKeysFeature) ||
				!slices.Contains(next.Features, keymap.WheelAimFeature) ||
				!slices.Contains(next.Features, "recordings.v1") ||
				next.Session != session || next.Document != path || next.Root != m.Root.Dir || next.Instance != i || !filepath.IsAbs(next.CLI) {
				t.Fatalf("missing or mismatched managed window context: %+v", next)
			}
			for k, want := range map[string]string{
				"MODAVD_KEYMAP_DOCUMENT":          path,
				"MODAVD_KEYMAP_MANAGER_PROTOCOL":  "1",
				"MODAVD_KEYMAP_CAPABILITY_REPORT": path + ".capabilities.json",
			} {
				got, exists := lastEnv(env, k)
				if exists != tc.attach || (tc.attach && got != want) {
					t.Errorf("%s = %q, present %t; want %q present %t", k, got, exists, want, tc.attach)
				}
			}
		})
	}
}

// TestWindowShowWithoutWindowProgram: asking to show a new instance's window when the window program
// cannot run is an error that names the reason, not a silent "no windows".
func TestWindowShowWithoutWindowProgram(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	savedScan := qemuScan
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	defer func() { qemuScan = savedScan }()
	f := &windowFakes{find: func(uint32) (host.Process, bool) { return host.Process{}, false }}
	f.install(t)
	_, err := m.SetWindowVisible(context.Background(), i, true)
	if err == nil || !strings.Contains(err.Error(), "这套 ModAVD 缺少窗口程序") {
		t.Fatalf("show without a window program: %v", err)
	}
}

func TestStopAlreadyOfflineTracesVerifiedWindowOnly(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	savedScan := qemuScan
	qemuScan = func([]int) map[int]host.Process { return nil }
	t.Cleanup(func() { qemuScan = savedScan })
	path := filepath.Join(m.Root.LogsDir(), root.AvdName(i)+"-shutdown-timing.log")
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	p := windowProgramFor(i, time.Now())

	assertStop := func() {
		t.Helper()
		res, err := m.Stop(t.Context(), i, StopOptions{})
		if err != nil || res.Method != "already_offline" || res.PID != 0 || res.Synced {
			t.Fatalf("offline stop: %+v %v", res, err)
		}
	}
	assertStop()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("no-window stop wrote a trace: %v", err)
	}

	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	f := &windowFakes{
		find: func(uint32) (host.Process, bool) { return p, true },
		waited: func(got host.Process, wait time.Duration) bool {
			if got.PID != p.PID || got.Created != p.Created || wait <= 0 {
				t.Fatalf("wrong recorded window: %+v (%v)", got, wait)
			}
			return true
		},
		kill: func(host.Process) error { t.Fatal("already exited window was killed"); return nil },
	}
	f.install(t)
	assertStop()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	trace := string(got)
	for _, want := range []string{"phase=stop qemu-already-offline", "phase=window start",
		"phase=window done", "phase=stop return method=already_offline ok=true"} {
		if !strings.Contains(trace, want) {
			t.Errorf("trace missing %q: %s", want, trace)
		}
	}
	if strings.Contains(trace, "phase=svc ") || strings.Contains(trace, "phase=sync ") {
		t.Fatalf("offline trace claimed guest commands: %s", trace)
	}
}

func (m *Manager) readWindowRecord(i int) (windowRecord, bool) { return m.windowProcess().Read(i) }
func (m *Manager) writeWindowRecord(i int, r windowRecord) error {
	return m.windowProcess().Write(i, r)
}
func (m *Manager) windowLogPath(i int) string { return m.windowProcess().LogPath(i) }
func (m *Manager) windowProgramEnv(i int) ([]string, error) {
	env, _, err := m.windowProcess().Environment(i)
	return env, err
}

// ==================== window_test.go ====================
// TestRaiseWindow: the window that was shown is brought to the front, by the process it belongs to; there is nothing to
// raise without one, and a window that cannot be raised is still shown.
func TestRaiseWindow(t *testing.T) {
	m := New(managerTestRoot(t, 1), nil)
	logs := &logx.Collector{}
	m.Log = logx.New(logs.Sink())
	scan, set, raise := qemuScan, setEmulatorWindowsVisible, raiseWindow
	t.Cleanup(func() { qemuScan, setEmulatorWindowsVisible, raiseWindow = scan, set, raise })
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{1: {PID: 4242}} }
	windows := 2
	setEmulatorWindowsVisible = func(uint32, bool) (int, error) { return windows, nil }
	var raised []uint32
	var raiseErr error
	raiseWindow = func(pid uint32, program bool) (bool, error) {
		if program {
			t.Error("a classic instance has no window program")
		}
		raised = append(raised, pid)
		return raiseErr == nil, raiseErr
	}
	if res, err := m.RaiseWindow(context.Background(), 1); err != nil || res.Windows != 2 || !slices.Equal(raised, []uint32{4242}) {
		t.Fatalf("%+v %v, raised %v", res, err, raised)
	}
	raiseErr = errors.New("test raise failed")
	if res, err := m.RaiseWindow(context.Background(), 1); err != nil || res.Windows != 2 || len(logs.Messages()) == 0 {
		t.Fatalf("%+v %v, log %q", res, err, logs.Messages())
	}
	windows, raised = 0, nil
	if res, err := m.RaiseWindow(context.Background(), 1); err != nil || res.Windows != 0 || len(raised) != 0 {
		t.Fatalf("headless: %+v %v, raised %v", res, err, raised)
	}
	if _, err := m.RaiseWindow(context.Background(), 11); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("index 11: %v", err)
	}
}

// An instance whose qemu does not run has no window to show or hide: zero windows, no error, no warning (scripts call
// this every round); the running check is the Manager's own process scan.
func TestSetWindowVisibleNotRunning(t *testing.T) {
	m, logs := opsTestManager(t)
	created, err := m.Create(context.Background(), CreateRequest{filesOnly: true})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	asked := qemuScanRecorder(t)
	for _, visible := range []bool{true, false} {
		res, err := m.SetWindowVisible(context.Background(), i, visible)
		if err != nil || res.Index != i || res.Visible != visible || res.Windows != 0 {
			t.Fatalf("visible %v: %+v %v", visible, res, err)
		}
	}
	if len(*asked) != 2 || !slices.Equal((*asked)[0], []int{i}) || !slices.Equal((*asked)[1], []int{i}) {
		t.Fatalf("scans = %v", *asked)
	}
	if w := logs.Messages(); len(w) != 0 {
		t.Fatalf("warnings: %q", w)
	}
	if _, err := m.SetWindowVisible(context.Background(), 11, true); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("index 11: %v", err)
	}
}

func TestSetWindowVisibleHostErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"success", nil},
		{"ordinary failure", errors.New("test window failed")},
		{"unsupported", errs.New(errs.Unsupported, "test window unsupported")},
	} {
		for _, visible := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/visible=%v", tc.name, visible), func(t *testing.T) {
				apiErr := tc.err
				m := New(managerTestRoot(t, 1), nil)
				logs := &logx.Collector{}
				m.Log = logx.New(logs.Sink())
				scan, set := qemuScan, setEmulatorWindowsVisible
				t.Cleanup(func() { qemuScan, setEmulatorWindowsVisible = scan, set })
				qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{1: {PID: 4242}} }
				called := false
				setEmulatorWindowsVisible = func(pid uint32, show bool) (int, error) {
					called = true
					if pid != 4242 || show != visible {
						t.Fatalf("pid=%d show=%v", pid, show)
					}
					return 2, apiErr
				}
				res, err := m.SetWindowVisible(context.Background(), 1, visible)
				if !called {
					t.Fatal("window API was not called")
				}
				if errs.CodeOf(apiErr) == errs.Unsupported {
					if !errors.Is(err, apiErr) || res != nil {
						t.Fatalf("lost window unsupported: result=%+v error=%v", res, err)
					}
				} else {
					want := 2
					if apiErr != nil {
						want = 0
					}
					if err != nil || res == nil || res.Windows != want || res.Visible != visible {
						t.Fatalf("result=%+v error=%v", res, err)
					}
					if apiErr != nil && len(logs.Messages()) != 1 {
						t.Fatalf("warnings=%v", logs.Messages())
					}
				}
			})
		}
	}
}

// A start that adb refused leaves the instance running: HOME, sync and the shutdown command would be refused as well,
// so ending it, for a restart too, is a power cut for a running Android (ModAVD/ModAVD#990).
func TestStartRefusedByADBLeavesTheInstanceRunning(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(5101, time.Now().Add(-time.Minute))
	withVar(t, &startInstanceStep, func(*Manager, context.Context, *avd.Instance, StartOptions, time.Time) (*StartResult, error) {
		return &StartResult{Launched: true, qemu: q}, m.adbUnauthorizedError(i, 30*time.Second)
	})
	withVar(t, &stopOpsOf, func(*Manager, context.Context, int, host.Process) stopOps {
		t.Error("the refused start stopped the instance")
		return (&stopFake{syncOK: true}).ops()
	})
	withVar(t, &bridgeStart, func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		t.Error("the refused start booted the instance again")
		return nil, errors.New("unexpected start")
	})
	res, err := m.Start(t.Context(), i, StartOptions{NoBridge: true})
	if !errors.Is(err, contract.ErrADBRefused) || errs.CodeOf(err) != errs.Timeout {
		t.Fatalf("err %v, want the refusal", err)
	}
	if res == nil || !res.Launched || res.qemu != q {
		t.Fatalf("result %+v, want the running instance", res)
	}
	if advice := errs.As(err).Advice; !strings.Contains(advice, "实例还开着") || !strings.Contains(advice, "允许") {
		t.Errorf("advice %q does not say that it is running and what to click", advice)
	}
}
