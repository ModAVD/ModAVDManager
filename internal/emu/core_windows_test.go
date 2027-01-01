//go:build windows

// 合并自：adbcmd_test.go、batch_windows_test.go、capture_policy_windows_test.go、capture_review_windows_test.go、check_accel_windows_test.go、check_image_choice_windows_test.go、clone_test.go、crash_archive_windows_test.go、create_report_fixture_windows_test.go、createinit_test.go、crud_test.go、diagnostic_review_windows_test.go、diagnostics_windows_test.go、engine_components_test.go、engine_create_windows_test.go、engine_process_windows_test.go、error_details_windows_test.go、kernelsu_next_windows_test.go、kernelsu_test.go、logcat_test.go、logs_helpers_windows_test.go、manager_test.go、ops_root_test.go、overlay_next_test.go、overlay_place_windows_test.go、overlay_test.go、portplan_test.go、precheck_helper_windows_test.go、prefetch_next_windows_test.go、start_test.go、status_test.go、stop_create_test.go、stop_record_windows_test.go、stop_test.go、stop_trace_windows_test.go

package emu

import (
	"archive/zip"
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"image/png"
	"io"
	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/bosskey"
	"modavd/internal/diagnostics"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/clonetree"
	emudiag "modavd/internal/emu/diag"
	"modavd/internal/emu/guesttune"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/emu/hostsched"
	emuoverlay "modavd/internal/emu/overlay"
	"modavd/internal/emu/precheck"
	"modavd/internal/emu/provision"
	emuwatch "modavd/internal/emu/watch"
	emuwindow "modavd/internal/emu/window"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/hostmem"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/kernelsu"
	"modavd/internal/keymap"
	"modavd/internal/lnkfix"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"modavd/internal/win"
	"modavd/internal/win/wintest"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// ==================== adbcmd_test.go ====================
// qemuScanRecorder makes the process scan find nothing and records the indexes it is asked for, so a test sees that
// a call looked through its Manager (m.qemuOf goes through qemuScan) without any qemu or adb.
func qemuScanRecorder(t *testing.T) *[][]int {
	t.Helper()
	asked := &[][]int{}
	saved := qemuScan
	qemuScan = func(indexes []int) map[int]win.Process {
		*asked = append(*asked, slices.Clone(indexes))
		return map[int]win.Process{}
	}
	t.Cleanup(func() { qemuScan = saved })
	return asked
}

// opsTestInstance is a Manager on a fresh root with one instance, and that instance's index.
func opsTestInstance(t *testing.T) (*Manager, int) {
	t.Helper()
	m, _ := opsTestManager(t)
	created, err := m.Create(context.Background(), CreateRequest{filesOnly: true})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	return m, created.Index
}

// Shell on an instance whose qemu does not run is Unsupported, decided by the Manager's own process scan before any
// adb command.
func TestShellNotRunning(t *testing.T) {
	m, i := opsTestInstance(t)
	asked := qemuScanRecorder(t)
	_, err := m.Shell(context.Background(), i, "getprop ro.build.version.sdk", 0)
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "没有在运行") {
		t.Fatalf("shell: %v", err)
	}
	if len(*asked) != 1 || !slices.Equal((*asked)[0], []int{i}) {
		t.Fatalf("scans = %v", *asked)
	}

	if _, err := m.Shell(context.Background(), i, "  ", 0); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("empty command: %v", err)
	}
	if _, err := m.Shell(context.Background(), 5, "id", 0); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("index 5: %v", err)
	}
	if len(*asked) != 1 {
		t.Fatalf("invalid calls scanned: %v", *asked)
	}
}

// ==================== batch_windows_test.go ====================
// A create/clone can be requested while import holds the target create lock
// but has not published its instance directory or registration yet.
func TestAllocationSkipsUnpublishedCreateLock(t *testing.T) {
	m, _ := opsTestManager(t)
	first, err := m.FreeIndex()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := m.creationAttempt().Begin(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer lock.Unlock()
		if next, err := m.FreeIndex(); err != nil || next == first {
			t.Fatalf("held slot %d returned by FreeIndex: next=%d err=%v", first, next, err)
		}
		if batch, err := m.FreeIndexes(2); err != nil || slices.Contains(batch, first) {
			t.Fatalf("held slot %d in batch: %v err=%v", first, batch, err)
		}
		if next, err := m.nextArchiveIndex(); err != nil || next == first {
			t.Fatalf("another import selected held slot %d: next=%d err=%v", first, next, err)
		}
	}()
	if next, err := m.FreeIndex(); err != nil || next != first {
		t.Fatalf("released slot %d lost: next=%d err=%v", first, next, err)
	}
}

// TestFreeIndexes: a batch create's indexes follow FreeIndex, in order and skipping instances; asking for more
// than are free is refused, saying how many are (ModAVD/ModAVD#240).
func TestFreeIndexes(t *testing.T) {
	m, _ := opsTestManager(t)
	two := 2
	_, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &two, NoBridge: true})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	first, err := m.FreeIndex()
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.FreeIndexes(3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != first || !slices.IsSorted(got) || slices.Contains(got, 2) || slices.Contains(got, 5) ||
		len(slices.Compact(slices.Clone(got))) != 3 {
		t.Fatalf("FreeIndexes(3) = %v (FreeIndex %d)", got, first)
	}
	// nine valid indexes, one taken: at most eight
	_, err = m.FreeIndexes(root.MaxIndex)
	if errs.CodeOf(err) != errs.Busy || !strings.Contains(errs.As(err).Message, "无法一次新建 9 台") {
		t.Fatalf("FreeIndexes(9) = %v", err)
	}
}

// TestCreateSpaceError: the batch create's disk check is check's 磁盘 item, on the drive of the instances.
func TestCreateSpaceError(t *testing.T) {
	m := diskTestManager(t, minFreeDiskGBToBoot<<30)
	if err := m.CreateSpaceError(""); err != nil {
		t.Fatalf("enough space: %v", err)
	}
	m = diskTestManager(t, 3<<30)
	err := m.CreateSpaceError("")
	e := errs.As(err)
	if errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(e.Message, "剩余 3.0 GB") || e.Advice == "" {
		t.Fatalf("low space: %v", err)
	}
}

// ==================== capture_policy_windows_test.go ====================
// sdk\platform-tools (or the root folder) reached through a junction: the adb image path the process reports has the
// link resolved, the root's AdbExe does not; both name our adb (ModAVD/ModAVD#135).
func TestCapturePathMatchesThroughJunction(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "sdk-shared", "platform-tools")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	adbReal := filepath.Join(target, "adb.exe")
	other := filepath.Join(target, "AdbWinApi.dll")
	for _, f := range []string{adbReal, other} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "root", "sdk", "platform-tools")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
	t.Cleanup(func() { os.Remove(link) }) // the junction only
	adbLinked := filepath.Join(link, "adb.exe")
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{adbReal, adbLinked, true},
		{adbLinked, adbReal, true},
		{target, link, true},                      // a root folder that is itself a junction
		{strings.ToUpper(adbReal), adbReal, true}, // same name, other case
		{other, adbLinked, false},
		{filepath.Join(target, "missing.exe"), filepath.Join(link, "missing.exe"), false},
		{"", adbLinked, false},
	} {
		if got := capturePathMatches(c.a, c.b); got != c.want {
			t.Errorf("capturePathMatches(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func liveDiagnosticCapture(t *testing.T) (*Manager, win.Process, string) {
	t.Helper()
	r, log := portPlanRoot(t)
	// The manager's warnings say why a switch was not waited for (runtime unreadable, an external capture); a failure
	// prints them. Collected rather than t.Logf: the helper's goroutines may log after the test ends.
	var logMu sync.Mutex
	var managerLog strings.Builder
	m := New(r, logx.New(func(level logx.Level, msg string) {
		logMu.Lock()
		fmt.Fprintf(&managerLog, "%v %s\n", level, msg)
		logMu.Unlock()
	}))
	t.Cleanup(func() {
		if t.Failed() {
			logMu.Lock()
			t.Logf("manager log:\n%s", managerLog.String())
			logMu.Unlock()
		}
	})
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{Index: &six, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	copyTestExe(t, filepath.Join(r.Dir, "tools", "modavd.exe"))
	q := fakeQemu(t, filepath.Join(r.RuntimeSDK(), "emulator", "qemu", "windows-x86_64"), 6, 21060, false, filepath.Join(r.AvdHome(), "mas_6.avd"))
	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{6: q} }
	t.Cleanup(func() { qemuScan = saved })
	gate := filepath.Join(r.Dir, "stream-gate")
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeLogcatStreamEnv, gate)
	if path := m.ensureLogcat(context.Background(), 6); path == "" {
		t.Fatal("capture did not start")
	}
	t.Cleanup(func() {
		q.Kill()
		q.Wait(time.Second)
		waitLogcatTest(t, func() bool { return !m.lockHeld(6, "logcat") })
	})
	return m, q, log
}

func TestDiagnosticCaptureSwitchAndReregisterPreserveOtherClients(t *testing.T) {
	m, _, _ := liveDiagnosticCapture(t)
	ctx := context.Background()
	serial := m.Root.Ports().Serial(6)
	port := strconv.Itoa(m.Root.AdbServerPort())
	for _, enabled := range []bool{true, false} {
		if _, err := m.SetDiagnostics(ctx, 6, enabled); err != nil {
			t.Fatal(err)
		}
		state, err := m.readCaptureState(6)
		if err != nil || state.Enabled != enabled {
			t.Fatalf("capture state = %+v/%v", state, err)
		}
		client, ok := m.ownedCapture(6, state)
		if !ok {
			t.Fatal("owned client identity missing")
		}
		args, err := client.CommandLine()
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Join(args, " ")
		if enabled != strings.Contains(all, "main,system,crash,events,kernel") {
			t.Fatalf("wrong buffers: %s", all)
		}
		if enabled && !strings.Contains(all, "shell su 0 logcat") {
			t.Fatalf("kernel capture is not root: %s", all)
		}
	}
	// Both have the same root adb and serial. Neither is owned by the capture helper: one is a single dump,
	// deliberately held open by the fake, and the other is a user-started stream.
	var foreign []win.Process
	for _, args := range [][]string{
		{"-P", port, "-s", serial, "logcat", "-d", "-b", "all"},
		{"-P", port, "-s", serial, "logcat", "-b", "main"},
	} {
		p, err := win.StartDetached(m.Root.AdbExe(), args, win.StartOptions{Env: m.ADB.Env()})
		if err != nil {
			t.Fatal(err)
		}
		foreign = append(foreign, p)
	}
	t.Cleanup(func() { endProcesses(foreign, time.Second) })
	server := m.privateServerProcess()
	if server.PID == 0 || server.Kill() != nil || !server.Wait(time.Second) {
		t.Fatal("fake private server did not stop")
	}
	startFake(t, m.Root.AdbExe(), "server", m.Root.AdbServerPort())
	var wg sync.WaitGroup
	errors := make(chan error, 2)
	for _, enabled := range []bool{true, false} {
		wg.Add(1)
		go func(enabled bool) { defer wg.Done(); _, err := m.SetDiagnostics(ctx, 6, enabled); errors <- err }(enabled)
	}
	wg.Add(1)
	go func() { defer wg.Done(); m.logcatAfterReregister(serial) }()
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	waitLogcatTest(t, func() bool {
		owned, _ := m.findOwnedLogcatProcesses(serial)
		return len(owned) == 0 && !m.lockHeld(6, "logcat")
	})
	for _, p := range foreign {
		if !p.Alive() {
			t.Fatal("diagnostic switch ended an independent logcat", p.PID)
		}
	}
}

// TestCaptureWaitIgnoresUnreadablePolicy: an unreadable policy reads as off, which the old off capture matches; the
// wait for an on switch must not end there (the CI flake where SetDiagnostics(on) returned with capture still off).
func TestCaptureWaitIgnoresUnreadablePolicy(t *testing.T) {
	m, _, _ := liveDiagnosticCapture(t)
	if _, err := m.persistDiagnostics(context.Background(), 6, true); err != nil {
		t.Fatal(err)
	}
	saved := readOperationalDiagnostics
	t.Cleanup(func() { readOperationalDiagnostics = saved })
	var mu sync.Mutex
	failures := 3
	readOperationalDiagnostics = func(r *root.Root) (map[int]diagnostics.State, error) {
		mu.Lock()
		defer mu.Unlock()
		if failures > 0 {
			failures--
			return nil, os.ErrPermission
		}
		return saved(r)
	}
	// The wait ends on the capture state, not on this bound; the bound is only a hang guard, sized for a slow CI
	// machine where each process scan takes seconds.
	if err := m.waitDiagnosticCapture(context.Background(), 6, 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	state, err := m.readCaptureState(6)
	if err != nil || !state.Enabled {
		t.Fatalf("wait ended before the capture switched on: %+v/%v", state, err)
	}
	if _, ok := m.ownedCapture(6, state); !ok {
		t.Fatal("switched capture is not owned")
	}
}

func TestDelayedGuestPolicyReadsLatestMetadata(t *testing.T) {
	m, _, log := liveDiagnosticCapture(t)
	if _, err := m.persistDiagnostics(context.Background(), 6, true); err != nil {
		t.Fatal(err)
	}
	lock, err := m.Root.LockInstanceConfig(6)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := m.applyDiagnosticGuest(context.Background(), 6); done <- err }()
	// This stands in for an external metadata writer which does not take the instance config lock.
	if err := diagnostics.Set(m.Root, 6, false, time.Now()); err != nil {
		lock.Unlock()
		t.Fatal(err)
	}
	lock.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := m.waitDiagnosticCapture(context.Background(), 6, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var last string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var args []string
		if json.Unmarshal([]byte(line), &args) != nil {
			continue
		}
		text := strings.Join(args, " ")
		if strings.Contains(text, "persist.logd.size 16M") {
			last = text
		}
	}
	if last == "" || strings.Contains(last, "32M") || !strings.Contains(last, "logcat -b all -G 16M") {
		t.Fatalf("stale on policy applied: %s", last)
	}
}

// ==================== capture_review_windows_test.go ====================
func reviewCaptureFixture(t *testing.T) (*Manager, win.Process, string) {
	t.Helper()
	r, adbLog := portPlanRoot(t)
	m := New(r, nil)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	q := fakeQemu(t, filepath.Join(r.RuntimeSDK(), "emulator", "qemu", "windows-x86_64"), i, 21060, false, filepath.Join(r.AvdHome(), "mas_6.avd"))
	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{6: q} }
	t.Cleanup(func() { qemuScan = saved })
	gate := filepath.Join(r.Dir, "stream-gate")
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeLogcatStreamEnv, gate)
	return m, q, adbLog
}

func externalReviewCapture(t *testing.T, m *Manager) win.Process {
	t.Helper()
	p, err := win.StartDetached(m.Root.AdbExe(), logcatArgs(m.Root.AdbServerPort(), m.Root.Ports().Serial(6)), win.StartOptions{Env: m.ADB.Env()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Kill(); p.Wait(time.Second) })
	return p
}

func runReviewCapture(t *testing.T, m *Manager, q win.Process, stderr *bytes.Buffer) chan int {
	t.Helper()
	done := make(chan int, 1)
	go func() {
		done <- runLogcatCapture([]string{m.Root.Dir, "6", strconv.FormatUint(uint64(q.PID), 10), strconv.FormatUint(q.Created, 10)}, stderr, logcatSegmentBytes)
	}()
	t.Cleanup(func() {
		q.Kill()
		q.Wait(time.Second)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("capture did not stop")
		}
	})
	return done
}

func TestExternalCaptureBlocksEnsureAndDiagnosticUpdateImmediately(t *testing.T) {
	m, _, _ := reviewCaptureFixture(t)
	foreign := externalReviewCapture(t, m)
	if got := m.ensureLogcat(context.Background(), 6); got != "" {
		t.Fatal("adopted unknown external output", got)
	}
	on := true
	started := time.Now()
	res, err := m.Update(context.Background(), 6, UpdateRequest{Diagnostics: &on})
	if err != nil || !res.Instance.Diagnostics || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "未接管") {
		t.Fatalf("update=%+v/%v", res, err)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatal("waited for an external capture to switch")
	}
	if !foreign.Alive() || m.lockHeld(6, "logcat") {
		t.Fatal("external capture killed or duplicate helper started")
	}
	clients, err := m.findLogcatProcesses(m.Root.Ports().Serial(6))
	if err != nil || len(clients) != 1 || clients[0].PID != foreign.PID {
		t.Fatalf("clients=%v/%v", clients, err)
	}
}

func TestOwnedReplacementDuringProcessSnapshotIsNotExternal(t *testing.T) {
	m, _, _ := liveDiagnosticCapture(t)
	previous, err := m.readCaptureState(6)
	if err != nil {
		t.Fatal(err)
	}
	saved := logcatListProcesses
	var delayed atomic.Bool
	logcatListProcesses = func(match func(string) bool) ([]win.Process, error) {
		if delayed.CompareAndSwap(false, true) {
			deadline := time.Now().Add(4 * time.Second)
			for {
				current, err := m.readCaptureState(6)
				if err == nil && current.Enabled && current.ClientPID != previous.ClientPID {
					break
				}
				if time.Now().After(deadline) {
					return nil, errors.New("owned helper did not publish its replacement")
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
		return saved(match)
	}
	t.Cleanup(func() { logcatListProcesses = saved })
	enabled := true
	result, err := m.Update(context.Background(), 6, UpdateRequest{Diagnostics: &enabled})
	if err != nil || len(result.Warnings) != 0 {
		t.Fatalf("owned replacement reported as external: %+v/%v", result, err)
	}
	if !delayed.Load() {
		t.Fatal("replacement barrier was not exercised")
	}
}

func TestLogcatChecksAgainImmediatelyBeforeAdbStart(t *testing.T) {
	m, _, _ := reviewCaptureFixture(t)
	if err := m.logcatStartGuard(6); err != nil {
		t.Fatal(err)
	}
	var external win.Process
	var output bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := captureLogcatStarted(ctx, m.Root.AdbExe(), logcatArgs(m.Root.AdbServerPort(), m.Root.Ports().Serial(6)), m.ADB.Env(), &output, func() error {
		external = externalReviewCapture(t, m)
		return m.logcatStartGuard(6)
	}, nil)
	if !errors.Is(err, errLogcatPresent) || !external.Alive() || output.Len() != 0 {
		t.Fatalf("guard=%v, external=%v, bytes=%d", err, external, output.Len())
	}
}

func TestExternalCaptureWinsOwnedPolicyRestartGap(t *testing.T) {
	m, q, _ := reviewCaptureFixture(t)
	var inserted atomic.Bool
	var scans atomic.Int32
	var foreign win.Process
	saved := logcatListProcesses
	logcatListProcesses = func(match func(string) bool) ([]win.Process, error) {
		if scans.Add(1) == 3 { // initial helper discovery, pre-adb guard, then the next policy generation
			foreign = externalReviewCapture(t, m)
			inserted.Store(true)
		}
		return saved(match)
	}
	t.Cleanup(func() { logcatListProcesses = saved })
	var stderr bytes.Buffer
	done := runReviewCapture(t, m, q, &stderr)
	waitLogcatTest(t, func() bool { s, err := m.readCaptureState(6); return err == nil && s.ClientPID != 0 })
	if err := diagnostics.Set(m.Root, 6, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		done <- code // leave completion available to the cleanup
		if code != 0 {
			t.Fatalf("helper=%d: %s", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not yield restart gap to external capture")
	}
	if !inserted.Load() || !foreign.Alive() {
		t.Fatal("external capture was not preserved")
	}
	clients, err := m.findLogcatProcesses(m.Root.Ports().Serial(6))
	if err != nil || len(clients) != 1 || clients[0].PID != foreign.PID {
		t.Fatalf("duplicate after restart: %v/%v", clients, err)
	}
}

func TestUnknownServerObservationDoesNotRestartOrRedump(t *testing.T) {
	m, q, _ := reviewCaptureFixture(t)
	saved := captureServerProcess
	var observations atomic.Int32
	captureServerProcess = func(m *Manager) win.Process {
		if observations.Add(1) == 1 {
			return saved(m)
		}
		return win.Process{} // listener/process observation failed after a known server
	}
	t.Cleanup(func() { captureServerProcess = saved })
	var stderr bytes.Buffer
	runReviewCapture(t, m, q, &stderr)
	waitLogcatTest(t, func() bool { return observations.Load() >= 3 })
	clients, err := m.findLogcatProcesses(m.Root.Ports().Serial(6))
	_, paths := readLogcatSegments(t, m.Root.LogsDir(), 6)
	data, _ := readLogcatSegments(t, m.Root.LogsDir(), 6)
	if err != nil || len(clients) != 1 || len(paths) != 1 || bytes.Count(data, []byte("sequence=000000")) != 1 {
		t.Fatalf("unknown observation restarted: clients=%v files=%v/%v", clients, paths, err)
	}
}

func TestCaptureServerChangesRequireTwoKnownIdentities(t *testing.T) {
	var observed win.Process
	if captureServerChanged(&observed, win.Process{PID: 1, Created: 2}) || captureServerChanged(&observed, win.Process{}) {
		t.Fatal("unknown observation treated as replacement")
	}
	if !captureServerChanged(&observed, win.Process{PID: 1, Created: 3}) {
		t.Fatal("PID reuse was not a replacement")
	}
	if captureServerChanged(&observed, win.Process{PID: 1, Created: 3}) {
		t.Fatal("same server restarted")
	}
	if capturePollInterval < time.Second || capturePollInterval > 2*time.Second {
		t.Fatal("capture polling too dense", capturePollInterval)
	}
}

func TestCaptureParentIdentityRejectsReusedPID(t *testing.T) {
	helper := win.Process{PID: 12, Created: 100}
	for _, client := range []win.Process{{PPID: 12, Created: 99}, {PPID: 12}, {PPID: 13, Created: 101}} {
		if captureChildOf(client, helper) {
			t.Fatalf("impossible or unknown parent relation accepted: %+v", client)
		}
	}
	if !captureChildOf(win.Process{PPID: 12, Created: 100}, helper) || !captureChildOf(win.Process{PPID: 12, Created: 101}, helper) {
		t.Fatal("valid helper child rejected")
	}
}

func TestBadDiagnosticMetadataCapturesAndBuffersOrdinarily(t *testing.T) {
	for _, failure := range []string{"bad-value", "unreadable"} {
		t.Run(failure, func(t *testing.T) {
			m, q, adbLog := reviewCaptureFixture(t)
			if failure == "bad-value" {
				if err := m.Root.EditInstanceMeta(0, func(meta *jsonord.Obj) error { meta.Set("diagnostics", jsonord.NewString("bad")); return nil }); err != nil {
					t.Fatal(err)
				}
			} else {
				saved := readOperationalDiagnostics
				readOperationalDiagnostics = func(*root.Root) (map[int]diagnostics.State, error) { return nil, os.ErrPermission }
				t.Cleanup(func() { readOperationalDiagnostics = saved })
			}
			var warnings logx.Collector
			m = m.withLog(warnings.Sink())
			for n := 0; n < 3; n++ {
				if _, err := m.applyDiagnosticGuest(context.Background(), 6); err != nil {
					t.Fatal(err)
				}
			}
			if got := warnings.Messages(); len(got) != 1 {
				t.Fatalf("repeated warnings=%v", got)
			}
			var stderr bytes.Buffer
			done := runReviewCapture(t, m, q, &stderr)
			waitLogcatTest(t, func() bool {
				state, err := m.readCaptureState(6)
				return err == nil && !state.Enabled && state.ClientPID != 0
			})
			waitLogcatTest(t, func() bool {
				data, _ := readLogcatSegments(t, m.Root.LogsDir(), 6)
				return bytes.Contains(data, []byte("sequence="))
			})
			q.Kill()
			q.Wait(time.Second)
			select {
			case code := <-done:
				done <- code
				if code != 0 {
					t.Fatalf("capture failed=%d %s", code, stderr.String())
				}
			case <-time.After(3 * time.Second):
				t.Fatal("helper stuck")
			}
			if strings.Count(stderr.String(), "诊断策略读不了") != 1 {
				t.Fatalf("helper warning episode=%s", stderr.String())
			}
			raw, _ := os.ReadFile(adbLog)
			if !bytes.Contains(raw, []byte("logcat -b all -G 16M")) || bytes.Contains(raw, []byte("-G 32M")) {
				t.Fatalf("ordinary buffers not applied: %s", raw)
			}
			data, _ := readLogcatSegments(t, m.Root.LogsDir(), 6)
			if !bytes.Contains(data, []byte("sequence=")) {
				t.Fatal("bad metadata dropped logcat")
			}
		})
	}
}

// ==================== check_accel_windows_test.go ====================
const accelFakeEnv = "MODAVD_TEST_ACCEL_FAKE"

type accelFakeResult struct {
	Code   int    `json:"code"`
	Output string `json:"output"`
}

type accelFakeConfig struct {
	Calls   string                     `json:"calls"`
	Results map[string]accelFakeResult `json:"results"`
}

// init runs in a copy of this test binary placed as emulator.exe (the classic
// engine's probe) or emulator-check.exe (the new engine's): it records the call
// and answers as configured. The real launcher is never run.
func init() {
	path := os.Getenv(accelFakeEnv)
	if path == "" {
		return
	}
	switch strings.ToLower(filepath.Base(os.Args[0])) {
	case "emulator.exe", "emulator-check.exe":
	default:
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		os.Exit(90)
	}
	var cfg accelFakeConfig
	if json.Unmarshal(b, &cfg) != nil {
		os.Exit(91)
	}
	key := strings.ToLower(filepath.Clean(os.Args[0]))
	res, ok := cfg.Results[key]
	if !ok {
		os.Exit(92)
	}
	if f, err := os.OpenFile(cfg.Calls, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		f.WriteString(key + "\n")
		f.Close()
	}
	os.Stdout.WriteString(res.Output)
	os.Exit(res.Code)
}

// TestCheckAccelerationProbesEachEngine: Check probes each engine with its own
// program (the classic launcher's -accel-check, the new engine's
// emulator-check.exe accel) and caches the results apart (the same probe and
// cache as the boot precheck); the preview variable no longer changes that.
func TestCheckAccelerationProbesEachEngine(t *testing.T) {
	m, _ := opsTestManager(t)
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	classicExe := m.Root.EmulatorExe()
	nextExe := m.prechecker().AccelCheckExe(spec)
	copyTestExe(t, classicExe)
	copyTestExe(t, nextExe)
	classicKey := strings.ToLower(filepath.Clean(classicExe))
	nextKey := strings.ToLower(filepath.Clean(nextExe))

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "accel.json")
	calls := filepath.Join(dir, "calls")
	writeCfg := func(classic, next accelFakeResult) {
		t.Helper()
		b, err := json.Marshal(accelFakeConfig{Calls: calls, Results: map[string]accelFakeResult{
			classicKey: classic,
			nextKey:    next,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	readCalls := func() []string {
		t.Helper()
		b, err := os.ReadFile(calls)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(b))
	}
	resetCalls := func() {
		t.Helper()
		if err := os.Remove(calls); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	cached := func() (classic, next precheck.AccelResult, classicOK, nextOK bool) {
		classic, classicOK = precheck.CachedAccelForTest(m.Root.Dir, engine.Classic)
		next, nextOK = precheck.CachedAccelForTest(m.Root.Dir, engine.Next)
		return
	}

	// The Vulkan probe is not what this test checks; keep it to a quick stand-in.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(precheck.SetVulkanProbeArgvForTest(func() ([]string, error) {
		return []string{exe, "-test.run=^TestVulkanProbeHelperProcess$"}, nil
	}))

	t.Setenv("MODAVD_TEST_VKPROBE_CHILD", "1")
	t.Setenv(accelFakeEnv, cfgPath)
	t.Setenv(engine.PreviewEnv, "1")
	ctx := context.Background()
	fail := accelFakeResult{Code: 1, Output: "accel:\r\n-1\r\nWHPX is not installed\r\naccel\r\n"}
	pass := accelFakeResult{Code: 0, Output: "accel:\r\n0\r\nWHPX(10.0.26200) is installed and usable.\r\naccel\r\n"}

	// Classic fails, the new engine passes: the check's own item is the new
	// engine's (new instances are Android 17), and each result sits in its own
	// cache entry.
	writeCfg(fail, pass)
	res, err := m.Check(ctx, CheckOptions{Refresh: true})
	if err != nil {
		t.Fatal(err)
	}
	var accel CheckItem
	for _, it := range res.Items {
		if it.ID == "acceleration" {
			accel = it
		}
	}
	if accel.OK == nil || !*accel.OK {
		t.Fatalf("the check's acceleration item is not the new engine's success: %+v", accel)
	}
	if got := readCalls(); len(got) != 2 || got[0] == got[1] {
		t.Fatalf("calls = %v, want both probes once", got)
	}
	classic, next, classicOK, nextOK := cached()
	if !classicOK || classic.OK {
		t.Fatalf("classic cache = %+v (%v), want the failure", classic, classicOK)
	}
	if !nextOK || !next.OK {
		t.Fatalf("next cache = %+v (%v), want the success", next, nextOK)
	}

	// The other way round: only the new engine's result changes.
	resetCalls()
	writeCfg(pass, fail)
	if _, err := m.Check(ctx, CheckOptions{Refresh: true}); err != nil {
		t.Fatal(err)
	}
	classic, next, _, _ = cached()
	if !classic.OK || next.OK {
		t.Fatalf("classic = %+v, next = %+v; want success and failure", classic, next)
	}

	// Preview variable off: the new engine is still probed; the variable changes nothing.
	resetCalls()
	t.Setenv(engine.PreviewEnv, "0")
	if _, err := m.Check(ctx, CheckOptions{Refresh: true}); err != nil {
		t.Fatal(err)
	}
	if got := readCalls(); len(got) != 2 || got[0] == got[1] {
		t.Fatalf("preview variable off calls = %v, want both probes once", got)
	}
}

// ==================== check_image_choice_windows_test.go ====================
// The real Check on roots with each system image on disk. New instances are
// Android 17 only: the required rows are the new engine's, and the Android 14
// image is required only while a classic instance exists. Only Windows runs the
// new engine, so these need the real manager entry and live here.

// imageChoiceManager lays out a root with adb, the classic emulator and, when nextEngine, the new engine; the images
// are what the flags say. Both engines' acceleration probes are answered from the cache, so no program is started.
func imageChoiceManager(t *testing.T, classicImg, nextImg, nextEngine bool) *Manager {
	t.Helper()
	m, _ := opsTestManager(t)
	r := m.Root
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	p := root.CurrentPlatform()
	if nextEngine {
		writeNextEngine(t, r, spec)
	}
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "platform-tools", p.ADB), "MZ")
	emuDir := filepath.Join(r.RuntimeSDK(), "emulator")
	writeTestFile(t, filepath.Join(emuDir, p.Emulator), "MZ")
	writeTestFile(t, filepath.Join(emuDir, "qemu", p.QemuDir, p.QEMU), "MZ")
	writeTestFile(t, filepath.Join(emuDir, "qemu", p.QemuDir, p.QEMUHeadless), root.SelfBuiltMark)
	writeTestFile(t, filepath.Join(emuDir, root.EngineProps), "Pkg.Revision=1.2.3\nPkg.BuildId=mas-99\n")
	image := func(dir string) {
		for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
			writeTestFile(t, filepath.Join(r.RuntimeSDK(), dir, f), "x")
		}
	}
	if classicImg {
		image(p.SystemImageDir)
	}
	if nextImg {
		image(spec.ImageSysdir)
	}
	pass := precheck.AccelResult{OK: true, Detail: "WHPX(10.0.26200) is installed and usable."}
	precheck.SetAccelCacheForTest(r.Dir, engine.Classic, pass)
	precheck.SetAccelCacheForTest(r.Dir, engine.Next, pass)
	t.Cleanup(func() {
		precheck.ClearAccelCacheForTest(r.Dir, engine.Classic)
		precheck.ClearAccelCacheForTest(r.Dir, engine.Next)
	})
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(precheck.SetVulkanProbeArgvForTest(func() ([]string, error) {
		return []string{exe, "-test.run=^TestVulkanProbeHelperProcess$"}, nil
	}))
	t.Setenv("MODAVD_TEST_VKPROBE_CHILD", "1")
	return m
}

type imageCheck struct {
	res    *CheckResult
	byID   map[string]CheckItem
	byKind map[string]EngineCheck
	raw    string
}

func runImageCheck(t *testing.T, m *Manager) imageCheck {
	t.Helper()
	res, err := m.Check(context.Background(), CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := imageCheck{res: res, byID: map[string]CheckItem{}, byKind: map[string]EngineCheck{}}
	for _, it := range res.Items {
		c.byID[it.ID] = it
	}
	for _, e := range res.EngineChecks {
		c.byKind[e.Kind] = e
	}
	b, _ := json.Marshal(res)
	c.raw = string(b)
	return c
}

// otherBlockers are blocking items that failed for reasons of the machine running the test (a full disk), which
// the verdicts below must not depend on.
func (c imageCheck) otherBlockers() bool {
	for _, it := range c.res.Items {
		if it.ID != "components" && it.Blocking && it.OK != nil && !*it.OK {
			return true
		}
	}
	return false
}

func (c imageCheck) wantReady(t *testing.T, want bool) {
	t.Helper()
	if c.otherBlockers() {
		t.Logf("a host item fails here, the verdict is judged on the components item only")
		return
	}
	if c.res.Ready != want {
		t.Errorf("ready = %v, want %v: %s", c.res.Ready, want, c.raw)
	}
}

// createClassic makes a classic instance (files only) in m's root.
func createClassic(t *testing.T, m *Manager) {
	t.Helper()
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true}); err != nil {
		t.Fatal(err)
	}
}

// setAccelResults replaces the cached acceleration answers of the two engines of m's root (imageChoiceManager cleans up).
func setAccelResults(m *Manager, classic, next precheck.AccelResult) {
	precheck.SetAccelCacheForTest(m.Root.Dir, engine.Classic, classic)
	precheck.SetAccelCacheForTest(m.Root.Dir, engine.Next, next)
}

var (
	accelPass = precheck.AccelResult{OK: true, Detail: "WHPX(10.0.26200) is installed and usable."}
	accelFail = precheck.AccelResult{OK: false, Detail: "WHPX is not installed"}
)

func imageRow(t *testing.T, c CheckResult, id string) (ComponentStatus, bool) {
	t.Helper()
	for _, x := range c.Components {
		if x.ID == id {
			return x, true
		}
	}
	return ComponentStatus{}, false
}

// TestCheckRequiresTheNewEnginesImage: with no instance at all, the required rows are the new engine's. The Android 14
// image is neither required nor listed, whether it is on disk or not.
func TestCheckRequiresTheNewEnginesImage(t *testing.T) {
	for _, c := range []struct {
		name                string
		classicImg, nextImg bool
		ready               bool
	}{
		{"neither image", false, false, false},
		{"Android 17 only", false, true, true},
		{"Android 14 only does not count", true, false, false},
		{"both", true, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := imageChoiceManager(t, c.classicImg, c.nextImg, true)
			got := runImageCheck(t, m)
			got.wantReady(t, c.ready)
			it := got.byID["components"]
			if c.nextImg {
				if it.OK == nil || !*it.OK {
					t.Errorf("components = %+v", it)
				}
			} else if it.OK == nil || *it.OK || !strings.Contains(it.Reason, root.NextSystemImageName) {
				t.Errorf("components = %+v, want the missing API 37 image", it)
			}
			if _, ok := imageRow(t, *got.res, "classic-system-image"); ok {
				t.Errorf("the classic image is a required row without a classic instance: %s", got.raw)
			}
			si := got.res.SystemImage
			if si == nil || si.Choice || len(si.Images) != 1 || si.Images[0].Kind != root.NextEngineName ||
				si.Images[0].Installed != c.nextImg {
				t.Errorf("system_image = %+v", si)
			}
		})
	}
}

// TestCheckClassicImageOnlyWithAClassicInstance: the Android 14 image is required (and named) only while a classic
// instance exists. Missing, it says it is no longer downloaded; nothing offers a fetch for it.
func TestCheckClassicImageOnlyWithAClassicInstance(t *testing.T) {
	t.Run("classic instance, image missing", func(t *testing.T) {
		m := imageChoiceManager(t, false, true, true)
		createClassic(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, false)
		row, ok := imageRow(t, *got.res, "classic-system-image")
		if !ok || row.Installed || row.Name != root.SystemImageName {
			t.Fatalf("classic image row = %+v, %v: %s", row, ok, got.raw)
		}
		it := got.byID["components"]
		if it.OK == nil || *it.OK {
			t.Errorf("components = %+v", it)
		}
		if it.Advice != root.ClassicImageMissing {
			t.Errorf("advice = %q, want %q", it.Advice, root.ClassicImageMissing)
		}
		if strings.Contains(it.Advice, "components fetch") || strings.Contains(it.Advice, "下载组件") {
			t.Errorf("the retired image still offers a download: %q", it.Advice)
		}
		si := got.res.SystemImage
		if si == nil || si.Choice || len(si.Images) != 2 ||
			si.Images[0].Kind != root.NextEngineName || !si.Images[0].Installed ||
			si.Images[1].Kind != root.ClassicEngineName || si.Images[1].Installed {
			t.Errorf("system_image = %+v", si)
		}
	})
	t.Run("classic instance, image there", func(t *testing.T) {
		m := imageChoiceManager(t, true, true, true)
		createClassic(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, true)
		if row, ok := imageRow(t, *got.res, "classic-system-image"); !ok || !row.Installed {
			t.Errorf("classic image row = %+v, %v", row, ok)
		}
	})
	t.Run("only a next instance: no classic row", func(t *testing.T) {
		m := imageChoiceManager(t, false, true, true)
		nextInstance(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, true)
		if _, ok := imageRow(t, *got.res, "classic-system-image"); ok {
			t.Errorf("the classic image is required with no classic instance: %s", got.raw)
		}
	})
}

// TestCheckClassicOnlyRootIsReady: Ready says whether the instances of the folder can start. A folder with only
// classic instances whose Android 14 image is there is ready without the Android 17 image; what a new instance lacks
// is a hint, not a blocker. A Next instance (or none yet) needs the Android 17 image.
func TestCheckClassicOnlyRootIsReady(t *testing.T) {
	t.Run("classic instance, only the Android 14 image", func(t *testing.T) {
		m := imageChoiceManager(t, true, false, true)
		createClassic(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, true)
		if it := got.byID["components"]; it.OK == nil || !*it.OK {
			t.Errorf("components = %+v", it)
		}
		hint, ok := got.byID["new-instance"]
		if !ok || hint.OK == nil || *hint.OK || hint.Blocking || !strings.Contains(hint.Reason, root.NextSystemImageName) ||
			!strings.Contains(hint.Advice, "components fetch --engine next") {
			t.Errorf("new-instance hint = %+v, %v", hint, ok)
		}
		if e := got.byKind[root.ClassicEngineName]; !e.Ready {
			t.Errorf("classic engine check = %+v", e)
		}
	})
	t.Run("classic instance, both images: no hint", func(t *testing.T) {
		m := imageChoiceManager(t, true, true, true)
		createClassic(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, true)
		if _, ok := got.byID["new-instance"]; ok {
			t.Errorf("a hint with the Android 17 image there: %s", got.raw)
		}
	})
	t.Run("mixed root: Next still needs its own image", func(t *testing.T) {
		m := imageChoiceManager(t, true, false, true)
		createClassic(t, m)
		nextInstance(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, true)
		if _, ok := got.byID["new-instance"]; ok {
			t.Errorf("the image is missing for an existing instance, not just for creation: %s", got.raw)
		}
		if !got.byKind[root.ClassicEngineName].Ready || got.byKind[root.NextEngineName].Ready {
			t.Errorf("only Classic can boot: %s", got.raw)
		}
	})
}

// TestCheckAccelerationIsTheNewEngines: the root check is about new Next instances now, so its acceleration item is
// the new engine's probe; the classic gate keeps its own.
func TestCheckAccelerationIsTheNewEngines(t *testing.T) {
	for _, c := range []struct {
		name          string
		classic, next precheck.AccelResult
	}{
		{"new engine passes, classic fails", accelFail, accelPass},
		{"new engine fails, classic passes", accelPass, accelFail},
		{"both pass", accelPass, accelPass},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := imageChoiceManager(t, true, true, true)
			setAccelResults(m, c.classic, c.next)
			got := runImageCheck(t, m)
			want := precheck.AccelItem(c.next)
			if acc := got.byID["acceleration"]; !reflect.DeepEqual(acc, want) {
				t.Errorf("acceleration = %+v, want %+v", acc, want)
			}
			if got.res.Ready != c.next.OK {
				t.Errorf("ready = %v, want %v: %s", got.res.Ready, c.next.OK, got.raw)
			}
			if e := got.byKind[root.ClassicEngineName]; e.Ready != c.classic.OK {
				t.Errorf("classic gate = %+v", e)
			}
		})
	}
}

// TestCheckBrokenNextMarkerStillListsItsRows: with the marker not matching its files the emulator item fails, but the
// component rows are still the new engine's: a broken engine does not bring the Android 14 choice back.
func TestCheckBrokenNextMarkerStillListsItsRows(t *testing.T) {
	m := imageChoiceManager(t, false, true, true)
	spec, _ := engine.For(engine.Next)
	launcher := filepath.Join(m.Root.RuntimeSDK(), "emulator", spec.Dir, spec.Launcher)
	writeTestFile(t, launcher, "MZ changed after the marker was written")
	got := runImageCheck(t, m)
	if got.res.Ready {
		t.Errorf("ready with an engine whose marker does not match: %s", got.raw)
	}
	si := got.res.SystemImage
	if si == nil || si.Choice || len(si.Images) != 1 || si.Images[0].Kind != root.NextEngineName {
		t.Errorf("system_image = %+v", si)
	}
	if em := got.byKind[root.NextEngineName]; em.Ready || len(em.Missing) != 0 {
		t.Errorf("next gate = %+v: its files are all there, its emulator item is what fails", em)
	}
}

// TestCheckEveryEntryCounts: the check reads the disk, not the way the image came: Android 17 put there by a file copy
// (what any download entry ends in) is the same as one the component page fetched.
func TestCheckEveryEntryCounts(t *testing.T) {
	m := imageChoiceManager(t, false, false, true)
	before := runImageCheck(t, m)
	before.wantReady(t, false)
	spec, _ := engine.For(engine.Next)
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir, f), "x")
	}
	after := runImageCheck(t, m)
	after.wantReady(t, true)
	if it := after.byID["components"]; it.OK == nil || !*it.OK {
		t.Errorf("components = %+v", it)
	}
}

// Use the actual Check on a Classic-only folder. The Next probes stay
// visible as hints, without misleading the existing Classic boot gate or
// claiming that present components need to be fetched.
func TestCheckClassicOnlyScopesNextDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		brokenMarker, accelFail, noImage bool
	}{
		{name: "untrusted marker", brokenMarker: true},
		{name: "failed acceleration probe", accelFail: true},
		{name: "each of the three hints is distinct", brokenMarker: true, accelFail: true, noImage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := imageChoiceManager(t, true, !tc.noImage, true)
			createClassic(t, m)
			spec, _ := engine.For(engine.Next)
			if tc.brokenMarker {
				writeTestFile(t, filepath.Join(m.Root.EngineEmulatorDir(), spec.Launcher), "MZ marker no longer matches")
			}
			if tc.accelFail {
				setAccelResults(m, accelPass, accelFail)
			}
			got := runImageCheck(t, m)
			got.wantReady(t, true)
			if !got.byKind[root.ClassicEngineName].Ready || got.byKind[root.NextEngineName].Ready {
				t.Fatalf("independent engine verdicts: %s", got.raw)
			}
			for id, want := range map[string]bool{
				"emulator-next": tc.brokenMarker, "acceleration-next": tc.accelFail, "new-instance": tc.noImage,
			} {
				it, found := got.byID[id]
				if found != want || found && (it.OK == nil || *it.OK || it.Blocking || it.Reason == "" || it.Advice == "") {
					t.Errorf("%s = %+v (found %t), want nonblocking failure %t", id, it, found, want)
				}
			}
			if it := got.byID["acceleration-next"]; strings.Contains(it.Reason, "模拟器不能开机") {
				t.Errorf("Next warning wrongly says ModAVD cannot boot: %+v", it)
			}
		})
	}
}

// Either healthy engine keeps the mixed root usable, but does not make
// the other engine's own launcher and acceleration checks pass.
func TestCheckMixedRootChecksBothEngines(t *testing.T) {
	for _, tc := range []struct {
		name               string
		badBuild, badAccel engine.Kind
	}{
		{name: "both pass"},
		{name: "classic build fails", badBuild: engine.Classic},
		{name: "classic acceleration fails", badAccel: engine.Classic},
		{name: "Next build fails", badBuild: engine.Next},
		{name: "Next acceleration fails", badAccel: engine.Next},
		{name: "both independently fail", badBuild: engine.Classic, badAccel: engine.Next},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := imageChoiceManager(t, true, true, true)
			createClassic(t, m)
			nextInstance(t, m)
			spec, _ := engine.For(engine.Next)
			switch tc.badBuild {
			case engine.Classic:
				writeTestFile(t, m.Root.QemuHeadlessExe(), "MZ unmarked Classic")
			case engine.Next:
				writeTestFile(t, filepath.Join(m.Root.EngineEmulatorDir(), spec.Launcher), "MZ new launcher; old marker")
			}
			switch tc.badAccel {
			case engine.Classic:
				setAccelResults(m, accelFail, accelPass)
			case engine.Next:
				setAccelResults(m, accelPass, accelFail)
			}
			got := runImageCheck(t, m)
			classic := tc.badBuild != engine.Classic && tc.badAccel != engine.Classic
			next := tc.badBuild != engine.Next && tc.badAccel != engine.Next
			wantReady := classic || next
			for id, want := range map[string]bool{
				"emulator-classic":     tc.badBuild != engine.Classic,
				"acceleration-classic": tc.badAccel != engine.Classic,
				"emulator":             tc.badBuild != engine.Next,
				"acceleration":         tc.badAccel != engine.Next,
			} {
				it, ok := got.byID[id]
				blocking := want || !wantReady
				if !ok || it.OK == nil || *it.OK != want || it.Blocking != blocking {
					t.Errorf("%s = %+v, want ok=%t blocking=%t", id, it, want, blocking)
				}
			}
			if got.res.Ready != wantReady {
				t.Errorf("mixed root ready=%t, want %t: %s", got.res.Ready, wantReady, got.raw)
			}
			if _, failed := precheck.FirstBlockingFailure(got.res.Items); failed == wantReady {
				t.Errorf("legacy blocking items contradict root readiness: %s", got.raw)
			}
			for _, k := range []engine.Kind{engine.Classic, engine.Next} {
				e := got.byKind[string(k)]
				want := tc.badBuild != k && tc.badAccel != k
				if e.Ready != want {
					t.Errorf("%s independent ready=%t, want %t: %s", k, e.Ready, want, got.raw)
				}
			}
		})
	}
}

// A missing engine-check executable is an incomplete package, not a
// failed hardware test. The component hint covers both absence cases.
func TestCheckClassicOnlyMissingNextProbeIsAComponentHint(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		nextImage, nextInstalled bool
	}{
		{name: "no Next package"},
		{name: "only the Next probe is missing", nextImage: true, nextInstalled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := imageChoiceManager(t, true, tc.nextImage, tc.nextInstalled)
			createClassic(t, m)
			if tc.nextInstalled {
				spec, _ := engine.For(engine.Next)
				if err := os.Remove(m.prechecker().AccelCheckExe(spec)); err != nil {
					t.Fatal(err)
				}
			}
			got := runImageCheck(t, m)
			if !got.res.Ready || !got.byKind[root.ClassicEngineName].Ready || got.byKind[root.NextEngineName].Ready {
				t.Fatalf("Classic should be usable but not Next: %s", got.raw)
			}
			hint, found := got.byID["new-instance"]
			if !found || hint.Blocking || hint.OK == nil || *hint.OK || !strings.Contains(hint.Reason, root.EmulatorName) ||
				!strings.Contains(hint.Advice, map[bool]string{false: root.NextPackageAdvice, true: root.NextRepairAdvice}[tc.nextInstalled]) {
				t.Errorf("expected only the incomplete package component hint: %+v", hint)
			}
			if tc.nextImage && strings.Contains(hint.Advice, "components fetch") {
				t.Errorf("a missing probe requires the full package, not a component download: %+v", hint)
			}
			for _, id := range []string{"emulator-next", "acceleration-next"} {
				if _, found := got.byID[id]; found {
					t.Errorf("duplicate diagnostic %q for an incomplete package: %s", id, got.raw)
				}
			}
		})
	}
}

func TestCheckMixedComponentsMatchEngineGates(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		classicOK, nextOK, noSharedADB bool
	}{
		{name: "Classic image absent", nextOK: true},
		{name: "Next image absent", classicOK: true},
		{name: "both images absent"},
		{name: "both images but no shared platform tools", classicOK: true, nextOK: true, noSharedADB: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := imageChoiceManager(t, tc.classicOK, tc.nextOK, true)
			createClassic(t, m)
			nextInstance(t, m)
			if tc.noSharedADB {
				adb := filepath.Join(m.Root.RuntimeSDK(), "platform-tools", root.CurrentPlatform().ADB)
				if err := os.Remove(adb); err != nil {
					t.Fatal(err)
				}
			}
			got := runImageCheck(t, m)
			classic, next := tc.classicOK && !tc.noSharedADB, tc.nextOK && !tc.noSharedADB
			wantReady := classic || next
			if got.res.Ready != wantReady || got.byKind[root.ClassicEngineName].Ready != classic ||
				got.byKind[root.NextEngineName].Ready != next {
				t.Fatalf("mixed root ready=%t, want=%t, classic=%t and next=%t: %s", got.res.Ready, wantReady, classic, next, got.raw)
			}
			// The legacy aggregate components line remains visible, but
			// consumers of that line must not block a healthy engine.
			if it := got.byID["components"]; it.OK == nil || *it.OK || it.Blocking == wantReady {
				t.Errorf("combined components should fail with blocking=%t: %+v", !wantReady, it)
			}
		})
	}
}

func TestCheckUnknownEngineDoesNotAssumeMixedRoot(t *testing.T) {
	m := imageChoiceManager(t, false, true, true)
	inst, err := m.Create(t.Context(), CreateRequest{filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Root.EditInstanceMeta(inst.Index, func(meta *jsonord.Obj) error {
		meta.Set("engine", jsonord.NewString("unknown-fixture"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	nextInstance(t, m)
	got := runImageCheck(t, m)
	if got.res.Ready || !got.byKind[root.NextEngineName].Ready {
		t.Fatalf("unknown registration does not imply a second supported engine: %s", got.raw)
	}
}

// ==================== clone_test.go ====================
// fakeCloneQemuImg stands in for qemu-img (nothing is started): info answers from backing (by file base name),
// convert writes the target, rebase fails when rebaseCode is not 0. calls records every run.
type fakeCloneQemuImg struct {
	mu         sync.Mutex
	backing    map[string]string // base name -> backing-filename
	snapshots  map[string]bool
	rebaseCode int
	calls      [][]string
}

func (f *fakeCloneQemuImg) run(_ *Manager, _ context.Context, _ time.Duration, args ...string) ([]byte, []byte, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string(nil), args...))
	switch args[0] {
	case "info":
		img := args[len(args)-1]
		b := f.backing[filepath.Base(img)]
		snaps := "[]"
		if f.snapshots[filepath.Base(img)] {
			snaps = `[{"id":"1"}]`
		}
		js := fmt.Sprintf(`{"format":"qcow2","virtual-size":1024,"backing-filename":%q,"backing-filename-format":"qcow2","snapshots":%s}`,
			b, snaps)
		return []byte(js), nil, 0, nil
	case "convert":
		if err := os.WriteFile(args[len(args)-1], []byte("flattened"), 0o644); err != nil {
			return nil, nil, 0, err
		}
		return nil, nil, 0, nil
	case "rebase":
		return nil, []byte("rebase says no"), f.rebaseCode, nil
	}
	return nil, []byte("unexpected"), 1, nil
}

func (f *fakeCloneQemuImg) ran(verb string) [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [][]string
	for _, c := range f.calls {
		if c[0] == verb {
			out = append(out, c)
		}
	}
	return out
}

// cloneTestSetup is a test root (never the real one) with a next instance 0 holding a small fake instance directory,
// a fake qemu-img and plenty of fake free space. New instances are Android 17 only, and copying a classic one is
// refused (TestCloneRefusesClassic).
func cloneTestSetup(t *testing.T) (*Manager, *fakeCloneQemuImg, *avd.Instance) {
	t.Helper()
	m, _ := opsTestManager(t)
	// Clone tests expect indexes 1 and 2. Keep their ports off the default instance range.
	writeTestFile(t, filepath.Join(m.Root.Dir, root.MetadataFile),
		`{"portBase": 21000, "adbServerPort": 21099, "scriptAdbServerPort": 21098}`)
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, m.Root, spec)
	zero := 0
	if _, err := m.Create(context.Background(), CreateRequest{Engine: engine.Next, filesOnly: true, Index: &zero, Title: "源实例"}); err != nil {
		opsSkipIfNotImplemented(t, err)
		t.Fatal(err)
	}
	in, err := m.instance(0)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"userdata.img":             "base",
		"userdata.img.qcow2":       strings.Repeat("game data ", 1000),
		"cache.img.qcow2":          "cache",
		"system.img.qcow2":         "system overlay",
		"encryptionkey.img":        "key",
		"encryptionkey.img.qcow2":  "key overlay",
		"hardware-qemu.ini":        `disk.dataPartition.path = C:\elsewhere\mas_0.avd\userdata.img`,
		"emu-launch-params.txt":    "mas_0",
		"multiinstance.lock":       "",
		"config.ini.modavd-99.tmp": "dead writer",
		filepath.Join("snapshots", "default_boot", "ram.img"): "ram",
		filepath.Join("data", "misc", "pstore", "pstore.bin"): "pstore",
	} {
		writeTestFile(t, filepath.Join(in.Dir, name), content)
	}
	if err := m.Root.EditInstanceMeta(0, func(o *jsonord.Obj) error {
		o.Set("sound", jsonord.NewBool(true))
		o.Set("bridge", jsonord.NewBool(true))
		o.Set(bosskey.MetaKey, jsonord.NewString("Ctrl+Alt+0"))
		o.Set("diagnostics", jsonord.NewBool(false))
		o.Set("initialized", jsonord.NewBool(true))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir, "encryptionkey.img")
	writeTestFile(t, key, "SDK key")
	fake := &fakeCloneQemuImg{backing: map[string]string{"userdata.img.qcow2": "userdata.img", "encryptionkey.img.qcow2": key}}
	savedRun, savedFree := cloneRunQemuImg, cloneDiskFree
	cloneRunQemuImg = fake.run
	cloneDiskFree = func(string) (uint64, error) { return 1 << 40, nil }
	t.Cleanup(func() { cloneRunQemuImg, cloneDiskFree = savedRun, savedFree })
	return m, fake, in
}

// nothingOf1: no trace of instance 1 (the clone's index) is left: files, metadata, lock files.
func nothingOf1(t *testing.T, m *Manager, label string) {
	t.Helper()
	if left := provision.Leftovers(m.Root, 1); len(left) != 0 {
		t.Errorf("%s: left %v", label, left)
	}
	for _, kind := range []string{"create", "stop"} {
		if fileOrDirExists(m.lockPath(1, kind)) {
			t.Errorf("%s: lock file %s left", label, kind)
		}
	}
}

// nextCloneSetup: cloneTestSetup's manager with a next instance (files only)
// beside the classic one, and that instance's image directory.
func nextCloneSetup(t *testing.T) (m *Manager, fake *fakeCloneQemuImg, i int, dir, imageDir string) {
	t.Helper()
	m, fake, _ = cloneTestSetup(t)
	i = nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	return m, fake, i, in.Dir, filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir)
}

// TestCloneNextKeepsKeydisk: the new engine's key disk is copied whole, with
// its backing to the image directory (never flattened or rebased); the data
// disk's own relative chain stays as it is; the copy keeps the engine and gets
// its own identity keys.
func TestCloneNextKeepsKeydisk(t *testing.T) {
	m, fake, i, dir, imageDir := nextCloneSetup(t)
	keyImage := filepath.Join(imageDir, "encryptionkey.img")
	writeTestFile(t, keyImage, "the root key image")
	keyOverlay := filepath.Join(dir, "encryptionkey.img.qcow2")
	writeTestFile(t, keyOverlay, strings.Repeat("key overlay ", 100))
	writeTestFile(t, filepath.Join(dir, "userdata.img.qcow2"), strings.Repeat("data overlay ", 100))
	const logical = 64 << 20
	sparseTestFile(t, filepath.Join(dir, "userdata.img"), logical, map[int64][]byte{
		0:              []byte("header"),
		8 << 20:        bytes.Repeat([]byte("data "), 1024),
		logical - 4096: []byte("tail"),
	})
	fake.backing["userdata.img.qcow2"] = "userdata.img"
	fake.backing["encryptionkey.img.qcow2"] = keyImage
	keyBefore := fileHash(t, keyOverlay)
	overlayBefore := fileHash(t, filepath.Join(dir, "userdata.img.qcow2"))

	res, err := m.Clone(context.Background(), i, CloneRequest{})
	if err != nil {
		t.Fatal(err)
	}
	dst := res.Instance.Path
	if res.Instance.Engine != string(engine.Next) {
		t.Errorf("copy engine = %q, want next", res.Instance.Engine)
	}
	if got := fileHash(t, filepath.Join(dst, "encryptionkey.img.qcow2")); got != keyBefore {
		t.Errorf("the key disk changed: %x != %x", got, keyBefore)
	}
	if got := fileHash(t, filepath.Join(dst, "userdata.img.qcow2")); got != overlayBefore {
		t.Errorf("the data overlay changed (its backing must stay relative): %x != %x", got, overlayBefore)
	}
	if fi, err := os.Stat(filepath.Join(dst, "userdata.img")); err != nil || fi.Size() != logical {
		t.Errorf("the sparse data disk copy: %v %v", fi, err)
	} else if got := clonetree.Occupied(filepath.Join(dst, "userdata.img"), logical); got >= logical/4 {
		t.Errorf("the data disk copy occupies %d of %d: not sparse", got, logical)
	}
	if calls := fake.ran("convert"); len(calls) != 0 {
		t.Errorf("a disk was flattened: %v", calls)
	}
	if calls := fake.ran("rebase"); len(calls) != 0 {
		t.Errorf("a backing was rewritten: %v", calls)
	}
	if k, ok := engine.Of(m.Root.InstanceMeta(res.Instance.Index)); !ok || k != engine.Next {
		t.Errorf("copy metadata engine = %q, %v", k, ok)
	}
	cfg, err := avd.ReadIni(avd.ConfigPath(m.Root, res.Instance.Index))
	if err != nil {
		t.Fatal(err)
	}
	name := root.AvdName(res.Instance.Index)
	if cfg.Value("avd.id") != name || cfg.Value("avd.name") != name {
		t.Errorf("copy identity: avd.id=%q avd.name=%q, want %s", cfg.Value("avd.id"), cfg.Value("avd.name"), name)
	}
	if ini, err := avd.ReadIni(avd.IniPath(m.Root, res.Instance.Index)); err != nil || ini.Value("path") != dst {
		t.Errorf("copy .ini path: %v %v, want %s", ini, err, dst)
	}
}

// TestCloneNextRefusesKeydiskBackingOutside: a key disk whose backing is not
// the instance's image, or whose backing file is missing, refuses the copy
// before anything is written (a flattened copy would not boot).
func TestCloneNextRefusesKeydiskBackingOutside(t *testing.T) {
	for _, c := range []struct {
		name    string
		backing func(imageDir string) string
		write   bool
		want    string
	}{
		{"elsewhere", func(imageDir string) string { return filepath.Join(filepath.Dir(imageDir), "encryptionkey.img") }, true, "系统镜像与这台实例不符"},
		{"missing", func(imageDir string) string { return filepath.Join(imageDir, "encryptionkey.img") }, false, "缺少原实例磁盘依赖的系统镜像"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, fake, i, dir, imageDir := nextCloneSetup(t)
			backing := c.backing(imageDir)
			if c.write {
				writeTestFile(t, backing, "key image")
			} else if err := os.Remove(backing); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(dir, "encryptionkey.img.qcow2"), "key overlay")
			fake.backing["encryptionkey.img.qcow2"] = backing
			before, err := os.ReadFile(m.Root.MetadataPath())
			if err != nil {
				t.Fatal(err)
			}
			_, err = m.Clone(context.Background(), i, CloneRequest{})
			if errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("clone with a bad key disk backing: %v", err)
			}
			if after, _ := os.ReadFile(m.Root.MetadataPath()); !bytes.Equal(before, after) {
				t.Error("metadata changed")
			}
			if calls := fake.ran("convert"); len(calls) != 0 {
				t.Errorf("qemu-img convert ran: %v", calls)
			}
			nothingOfOtherInstances(t, m, 0, i)
		})
	}
}

// TestCloneNextWithoutKeydisk: an instance that never booted has no key disk
// overlay; the copy carries the rest over without one (the existing handling:
// a disk the source does not have is simply not copied) and nothing is refused.
func TestCloneNextWithoutKeydisk(t *testing.T) {
	m, fake, i, _, _ := nextCloneSetup(t)
	res, err := m.Clone(context.Background(), i, CloneRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if fileOrDirExists(filepath.Join(res.Instance.Path, "encryptionkey.img.qcow2")) {
		t.Error("a key disk appeared in the copy")
	}
	for _, c := range fake.ran("info") {
		if strings.EqualFold(filepath.Base(c[len(c)-1]), "encryptionkey.img.qcow2") {
			t.Errorf("the missing key disk was inspected: %v", c)
		}
	}
}

// avdHomeNames is what avd\ holds, to see that a refused clone changed nothing.
func avdHomeNames(t *testing.T, m *Manager) string {
	t.Helper()
	entries, err := os.ReadDir(m.Root.AvdHome())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, "\n")
}

// breakMetadata makes mas-avd.json unreadable (invalid JSON), as a file held
// by another program or a broken write would be.
func breakMetadata(t *testing.T, m *Manager) {
	t.Helper()
	if err := os.WriteFile(m.Root.MetadataPath(), []byte(`{"broken": `), 0o644); err != nil {
		t.Fatal(err)
	}
}

// nothingOfOtherInstances: after a rolled-back clone, nothing of any index but
// keep exists: no .ini, directory or metadata entry, and no create / stop lock.
// The target index is not fixed (freeIndex skips indexes whose ports are busy).
func nothingOfOtherInstances(t *testing.T, m *Manager, keep ...int) {
	t.Helper()
	kept := map[int]bool{}
	for _, i := range keep {
		kept[i] = true
	}
	for i := 0; i <= root.MaxIndex; i++ {
		if kept[i] || !root.ValidIndex(i) {
			continue
		}
		if left := provision.Leftovers(m.Root, i); len(left) != 0 {
			t.Errorf("leftover of instance %d: %v", i, left)
		}
		for _, kind := range []string{"create", "stop"} {
			if fileOrDirExists(m.lockPath(i, kind)) {
				t.Errorf("lock file of instance %d left: %s", i, kind)
			}
		}
	}
}

// TestCloneRefusesNextWhenEngineUnreadable: the list shows an unreadable
// mas-avd.json as classic, but Clone reads the source's engine strictly: a next
// instance whose metadata cannot be read is refused, no target directory or
// file appears, qemu-img does not run and mas-avd.json is not rewritten.
func TestCloneRefusesNextWhenEngineUnreadable(t *testing.T) {
	m, fake, _ := cloneTestSetup(t)
	i := nextInstance(t, m)
	before := avdHomeNames(t, m)
	breakMetadata(t, m)
	_, err := m.Clone(context.Background(), i, CloneRequest{})
	if errs.CodeOf(err) != errs.MetadataUnreadable ||
		!strings.Contains(err.Error(), "读不到实例 "+fmt.Sprint(i)+" 的引擎类型，没有复制") {
		t.Fatalf("clone with unreadable metadata: %v", err)
	}
	if after := avdHomeNames(t, m); after != before {
		t.Errorf("the refused clone changed the avd directory: %q -> %q", before, after)
	}
	if got, _ := os.ReadFile(m.Root.MetadataPath()); string(got) != `{"broken": ` {
		t.Errorf("metadata rewritten: %q", got)
	}
	if len(fake.calls) != 0 {
		t.Errorf("qemu-img ran for a refused clone: %v", fake.calls)
	}
}

// TestCloneRefusesClassic: copying a classic instance would make another Android 14
// instance, which is retired. Nothing is copied.
func TestCloneRefusesClassic(t *testing.T) {
	m, _ := opsTestManager(t)
	created, err := m.Create(context.Background(), CreateRequest{filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Clone(context.Background(), created.Index, CloneRequest{})
	if errs.CodeOf(err) != errs.Usage || !strings.Contains(err.Error(), avd.ClassicCreationRetired) {
		t.Fatalf("clone of a classic instance: %v", err)
	}
	if _, err := m.SharedDisk(t.Context(), created.Index, "share", nil); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("share of a classic instance: %v", err)
	}
	nothingOfOtherInstances(t, m, created.Index)
}

// TestCloneRefusesWhenEngineUnreadable: the strict read refuses a source when
// its metadata cannot be read: no copy without a readable engine (a readable
// source still copies, TestCloneCopiesInstance). Nothing is written and the
// metadata stays as it was.
func TestCloneRefusesWhenEngineUnreadable(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	before := avdHomeNames(t, m)
	breakMetadata(t, m)
	_, err := m.Clone(context.Background(), 0, CloneRequest{})
	if errs.CodeOf(err) != errs.MetadataUnreadable ||
		!strings.Contains(err.Error(), "读不到实例 0 的引擎类型，没有复制") {
		t.Fatalf("clone with unreadable metadata: %v", err)
	}
	if after := avdHomeNames(t, m); after != before {
		t.Errorf("the refused clone changed the avd directory: %q -> %q", before, after)
	}
	if got, _ := os.ReadFile(m.Root.MetadataPath()); string(got) != `{"broken": ` {
		t.Errorf("metadata rewritten: %q", got)
	}
}

// TestCloneRegistersNothingForUnknownEngine: the entry is made to read the
// source as classic (as the list would show a failed read); the registration
// reads the real metadata, sees an engine this version does not know and
// refuses the copy, and the copied files are rolled back.
func TestCloneRegistersNothingForUnknownEngine(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	i := nextInstance(t, m)
	if err := m.Root.EditInstanceMeta(i, func(o *jsonord.Obj) error {
		o.Set(root.InstanceEngineKey, jsonord.NewString("bogus"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	saved := cloneSourceEngine
	cloneSourceEngine = func(*Manager, int) (engine.Kind, error) { return engine.Next, nil }
	t.Cleanup(func() { cloneSourceEngine = saved })
	_, err := m.Clone(context.Background(), i, CloneRequest{})
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "引擎这一版不认识") {
		t.Fatalf("clone registered despite the engine: %v", err)
	}
	nothingOfOtherInstances(t, m, 0, i)
}

func TestCloneCopiesInstance(t *testing.T) {
	m, fake, src := cloneTestSetup(t)
	var steps []Progress
	res, err := m.Clone(context.Background(), 0, CloneRequest{Title: "副本", Progress: func(p Progress) { steps = append(steps, p) }})
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != 0 || res.Instance.Index != 1 || res.Instance.Title != "副本" || res.Instance.Status != StatusOffline {
		t.Fatalf("result %+v", res)
	}
	dst := avd.Dir(m.Root, 1)
	for _, name := range []string{"userdata.img", "userdata.img.qcow2", "cache.img.qcow2", "system.img.qcow2",
		"encryptionkey.img", "encryptionkey.img.qcow2", filepath.Join("data", "misc", "pstore", "pstore.bin")} {
		a, err := os.ReadFile(filepath.Join(src.Dir, name))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || !bytes.Equal(a, b) {
			t.Errorf("%s not copied: %v", name, err)
		}
	}
	for _, name := range []string{"hardware-qemu.ini", "emu-launch-params.txt", "multiinstance.lock", "snapshots",
		"config.ini.modavd-99.tmp"} {
		if fileOrDirExists(filepath.Join(dst, name)) {
			t.Errorf("%s copied", name)
		}
	}
	// what is in the copy, config.ini as copied (RegisterCopy rewrites it afterwards) and the bridge marker included
	var copiedFiles uint64
	filepathWalkSizes(t, dst, &copiedFiles)
	cfgSize := func(dir string) int64 { fi, _ := os.Stat(filepath.Join(dir, "config.ini")); return fi.Size() }
	want := int64(copiedFiles) - cfgSize(dst) + cfgSize(src.Dir)
	if res.CopiedBytes != want {
		t.Errorf("copied %d bytes, want %d", res.CopiedBytes, want)
	}
	// A Next instance has its own system overlay inside the instance directory (the Android 14 one was the shared
	// image's and was not asked). It is part of the copy, so its backing is inspected, and only the copy's own file:
	// never the shared image. The relative data disk chain needs nothing.
	seen := false
	for _, c := range fake.ran("info") {
		if strings.EqualFold(filepath.Base(c[len(c)-1]), "system.img.qcow2") {
			seen = true
			if rel, err := filepath.Rel(src.Dir, c[len(c)-1]); err != nil || strings.HasPrefix(rel, "..") {
				t.Errorf("system overlay outside the source instance inspected: %v", c)
			}
		}
	}
	if !seen {
		t.Errorf("the instance's own system overlay was not inspected: %v", fake.calls)
	}
	if len(fake.ran("rebase"))+len(fake.ran("convert")) != 0 {
		t.Errorf("relative backing rewritten: %v", fake.calls)
	}

	cfg, err := avd.ReadIni(avd.ConfigPath(m.Root, 1))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Value("avd.name") != "mas_1" || cfg.Value("avd.id") != "mas_1" || cfg.Value("avd.ini.displayname") != "副本" ||
		cfg.Value("hw.ramSize") != src.Config.Value("hw.ramSize") || cfg.Value("hw.lcd.vsync") != src.Config.Value("hw.lcd.vsync") {
		t.Errorf("config.ini %v", cfg.Encode())
	}
	ini, err := avd.ReadIni(avd.IniPath(m.Root, 1))
	if err != nil || ini.Value("path") != dst || ini.Value("path.rel") != filepath.Join("avd", "mas_1.avd") {
		t.Errorf("mas_1.ini %v %v", ini, err)
	}
	meta := m.Root.InstanceMeta(1)
	if s, _ := meta.Get("sound").BoolVal(); !s {
		t.Error("sound not carried over")
	}
	if b, _ := meta.Get("initialized").BoolVal(); !b {
		t.Error("initialized not carried over")
	}
	for _, k := range []string{bosskey.MetaKey, "diagnostics", "creationState"} {
		if meta.Has(k) {
			t.Errorf("%s carried over", k)
		}
	}
	if c, _ := meta.Get("createdAt").Str(); c == "" {
		t.Error("no createdAt")
	}
	// the source is as it was
	if s, _ := m.Root.InstanceMeta(0).Get(bosskey.MetaKey).Str(); s != "Ctrl+Alt+0" {
		t.Error("source metadata changed")
	}
	if in0, _ := m.instance(0); in0.Config.Value("avd.name") != "mas_0" || in0.Title != "源实例" {
		t.Errorf("source config changed: %+v", in0)
	}
	if len(steps) < 2 || steps[len(steps)-1].Done != 1000 || steps[0].Step != "copy" {
		t.Errorf("progress %+v", steps)
	}
	// no title: the AVD name, like create
	res, err = m.Clone(context.Background(), 0, CloneRequest{})
	if err != nil || res.Instance.Index != 2 || res.Instance.Title != "mas_2" {
		t.Fatalf("second clone: %+v %v", res, err)
	}
}

// sparseTestFile makes a sparse file: logical bytes long, with data only at the given offsets. It returns what the
// file occupies on disk.
func sparseTestFile(t *testing.T, path string, logical int64, chunks map[int64][]byte) uint64 {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var returned uint32
	if err := windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &returned, nil); err != nil {
		if err == windows.ERROR_INVALID_FUNCTION || err == windows.ERROR_NOT_SUPPORTED {
			t.Skipf("this volume cannot make sparse files: %v", err)
		}
		t.Fatal(err)
	}
	for off, b := range chunks {
		if _, err := f.WriteAt(b, off); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Truncate(logical); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	return uint64(clonetree.Occupied(path, logical))
}

func fileHash(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out
}

// The new engine's raw data disk is sparse: copying it byte by byte would write its whole logical
// size. The plan counts what it occupies and the copy keeps the holes.
func TestCloneSparseDataDiskStaysSparse(t *testing.T) {
	m, _ := opsTestManager(t)
	srcDir, dstDir := t.TempDir(), t.TempDir()
	const logical = 64 << 20
	payload := bytes.Repeat([]byte("sparse data "), 4096)
	src := filepath.Join(srcDir, "userdata.img")
	occupied := sparseTestFile(t, src, logical, map[int64][]byte{
		0:              []byte("header"),
		4 << 20:        payload,
		logical - 4096: []byte("tail"),
	})
	if occupied >= logical/4 {
		t.Fatalf("the source is not sparse: %d of %d", occupied, logical)
	}
	files, need, err := m.cloneFiles().Plan(context.Background(), srcDir, engine.Spec{}, "")
	if err != nil || len(files) != 1 {
		t.Fatalf("plan %v: %v", files, err)
	}
	if need != int64(occupied) || need >= logical/4 {
		t.Errorf("plan counts %d bytes, the file occupies %d of %d", need, occupied, logical)
	}
	copied, err := m.cloneFiles().Copy(context.Background(), 6, srcDir, dstDir, files, need, nil)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dstDir, "userdata.img")
	target := clonetree.Occupied(dst, logical)
	if target >= logical/4 {
		t.Errorf("the copy occupies %d of %d: not sparse", target, logical)
	}
	if copied != int64(occupied) {
		t.Errorf("copied %d bytes, the source occupies %d", copied, occupied)
	}
	if a, b := fileHash(t, src), fileHash(t, dst); a != b {
		t.Errorf("the copy's content differs: %x != %x", a, b)
	}
	if fi, err := os.Stat(dst); err != nil || fi.Size() != logical {
		t.Errorf("the copy's length: %v %v", fi, err)
	}
}

// Without a platform that keeps holes, the plan counts the full length the ordinary copy writes, not what the
// sparse source occupies: the space precheck then matches the copy.
func TestClonePlanCountsFullLengthWithoutSparseCopy(t *testing.T) {
	m, _ := opsTestManager(t)
	dir := t.TempDir()
	const logical = 64 << 20
	occupied := sparseTestFile(t, filepath.Join(dir, "userdata.img"), logical, map[int64][]byte{0: []byte("header")})
	if occupied >= logical/4 {
		t.Fatalf("the source is not sparse: %d of %d", occupied, logical)
	}
	saved := cloneSparseCopy
	cloneSparseCopy = false
	defer func() { cloneSparseCopy = saved }()
	files, need, err := m.cloneFiles().Plan(context.Background(), dir, engine.Spec{}, "")
	if err != nil || len(files) != 1 {
		t.Fatalf("plan %v: %v", files, err)
	}
	if need != logical {
		t.Errorf("plan counts %d bytes, the ordinary copy writes %d", need, logical)
	}
}

// A cancel in the middle of a long allocated range stops the sparse copy at the next block, not at the end of the
// range, and removes the half-written target.
func TestSparseCopyCanceledMidwayRemovesTarget(t *testing.T) {
	dir := t.TempDir()
	const logical = 64 << 20
	payload := bytes.Repeat([]byte("sparse data "), 4096)
	src := filepath.Join(dir, "userdata.img")
	sparseTestFile(t, src, logical, map[int64][]byte{0: payload})
	dst := filepath.Join(dir, "copy.img")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var written int64
	handled, err := clonetree.CopySparse(ctx, src, dst, logical, make([]byte, 4096), func(n int64) {
		if written += n; written >= 4096 {
			cancel()
		}
	})
	if !handled || errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("handled=%v err=%v, want a canceled sparse copy", handled, err)
	}
	if fileOrDirExists(dst) {
		t.Fatal("the half-written target was left")
	}
}

// When the volume cannot keep the holes the plan counted the source's occupancy, so the ordinary copy checks the
// room again before writing the full length.
func TestCloneFallbackRechecksRoom(t *testing.T) {
	m, _ := opsTestManager(t)
	srcDir, dstDir := t.TempDir(), t.TempDir()
	const logical = 64 << 20
	sparseTestFile(t, filepath.Join(srcDir, "userdata.img"), logical, map[int64][]byte{0: []byte("header")})
	files, need, err := m.cloneFiles().Plan(context.Background(), srcDir, engine.Spec{}, "")
	if err != nil || len(files) != 1 || need >= logical {
		t.Fatalf("plan %v need %d: %v", files, need, err)
	}
	savedCopy, savedFree := cloneSparseCopyFile, cloneDiskFree
	cloneSparseCopyFile = func(context.Context, string, string, int64, []byte, func(int64)) (bool, error) {
		return false, nil // this volume cannot keep the holes
	}
	cloneDiskFree = func(string) (uint64, error) { return uint64(logical) - 1, nil }
	t.Cleanup(func() { cloneSparseCopyFile, cloneDiskFree = savedCopy, savedFree })
	if _, err := m.cloneFiles().Copy(context.Background(), 6, srcDir, dstDir, files, need, nil); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("fallback with no room: %v", err)
	}
}

// A cancel that lands after the last block (the final progress report) must not register the new instance: Clone
// checks once more before registering and rolls the copy back.
func TestCloneDoesNotRegisterAfterCancel(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := m.Clone(ctx, 0, CloneRequest{Progress: func(p Progress) {
		if p.Done == 1000 {
			cancel()
		}
	}})
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("canceled at the end: %v", err)
	}
	nothingOf1(t, m, "canceled at the end")
}

func TestCloneRefusesBusySource(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	ctx := context.Background()

	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{0: {PID: 4242}} }
	_, err := m.Clone(ctx, 0, CloneRequest{})
	qemuScan = saved
	if errs.CodeOf(err) != errs.Busy {
		t.Fatalf("running: %v", err)
	}
	wantErrorDetails(t, err, map[string]string{errs.Reason: "running"})
	nothingOf1(t, m, "running")

	for _, kind := range []string{"start", "stop", "bridge", "create", "disk"} {
		l, ok, err := win.TryLock(m.lockPath(0, kind))
		if err != nil || !ok {
			t.Fatalf("TryLock %s: %v %v", kind, ok, err)
		}
		_, err = m.Clone(ctx, 0, CloneRequest{})
		l.Unlock()
		if errs.CodeOf(err) != errs.Busy {
			t.Fatalf("%s lock held: %v", kind, err)
		}
		wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: kind})
		nothingOf1(t, m, kind)
	}

	if _, err := m.Clone(ctx, 3, CloneRequest{}); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("missing source: %v", err)
	}
	if _, err := m.Clone(ctx, 0, CloneRequest{Title: "a\nb"}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("bad title: %v", err)
	}
	nothingOf1(t, m, "bad title")
	// a source whose setup failed is refused
	if err := m.creationAttempt().Set(0, creationFailed, "boom", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Clone(ctx, 0, CloneRequest{}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("create_failed source: %v", err)
	}
	nothingOf1(t, m, "create_failed")
}

func TestCloneRefusesWithoutRoom(t *testing.T) {
	m, _, src := cloneTestSetup(t)
	spec, _ := engine.For(engine.Next)
	imageDir := filepath.Join(m.Root.RuntimeSDK(), src.Config.Value("image.sysdir.1"))
	_, n, err := m.cloneFiles().Plan(context.Background(), src.Dir, spec, imageDir)
	if err != nil {
		t.Fatal(err)
	}
	var all uint64
	filepathWalkSizes(t, src.Dir, &all)
	need := uint64(n)
	if need == 0 || need >= all {
		t.Fatalf("plan %d bytes of %d: the skipped files must not count", need, all)
	}
	cloneDiskFree = func(string) (uint64, error) { return need + cloneHeadroom - 1, nil }
	_, err = m.Clone(context.Background(), 0, CloneRequest{})
	if errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("no room: %v", err)
	}
	wantErrorDetails(t, err, map[string]string{errs.Reason: "disk_space"})
	nothingOf1(t, m, "no room")
	// exactly enough: it goes through
	cloneDiskFree = func(string) (uint64, error) { return need + cloneHeadroom, nil }
	if _, err := m.Clone(context.Background(), 0, CloneRequest{}); err != nil {
		t.Fatalf("just enough room: %v", err)
	}
}

func TestCloneRefusesPendingInstallerRecovery(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	if err := m.beginInstallerX(i, ""); err != nil {
		t.Fatal(err)
	}
	j := i + 1
	if _, err := m.Clone(context.Background(), i, CloneRequest{}); !installerXNeedsRecovery(err) {
		t.Fatalf("clone pending source: %v", err)
	}
	if _, err := os.Lstat(avd.Dir(m.Root, j)); !os.IsNotExist(err) {
		t.Fatalf("target was created: %v", err)
	}
}

// filepathWalkSizes adds up every file below dir (more than the clone copies: the skipped files count too).
func filepathWalkSizes(t *testing.T, dir string, total *uint64) {
	t.Helper()
	err := filepath.Walk(dir, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			*total += uint64(fi.Size())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCloneRollsBack(t *testing.T) {
	m, fake, src := cloneTestSetup(t)

	// a failing step half way (the data disk's absolute backing inside the source cannot be renamed)
	fake.backing["userdata.img.qcow2"] = filepath.Join(src.Dir, "userdata.img")
	fake.rebaseCode = 1
	_, err := m.Clone(context.Background(), 0, CloneRequest{})
	if err == nil || !strings.Contains(err.Error(), "无法更新副本引用的磁盘位置") || strings.Contains(err.Error(), "rebase") || !strings.Contains(errs.OutputOf(err), "qemu-img rebase") {
		t.Fatalf("rebase failure: %v", err)
	}
	nothingOf1(t, m, "rebase failed")
	if r := fake.ran("rebase"); len(r) != 1 || r[0][2] != "-b" || r[0][3] != "userdata.img" ||
		filepath.Dir(r[0][len(r[0])-1]) != avd.Dir(m.Root, 1) {
		t.Fatalf("rebase %v", r)
	}

	// canceled half way
	fake.rebaseCode = 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	_, err = m.Clone(ctx, 0, CloneRequest{Progress: func(Progress) {
		if calls++; calls == 1 {
			cancel()
		}
	}})
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("canceled: %v", err)
	}
	nothingOf1(t, m, "canceled")

}

// A canceled copy whose files somebody has open: for a moment, and it is gone as well; for longer, and the error does not
// say it was deleted but how to do that, which then works.
func TestCloneCanceledWhileAFileIsOpen(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	cancelHolding := func(hold func(*os.File)) error {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		held := false
		_, err := m.Clone(ctx, 0, CloneRequest{Progress: func(p Progress) {
			if p.Done != 1000 || held {
				return
			}
			f, err := os.Open(filepath.Join(avd.Dir(m.Root, 1), "userdata.img.qcow2"))
			if err != nil {
				t.Error(err)
			} else {
				held = true
				hold(f)
			}
			cancel()
		}})
		if !held || errs.CodeOf(err) != errs.Canceled {
			t.Fatalf("held %v: %v", held, err)
		}
		return err
	}

	closed := make(chan struct{})
	err := cancelHolding(func(f *os.File) {
		go func() {
			defer close(closed)
			time.Sleep(150 * time.Millisecond)
			f.Close()
		}()
	})
	<-closed
	nothingOf1(t, m, "open for a moment")
	if strings.Contains(err.Error(), "没有删掉") {
		t.Errorf("open for a moment: %v", err)
	}

	var open *os.File
	err = cancelHolding(func(f *os.File) { open = f })
	open.Close()
	e := errs.As(err)
	if !strings.Contains(e.Message, "实例 1 的部分文件没有删掉") || !strings.Contains(e.Advice, "modavd delete 1 --yes") {
		t.Errorf("open all the time: %q, advice %q", e.Message, e.Advice)
	}
	if len(provision.Leftovers(m.Root, 1)) == 0 {
		t.Error("open all the time: nothing left, the case tests nothing")
	}
	if _, err := m.Delete(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	nothingOf1(t, m, "deleted afterwards")
}
func TestCloneBackings(t *testing.T) {
	m, fake, src := cloneTestSetup(t)
	outside := filepath.Join(t.TempDir(), "base.img")
	writeTestFile(t, outside, strings.Repeat("x", 4096))
	fake.backing["userdata.img.qcow2"] = strings.ToUpper(filepath.Join(src.Dir, "userdata.img")) // any case
	fake.backing["cache.img.qcow2"] = outside
	res, err := m.Clone(context.Background(), 0, CloneRequest{})
	if err != nil {
		t.Fatal(err)
	}
	dst := res.Instance.Path
	if r := fake.ran("rebase"); len(r) != 1 || !strings.EqualFold(r[0][3], "userdata.img") || r[0][len(r[0])-1] != filepath.Join(dst, "userdata.img.qcow2") {
		t.Errorf("rebase %v", r)
	}
	c := fake.ran("convert")
	if len(c) != 1 || c[0][len(c[0])-2] != filepath.Join(src.Dir, "cache.img.qcow2") || c[0][len(c[0])-1] != filepath.Join(dst, "cache.img.qcow2") {
		t.Errorf("convert %v", c)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "cache.img.qcow2")); string(b) != "flattened" {
		t.Errorf("flattened copy %q", b)
	}

	// internal snapshots in a disk: refused before anything is written
	fake.snapshots = map[string]bool{"userdata.img.qcow2": true}
	if _, err := m.Clone(context.Background(), 0, CloneRequest{}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("snapshots: %v", err)
	}
	if left := provision.Leftovers(m.Root, 2); len(left) != 0 {
		t.Errorf("snapshots: left %v", left)
	}
}

func TestCloneKeymapIsIndependent(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	ctx := context.Background()
	doc, err := keymap.Load(m.Root, 0)
	if err != nil {
		t.Fatal(err)
	}
	doc.ShowHints = true
	source, err := keymap.Save(ctx, m.Root, 0, doc.Revision, doc)
	if err != nil {
		t.Fatal(err)
	}
	clone, err := m.Clone(ctx, 0, CloneRequest{})
	if err != nil {
		t.Fatal(err)
	}
	index := clone.Instance.Index
	copyDoc, err := keymap.Load(m.Root, index)
	if err != nil || copyDoc.Revision != source.Revision || !copyDoc.ShowHints {
		t.Fatalf("copied keymap: %+v, %v", copyDoc, err)
	}
	copyDoc.ShowHints = false
	if _, err := keymap.Save(ctx, m.Root, index, copyDoc.Revision, copyDoc); err != nil {
		t.Fatal(err)
	}
	stillSource, err := keymap.Load(m.Root, 0)
	if err != nil || stillSource.Revision != source.Revision || !stillSource.ShowHints {
		t.Fatalf("editing the copy changed source: %+v, %v", stillSource, err)
	}
}

// ==================== crash_archive_windows_test.go ====================
const crashTestLaunchArg = "__test_crash_archive_launch"
const crashTestGateEnv = "MODAVD_TEST_CRASH_GATE"

func crashTestRoot(t *testing.T) (*Manager, diagnostics.State, string) {
	t.Helper()
	m := diagnosticTestManager(t)
	if _, err := m.SetDiagnostics(context.Background(), 0, true); err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	temp := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("TEMP", temp)
	t.Setenv("TMP", temp)
	source := filepath.Join(local, "Temp", "AndroidEmulator", "emu-crash-37.2.10-mas.db", "reports", "test.dmp")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("PUBLIC"), 0o644); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-time.Minute)
	if err := os.Chtimes(source, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	states, err := diagnostics.Read(m.Root)
	if err != nil {
		t.Fatal(err)
	}
	return m, states[0], source
}

func TestDiagnosticCrashArchivePreservesPayloadAndWatermark(t *testing.T) {
	m, state, source := crashTestRoot(t)
	through := time.Now()
	if err := m.archiveDiagnosticCrashes(context.Background(), 0, state, through); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(m.Root.LogsDir(), "mas_0-crashdumps")
	files := names(t, dir)
	if len(files) != 1 || !strings.HasSuffix(files[0], "test.dmp") {
		t.Fatalf("archive = %q", files)
	}
	want, _ := os.ReadFile(source)
	got, err := os.ReadFile(filepath.Join(dir, files[0]))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("archive = %q/%v", got, err)
	}
	var scan crashScanState
	b, err := os.ReadFile(m.crashScanPath(0))
	if err != nil || json.Unmarshal(b, &scan) != nil || scan.Policy != state || !scan.Through.Equal(through) {
		t.Fatalf("watermark = %+v / %v", scan, err)
	}
	if err := m.archiveDiagnosticCrashes(context.Background(), 0, state, through.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if files := names(t, dir); len(files) != 1 {
		t.Fatalf("duplicate archive = %q", files)
	}
	if _, err := m.SetDiagnostics(context.Background(), 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("off archive remains: %v", err)
	}
	if _, err := os.Stat(m.crashScanPath(0)); !os.IsNotExist(err) {
		t.Fatalf("off watermark remains: %v", err)
	}
}

func TestDiagnosticCrashGrowthDoesNotAdvanceWatermark(t *testing.T) {
	m, state, source := crashTestRoot(t)
	saved := copyDiagnosticDump
	t.Cleanup(func() { copyDiagnosticDump = saved })
	copyDiagnosticDump = func(ctx context.Context, out io.Writer, in io.Reader, size int64) (int64, error) {
		f, err := os.OpenFile(source, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			return 0, err
		}
		_, err = f.Write([]byte("-growth"))
		f.Close()
		if err != nil {
			return 0, err
		}
		return saved(ctx, out, in, size)
	}
	if err := m.archiveDiagnosticCrashes(context.Background(), 0, state, time.Now()); err == nil {
		t.Fatal("growing dump was published")
	}
	if _, err := os.Stat(m.crashScanPath(0)); !os.IsNotExist(err) {
		t.Fatal("failed copy advanced watermark")
	}
	if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), "mas_0-crashdumps")); !os.IsNotExist(err) {
		t.Fatal("failed dump archive exists")
	}
	copyDiagnosticDump = saved
	if err := m.archiveDiagnosticCrashes(context.Background(), 0, state, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("retry: %v", err)
	}
}

func TestDiagnosticCrashRejectsSameSizeReplacement(t *testing.T) {
	m, state, source := crashTestRoot(t)
	candidates, err := diagnosticCrashSources(time.Now().Add(-diagnostics.MaxAge), time.Now())
	if err != nil || len(candidates) != 1 {
		t.Fatalf("sources = %+v/%v", candidates, err)
	}
	selected := candidates[0]
	if err := os.Rename(source, source+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(source, selected.Info.ModTime(), selected.Info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := m.copyAndPublishCrash(context.Background(), 0, state, selected); err == nil {
		t.Fatal("replacement dump was copied")
	}
	if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), "mas_0-crashdumps")); !os.IsNotExist(err) {
		t.Fatal("replacement archive exists")
	}
}

func TestOldCrashCopyCannotPublishAfterOffOnOrRecreate(t *testing.T) {
	for _, recreate := range []bool{false, true} {
		t.Run(fmt.Sprint(recreate), func(t *testing.T) {
			m, state, _ := crashTestRoot(t)
			sources, err := diagnosticCrashSources(time.Now().Add(-diagnostics.MaxAge), time.Now())
			if err != nil || len(sources) != 1 {
				t.Fatalf("sources = %v/%v", sources, err)
			}
			started, release := make(chan struct{}), make(chan struct{})
			saved := copyDiagnosticDump
			t.Cleanup(func() { copyDiagnosticDump = saved })
			copyDiagnosticDump = func(ctx context.Context, out io.Writer, in io.Reader, size int64) (int64, error) {
				close(started)
				<-release
				return saved(ctx, out, in, size)
			}
			done := make(chan error, 1)
			go func() { done <- m.copyAndPublishCrash(context.Background(), 0, state, sources[0]) }()
			<-started
			// Copy does not hold retention while blocked on I/O.
			lock, err := m.retentionLock()
			if err != nil {
				close(release)
				t.Fatal("copy held retention", err)
			}
			lock.Unlock()
			if recreate {
				if _, err := m.Delete(context.Background(), 0); err != nil {
					close(release)
					t.Fatal(err)
				}
				zero := 0
				if _, err := m.Create(context.Background(), CreateRequest{Index: &zero, filesOnly: true}); err != nil {
					close(release)
					t.Fatal(err)
				}
			} else {
				if _, err := m.SetDiagnostics(context.Background(), 0, false); err != nil {
					close(release)
					t.Fatal(err)
				}
			}
			if _, err := m.SetDiagnostics(context.Background(), 0, true); err != nil {
				close(release)
				t.Fatal(err)
			}
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), "mas_0-crashdumps")); !os.IsNotExist(err) {
				t.Fatal("old generation revived archive", err)
			}
		})
	}
}

func TestDiagnosticCrashHelperSurvivesShortLauncher(t *testing.T) {
	m, _, _ := crashTestRoot(t)
	copyTestExe(t, filepath.Join(m.Root.Dir, "tools", "modavd.exe"))
	gate := filepath.Join(m.Root.Dir, "copy-release")
	t.Setenv(crashTestGateEnv, gate)
	self, _ := os.Executable()
	cmd := exec.Command(self, crashTestLaunchArg, m.Root.Dir, "0")
	win.HideConsoleCmd(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launcher = %s/%v", out, err)
	}
	waitLogcatTest(t, func() bool { _, err := os.Stat(gate + ".started"); return err == nil })
	var helper win.Process
	processes, err := win.ListProcesses()
	if err != nil {
		t.Fatal(err)
	}
	for _, process := range processes {
		args, err := process.CommandLine()
		if err == nil && len(args) == 7 && args[1] == DiagnosticArchiveArg && strings.EqualFold(args[2], m.Root.Dir) {
			helper = process
			break
		}
	}
	if helper.PID == 0 || !helper.Alive() {
		t.Fatal("orphan did not survive launcher")
	}
	// The exit code outlives a process only while some handle to it is open (win.Process.ExitCode). The helper was
	// found in the process table, so nothing in this test holds one: hold it here, or on a machine where nobody else
	// does (the CI runner) its exit code is gone by the time it is read below.
	held, err := syscall.OpenProcess(syscall.SYNCHRONIZE|syscall.PROCESS_QUERY_INFORMATION, false, helper.PID)
	if err != nil {
		t.Fatal("open copy helper", err)
	}
	t.Cleanup(func() { syscall.CloseHandle(held) })
	t.Cleanup(func() { helper.Kill(); helper.Wait(time.Second) })
	if _, err := os.Stat(m.crashScanPath(0)); !os.IsNotExist(err) {
		t.Fatal("unfinished copy advanced watermark")
	}
	lock, err := m.retentionLock()
	if err != nil {
		t.Fatal("blocked copy held retention", err)
	}
	lock.Unlock()
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !helper.Wait(10 * time.Second) {
		t.Fatal("copy helper did not exit")
	}
	if code, ok := helper.ExitCode(); !ok || code != 0 {
		t.Fatalf("copy helper exit = %d/%v", code, ok)
	}
	if _, err := os.Stat(m.crashScanPath(0)); err != nil {
		t.Fatal("completed copy missing watermark", err)
	}
}

func configureCrashTestCopyGate() {
	gate := os.Getenv(crashTestGateEnv)
	if gate == "" {
		return
	}
	saved := copyDiagnosticDump
	copyDiagnosticDump = func(ctx context.Context, out io.Writer, in io.Reader, size int64) (int64, error) {
		if err := os.WriteFile(gate+".started", nil, 0o644); err != nil {
			return 0, err
		}
		for {
			if _, err := os.Stat(gate); err == nil {
				return saved(ctx, out, in, size)
			}
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
}

func runCrashTestLauncher(args []string) int {
	if len(args) != 2 {
		return 2
	}
	r, err := root.New(args[0])
	if err != nil {
		return 1
	}
	i, err := strconv.Atoi(args[1])
	if err != nil {
		return 2
	}
	win.OrphanHelper, _ = os.Executable()
	New(r, nil).startDiagnosticArchive(i)
	return 0
}

// ==================== create_report_fixture_windows_test.go ====================
// FakeCLICreate supplies only the boot and shutdown substitutes for the external CLI test.
func FakeCLICreate(t *testing.T) *root.Root {
	t.Helper()
	// the CLI creates a Next instance (the only engine a new instance can have), so the root needs its files
	m := imageChoiceManager(t, false, true, true)
	h := createHooks{start: func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		if err := os.MkdirAll(m.Root.LogsDir(), 0755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(m.Root.LogsDir(), fmt.Sprintf("mas_%d-20261217-120000.log", i))
		if err := os.WriteFile(path, []byte("emulator output\n"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, ev := range oneBoot(true) {
			if ev.Step == "launch" {
				ev.Message = "launched (pid 34348)"
			}
			opt.Progress(ev)
		}
		return &StartResult{LogFile: path, HostIME: true}, nil
	}}
	h.install(t)
	return m.Root
}

// ==================== createinit_test.go ====================
// createHooks replaces the setup's boot, check and shutdown (and the qemu scan of resume) for one test.
type createHooks struct {
	start   func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error)
	check   error
	stopped int
	stopErr error
	onStop  func(m *Manager, i int)
	running bool     // a qemu of the instance runs (until a stop)
	order   []string // "stop" / "start", as called
	opts    []StartOptions
}

func (h *createHooks) install(t *testing.T) {
	t.Helper()
	savedStart, savedStop, savedCheck, savedRunning := createStart, createStop, createCheck, createRunning
	t.Cleanup(func() {
		createStart, createStop, createCheck, createRunning = savedStart, savedStop, savedCheck, savedRunning
	})
	createStart = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		h.opts = append(h.opts, opt)
		h.order = append(h.order, "start")
		if h.start != nil {
			return h.start(m, ctx, i, opt)
		}
		return &StartResult{HostIME: true, LogFile: `D:\r\logs\mas_6-boot.log`}, nil
	}
	createCheck = func(*Manager, context.Context, int, bool, *StartResult) error { return h.check }
	createStop = func(m *Manager, _ context.Context, i int) error {
		h.stopped++
		h.order = append(h.order, "stop")
		if h.onStop != nil {
			h.onStop(m, i)
		}
		if h.stopErr != nil {
			return h.stopErr
		}
		h.running = false
		return nil
	}
	createRunning = func(*Manager, int) (bool, error) { return h.running, nil }
}

type trimGuest struct {
	discard             int64
	probes, trims, code int
	trimOut             string // printed by the trim request
	onTrim              func(context.Context)
}

func (g *trimGuest) exec(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	switch args[len(args)-1] {
	case "su 0 sh -c 'cat " + vdcDiscardMaxPath + "'":
		g.probes++
		fmt.Fprintln(stdout, g.discard)
		return 0
	case "su 0 sh -c 'sm idle-maint run'":
		g.trims++
		if g.onTrim != nil {
			g.onTrim(ctx)
		}
		if g.trimOut != "" {
			fmt.Fprint(stdout, g.trimOut)
		}
		return g.code
	default:
		return fakeAdbInProcess(ctx, args, stdout, stderr)
	}
}

func TestCreateBridgeDefersFirstAutoTrim(t *testing.T) {
	for _, noBridge := range []bool{false, true} {
		t.Run(fmt.Sprintf("noBridge=%v", noBridge), func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			g := &trimGuest{discard: 1 << 31}
			m.ADB.Exec = g.exec
			i := 6
			check := func(want int) {
				t.Helper()
				at, _ := r.InstanceMeta(i).Get(diskTrimAtKey).Int()
				if g.probes != want || g.trims != want || (at > 0) != (want > 0) {
					t.Fatalf("probes=%d trims=%d diskTrimAt=%d, want %d attempts", g.probes, g.trims, at, want)
				}
			}
			var h createHooks
			h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
				// Failure to place the writable marker does not cancel the
				// boot. Only a later resume can finish installing the bridge.
				if h.check != nil {
					if err := os.Remove(bridgeMarker(r, i)); err != nil {
						t.Fatal(err)
					}
				} else if !noBridge {
					if err := writeBridgeMarker(r, i); err != nil {
						t.Fatal(err)
					}
				}
				m.autoTrim(ctx, i, setupLaunched)
				if noBridge {
					check(1)
				} else {
					check(0)
					// After a guest-only reboot the independent boot watch has
					// neither the creator's context nor its StartOptions.
					watch := New(r, nil)
					watch.ADB.Exec = g.exec
					watch.autoTrim(t.Context(), i, setupOwed)
					check(0)
					// The bridge installer restarts the instance during the same create.
					m.autoTrim(ctx, i, setupLaunched)
					check(0)
				}
				return &StartResult{Launched: true, HostIME: true}, nil
			}
			h.onStop = func(*Manager, int) {
				if h.check == nil {
					check(1)
				} else {
					check(0)
				}
			}
			h.install(t)
			ctx := t.Context()
			if !noBridge {
				h.check = errs.New(errs.NotReady, "bridge install failed")
			}
			_, err := m.Create(ctx, CreateRequest{Index: &i, NoBridge: noBridge})
			if !noBridge {
				if errs.CodeOf(err) != errs.NotReady {
					t.Fatalf("bridge failure: %v", err)
				}
				check(0)
				// A failed create can still boot for installer recovery, or
				// the boot watch can pick up a guest reboot before --resume.
				recovery := New(r, nil)
				recovery.ADB.Exec = g.exec
				recovery.autoTrim(ctx, i, setupOwed)
				recovery.autoTrim(ctx, i, setupLaunched)
				check(0)
				h.check = nil
				_, err = m.Create(ctx, CreateRequest{Index: &i, Resume: true})
			}
			if err != nil {
				t.Fatal(err)
			}
			check(1)
			m.autoTrim(ctx, i, setupLaunched)
			m.autoTrim(ctx, i, setupOwed)
			check(1)
		})
	}
}

func TestCreateTrimCanceledAfterCheck(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	g := &trimGuest{discard: 1 << 31}
	m.ADB.Exec = g.exec
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := createHooks{start: func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return &StartResult{Launched: true, HostIME: true}, nil
	}}
	h.install(t)
	createCheck = func(*Manager, context.Context, int, bool, *StartResult) error {
		cancel()
		return nil
	}
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("create: %v", err)
	}
	if g.probes != 0 || g.trims != 0 || r.InstanceMeta(i).Has(diskTrimAtKey) || h.stopped != 1 {
		t.Fatal("canceled create attempted a trim or skipped shutdown")
	}
}

func TestCreateBridgeTrimBudget(t *testing.T) {
	const reserve = createStopTimeout + stopLockWait
	for _, tc := range []struct {
		name     string
		timeout  time.Duration
		cancel   bool
		attempts int
	}{
		{"short deadline", 2 * time.Second, false, 0},
		{"slow request", reserve + 2*time.Second, false, 1},
		{"caller cancels during request", DefaultCreateTimeout, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var createDeadline time.Time
			h := createHooks{start: func(_ *Manager, boot context.Context, _ int, _ StartOptions) (*StartResult, error) {
				createDeadline, _ = boot.Deadline()
				return &StartResult{Launched: true, HostIME: true}, nil
			}}
			h.install(t)
			g := &trimGuest{discard: 1 << 31}
			g.onTrim = func(request context.Context) {
				if tc.cancel {
					cancel()
				}
				select {
				case <-request.Done():
				case <-time.After(5 * time.Second):
					t.Error("slow request did not stop within the trim budget")
				}
				if deadline, ok := request.Deadline(); !ok || deadline.After(createDeadline.Add(-reserve)) {
					t.Error("trim did not reserve time for shutdown and completion")
				}
			}
			m.ADB.Exec = g.exec
			i := 6
			info, err := m.Create(ctx, CreateRequest{Index: &i, Timeout: tc.timeout})
			if tc.cancel {
				if errs.CodeOf(err) != errs.Canceled {
					t.Errorf("cancel: %v", err)
				}
			} else if err != nil || info.Creation != "" || info.Status != StatusOffline {
				t.Errorf("create: %+v %v", info, err)
			}
			if h.stopped != 1 || g.probes != tc.attempts || g.trims != tc.attempts || r.InstanceMeta(i).Has(diskTrimAtKey) {
				t.Fatalf("stops=%d probes=%d trims=%d recorded=%v", h.stopped, g.probes, g.trims, r.InstanceMeta(i).Has(diskTrimAtKey))
			}
		})
	}
}

func TestAutoTrimRetryAfterCreate(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := t.Context()
	i := 6
	g := &trimGuest{code: 1}
	m.ADB.Exec = g.exec
	// The default create hook returns Launched=false. Passing the final check
	// must not turn an adopted boot into a trim opportunity.
	var h createHooks
	h.install(t)
	if _, err := m.Create(ctx, CreateRequest{Index: &i}); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	trimAt := func() int64 {
		at, _ := r.InstanceMeta(i).Get(diskTrimAtKey).Int()
		return at
	}
	m.autoTrim(canceled, i, setupLaunched)
	m.autoTrim(ctx, i, setupAdopted)
	if g.probes != 0 || g.trims != 0 || trimAt() != 0 {
		t.Fatal("cancellation or adoption triggered a trim")
	}
	m.tryAutoTrim(ctx, i, true)
	if g.probes != 0 {
		t.Fatal("post-install attempt without a creation state")
	}
	m.autoTrim(ctx, i, setupLaunched)
	if g.probes != 1 || g.trims != 0 || trimAt() != 0 {
		t.Fatal("missing discard support consumed an attempt")
	}
	g.discard = 1 << 31
	m.autoTrim(ctx, i, setupOwed)
	at := trimAt()
	m.autoTrim(ctx, i, setupLaunched)
	if g.probes != 2 || g.trims != 1 || at == 0 || trimAt() != at {
		t.Fatalf("failed request: probes=%d trims=%d at=%d", g.probes, g.trims, at)
	}
	// An older manager may already have tried before a failed installation.
	// A due retry on --resume keeps its usual place during boot.
	if err := m.creationAttempt().Set(i, creationFailed, "failed", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.writeDiskTrimAt(ctx, i, time.Now().Add(-autoTrimInterval).Unix()); err != nil {
		t.Fatal(err)
	}
	h.start = func(m *Manager, ctx context.Context, i int, _ StartOptions) (*StartResult, error) {
		m.autoTrim(ctx, i, setupLaunched)
		if g.trims != 2 {
			t.Fatal("resume delayed a due retry")
		}
		return &StartResult{Launched: true, HostIME: true}, nil
	}
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true}); err != nil || g.trims != 2 {
		t.Fatalf("resume: trims=%d err=%v", g.trims, err)
	}
}

// The end of an automatic trim is a line of its own, apart from the manual
// trim's CLI text: the elapsed round trip on success, the reason on failure.
func TestAutoTrimLogsOutcome(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		out  string
		want *regexp.Regexp
	}{
		{"success", 0, "", regexp.MustCompile(`^实例 6 开机后自动回收磁盘空间完成：命令往返 \d+\.\d 秒`)},
		{"failure", 1, "boom", regexp.MustCompile(`^实例 6 开机后自动回收磁盘空间失败：24 小时后再试；boom$`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			var msgs []string
			m := New(r, logx.New(func(_ logx.Level, msg string) { msgs = append(msgs, msg) }))
			h := createHooks{}
			h.install(t)
			i := 6
			if _, err := m.Create(t.Context(), CreateRequest{Index: &i}); err != nil {
				t.Fatal(err)
			}
			g := &trimGuest{discard: 1 << 31, code: tc.code, trimOut: tc.out}
			m.ADB.Exec = g.exec
			m.autoTrim(t.Context(), i, setupLaunched)
			var got string
			for _, msg := range msgs {
				if strings.Contains(msg, "自动回收磁盘空间") {
					got = msg
				}
			}
			if !tc.want.MatchString(got) {
				t.Fatalf("trim log %q, want %s (all: %q)", got, tc.want, msgs)
			}
		})
	}
}

// TestCreateResumeStopsLeftover: --resume shuts down (normally) the emulator the failed setup left running, then sets
// the instance up; when that shutdown fails it changes nothing.
func TestCreateResumeStopsLeftover(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	var h createHooks
	h.check = errs.New(errs.NotReady, "没做完：宿主输入法")
	h.install(t)
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i, NoBridge: true}); errs.CodeOf(err) != errs.NotReady {
		opsSkipIfNotImplemented(t, err)
		t.Fatalf("create: %v", err)
	}
	h.check, h.running, h.order = nil, true, nil
	h.stopErr = errs.New(errs.Timeout, "关机超时")
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true}); errs.CodeOf(err) != errs.Timeout ||
		!strings.Contains(err.Error(), "未能正常关机：关机超时") {
		t.Fatalf("resume with a qemu that does not stop: %v", err)
	}
	if !slices.Equal(h.order, []string{"stop"}) {
		t.Fatalf("calls %v", h.order)
	}
	if info, _ := m.Info(ctx, 6); info == nil || info.Status != StatusCreateFailed {
		t.Fatalf("after a resume that could not stop: %+v", info)
	}
	h.stopErr, h.order = nil, nil
	info, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true})
	if err != nil || info.Status != StatusOffline || info.Creation != "" {
		t.Fatalf("resume: %+v %v", info, err)
	}
	if !slices.Equal(h.order, []string{"stop", "start", "stop"}) {
		t.Fatalf("calls %v, want the leftover stopped first", h.order)
	}
}

func TestResumePreBootFailureDetails(t *testing.T) {
	for _, phase := range []string{"probe", "shutdown", "canceled shutdown"} {
		t.Run(phase, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := 6
			if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
				t.Fatal(err)
			}
			if err := m.creationAttempt().Set(i, creationFailed, "old failure", ""); err != nil {
				t.Fatal(err)
			}
			h := &createHooks{running: true}
			h.install(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cause := errors.New("leftover operation failed")
			failure := errs.Wrap(errs.Timeout, cause, "leftover shutdown timed out")
			running := "true"
			if phase == "probe" {
				failure = errs.Wrap(errs.Unsupported, cause, "qemu snapshot unavailable")
				createRunning = func(*Manager, int) (bool, error) { return false, failure }
				running = unknownState
			} else if phase == "shutdown" {
				h.stopErr = failure
			} else {
				failure = errs.Wrap(errs.Canceled, cause, "leftover shutdown canceled")
				createRunning = func(*Manager, int) (bool, error) { cancel(); return true, nil }
				createStop = func(_ *Manager, sctx context.Context, _ int) error {
					if sctx.Err() != context.Canceled {
						t.Fatalf("lost caller cancellation: %v", sctx.Err())
					}
					h.stopped++
					return failure
				}
			}
			// The cleanup did not end this qemu, or the snapshot failed; #105
			// must preserve true / unknown rather than infer offline.
			saved := errorRunning
			t.Cleanup(func() { errorRunning = saved })
			errorRunning = func(*Manager, int) string { return running }
			_, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true})
			if !errors.Is(err, cause) || errs.CodeOf(err) != failure.Code || m.creationAttempt().Recorded(i) != creationFailed ||
				!strings.Contains(metaText(m.Root.InstanceMeta(i).Get("creationError")), failure.Message) {
				t.Fatalf("resume failure: %v, meta %v", err, m.Root.InstanceMeta(i))
			}
			if len(h.opts) != 0 || h.stopped != map[string]int{"probe": 0, "shutdown": 1, "canceled shutdown": 1}[phase] {
				t.Fatalf("resume continued after failure: starts %d, stops %d", len(h.opts), h.stopped)
			}
			for key, want := range map[string]string{errs.InstanceExists: "true", errs.InstanceStatus: "create_failed", errs.QemuRunning: running} {
				if got := errs.DetailsOf(err)[key]; got != want {
					t.Errorf("error detail %s = %q, want %q", key, got, want)
				}
			}
		})
	}
}

func TestResumeStopCancellationStillStopsLeftover(t *testing.T) {
	m, _ := opsTestManager(t)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.creationAttempt().Set(i, creationFailed, "old failure", ""); err != nil {
		t.Fatal(err)
	}
	h := &createHooks{}
	h.install(t)
	createRunning = func(m *Manager, i int) (bool, error) {
		if _, err := New(m.Root, nil).Stop(context.Background(), i, StopOptions{CancelCreate: true}); err != nil {
			t.Fatal(err)
		}
		return true, nil
	}
	createStop = func(_ *Manager, sctx context.Context, _ int) error {
		if sctx.Err() != nil {
			t.Fatalf("leftover shutdown inherited cancellation: %v", sctx.Err())
		}
		h.stopped++
		return nil
	}
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		return m.Start(ctx, i, opt)
	}
	_, err := m.Create(context.Background(), CreateRequest{Index: &i, Resume: true})
	if errs.CodeOf(err) != errs.Canceled || h.stopped != 2 || m.creationAttempt().Recorded(i) != creationFailed {
		t.Fatalf("canceled resume: %v, stops %d, state %s", err, h.stopped, m.creationAttempt().Recorded(i))
	}
}

// TestCreateResumeDropsOldProgress: --resume of a killed setup does not show the percentage that setup left on disk
// while it shuts the leftover emulator down: from the moment it holds the lock, status reads creating at 0%.
func TestCreateResumeDropsOldProgress(t *testing.T) {
	m, _ := opsTestManager(t)
	other := New(m.Root, nil)
	ctx := context.Background()
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i, filesOnly: true}); err != nil {
		opsSkipIfNotImplemented(t, err)
		t.Fatal(err)
	}
	// killed at 63%: "creating" recorded, its progress file and its emulator left behind
	if err := m.Root.EditInstanceMeta(6, func(meta *jsonord.Obj) error {
		meta.Set("creationState", jsonord.NewString("creating"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	m.writeCreateProgress(6, Progress{Step: "boot", Done: 630, Total: progressTotal})
	if got, _ := other.Info(ctx, 6); got == nil || got.Status != StatusCreateFailed {
		t.Fatalf("killed: %+v", got)
	}
	var h createHooks
	var during []*InstanceInfo
	h.running = true
	h.onStop = func(*Manager, int) {
		info, _ := other.Info(ctx, 6)
		during = append(during, info)
	}
	h.install(t)
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true, NoBridge: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.order, []string{"stop", "start", "stop"}) {
		t.Fatalf("calls %v", h.order)
	}
	if left := during[0]; left == nil || left.Status != StatusCreating || left.CreationProgress != 0 {
		t.Fatalf("while the leftover shuts down: %+v", left)
	}
	if fileOrDirExists(m.createProgressPath(6)) {
		t.Fatal("progress file left")
	}
}

// TestStatusCreatingThroughGetprop: a status whose getprop waits while the setup ends (the setup's shutdown is what
// makes it wait) reads creating with the percentage, as at its process snapshot, not a "starting" qemu.
func TestStatusCreatingThroughGetprop(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i, filesOnly: true}); err != nil {
		opsSkipIfNotImplemented(t, err)
		t.Fatal(err)
	}
	if err := m.creationAttempt().Set(6, creationCreating, "", ""); err != nil {
		t.Fatal(err)
	}
	l, ok, err := win.TryLock(m.lockPath(6, "create"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	unlocked := false
	t.Cleanup(func() {
		if !unlocked {
			l.Unlock()
		}
	})
	m.writeCreateProgress(6, Progress{Step: "create_stop", Done: 880, Total: progressTotal})
	savedScan, savedBooted := qemuScan, statusBooted
	t.Cleanup(func() { qemuScan, statusBooted = savedScan, savedBooted })
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{6: {PID: 4242}} }
	statusBooted = func(m *Manager, _ context.Context, i int) (bool, bool) {
		// the setup is over while the guest shuts down
		m.removeCreateProgress(i)
		if err := m.creationAttempt().Set(i, "", "", ""); err != nil {
			t.Error(err)
		}
		l.Unlock()
		unlocked = true
		return false, false
	}
	info, err := m.Info(ctx, 6)
	if err != nil || !info.Running || info.Status != StatusCreating || info.Busy != "creating" || info.CreationProgress != 88 {
		t.Fatalf("a setup that ends during the getprop: %+v %v", info, err)
	}
}

// TestCreateSetsUp: create sets the instance up before it returns; meanwhile it is "creating" and every other
// operation on it is refused as busy; afterwards nothing of the creation state is left.
func TestCreateSetsUp(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	var h createHooks
	var during *InstanceInfo
	var refused []error
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		during, _ = m.Info(ctx, i)
		_, e1 := m.Start(ctx, i, StartOptions{})
		_, e2 := m.Update(ctx, i, UpdateRequest{Title: new("x")})
		_, e3 := m.Delete(ctx, i)
		_, e4 := m.Bridge(ctx, i, "verify")
		j := i
		_, e5 := m.Create(ctx, CreateRequest{Index: &j})
		_, e6 := m.Stop(ctx, i, StopOptions{})
		refused = []error{e1, e2, e3, e4, e5, e6}
		return &StartResult{HostIME: true}, nil
	}
	h.install(t)
	var steps []Progress
	i := 6
	info, err := m.Create(ctx, CreateRequest{Index: &i, Progress: func(p Progress) { steps = append(steps, p) }})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	if during == nil || during.Status != StatusCreating || during.Busy != "creating" || during.Creation != "creating" {
		t.Fatalf("during the setup: %+v", during)
	}
	for k, e := range refused {
		if errs.CodeOf(e) != errs.Busy {
			t.Errorf("operation %d during the setup: %v", k, e)
		}
	}
	if info.Status != StatusOffline || info.Creation != "" || info.CreationError != "" || h.stopped != 1 {
		t.Fatalf("after: %+v (stopped %d)", info, h.stopped)
	}
	if meta := m.Root.InstanceMeta(6); meta == nil || meta.Get("creationState") != nil || meta.Get("creationError") != nil {
		t.Fatal("creation keys left in mas-avd.json")
	}
	if len(h.opts) != 1 || !h.opts[0].creating || h.opts[0].NoBridge {
		t.Fatalf("setup boot options %+v", h.opts)
	}
	if got := h.opts[0].Timeout; got != 10*time.Minute {
		t.Fatalf("initialization boot timeout = %v, want 10m", got)
	}
	if len(steps) < 3 || steps[0].Step != "create" || steps[len(steps)-1].Step != "done" || steps[len(steps)-1].Done != progressTotal {
		t.Fatalf("progress %+v", steps)
	}
	if _, err := m.Start(ctx, 6, StartOptions{watchQemu: &win.Process{}}); errs.CodeOf(err) == errs.Busy &&
		strings.Contains(err.Error(), "新建") {
		t.Fatal("a created instance is still refused")
	}
}

// TestCreateFailsThenResumes: a failed setup shuts the instance down, leaves create_failed with the reason and the
// log; start / set say not ready, delete may go; --resume (with the bridge setting recorded at create) sets it up.
func TestCreateFailsThenResumes(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	history := jsonord.NewObject()
	history.Obj().Set("keep", jsonord.NewInt(1234))
	if err := m.Root.UpdateMetadata(func(o *jsonord.Obj) error {
		o.Set("createStageMs", history)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var h createHooks
	h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return &StartResult{HostIME: true, LogFile: `D:\r\logs\mas_6-x.log`}, nil
	}
	h.check = errs.New(errs.NotReady, "没做完：宿主输入法")
	h.install(t)
	i := 6
	_, err := m.Create(ctx, CreateRequest{Index: &i, NoBridge: true})
	opsSkipIfNotImplemented(t, err)
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "新建失败") || !strings.Contains(err.Error(), "--resume 6") {
		t.Fatalf("failed create: %v", err)
	}
	if h.stopped != 1 {
		t.Fatalf("a failed setup did not shut down (%d)", h.stopped)
	}
	info, err := m.Info(ctx, 6)
	if err != nil || info.Status != StatusCreateFailed || info.Creation != "failed" ||
		!strings.Contains(info.CreationError, "宿主输入法") || info.CreationLog != `D:\r\logs\mas_6-x.log` {
		t.Fatalf("after the failure: %+v %v", info, err)
	}
	if _, err := m.Start(ctx, 6, StartOptions{}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("start of a failed instance: %v", err)
	}
	if _, err := m.Update(ctx, 6, UpdateRequest{Title: new("x")}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("set of a failed instance: %v", err)
	}

	h.check = nil
	h.opts = nil
	info2, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true})
	if err != nil || info2.Status != StatusOffline || info2.Creation != "" {
		t.Fatalf("resume: %+v %v", info2, err)
	}
	if got := m.Root.MetadataLoose().Obj().Get("createStageMs"); string(got.MarshalPython()) != string(history.MarshalPython()) {
		t.Fatalf("--resume changed timing history: %s", got.MarshalPython())
	}
	if len(h.opts) != 1 || !h.opts[0].NoBridge {
		t.Fatalf("resume did not keep --no-bridge: %+v", h.opts)
	}
	if got := h.opts[0].Timeout; got != 10*time.Minute {
		t.Fatalf("resumed initialization boot timeout = %v, want 10m", got)
	}
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("resume of a ready instance: %v", err)
	}
	if _, err := m.Create(ctx, CreateRequest{Resume: true}); errs.CodeOf(err) != errs.Usage {
		t.Fatalf("resume without index: %v", err)
	}
	seven := 7
	if _, err := m.Create(ctx, CreateRequest{Index: &seven, Resume: true}); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("resume of a missing instance: %v", err)
	}
	if _, err := m.Delete(ctx, 6); err != nil {
		t.Fatal(err)
	}
}

func TestCreateKeepsGuestAvailableForInstallerRecovery(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	h := createHooks{
		start: func(m *Manager, _ context.Context, i int, _ StartOptions) (*StartResult, error) {
			if err := m.beginInstallerX(i, ""); err != nil {
				t.Fatal(err)
			}
			return &StartResult{Launched: true}, installerXRecoveryError(i, "true", errInstallerXUnsafe)
		},
	}
	h.install(t)
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i}); errs.DetailsOf(err)[errs.Reason] != installerXUnsafeReason ||
		!strings.Contains(err.Error(), "recover-installer") {
		t.Fatalf("create recovery error: %v", err)
	}
	if h.stopped != 0 || m.creationAttempt().Recorded(i) != creationFailed {
		t.Fatalf("unsafe create did not preserve recovery: stopped=%d state=%s", h.stopped, m.creationAttempt().Recorded(i))
	}
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true}); errs.DetailsOf(err)[errs.Reason] != installerXUnsafeReason {
		t.Fatalf("resume recovery error: %v", err)
	}
	if h.stopped != 0 || len(h.opts) != 1 {
		t.Fatalf("resumed while recovery was pending: stopped=%d starts=%d", h.stopped, len(h.opts))
	}
}

// TestCreateFailureLogIsThisAttempts: a create that fails before the emulator is launched (no adb, no system image)
// does not point at a log an earlier boot of the index left; one the attempt wrote is named (ModAVD/ModAVD#174).
func TestCreateFailureLogIsThisAttempts(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	logs := m.Root.LogsDir()
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(logs, "mas_6-20260101-080000.log")
	if err := os.WriteFile(old, []byte("old boot\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	twoDaysAgo := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(old, twoDaysAgo, twoDaysAgo); err != nil {
		t.Fatal(err)
	}
	var h createHooks
	var fresh string // set: the failed start wrote this log but did not return it
	h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		if fresh != "" {
			if err := os.WriteFile(fresh, []byte("this boot\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return nil, errs.New(errs.NotReady, "根目录缺 adb")
	}
	h.install(t)
	i := 6
	_, err := m.Create(ctx, CreateRequest{Index: &i, NoBridge: true})
	opsSkipIfNotImplemented(t, err)
	if err == nil || strings.Contains(errs.OutputOf(err), logs) || strings.Contains(err.Error(), logs) {
		t.Fatalf("pre-launch failure names a log: %v", err)
	}
	if info, _ := m.Info(ctx, 6); info == nil || info.CreationLog != "" {
		t.Fatalf("pre-launch failure recorded a log: %+v", info)
	}

	fresh = filepath.Join(logs, "mas_6-20260110-080000.log")
	_, err = m.Create(ctx, CreateRequest{Index: &i, Resume: true})
	if err == nil || !strings.Contains(errs.OutputOf(err), fresh) || strings.Contains(err.Error(), fresh) {
		t.Fatalf("failure after a launch does not name its log: %v", err)
	}
}

// TestCreateKilled: "creating" that nobody works on (the create was killed, its lock went with it) reads as failed and
// can be resumed or deleted.
func TestCreateKilled(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i, filesOnly: true}); err != nil {
		opsSkipIfNotImplemented(t, err)
		t.Fatal(err)
	}
	if err := m.Root.EditInstanceMeta(6, func(meta *jsonord.Obj) error {
		meta.Set("creationState", jsonord.NewString("creating"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	info, err := m.Info(ctx, 6)
	if err != nil || info.Status != StatusCreateFailed || info.CreationError != interruptedCreation {
		t.Fatalf("killed create: %+v %v", info, err)
	}
	if _, err := m.Start(ctx, 6, StartOptions{}); errs.CodeOf(err) != errs.NotReady ||
		!strings.Contains(err.Error(), "上次新建时未完成初始化，不能开机") || !strings.Contains(err.Error(), interruptedCreation) {
		t.Errorf("start after a killed create: %v", err)
	}
	// while somebody holds the lock it is creating
	l, ok, err := win.TryLock(m.lockPath(6, "create"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	info, _ = m.Info(ctx, 6)
	if _, derr := m.Delete(ctx, 6); errs.CodeOf(derr) != errs.Busy {
		t.Errorf("delete while creating: %v", derr)
	}
	l.Unlock()
	if info.Status != StatusCreating {
		t.Fatalf("with the lock held: %+v", info)
	}
	var h createHooks
	h.install(t)
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true}); err != nil {
		t.Fatal(err)
	}
}

// TestCreateTimeout: --timeout bounds the whole setup; on the deadline the instance is shut down (on a context of its
// own) and marked failed with a timeout.
func TestCreateTimeout(t *testing.T) {
	m, _ := opsTestManager(t)
	var h createHooks
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		<-ctx.Done()
		return nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
	}
	h.install(t)
	i := 6
	t0 := time.Now()
	_, err := m.Create(context.Background(), CreateRequest{Index: &i, Timeout: 50 * time.Millisecond})
	opsSkipIfNotImplemented(t, err)
	if errs.CodeOf(err) != errs.Timeout || time.Since(t0) > 5*time.Second || h.stopped != 1 {
		t.Fatalf("timeout: %v after %v, stopped %d", err, time.Since(t0), h.stopped)
	}
	if info, _ := m.Info(context.Background(), 6); info == nil || info.Status != StatusCreateFailed {
		t.Fatalf("after the timeout: %+v", info)
	}

	// Ctrl+C: canceled, shut down all the same
	h.stopped = 0
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Create(cctx, CreateRequest{Index: &i, Resume: true}); errs.CodeOf(err) != errs.Canceled || h.stopped != 1 ||
		errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled: %v, stopped %d", err, h.stopped)
	}
}

// A bridge restart can embed Start's "emulator left running" advice in its error.
// The creation's cleanup changes that fact, so its final error must describe the
// state after cleanup, while retaining the original cause for diagnostics.
func TestCreateCanceledReportsFinalShutdown(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		t.Run(fmt.Sprint(stopped), func(t *testing.T) {
			m, _ := opsTestManager(t)
			startErr := errs.New(errs.Canceled, "装执行桥时关机再开机失败: 已取消。模拟器没有关：稍后再启动")
			h := &createHooks{running: true}
			h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
				return nil, startErr
			}
			if !stopped {
				h.stopErr = errs.New(errs.Timeout, "关机超时")
			}
			h.install(t)
			i := 6
			_, err := m.Create(context.Background(), CreateRequest{Index: &i})
			if errs.CodeOf(err) != errs.Canceled || !errors.Is(err, startErr) || h.stopped != 1 {
				t.Fatalf("create: %v; shutdown calls %d", err, h.stopped)
			}
			if got := m.Root.MetadataLoose().Obj().Get("createStageMs"); got != nil {
				t.Fatalf("canceled create wrote timing history: %s", got.MarshalPython())
			}
			info, ierr := m.Info(context.Background(), i)
			if ierr != nil || info.Status != StatusCreateFailed || info.Creation != creationFailed {
				t.Fatalf("persisted state: %+v %v", info, ierr)
			}
			if stopped {
				if strings.Contains(info.CreationError, "模拟器没有关") || !strings.Contains(info.CreationError, "已关机") ||
					!strings.Contains(errs.As(err).Message, "已关机") {
					t.Fatalf("stale startup state after successful cleanup: %q; %v", info.CreationError, err)
				}
			} else if strings.Contains(info.CreationError, "已关机") || !strings.Contains(info.CreationError, "关机未确认") {
				t.Fatalf("must not claim a failed cleanup stopped Android: %q", info.CreationError)
			}
		})
	}
}

// What to do about the cause of a failed first boot comes before the command that resumes the creation, and its details
// reach the caller.
func TestCreateFailureKeepsAdviceOfCause(t *testing.T) {
	m, _ := opsTestManager(t)
	h := &createHooks{}
	h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return nil, errs.WithDetail(errs.New(errs.LaunchFailed, "显卡驱动太旧").WithAdvice("请更新显卡驱动").WithOutput("raw log"), errs.Reason, errs.GraphicsDriverTooOld)
	}
	h.install(t)
	i := 6
	_, err := m.Create(context.Background(), CreateRequest{Index: &i})
	e := errs.As(err)
	if got := metaText(m.Root.InstanceMeta(i).Get("creationError")); got != "显卡驱动太旧" || errs.OutputOf(err) != "raw log" || strings.Contains(err.Error(), "raw log") {
		t.Fatalf("creation_error=%v, output=%q", got, errs.OutputOf(err))
	}
	if e.Code != errs.LaunchFailed || !strings.HasPrefix(e.Advice, "请更新显卡驱动。请继续新建") ||
		errs.DetailsOf(err)[errs.Reason] != errs.GraphicsDriverTooOld {
		t.Fatalf("%s %q %v", e.Code, e.Advice, errs.DetailsOf(err))
	}
}

// A cancel whose cleanup cannot confirm the shutdown keeps the cancellation code,
// but must say the shutdown is unconfirmed and ask to confirm it first: the
// background emulator may still be running, so resuming or deleting comes later.
func TestCreateCanceledCleanupTimeoutReportsUnconfirmedShutdown(t *testing.T) {
	m, _ := opsTestManager(t)
	cancelErr := errs.New(errs.Canceled, "已取消")
	stopErr := errs.Newf(errs.Timeout, "实例 %d 的启动器（pid %d）还在运行，但 qemu 一直没登记，关机状态不确定", 6, 1234).
		WithAdvice("稍后用 modavd stop 6 确认")
	h := &createHooks{running: true, stopErr: stopErr}
	h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return nil, cancelErr
	}
	h.install(t)
	i := 6
	_, err := m.Create(context.Background(), CreateRequest{Index: &i})
	if errs.CodeOf(err) != errs.Canceled || !errors.Is(err, cancelErr) || h.stopped != 1 {
		t.Fatalf("create: %v; shutdown calls %d", err, h.stopped)
	}
	e := errs.As(err)
	if !strings.Contains(e.Message, "关机未确认") || strings.Contains(e.Message, "pid") || !strings.Contains(errs.OutputOf(err), "关机状态不确定") {
		t.Errorf("message must keep the unconfirmed shutdown: %q", e.Message)
	}
	if !strings.Contains(e.Advice, "确认已关机") || strings.Contains(e.Advice, "恢复新建") {
		t.Errorf("advice must ask to confirm the shutdown first: %q", e.Advice)
	}
	info, ierr := m.Info(context.Background(), i)
	if ierr != nil || info.Status != StatusCreateFailed || !strings.Contains(info.CreationError, "关机未确认") {
		t.Fatalf("persisted state: %+v %v", info, ierr)
	}
}

// oneBoot is what Start reports for one boot of the setup: the boot wait (polled by the clock), then the steps after
// it, the guest library fixes first. firstBoot adds the first-boot setup; a later boot mounts the fixes during the
// boot wait already (earlyGuestFixes), and the step after it only finds them mounted.
func oneBoot(firstBoot bool) []Progress {
	evs := []Progress{{Step: "launch", Done: progressLaunch}, {Step: "boot", Done: 150}}
	if !firstBoot {
		evs = append(evs, Progress{Step: "vulkan_fix", Done: 151})
	}
	evs = append(evs, Progress{Step: "boot", Done: 200}, Progress{Step: "boot", Done: progressBooted},
		Progress{Step: "vulkan_fix", Done: progressVulkanFix}, Progress{Step: "tune", Done: progressTune},
		Progress{Step: "ime", Done: progressIme})
	if firstBoot {
		evs = append(evs, Progress{Step: "first_boot", Done: progressFirstBoot})
	}
	return append(evs, Progress{Step: "done", Message: "实例 6 已就绪（共 45.7 秒）", Done: progressTotal})
}

// checkBar: Done never goes back, stays below 100 % until the last event, which is done at 100 %; the setup's own
// boots never say ready.
func checkBar(t *testing.T, got []Progress) {
	t.Helper()
	last := -1
	for k, e := range got {
		if e.Done < last || e.Total != progressTotal {
			t.Fatalf("event %d went back or has the wrong total: %+v", k, got)
		}
		if k < len(got)-1 && (e.Done >= progressTotal-9 || e.Step == "done") {
			t.Fatalf("event %d at %d before the end: %+v", k, e.Done, e)
		}
		if strings.Contains(e.Message, "已就绪") {
			t.Fatalf("event %d says ready while creating: %+v", k, e)
		}
		last = e.Done
	}
	if end := got[len(got)-1]; end.Done != progressTotal || end.Step != "done" || end.Percent() != 100 {
		t.Fatalf("end %+v", end)
	}
}

// doneAt is the Done of the first event of step.
func doneAt(t *testing.T, got []Progress, step string) int {
	t.Helper()
	for _, e := range got {
		if e.Step == step {
			return e.Done
		}
	}
	t.Fatalf("no %s in %+v", step, got)
	return 0
}

// TestCreatePlanOfSetup: the setup plans the boot of a new instance as its first boot, the boot of a resume as a
// later one, and the first-boot setup only while the instance is not initialized. A setup that fails leaves the bar
// where it got to for its shutdown.
func TestCreatePlanOfSetup(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	var h createHooks
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		for _, ev := range oneBoot(true) {
			opt.Progress(ev)
		}
		return &StartResult{HostIME: true}, nil
	}
	h.check = errs.New(errs.NotReady, "没做完：宿主输入法")
	h.install(t)
	// where the boot ends (the tuning starts), per mille
	tuneAt := func(req CreateRequest) int {
		var sent []Progress
		req.Progress = func(p Progress) { sent = append(sent, p) }
		if _, err := m.Create(ctx, req); errs.CodeOf(err) != errs.NotReady {
			opsSkipIfNotImplemented(t, err)
			t.Fatalf("create %+v: %v", req, err)
		}
		if stop := doneAt(t, sent, "create_stop"); stop != doneAt(t, sent, "setup") {
			t.Errorf("the shutdown of a failed setup moved the bar to %d", stop)
		}
		return doneAt(t, sent, "tune")
	}
	// the fixes after the boot: mounted there on a first boot, only checked after a later one
	want := func(boot, firstBoot float64) int {
		fix := provision.StageFixCheck
		if firstBoot > 0 {
			fix = provision.StageVulkanFix
		}
		total := provision.StagePrepare + boot + fix + provision.StageTune + provision.StageIme + firstBoot + provision.StageShutdown
		return int(float64(progressTotal) * (provision.StagePrepare + boot + fix) / total)
	}
	i := 6
	if d, w := tuneAt(CreateRequest{Index: &i, NoBridge: true}), want(provision.StageBoot, provision.StageFirstBoot); d != w {
		t.Errorf("create: the boot ends at %d, want %d", d, w)
	}
	if err := m.Root.EditInstanceMeta(6, func(meta *jsonord.Obj) error {
		meta.Set("initialized", jsonord.NewBool(true))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if d, w := tuneAt(CreateRequest{Index: &i, Resume: true}), want(provision.StageColdBoot, 0); d != w {
		t.Errorf("resume of an initialized instance: the boot ends at %d, want %d", d, w)
	}
	// a boot that fails in its wait (canceled from the manager: a normal shutdown)
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		opt.Progress(Progress{Step: "launch", Done: progressLaunch})
		return nil, errs.New(errs.LaunchFailed, "emulator.exe 退出码 1")
	}
	var sent []Progress
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true, Progress: func(p Progress) { sent = append(sent, p) }}); errs.CodeOf(err) != errs.LaunchFailed {
		t.Fatalf("resume with a failing boot: %v", err)
	}
	if stop, launch := doneAt(t, sent, "create_stop"), doneAt(t, sent, "launch"); stop != launch {
		t.Errorf("the shutdown after a boot that failed moved the bar from %d to %d", launch, stop)
	}
}

// TestCreateBootHasNoBridgeTask (ModAVD/ModAVD#327 review P2): a create's boot that wants the bridge, through the real
// Start (fake adb, fake qemu, temporary root), is no bridge startup task: create has its own plan, which goes by each
// boot's own steps. The end of the boot's setup moves the plan on to the bridge at once; nothing holds it back to jump
// later, and the bar never goes back.
func TestCreateBootHasNoBridgeTask(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.owedMarker()
	var sent []Progress
	plan := provision.Plan(provision.StageColdBoot, false, true, false)
	prog := provision.NewProgress(s.i, plan, nil)
	prog.OnEvent(func(p Progress) {
		sent = append(sent, p)
		if _, err := os.Stat(s.m.bridgeBootPath(s.i)); err == nil || s.m.lockHeld(s.i, bridgeTaskLock) {
			t.Errorf("a bridge task during the create's boot (at %s)", p.Step)
		}
	})
	if _, err := s.m.Start(context.Background(), s.i, StartOptions{creating: true, Timeout: time.Minute,
		Progress: prog.Boot}); err != nil {
		t.Fatal(err)
	}
	steps := make([]string, len(sent))
	for k, p := range sent {
		steps[k] = p.Step
		if k > 0 && p.Done < sent[k-1].Done {
			t.Errorf("the bar went back at %d: %+v", k, sent)
		}
	}
	tune := slices.Index(steps, "tune")
	if tune < 0 || steps[len(steps)-1] != "setup" || slices.Contains(steps[tune:], "boot") {
		t.Errorf("steps %v: want the boot's own steps, its setup ending them", steps)
	}
	if at := prog.Position(); at >= len(plan) || at != slices.IndexFunc(plan, func(s provision.Stage) bool { return s.Step == "bridge" }) {
		t.Errorf("the plan stays at %d of %v, want the bridge first stage", at, plan)
	}
}

// TestCreateProgressOnDisk: while the setup runs, status / list of another process (another Manager on the root)
// read its percentage; afterwards the file is gone and the field is 0.
func TestCreateProgressOnDisk(t *testing.T) {
	m, _ := opsTestManager(t)
	other := New(m.Root, nil)
	var logs strings.Builder
	m.Log = logx.New(logx.TextSink(&logs, logx.Info))
	var h createHooks
	var during *InstanceInfo
	var sent []Progress
	logFile := filepath.Join(t.TempDir(), "create-setup.log")
	const booted = "实例 6 安卓已开机（12.3 秒）"
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		for _, ev := range oneBoot(true) {
			if ev.Step == "launch" {
				ev.Message = "pid 34348"
			}
			if ev.Step == "boot" && ev.Done == progressBooted {
				// The real Start emitter nudges repeated values upward.
				// Drive a heartbeat to 610 and past it before actual completion.
				start := &progressor{fn: opt.Progress}
				start.emit("boot", "extra heartbeat sentinel", progressBooted-1)
				start.emit("boot", "extra heartbeat sentinel", progressBooted-1)
				start.emit("boot", "extra heartbeat sentinel", progressBooted-1)
				start.emitBootComplete(booted)
			} else {
				opt.Progress(ev)
			}
		}
		during, _ = other.Info(ctx, i)
		return &StartResult{HostIME: true, LogFile: logFile}, nil
	}
	h.install(t)
	i := 6
	info, err := m.Create(context.Background(), CreateRequest{Index: &i, NoBridge: true, LogToInstance: true,
		Progress: func(p Progress) { sent = append(sent, p) }})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	checkBar(t, sent)
	if during == nil || during.Status != StatusCreating || during.CreationProgress < 50 || during.CreationProgress > 95 {
		t.Fatalf("seen from another process during the setup: %+v", during)
	}
	if during.CreateETA.TotalMS != 63500 || during.CreateETA.EndMS == 0 || info.CreateETA != (CreateETA{}) {
		t.Fatalf("clock during/after: %+v %+v", during.CreateETA, info.CreateETA)
	}
	for _, part := range []string{"create instance 6 [launch] pid 34348", "create instance 6 [boot] elapsed=", "create instance 6 [create_stop] elapsed="} {
		if !strings.Contains(logs.String(), part) {
			t.Errorf("missing %q in %s", part, logs.String())
		}
	}
	trace, err := os.ReadFile(logFile)
	if err != nil || strings.Count(string(trace), booted) != 1 || strings.Contains(string(trace), "extra heartbeat sentinel") {
		t.Fatalf("setup trace: %v %q", err, trace)
	}
	if strings.Count(logs.String(), booted) != 1 ||
		!slices.ContainsFunc(sent, func(p Progress) bool { return p.Message == booted && p.BootComplete }) {
		t.Fatalf("missing boot completion: %s", logs.String())
	}
	if strings.Contains(logs.String(), "extra heartbeat sentinel") {
		t.Fatalf("repeat boot polls reached the info logs: %s", logs.String())
	}
	if !slices.ContainsFunc(sent, func(p Progress) bool { return p.Message == "extra heartbeat sentinel" }) {
		t.Fatal("a boot poll no longer reaches progress consumers")
	}
	history := func() string { return string(m.Root.MetadataLoose().Obj().Get("createStageMs").MarshalPython()) }
	saved := history()
	if !strings.Contains(saved, "launch.1") {
		t.Fatalf("missing launch: %s", saved)
	}
	if info.CreationProgress != 0 || fileOrDirExists(m.createProgressPath(6)) {
		t.Fatalf("after: %d, file left: %v", info.CreationProgress, fileOrDirExists(m.createProgressPath(6)))
	}
	// a failed setup removes it too
	h.check = errs.New(errs.NotReady, "没做完：宿主输入法")
	j := 7
	if _, err := m.Create(context.Background(), CreateRequest{Index: &j, NoBridge: true}); err == nil {
		t.Fatal("create did not fail")
	}
	if history() != saved {
		t.Fatal("failed create changed history")
	}
	if fileOrDirExists(m.createProgressPath(7)) {
		t.Fatal("progress file left after a failure")
	}
	if got, _ := m.Info(context.Background(), 7); got == nil || got.Status != StatusCreateFailed || got.CreationProgress != 0 {
		t.Fatalf("failed: %+v", got)
	}
}

// TestStopAndWaitLateRegistration: a launched emulator whose qemu has not registered yet is not "already shut
// down". stopAndWait waits for the registration or for the launcher to exit; when neither is confirmed it reports
// an unknown shutdown state. This test process stands in for the launcher.
func TestStopAndWaitLateRegistration(t *testing.T) {
	savedWait, savedRunning := createLaunchGoneWait, createRunning
	createLaunchGoneWait = 100 * time.Millisecond
	t.Cleanup(func() { createLaunchGoneWait, createRunning = savedWait, savedRunning })

	me, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Skip("cannot find this process")
	}
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.writeSetupMarker(6, setupMarker{EmulatorPID: me.PID, EmulatorCreated: me.Created}); err != nil {
		t.Fatal(err)
	}

	// The launcher is alive (this test process) and qemu never registers: unknown, not "shut down".
	createRunning = func(*Manager, int) (bool, error) { return false, nil }
	if err := m.stopAndWait(context.Background(), 6); err == nil || !strings.Contains(err.Error(), "关机状态不确定") {
		t.Fatalf("err = %v, want an unknown shutdown state", err)
	}

	// qemu registers while waiting: the wait says so.
	runs := 0
	createRunning = func(*Manager, int) (bool, error) {
		runs++
		return runs > 1, nil
	}
	if registered, err := m.waitLaunchRegistration(context.Background(), 6); err != nil || !registered {
		t.Fatalf("registered=%v err=%v", registered, err)
	}

	// The launcher is gone: nothing to wait for.
	if err := m.writeSetupMarker(6, setupMarker{EmulatorPID: 0xFFFFFFF0, EmulatorCreated: 1}); err != nil {
		t.Fatal(err)
	}
	createRunning = func(*Manager, int) (bool, error) { return false, nil }
	if err := m.stopAndWait(context.Background(), 6); err != nil {
		t.Fatalf("launcher gone: %v", err)
	}
}

func TestCreateTimingRejectsInvalidHistoricalStage(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int64
	}{
		{`{"classic":{"launch.1":1200001}}`, 1750},
		{`{"classic":{"launch.1":1200000}}`, 1200000},
		{`{"classic":{"launch.1":0}}`, 1750},
		{`{"classic":{"launch.1":-1}}`, 1750},
		{`{"classic":{"launch.1":"3000"}}`, 1750},
		{`{"classic":{"launch.2":3000}}`, 1750},
		{`{"classic":99}`, 1750},
		{`99`, 1750},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			m, _ := opsTestManager(t)
			prior, err := jsonord.Parse([]byte(tc.raw))
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Root.UpdateMetadata(func(o *jsonord.Obj) error {
				o.Set("createStageMs", prior)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			now := time.Unix(1, 0)
			got := provision.NewTiming(m.Root, engine.Classic, []provision.Stage{{Step: "launch", Seconds: 1.75}}, now, DefaultCreateTimeout)
			if got.Estimate().TotalMS != tc.want || got.Estimate().EndMS != now.UnixMilli()+tc.want {
				t.Fatalf("got %+v, want %d ms", got.Estimate(), tc.want)
			}
		})
	}
}

// ==================== crud_test.go ====================
func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A keepalive-only edit must also work on a legacy instance without rewriting
// its hardware settings. Missing means off. An unreadable switch preserves apps.
func TestUpdateAppKeepalive(t *testing.T) {
	m, _ := opsTestManager(t)
	i := createFiles(t, m, nil)
	if m.mustInfo(t, i).Config.AppKeepalive {
		t.Fatal("missing appKeepalive must default to off")
	}
	path := avd.ConfigPath(m.Root, i)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false} {
		res, err := m.Update(context.Background(), i, UpdateRequest{AppKeepalive: &on})
		if err != nil {
			t.Fatal(err)
		}
		saved, valid := m.Root.InstanceMeta(i).Get(appKeepaliveKey).BoolVal()
		if !valid || saved != on || res.Instance.Config.AppKeepalive != on || res.Applied["app_keepalive"] != on {
			t.Fatalf("keepalive %v: persisted %v/%v, result %+v", on, saved, valid, res)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatalf("config.ini changed or unreadable: %v", err)
	}
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{appKeepaliveKey: jsonord.NewString("invalid")}); err != nil {
		t.Fatal(err)
	}
	if !m.mustInfo(t, i).Config.AppKeepalive {
		t.Fatal("malformed keepalive switch must preserve apps")
	}
}

// TestUpdateRefusesUnreadableEngine: the list shows an unreadable mas-avd.json
// as classic, but a settings write reads the engine strictly: the whole request
// is refused before anything is written.
func TestUpdateRefusesUnreadableEngine(t *testing.T) {
	m, _ := opsTestManager(t)
	i := createFiles(t, m, nil)
	breakMetadata(t, m)
	on := true
	_, err := m.Update(context.Background(), i, UpdateRequest{AppKeepalive: &on})
	if errs.CodeOf(err) != errs.MetadataUnreadable ||
		!strings.Contains(err.Error(), "读不到实例 "+strconv.Itoa(i)+" 的引擎类型，没有修改") {
		t.Fatalf("update with unreadable metadata: %v", err)
	}
	if got, _ := os.ReadFile(m.Root.MetadataPath()); string(got) != `{"broken": ` {
		t.Errorf("metadata rewritten: %q", got)
	}
}

// TestUpdateRechecksEngineAtWrite: the entry is made to read the instance as
// classic; the keepalive write re-reads the engine under the metadata lock,
// sees a next instance and refuses before changing the setting.
func TestUpdateRechecksEngineAtWrite(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	before, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	saved := readInstanceEngine
	readInstanceEngine = func(*Manager, int, string) (engine.Kind, error) { return engine.Classic, nil }
	t.Cleanup(func() { readInstanceEngine = saved })
	on := true
	_, err = m.Update(context.Background(), i, UpdateRequest{AppKeepalive: &on})
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "实例引擎已变更") {
		t.Fatalf("keepalive written despite the engine: %v", err)
	}
	if after, _ := os.ReadFile(m.Root.MetadataPath()); string(after) != string(before) {
		t.Errorf("metadata changed:\n got %s\nwant %s", after, before)
	}
}

// TestDeleteKeepsOtherInstancesFiles: deleting one instance removes only its own auxiliary files. Instance numbers
// are prefixes of each other (1 of 10 and 12), so the match has to end at the dot after the number.
func TestDeleteKeepsOtherInstancesFiles(t *testing.T) {
	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{} }
	t.Cleanup(func() { qemuScan = saved })
	m := New(managerTestRoot(t, 1, 10, 12), nil)
	aux := func(i int) []string {
		return []string{
			m.lockPath(i, "start"),
			m.lockPath(i, "stop"),
			m.lockPath(i, "watch"),
			m.Root.ConfigLockPath(i),
			m.bootRecordPath(i),
		}
	}
	files := map[int][]string{}
	for _, i := range []int{1, 10, 12} {
		files[i] = aux(i)
		for _, p := range files[i] {
			writeTestFile(t, p, "")
		}
	}
	if _, err := m.Delete(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{10, 12} {
		for _, p := range files[i] {
			if !fileOrDirExists(p) {
				t.Errorf("deleting 1 removed %d's file %s", i, filepath.Base(p))
			}
		}
	}
	for _, p := range files[1] {
		if fileOrDirExists(p) {
			t.Errorf("1's file left: %s", filepath.Base(p))
		}
	}
	// The removal helper itself refuses another instance's path, even one computed wrong.
	m.removeInstanceFile(1, files[10][0])
	if !fileOrDirExists(files[10][0]) {
		t.Error("removeInstanceFile(1, 10's start lock) removed it")
	}
}

// Leftovers of a delete or create that stopped half-way are deleted like AUTO-MAS's delete_instance does (it lets
// NOT_FOUND through to delete_instance_files), and an explicit create on such an index says how to clear it.
func TestDeleteHalfInstances(t *testing.T) {
	m, logs := opsTestManager(t)
	ctx := context.Background()
	create := func(i int) {
		t.Helper()
		_, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &i})
		opsSkipIfNotImplemented(t, err)
		if err != nil {
			t.Fatal(err)
		}
	}
	deleted := func(label string, i int) {
		t.Helper()
		del, err := m.Delete(ctx, i)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if del.Index != i || del.Name != root.AvdName(i) || del.Path != avd.Dir(m.Root, i) {
			t.Fatalf("%s: result %+v", label, del)
		}
		if left := provision.Leftovers(m.Root, i); len(left) != 0 {
			t.Fatalf("%s: left %v", label, left)
		}
		for _, p := range []string{m.lockPath(i, "start"), m.lockPath(i, "stop"), m.Root.ConfigLockPath(i)} {
			if fileOrDirExists(p) {
				t.Errorf("%s: %s left", label, p)
			}
		}
	}

	// A delete that failed half-way (a held data disk): config.ini went, the disk and mas_0.ini stayed.
	create(0)
	writeTestFile(t, filepath.Join(avd.Dir(m.Root, 0), "userdata-qemu.img"), "disk")
	if err := os.Remove(avd.ConfigPath(m.Root, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Info(ctx, 0); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("not an instance any more: %v", err)
	}
	zero := 0
	_, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &zero})
	if errs.CodeOf(err) != errs.AlreadyExists || !strings.Contains(err.Error(), "不完整") ||
		!strings.Contains(err.Error(), "modavd delete 0 --yes") {
		t.Fatalf("explicit create on leftovers: %v", err)
	}
	deleted("directory without config.ini", 0)
	if !strings.Contains(strings.Join(logs.Messages(), "\n"), "ModAVD 实例 0 不完整（只剩：") {
		t.Errorf("leftovers not reported: %q", logs.Messages())
	}
	create(0) // the index is usable again

	// A create killed before mas_1.ini: the directory with config.ini.
	writeTestFile(t, avd.ConfigPath(m.Root, 1), "avd.name=mas_1\n")
	deleted("directory without .ini", 1)

	// mas_2.ini alone.
	writeTestFile(t, avd.IniPath(m.Root, 2), "path.rel=avd\\mas_2.avd\n")
	deleted(".ini only", 2)

	// instances.3 alone (the metadata write of a delete failed).
	if err := m.Root.UpdateInstanceMeta(3, map[string]*jsonord.Value{"memoryMb": jsonord.NewInt(4096)}); err != nil {
		t.Fatal(err)
	}
	deleted("metadata only", 3)

	// Nothing at all.
	if _, err := m.Delete(ctx, 4); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("nothing there: %v", err)
	}

	// Leftovers are still refused while their qemu runs or a start holds the lock.
	writeTestFile(t, avd.IniPath(m.Root, 6), "")
	saved := qemuScan
	qemuScan = func(indexes []int) map[int]win.Process { return map[int]win.Process{6: {PID: 4242}} }
	_, err = m.Delete(ctx, 6)
	qemuScan = saved
	if errs.CodeOf(err) != errs.Busy || !fileOrDirExists(avd.IniPath(m.Root, 6)) {
		t.Fatalf("running: %v", err)
	}
	wantErrorDetails(t, err, map[string]string{errs.Reason: "running"})
	l, ok, err := win.TryLock(m.lockPath(6, "start"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	_, err = m.Delete(ctx, 6)
	l.Unlock()
	if errs.CodeOf(err) != errs.Busy || !strings.Contains(err.Error(), "正在启动") {
		t.Fatalf("starting: %v", err)
	}
	deleted(".ini only, after all", 6)

	// A junction as the leftover directory is not followed; what it points to stays.
	target := filepath.Join(testutil.TempDir(t), "elsewhere")
	writeTestFile(t, filepath.Join(target, "userdata-qemu.img"), "someone else's disk")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", avd.Dir(m.Root, 7), target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
	defer os.Remove(avd.Dir(m.Root, 7))
	if _, err := m.Delete(ctx, 7); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("junction: %v", err)
	}
	if !fileOrDirExists(filepath.Join(target, "userdata-qemu.img")) {
		t.Fatal("junction target touched")
	}
}

// ==================== diagnostic_review_windows_test.go ====================
func TestDeleteDiagnosticHistoryBeforeRemovingPolicy(t *testing.T) {
	m := diagnosticTestManager(t)
	if _, err := m.SetDiagnostics(context.Background(), 0, true); err != nil {
		t.Fatal(err)
	}
	seedDiagnosticLogs(t, m)
	other := mkLog(t, m.Root.LogsDir(), "mas_1-20261028-120000.log", 100, -10)
	saved := removeRetainedLog
	failed := false
	removeRetainedLog = func(f logFile, log *logx.Logger) unlinkResult {
		lock, free, err := win.Lock(filepath.Join(m.Root.LogsDir(), ".modavd-retention.lock"), 0)
		if lock != nil {
			lock.Unlock()
		}
		if err != nil || free {
			t.Fatal("delete exposed off history before cleanup was serialized", err)
		}
		if !failed {
			failed = true
			return unlinkFailed
		}
		return saved(f, log)
	}
	t.Cleanup(func() { removeRetainedLog = saved })
	if _, err := m.Delete(context.Background(), 0); err == nil {
		t.Fatal("delete ignored incomplete diagnostic cleanup")
	}
	if _, err := os.Stat(filepath.Join(m.Root.AvdHome(), "mas_0.avd", "config.ini")); err != nil {
		t.Fatal("instance removed before cleanup completed", err)
	}
	removeRetainedLog = saved
	if _, err := m.Delete(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), "mas_0-crashdumps")); !os.IsNotExist(err) {
		t.Fatal("delete left dump archive", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("another instance's ordinary history removed", err)
	}
	for _, prefix := range []string{"mas_0-", "logcat-mas_0-", "modavd-bridge-0-"} {
		count := 0
		for _, name := range names(t, m.Root.LogsDir()) {
			if strings.HasPrefix(name, prefix) && !strings.HasSuffix(name, "-bootfail") {
				count++
			}
		}
		if count != 10 {
			t.Fatalf("history %s = %d", prefix, count)
		}
	}
}

func TestUnexpectedCrashArchiveSkipsOnlyThatItem(t *testing.T) {
	m := diagnosticTestManager(t)
	archive := filepath.Join(m.Root.LogsDir(), "mas_0-crashdumps")
	if err := os.WriteFile(archive, []byte("unrelated regular file"), 0o644); err != nil {
		t.Fatal(err)
	}
	for k := 0; k < 12; k++ {
		mkLog(t, m.Root.LogsDir(), "mas_0-20261105-1200"+string(rune('A'+k))+".log", 10, k)
	}
	removed, _, err := m.cleanupDiagnostics(context.Background(), 0)
	if err != nil || removed != 2 {
		t.Fatalf("cleanup stopped at unexpected archive: %d/%v", removed, err)
	}
	if raw, err := os.ReadFile(archive); err != nil || string(raw) != "unrelated regular file" {
		t.Fatalf("archive path touched: %q/%v", raw, err)
	}
}

func TestBootFailureSurvivesIdentityAndRetentionLockFailures(t *testing.T) {
	for _, failure := range []string{"identity", "retention-lock"} {
		t.Run(failure, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			i := 6
			if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
				t.Fatal(err)
			}
			if failure == "identity" {
				saved := bootDiagSelfProcess
				bootDiagSelfProcess = func() (win.Process, bool) { return win.Process{}, false }
				t.Cleanup(func() { bootDiagSelfProcess = saved })
			} else {
				if err := os.MkdirAll(filepath.Join(r.LogsDir(), ".modavd-retention.lock"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			got := m.saveBootFailure(context.Background(), 6, errs.New(errs.Timeout, "fixture boot timeout"), true)
			dir := errs.DetailsOf(got)[errs.BootDiagDir]
			if dir == "" || !strings.HasSuffix(dir, "-bootfail") {
				t.Fatalf("lost completed boot failure: %v", got)
			}
			if raw, err := os.ReadFile(filepath.Join(dir, "logcat.txt")); err != nil || !strings.Contains(string(raw), "zygote: fake") {
				t.Fatalf("lost collected logcat: %s/%v", raw, err)
			}
		})
	}
}

// ==================== diagnostics_windows_test.go ====================
func diagnosticTestManager(t *testing.T) *Manager {
	t.Helper()
	m, _ := portPlanTestRoot(t, 0)
	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return nil }
	t.Cleanup(func() { qemuScan = saved })
	if err := os.MkdirAll(m.Root.LogsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	return m
}

func seedDiagnosticLogs(t *testing.T, m *Manager) {
	t.Helper()
	for k := 0; k < 12; k++ {
		mkLog(t, m.Root.LogsDir(), fmt.Sprintf("mas_0-20261028-1200%02d.log", k), 10, k)
		mkLog(t, m.Root.LogsDir(), fmt.Sprintf("logcat-mas_0-20261028-1200%02d.txt", k), 20, k)
		mkLog(t, m.Root.LogsDir(), fmt.Sprintf("modavd-bridge-0-20261028-1200%02d.log", k), 30, k)
	}
	for k := 0; k < 5; k++ {
		mkDiag(t, m.Root.LogsDir(), fmt.Sprintf("mas_0-20261028-1200%02d-bootfail", k), k)
	}
	dir := filepath.Join(m.Root.LogsDir(), "mas_0-crashdumps")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mkLog(t, dir, "test.dmp", 100, 0)
}

func TestDiagnosticsPreviewAndOffUseSamePlan(t *testing.T) {
	m := diagnosticTestManager(t)
	if _, err := m.SetDiagnostics(context.Background(), 0, true); err != nil {
		t.Fatal(err)
	}
	seedDiagnosticLogs(t, m)
	m.pruneLogs(0)
	if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), "mas_0-20261028-120000.log")); err != nil {
		t.Fatal("diagnostics used the ordinary ten-file retention", err)
	}
	preview, err := m.PreviewDiagnostics(context.Background(), 0)
	if err != nil || preview.Files != 9 || preview.Bytes != 320 {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	result, err := m.SetDiagnostics(context.Background(), 0, false)
	if err != nil || result.Files != preview.Files || result.Bytes != preview.Bytes {
		t.Fatalf("off = %+v, %v; preview %+v", result, err, preview)
	}
	if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), "mas_0-crashdumps")); !os.IsNotExist(err) {
		t.Fatalf("off left the crash archive: %v", err)
	}
	states, err := diagnostics.Read(m.Root)
	if err != nil || states[0].Enabled || states[0].Since != "" {
		t.Fatalf("off metadata = %+v, %v", states, err)
	}
	if again, err := m.SetDiagnostics(context.Background(), 0, false); err != nil || again.Files != 0 || again.Bytes != 0 {
		t.Fatalf("repeated off = %+v, %v", again, err)
	}
}

func TestDiagnosticsRepeatedOffFinishesFailedCleanup(t *testing.T) {
	m := diagnosticTestManager(t)
	if _, err := m.SetDiagnostics(context.Background(), 0, true); err != nil {
		t.Fatal(err)
	}
	seedDiagnosticLogs(t, m)
	saved := removeRetainedLog
	t.Cleanup(func() { removeRetainedLog = saved })
	failed := false
	removeRetainedLog = func(f logFile, log *logx.Logger) unlinkResult {
		if !failed {
			failed = true
			return unlinkFailed
		}
		return saved(f, log)
	}
	first, err := m.SetDiagnostics(context.Background(), 0, false)
	if errs.CodeOf(err) != errs.Internal || !failed || first.Files != 8 {
		t.Fatalf("partial off = %+v, %v", first, err)
	}
	removeRetainedLog = saved
	second, err := m.SetDiagnostics(context.Background(), 0, false)
	if err != nil || second.Files != 1 {
		t.Fatalf("retry did not finish off = %+v, %v", second, err)
	}
}

func TestDiagnosticsUnreadableMetadataDeletesNothing(t *testing.T) {
	m := diagnosticTestManager(t)
	seedDiagnosticLogs(t, m)
	if err := os.WriteFile(m.Root.MetadataPath(), []byte(`{"instances":`), 0o644); err != nil {
		t.Fatal(err)
	}
	before := names(t, m.Root.LogsDir())
	if _, _, err := m.cleanupDiagnostics(context.Background(), 0); errs.CodeOf(err) != errs.MetadataUnreadable {
		t.Fatalf("corrupt metadata = %v", err)
	}
	for _, name := range before {
		if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), name)); err != nil {
			t.Fatal("corrupt metadata allowed deletion", name, err)
		}
	}
}

func TestDiagnosticsDeniedMetadataDeletesNothing(t *testing.T) {
	m := diagnosticTestManager(t)
	seedDiagnosticLogs(t, m)
	path, err := syscall.UTF16PtrFromString(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	handle, err := syscall.CreateFile(path, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(handle)
	before := names(t, m.Root.LogsDir())
	if _, _, err := m.cleanupDiagnostics(context.Background(), 0); errs.CodeOf(err) != errs.MetadataUnreadable {
		t.Fatalf("denied metadata = %v", err)
	}
	for _, name := range before {
		if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), name)); err != nil {
			t.Fatal("denied metadata allowed deletion", name, err)
		}
	}
}

func TestDiagnosticsLowDiskWarnsOnceAndUsesNormalRetention(t *testing.T) {
	m := diagnosticTestManager(t)
	if _, err := m.SetDiagnostics(context.Background(), 0, true); err != nil {
		t.Fatal(err)
	}
	seedDiagnosticLogs(t, m)
	saved := diagnosticDiskFree
	t.Cleanup(func() { diagnosticDiskFree = saved })
	diagnosticDiskFree = func(string) (uint64, error) { return 1, nil }
	var warnings []string
	m.Log = logx.New(func(level logx.Level, text string) {
		if level >= logx.Warn {
			warnings = append(warnings, text)
		}
	})
	for range 2 {
		m.pruneLogs(0)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "20 GiB") {
		t.Fatalf("warnings = %q", warnings)
	}
	if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), "mas_0-20261028-120000.log")); !os.IsNotExist(err) {
		t.Fatal("low disk did not fall back to ordinary retention")
	}
	diagnosticDiskFree = func(string) (uint64, error) { return 40 << 30, nil }
	m.pruneLogs(0)
	if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), ".mas_0-diagnostics-lowdisk")); !os.IsNotExist(err) {
		t.Fatal("recovered disk did not reset warning")
	}
}

func TestDiagnosticPoolsDoNotEvictOtherInstances(t *testing.T) {
	now := time.Now()
	files := []retainedLog{
		{LogFile: logFile{Path: "normal", Size: 900 << 20, Mtime: now}, Index: 1, Kind: emulatorLog},
		{LogFile: logFile{Path: "diag-old", Size: 3 << 30, Mtime: now.Add(-time.Hour)}, Index: 0, Kind: emulatorLog},
		{LogFile: logFile{Path: "diag-new", Size: 2 << 30, Mtime: now}, Index: 0, Kind: guestLog},
		{LogFile: logFile{Path: "other-diag", Size: 3 << 30, Mtime: now}, Index: 2, Kind: emulatorLog},
		{LogFile: logFile{Path: "expired", Size: 1, Mtime: now.Add(-31 * 24 * time.Hour)}, Index: 2, Kind: guestLog},
	}
	states := map[int]diagnostics.State{0: {Enabled: true}, 2: {Enabled: true}}
	plan := planCleanup(files, 0, 10, 1<<30, states, false, now)
	if len(plan.Files) != 2 || plan.Bytes != 3<<30+1 {
		t.Fatalf("pool plan = %+v", plan)
	}
	for _, f := range plan.Files {
		if f.Path != "diag-old" && f.Path != "expired" {
			t.Fatalf("wrong pool evicted %s", f.Path)
		}
	}
}

func TestUnpublishedBootDiagIsNeverClosedLog(t *testing.T) {
	m := diagnosticTestManager(t)
	dir := filepath.Join(m.Root.LogsDir(), ".mas_0-bootfail-writing")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mkLog(t, dir, "logcat.txt", 100, 0)
	mkLog(t, m.Root.LogsDir(), "mas_1-old.log", 100, 0)
	if _, _, err := pruneLogDir(m.Root.LogsDir(), 1, 0, 0, logx.Nop()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "logcat.txt")); err != nil {
		t.Fatal("incomplete snapshot was pruned", err)
	}
	if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), "mas_1-old.log")); !os.IsNotExist(err) {
		t.Fatal("test did not exercise deletion")
	}
}

func TestRetentionBindsSelectedFileIdentity(t *testing.T) {
	m := diagnosticTestManager(t)
	dir := m.Root.LogsDir()
	path := mkLog(t, dir, "mas_0-20261028-120000.log", 8, 0)
	files, err := managedLogFiles(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("candidates = %+v, %v", files, err)
	}
	selected := files[0]
	if err := os.Rename(path, filepath.Join(dir, "original.saved")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, selected.Mtime, selected.Mtime); err != nil {
		t.Fatal(err)
	}
	removed, freed, err := applyCleanup(cleanupPlan{Files: files, Bytes: selected.Size}, logx.Nop())
	if err == nil || removed != 0 || freed != 0 {
		t.Fatalf("replaced file deleted: %d/%d/%v", removed, freed, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "new-data" {
		t.Fatalf("replacement = %q, %v", b, err)
	}
}

func TestRetentionNeverFollowsReplacementLink(t *testing.T) {
	m := diagnosticTestManager(t)
	dir := m.Root.LogsDir()
	path := mkLog(t, dir, "mas_0-20261028-120000.log", 8, 0)
	files, err := managedLogFiles(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("candidates = %+v, %v", files, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "private.txt")
	if err := os.WriteFile(outside, []byte("private"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	removed, freed, err := applyCleanup(cleanupPlan{Files: files}, logx.Nop())
	if err == nil || removed != 0 || freed != 0 {
		t.Fatalf("replaced symlink accepted: %d/%d/%v", removed, freed, err)
	}
	if b, err := os.ReadFile(outside); err != nil || string(b) != "private" {
		t.Fatalf("outside = %q, %v", b, err)
	}
}

func TestPendingBootDiagRetainsOnlyDeadOwners(t *testing.T) {
	m := diagnosticTestManager(t)
	self, ok := win.FindProcess(uint32(os.Getpid()))
	if !ok || self.Created == 0 {
		t.Fatal("self identity unavailable")
	}
	live := fmt.Sprintf(".mas_0-20261105-120000-bootfail-%d-%d-live", self.PID, self.Created)
	if err := os.Mkdir(filepath.Join(m.Root.LogsDir(), live), 0o755); err != nil {
		t.Fatal(err)
	}
	mkLog(t, filepath.Join(m.Root.LogsDir(), live), "summary.txt", 1, 0)
	for k := 0; k < 4; k++ {
		name := fmt.Sprintf(".mas_0-20261105-12000%d-bootfail-4294967292-1-stale", k)
		path := filepath.Join(m.Root.LogsDir(), name)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		mkLog(t, path, "summary.txt", 2, k)
		stamp := time.Now().Add(time.Duration(k-10) * time.Minute)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	removed, freed, err := m.cleanupDiagnostics(context.Background(), 0)
	if err != nil || removed != 1 || freed != 2 {
		t.Fatalf("stale snapshots = %d/%d/%v", removed, freed, err)
	}
	if _, err := os.Stat(filepath.Join(m.Root.LogsDir(), live)); err != nil {
		t.Fatal("active snapshot removed", err)
	}
}

func TestDiagnosticsOnlyDoesNotRewriteInstanceSettings(t *testing.T) {
	for _, disk := range []string{"64G", "8G"} {
		t.Run(disk, func(t *testing.T) {
			m := diagnosticTestManager(t)
			path := filepath.Join(m.Root.AvdHome(), "mas_0.avd", "config.ini")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			before := bytes.ReplaceAll(raw, []byte("disk.dataPartition.size=256G"), []byte("disk.dataPartition.size="+disk))
			before = bytes.ReplaceAll(before, []byte("hw.ramSize=6144M"), []byte("hw.ramSize=auto"))
			if !bytes.Contains(before, []byte("disk.dataPartition.size="+disk)) || !bytes.Contains(before, []byte("hw.ramSize=auto")) {
				t.Fatal("fixture settings did not change")
			}
			if err := os.WriteFile(path, before, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := m.Root.EditInstanceMeta(0, func(meta *jsonord.Obj) error {
				meta.Set("memoryMb", jsonord.NewInt(0))
				meta.Set("unknown", jsonord.NewString("preserve"))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			for _, enabled := range []bool{true, false} {
				result, err := m.Update(context.Background(), 0, UpdateRequest{Diagnostics: &enabled})
				if err != nil || result.AppliesNextBoot || result.Instance.Diagnostics != enabled {
					t.Fatalf("diagnostics-only update=%+v/%v", result, err)
				}
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatal("diagnostics rewrote hardware config", err)
				}
				meta := m.Root.InstanceMeta(0)
				if memory, _ := meta.Get("memoryMb").Int(); memory != 0 {
					t.Fatal("diagnostics fixed automatic memory", memory)
				}
				if value, _ := meta.Get("unknown").Str(); value != "preserve" {
					t.Fatal("unknown metadata lost")
				}
			}
		})
	}
}

func TestMixedDiagnosticsRequestValidatesHardwareFirst(t *testing.T) {
	m := diagnosticTestManager(t)
	enabled := true
	invalid := 7
	if _, err := m.Update(context.Background(), 0, UpdateRequest{Diagnostics: &enabled, CPU: &invalid}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("mixed invalid request = %v", err)
	}
	states, err := diagnostics.Read(m.Root)
	if err != nil || states[0].Enabled {
		t.Fatalf("invalid mixed request changed diagnostics: %+v/%v", states, err)
	}
}

// ==================== engine_components_test.go ====================
// writeNextEngine lays out the new engine as the real package has it (launcher
// at the top, qemu under bin\), plus properties and a matching marker.
func writeNextEngine(t *testing.T, r *root.Root, spec engine.Spec) string {
	t.Helper()
	dir := filepath.Join(r.RuntimeSDK(), "emulator", spec.Dir)
	qemuRel := filepath.ToSlash(filepath.Join(spec.QemuDir, spec.Qemu))
	layout := testutil.WriteNextEngine(t, dir, spec.Launcher, qemuRel)
	marker, err := json.Marshal(root.EngineMarker{Version: "0.50.1", BaseCommit: "0123456789abcdef",
		SHA256: map[string]string{spec.Launcher: layout.LauncherHash, qemuRel: layout.QemuHash}})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, root.EngineMarkerFile), string(marker))
	return dir
}

// TestBootComponentChecksUseInstanceEngine: a root with only the API 37 image
// and the new engine's marked launcher passes the new engine's component check
// and misses the classic one (API 34 image, classic emulator). The same list
// feeds prepareLaunch's missing check and the components item of
// precheckBeforeLaunch.
func TestBootComponentChecksUseInstanceEngine(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeNextEngine(t, r, spec)
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "platform-tools", "adb.exe"), "MZ")
	img := filepath.Join(r.RuntimeSDK(), spec.ImageSysdir)
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(img, f), "x")
	}

	if missing := precheck.MissingFor(r, engine.Next); len(missing) != 0 {
		t.Errorf("new engine: missing %v, want nothing", missing)
	}
	classic := precheck.MissingFor(r, engine.Classic)
	for _, name := range []string{root.EmulatorName, root.SystemImageName} {
		if !slices.Contains(classic, name) {
			t.Errorf("classic: missing %v, want %q", classic, name)
		}
	}

	// The precheck's components item judges the same lists.
	nextItem := precheck.ComponentsItem(precheck.ComponentsFor(r, engine.Next), func([]string) string { return "" })
	if nextItem.OK == nil || !*nextItem.OK {
		t.Errorf("new engine components item: %+v", nextItem)
	}
	classicItem := precheck.ComponentsItem(precheck.ComponentsFor(r, engine.Classic), func([]string) string { return "" })
	if classicItem.OK == nil || *classicItem.OK {
		t.Errorf("classic components item: %+v", classicItem)
	}

	// Without its launcher the new engine reports it too.
	dir := r.EngineEmulatorDir()
	if err := os.Remove(filepath.Join(dir, spec.Launcher)); err != nil {
		t.Fatal(err)
	}
	if missing := precheck.MissingFor(r, engine.Next); !slices.Contains(missing, root.EmulatorName) {
		t.Errorf("new engine without launcher: missing %v, want %q", missing, root.EmulatorName)
	}
}

// TestComponentChecksDoNotCrossEngines: a missing classic image never makes a
// complete new engine look incomplete, and a missing API 37 image never
// changes what a classic instance's create / start check sees.
func TestComponentChecksDoNotCrossEngines(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeNextEngine(t, r, spec)
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "platform-tools", "adb.exe"), "MZ")
	nextImg := filepath.Join(r.RuntimeSDK(), spec.ImageSysdir)
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(nextImg, f), "x")
	}
	classicImg := filepath.Join(r.RuntimeSDK(), root.CurrentPlatform().SystemImageDir)
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(classicImg, f), "x")
	}

	nextBefore := precheck.MissingFor(r, engine.Next)
	if len(nextBefore) != 0 {
		t.Fatalf("new engine complete root misses %v", nextBefore)
	}
	classicBefore := precheck.MissingFor(r, engine.Classic)
	// only the classic image goes: the new engine's list does not change
	if err := os.RemoveAll(classicImg); err != nil {
		t.Fatal(err)
	}
	if nextAfter := precheck.MissingFor(r, engine.Next); !slices.Equal(nextBefore, nextAfter) {
		t.Errorf("classic image missing changed the new engine's list: %v -> %v", nextBefore, nextAfter)
	}
	if m := precheck.MissingFor(r, engine.Classic); !slices.Contains(m, root.SystemImageName) {
		t.Errorf("classic misses %v, want %q", m, root.SystemImageName)
	}
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(classicImg, f), "x")
	}

	classicBefore = precheck.MissingFor(r, engine.Classic)
	// only the API 37 image goes: the classic list (create / start precheck) does not change
	if err := os.RemoveAll(nextImg); err != nil {
		t.Fatal(err)
	}
	if classicAfter := precheck.MissingFor(r, engine.Classic); !slices.Equal(classicBefore, classicAfter) {
		t.Errorf("API 37 image missing changed the classic list: %v -> %v", classicBefore, classicAfter)
	}
	nextMissing := precheck.MissingFor(r, engine.Next)
	if !slices.Contains(nextMissing, root.NextSystemImageName) || slices.Contains(nextMissing, root.SystemImageName) {
		t.Errorf("new engine misses %v, want only %q", nextMissing, root.NextSystemImageName)
	}
	e := r.MissingErrorFor(root.NextEngineName, nextMissing)
	if strings.Contains(e.Advice, root.FetchComponentsAdvice) || !strings.Contains(e.Advice, "components fetch --engine next") {
		t.Errorf("new engine advice goes to the classic fetch: %q", e.Advice)
	}
}

// TestEngineChecksPerInstanceEngine: the page's boot gate (CheckResult.engine_checks)
// is each engine's own: with only the API 37 image and the new engine installed, the
// new engine is ready while the classic one is not (its API 34 image and emulator are
// missing), so a new-engine card is not blocked by the classic check.
func TestEngineChecksPerInstanceEngine(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeNextEngine(t, r, spec)
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "platform-tools", "adb.exe"), "MZ")
	img := filepath.Join(r.RuntimeSDK(), spec.ImageSysdir)
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(img, f), "x")
	}
	m := &Manager{Root: r}
	common := []CheckItem{{ID: "path", OK: checkOK(true), Blocking: true}}
	byKind := map[string]EngineCheck{}
	for _, c := range m.prechecker().EngineChecks(common, nil) {
		byKind[c.Kind] = c
	}
	if !byKind[string(engine.Next)].Ready {
		t.Errorf("new engine gate: %+v", byKind[string(engine.Next)])
	}
	classic := byKind[string(engine.Classic)]
	if classic.Ready {
		t.Errorf("classic gate passes without its image and emulator: %+v", classic)
	}
	for _, id := range []string{"emulator", "system-image"} {
		if !slices.Contains(classic.Missing, id) {
			t.Errorf("classic missing %v, want %q", classic.Missing, id)
		}
	}
}

// writeBootableEngines lays out a root where both engines' boot checks pass:
// each engine's launcher, image and adb.
func writeBootableEngines(t *testing.T, r *root.Root, spec engine.Spec) {
	t.Helper()
	writeNextEngine(t, r, spec)
	p := root.CurrentPlatform()
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "platform-tools", p.ADB), "MZ")
	for _, dir := range []string{
		filepath.Join(r.RuntimeSDK(), p.SystemImageDir),
		filepath.Join(r.RuntimeSDK(), spec.ImageSysdir),
	} {
		for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
			writeTestFile(t, filepath.Join(dir, f), "x")
		}
	}
	emuDir := filepath.Join(r.RuntimeSDK(), "emulator")
	writeTestFile(t, filepath.Join(emuDir, p.Emulator), "MZ")
	writeTestFile(t, filepath.Join(emuDir, "qemu", p.QemuDir, p.QEMU), "MZ")
	// the classic engine counts as our build when its headless qemu carries the mark
	writeTestFile(t, filepath.Join(emuDir, "qemu", p.QemuDir, p.QEMUHeadless), root.SelfBuiltMark)
	writeTestFile(t, filepath.Join(emuDir, root.EngineProps), "Pkg.Revision=1.2.3\nPkg.BuildId=mas-99\n")
}

// TestEngineChecksAccelerationPerEngine: the acceleration item is each engine's
// own probe result. Only the engine whose launcher failed is blocked, and two
// successful probes block neither.
func TestEngineChecksAccelerationPerEngine(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeBootableEngines(t, r, spec)
	m := &Manager{Root: r}
	common := []CheckItem{{ID: "path", OK: checkOK(true), Blocking: true}}
	okAccel := CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(true), Blocking: true}
	classicBad := CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(false), Blocking: true, Reason: "经典启动器超时"}
	nextBad := CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(false), Blocking: true, Reason: "新引擎启动器超时"}
	cases := []struct {
		name                  string
		classic, next         CheckItem
		wantClassic, wantNext bool
	}{
		{"classic fails, next passes", classicBad, okAccel, false, true},
		{"classic passes, next fails", okAccel, nextBad, true, false},
		{"both pass", okAccel, okAccel, true, true},
	}
	for _, c := range cases {
		byKind := map[string]EngineCheck{}
		for _, e := range m.prechecker().EngineChecks(common, map[engine.Kind]CheckItem{engine.Classic: c.classic, engine.Next: c.next}) {
			byKind[e.Kind] = e
		}
		for kind, want := range map[string]bool{string(engine.Classic): c.wantClassic, string(engine.Next): c.wantNext} {
			if got := byKind[kind].Ready; got != want {
				t.Errorf("%s: %s ready = %v, want %v (%+v)", c.name, kind, got, want, byKind[kind])
			}
		}
	}
}

// TestRootInfoShowsNextEngineVersion: status (list / info) carries the new
// engine's version when it is installed, and the classic fields stay as they
// are; without it the JSON has no new fields.
func TestRootInfoShowsNextEngineVersion(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "emulator", root.CurrentPlatform().Emulator), "classic")
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "emulator", root.EngineProps), "Pkg.Revision=1.2.3\nPkg.BuildId=mas-35\n")
	m := &Manager{Root: r}
	classic := m.RootInfo()
	if classic.Version != "0.35.0" || classic.NextVersion != "" || classic.NextBuildID != "" {
		t.Fatalf("classic root info: %+v", classic)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeNextEngine(t, r, spec)
	info := m.RootInfo()
	if info.Version != classic.Version || info.BuildID != classic.BuildID ||
		info.NextVersion != "0.50.1" || info.NextBuildID != "0.50.1" {
		t.Fatalf("next root info: %+v (classic was %+v)", info, classic)
	}
}

// TestPrecheckEmulatorItemUsesInstanceEngine: the emulator-version item reads
// the new engine's directory and marker, not the classic launcher's version.
func TestPrecheckEmulatorItemUsesInstanceEngine(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "emulator", root.CurrentPlatform().Emulator), "classic")
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "emulator", root.EngineProps), "Pkg.Revision=1.2.3\nPkg.BuildId=mas-99\n")
	writeNextEngine(t, r, spec)

	m := &Manager{Root: r}
	item := precheck.PlatformEmulatorItem(m.prechecker().EmulatorFactsFor(engine.Next))
	if item.OK == nil || !*item.OK {
		t.Fatalf("new engine item: %+v", item)
	}
	if !strings.Contains(item.Reason, "37.9.9") || strings.Contains(item.Reason, "1.2.3") {
		t.Fatalf("the new engine's item reads the classic version: %q", item.Reason)
	}
	classic := precheck.PlatformEmulatorItem(m.prechecker().EmulatorFactsFor(engine.Classic))
	if classic.OK == nil || *classic.OK {
		t.Fatalf("classic item: %+v", classic)
	}
}

// ==================== engine_create_windows_test.go ====================
// nextImage makes what avd.Create requires for a next instance: the API 37
// system image directory, and the engine's launcher, qemu, properties and
// marker (writeNextEngine, B3's check reads them).
func nextImage(t *testing.T, m *Manager, spec engine.Spec) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, m.Root, spec)
}

// TestCreateNextRunsSetup: a next create goes through the same setup as a
// classic one (boot, init, shutdown) now that B5 boots it. The boot itself is
// faked; afterBootNext is tested on its own (afterboot_next_test.go).
func TestCreateNextRunsSetup(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()

	t.Setenv(engine.PreviewEnv, "")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("image missing: %v", err)
	}
	nextImage(t, m, spec)

	var h createHooks
	h.start = func(m *Manager, _ context.Context, i int, _ StartOptions) (*StartResult, error) {
		// The one next step after the boot: recorded as initialized.
		if err := writeInitMetaFixture(m.Root, i, true, "", "", false, "host", nil); err != nil {
			return nil, err
		}
		return &StartResult{LogFile: `D:\r\logs\mas_1-next.log`}, nil
	}
	h.install(t)
	createCheck = (*Manager).checkCreated // the next setup's own check

	var first Progress
	info, err := m.Create(ctx, CreateRequest{Engine: engine.Next, Progress: func(ev Progress) {
		if first.Step == "" {
			first = ev
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	if first.CreateETA.TotalMS != 50000 { // one boot: no restart to activate the modules
		t.Errorf("estimate at the start: %+v", first)
	}
	if info.Engine != "next" || info.Status != StatusOffline || info.Creation != "" || !info.Initialized {
		t.Fatalf("info = %+v, want a next instance set up and stopped", info)
	}
	if h.stopped != 1 {
		t.Errorf("the setup shut down %d times, want 1", h.stopped)
	}
	if len(h.opts) != 1 || !h.opts[0].creating {
		t.Fatalf("setup boot options %+v", h.opts)
	}
	if meta := m.Root.InstanceMeta(info.Index); meta == nil || meta.Get("creationState") != nil ||
		meta.Get("creationError") != nil {
		t.Fatal("creation keys left in mas-avd.json")
	}
	if v, _ := m.Root.InstanceMeta(info.Index).Get("engine").Str(); v != "next" {
		t.Errorf("engine key = %q", v)
	}
	if c := info.EngineCaps; c == nil || !c.Known || c.Bridge || c.PlayStore || !info.PlayStore || c.KernelSU || c.GuestLibPatches ||
		!c.AppProxy || !c.ProxyNextBoot || !c.AppKeepalive || !c.Diagnostics || c.GLES32 || c.Keymap || !c.KeymapManage || !c.Clone ||
		!c.Disk.Info || !c.Disk.Compact || !c.Disk.Trim || !c.Disk.DownloadDisk || !c.Disk.Grow {
		t.Errorf("engine caps = %+v, want the new engine's", c)
	}
	entries, err := os.ReadDir(info.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "userdata") {
			t.Errorf("create made a data disk file %s; the engine makes it at its first boot", e.Name())
		}
	}
}

func TestNextCustomResources(t *testing.T) {
	m, _ := opsTestManager(t)
	spec, _ := engine.For(engine.Next)
	nextImage(t, m, spec)
	mb, cpu, fps := 1537, 3, 200
	ctx := t.Context()
	created, err := m.Create(ctx, CreateRequest{Engine: engine.Next, filesOnly: true, MemoryMB: &mb, CPU: &cpu, FPS: &fps})
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	if c := created.Config; c.CPU != cpu || c.MemoryMB != mb || c.FPS != fps {
		t.Fatalf("created: %+v", c)
	}
	check := func(want string, wantLowRAM bool) {
		t.Helper()
		in, err := avd.Get(m.Root, i)
		if err != nil {
			t.Fatal(err)
		}
		boot := avd.MemoryFor(m.Root, i)
		err = in.CheckNextResources(boot)
		cores, ok := in.CPU()
		if err != nil || boot != mb || in.Config.Value("hw.ramSize") != want || !ok || cores != cpu || in.FPS() != fps {
			t.Fatalf("boot %d/%v, cfg %v", boot, err, in.Config)
		}
		args, err := launchArgsFor(engine.Next, in, 20000, boot, hostlaunch.ArgsOptions{GPUMode: "host"})
		if err != nil {
			t.Fatalf("launch args: %v/%v", args, err)
		}
		got := strings.Join(args, " ")
		if !strings.Contains(got, "-memory "+want) || strings.Contains(got, "-lowram") != wantLowRAM {
			t.Fatalf("launch args: %v", args)
		}
	}
	check("1537", true)
	mb, cpu, fps = 3585, 5, 500
	up, err := m.Update(ctx, i, UpdateRequest{MemoryMB: &mb, CPU: &cpu, FPS: &fps})
	if err != nil || up.Instance.Config.CPU != cpu || up.Instance.Config.MemoryMB != mb || up.Instance.Config.FPS != fps || len(up.Warnings) > 0 {
		t.Fatalf("update: %+v/%v", up, err)
	}
	mb, cpu, fps = 8192, 6, 60
	up, err = m.Update(ctx, i, UpdateRequest{MemoryMB: &mb, CPU: &cpu, FPS: &fps})
	if err != nil || up.Instance.Config.CPU != cpu || up.Instance.Config.MemoryMB != mb || up.Instance.Config.FPS != fps || len(up.Warnings) > 0 {
		t.Fatalf("upper-bound update: %+v/%v", up, err)
	}
	check("8192", false)
	bad := 8193
	if _, err := m.Update(ctx, i, UpdateRequest{MemoryMB: &bad}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("above engine limit: %v", err)
	}
	check("8192", false)
}

func TestNextInvalidFPSStatusRepair(t *testing.T) {
	m, _ := opsTestManager(t)
	spec, _ := engine.For(engine.Next)
	nextImage(t, m, spec)
	ctx := t.Context()
	created, err := m.Create(ctx, CreateRequest{Engine: engine.Next, filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	path := avd.ConfigPath(m.Root, created.Index)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(data), "hw.lcd.vsync=60", "hw.lcd.vsync=bad", 1)
	if broken == string(data) {
		t.Fatal("missing fixture rate")
	}
	if err := os.WriteFile(path, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := m.Info(ctx, created.Index)
	if err != nil {
		t.Fatal(err)
	}
	marshalConfig := func(c InstanceConfig) string {
		t.Helper()
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if raw := marshalConfig(info.Config); !strings.Contains(raw, `"fps":60`) || !strings.Contains(raw, `"fps_invalid":true`) {
		t.Fatalf("settings readback did not mark the bad saved rate: %s", raw)
	}
	fps := 60
	updated, err := m.Update(ctx, created.Index, UpdateRequest{FPS: &fps})
	if err != nil {
		t.Fatal(err)
	}
	if raw := marshalConfig(updated.Instance.Config); !strings.Contains(raw, `"fps":60`) || strings.Contains(raw, `"fps_invalid"`) {
		t.Fatalf("settings returned invalid after save: %s", raw)
	}
}

// TestCreateNextResume: a failed next setup leaves create_failed, and
// create --resume runs it again (the B2 transitional refusal is gone).
func TestCreateNextResume(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	nextImage(t, m, spec)

	var h createHooks
	h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return &StartResult{LogFile: `D:\r\logs\mas_1-next.log`}, nil
	}
	h.check = errs.New(errs.NotReady, "没做完：首次初始化")
	h.install(t)

	i := 6
	_, err := m.Create(ctx, CreateRequest{Engine: engine.Next, Index: &i})
	if err == nil || !strings.Contains(err.Error(), "新建失败") {
		t.Fatalf("the setup should have failed: %v", err)
	}
	early, infoErr := m.Info(ctx, i)
	if infoErr != nil || early.Creation != creationFailed || early.Status != StatusCreateFailed {
		t.Fatalf("after the failure: %+v, %v", early, infoErr)
	}

	h.check = nil
	h.start = func(m *Manager, _ context.Context, i int, _ StartOptions) (*StartResult, error) {
		if err := writeInitMetaFixture(m.Root, i, true, "", "", false, "host", nil); err != nil {
			return nil, err
		}
		return &StartResult{LogFile: `D:\r\logs\mas_1-next2.log`}, nil
	}
	done, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if done.Status != StatusOffline || done.Creation != "" || !done.Initialized {
		t.Fatalf("after resume: %+v", done)
	}
}

// TestRequireBootableEngine: the host gates the new engine's boot (the preview
// variable does not); an unknown engine never boots.
func TestRequireBootableEngine(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "")
	in := &avd.Instance{Index: 1, Engine: engine.Next}
	if _, ok := engine.For(engine.Next); ok {
		if err := requireBootableEngine(in); err != nil {
			t.Errorf("next on a supported host: %v", err)
		}
	} else if err := requireBootableEngine(in); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("next on an unsupported host: %v", err)
	}
	t.Setenv(engine.PreviewEnv, "1")
	if _, ok := engine.For(engine.Next); ok {
		if err := requireBootableEngine(in); err != nil {
			t.Errorf("next with the preview variable: %v", err)
		}
	}
	if err := requireBootableEngine(&avd.Instance{Index: 1, Engine: engine.Kind("mystery")}); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("unknown engine: %v", err)
	}
	if err := requireBootableEngine(&avd.Instance{Index: 1}); err != nil {
		t.Errorf("classic: %v", err)
	}
}

// TestNextUnsupportedEntriesRefused: the execution bridge,
// classic KernelSU installation and GLES 3.2 stay
// refused for the new engine (the boot itself is B5's now).
func TestNextUnsupportedEntriesRefused(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	nextImage(t, m, spec)
	created, err := m.Create(ctx, CreateRequest{Engine: engine.Next, filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	check := func(name string, err error, want string) {
		t.Helper()
		if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want Unsupported with %q", name, err, want)
		}
	}
	for _, action := range []string{"install", "uninstall", "verify", "restore"} {
		_, err := m.Bridge(ctx, i, action)
		check("bridge "+action, err, "当前整包没有新引擎执行桥")
	}
	if fileOrDirExists(bridgeMarker(m.Root, i)) {
		t.Error("bridge wrote its boot marker")
	}
	if m.Root.InstanceMeta(i).Has(bridgeMetaKey) {
		t.Error("bridge wrote its setting")
	}
	check("kernelsu", m.KernelSUCheck(i, "install"), "KernelSU")

	// GLES 3.2 names the engine, not the missing bridge.
	metaBefore, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	entriesBefore, err := os.ReadDir(created.Path)
	if err != nil {
		t.Fatal(err)
	}
	glesErr := m.GLES32Check(i, "on")
	check("gles32", glesErr, "新引擎目前不支持报告 GLES 3.2")
	if strings.Contains(glesErr.Error(), "执行桥") {
		t.Errorf("gles32 names the bridge, not the engine: %v", glesErr)
	}
	metaAfter, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(metaAfter) != string(metaBefore) {
		t.Errorf("metadata changed:\n got %s\nwant %s", metaAfter, metaBefore)
	}
	entriesAfter, err := os.ReadDir(created.Path)
	if err != nil {
		t.Fatal(err)
	}
	names := func(entries []os.DirEntry) []string {
		out := make([]string, len(entries))
		for k, e := range entries {
			out[k] = e.Name()
		}
		return out
	}
	if !slices.Equal(names(entriesAfter), names(entriesBefore)) {
		t.Errorf("instance folder changed: %v -> %v", names(entriesBefore), names(entriesAfter))
	}
}

// TestInvalidEngineEntriesRefused: instances.<i>.engine that is there but not a
// string is "engine unclear", not classic. The instance is still listed (engine
// reported as unknown), but create --resume and start refuse it before a boot,
// a lock or a metadata write.
func TestInvalidEngineEntriesRefused(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	created, err := m.Create(ctx, CreateRequest{filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	// An instance waiting for its init (what a create that stopped half way
	// leaves) whose engine field was corrupted to a number.
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(root.InstanceEngineKey, jsonord.NewInt(1))
		meta.Set("creationState", jsonord.NewString(creationFailed))
		meta.Set("creationError", jsonord.NewString("test: waiting for init"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	metaBefore, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	locksBefore := map[string]bool{}
	for _, kind := range []string{"create", "start", "stop", "bridge"} {
		locksBefore[kind] = fileOrDirExists(m.lockPath(i, kind))
	}
	h := &createHooks{}
	h.install(t)

	idx := i
	_, err = m.Create(ctx, CreateRequest{Index: &idx, Resume: true})
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "引擎不明") {
		t.Fatalf("create --resume: %v, want Unsupported saying the engine is unclear", err)
	}
	if len(h.order) != 0 {
		t.Errorf("create --resume ran a boot: %v", h.order)
	}
	_, err = m.Start(ctx, i, StartOptions{})
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "引擎不明") {
		t.Fatalf("start: %v, want Unsupported saying the engine is unclear", err)
	}
	// The disk entries share the same check, before the overlay is looked at.
	if _, err := m.DiskInfo(ctx, i); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "引擎不明") {
		t.Errorf("disk info: %v, want Unsupported saying the engine is unclear", err)
	}
	for kind, before := range locksBefore {
		if got := fileOrDirExists(m.lockPath(i, kind)); got != before {
			t.Errorf("the %s lock changed (before %v, after %v)", kind, before, got)
		}
	}
	metaAfter, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(metaAfter) != string(metaBefore) {
		t.Errorf("metadata changed:\n got %s\nwant %s", metaAfter, metaBefore)
	}

	list, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got *InstanceInfo
	for k := range list.Instances {
		if list.Instances[k].Index == i {
			got = &list.Instances[k]
		}
	}
	if got == nil {
		t.Fatalf("instance %d is not listed", i)
	}
	if got.Engine != string(engine.Unknown) {
		t.Errorf("listed engine = %q, want %q (never classic)", got.Engine, engine.Unknown)
	}
	if c := got.EngineCaps; c == nil || c.Known || c.Bridge || c.PlayStore || c.KernelSU || c.Disk.Compact {
		t.Errorf("listed engine caps = %+v, want an unclear engine with nothing", c)
	}
}

// TestRootInfoEngines: the create form's engine list is there without any
// preview variable where this host can run the engine, and the preview
// variable changes nothing.
func TestRootInfoEngines(t *testing.T) {
	m := New(managerTestRoot(t, 1), nil)
	t.Setenv(engine.PreviewEnv, "")
	info := m.RootInfo()
	if !info.PreviewEngines {
		t.Fatal("PreviewEngines is false")
	}
	_, hostOK := engine.For(engine.Next)
	if !hostOK {
		if info.Engines != nil {
			t.Errorf("host cannot run the new engine: Engines = %+v, want none", info.Engines)
		}
		return
	}
	if len(info.Engines) != 1 || info.Engines[0].Kind != string(engine.Next) {
		t.Fatalf("Engines = %+v, want the new engine", info.Engines)
	}
	if c := info.Engines[0].EngineCaps; !c.Known || c.Bridge || c.MinMemoryMB != 1024 || c.MaxMemoryMB != 8192 || c.MinCPU != 1 || c.MaxCPU != 6 || c.MinFPS != 15 || c.MaxFPS != 500 || !slices.Equal(c.FPSChoices, engine.NextFPSChoices) || c.DefaultCPU != 6 || c.DefaultFPS != 60 || !slices.Equal(c.CPUChoices, []int{1, 2, 4, 6}) || !slices.Equal(c.MemoryChoices, []int{1024, 1536, 2048, 3072, 4096, 6144, 8192}) {
		t.Errorf("new engine option = %+v", c)
	}
	t.Setenv(engine.PreviewEnv, "1")
	if again := m.RootInfo(); len(again.Engines) != len(info.Engines) || again.PreviewEngines != info.PreviewEngines {
		t.Errorf("preview variable changed the engine list: %+v -> %+v", info, again)
	}
}

// ==================== engine_process_windows_test.go ====================
// nextRuntimeIni is a real new-engine runtime file (the gRPC token is fake):
// adb %d, console %d, avd.dir %s, gRPC %d.
const nextRuntimeIni = "port.adb=%d\nlauncher.dir=E:\\x\\engine\\emulator\nemulator.version=37.1.11\n" +
	"port.serial=%d\nemulator.build=redacted\navd.id=next299w\navd.name=next299w\n" +
	"cmdline=\"qemu-system-x86_64\" \"@dummy\"  \"-grpc-use-token\"\n" +
	"avd.dir=%s\ngrpc.port=%d\ngrpc.allowlist=E:\\x\\engine\\emulator\\lib\\emulator_access.json\n" +
	"grpc.token=SECRET-TOKEN-1234\n"

// fakeProcessAt is a process whose start time is at; nothing real is behind it
// (the claiming code only reads PID, creation time and the runtime file).
func fakeProcessAt(pid uint32, at time.Time) host.Process {
	ft := syscall.NsecToFiletime(at.UnixNano())
	return host.Process{PID: pid, Name: "qemu-system-x86_64.exe",
		Created: uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)}
}

func writeNextRuntime(t *testing.T, dir string, pid uint32, body string, written time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, fmt.Sprintf("pid_%d.ini", pid))
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, written, written); err != nil {
		t.Fatal(err)
	}
}

// nextInstance creates a next instance (files only) and returns its index.
func nextInstance(t *testing.T, m *Manager) int {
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
	if _, err := m.Create(context.Background(), CreateRequest{Engine: engine.Next, Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	return i
}

// TestScanQemuNextRuntimeOnly: the new engine is found by its runtime file
// alone - no command line is read - and only while the process it names is in
// the process table.
func TestScanQemuNextRuntimeOnly(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	now := time.Now()
	p := fakeProcessAt(4242, now.Add(-time.Minute))
	writeNextRuntime(t, adb.NextDiscoveryDir(m.Root), p.PID,
		fmt.Sprintf(nextRuntimeIni, 31181, 31180, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd"), 31182), now)

	saved := listQemuProcesses
	t.Cleanup(func() { listQemuProcesses = saved })
	listQemuProcesses = func() ([]host.Process, error) { return []host.Process{p}, nil }
	found, err := scanQemuOf([]*root.Root{m.Root}, []int{i})
	if err != nil || found[i].PID != p.PID {
		t.Fatalf("scanQemuOf = %v, %v; want %d", found, err, p.PID)
	}

	// The PID is gone from the process table: the runtime file alone is not enough.
	listQemuProcesses = func() ([]host.Process, error) { return nil, nil }
	if found, err = scanQemuOf([]*root.Root{m.Root}, []int{i}); err != nil || len(found) != 0 {
		t.Fatalf("scan without the process = %v, %v", found, err)
	}
}

// TestStatusNextPortsFromRuntime: a running next instance reports the PID and
// the ports its runtime file names, not the plan's.
func TestStatusNextPortsFromRuntime(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	now := time.Now()
	p := fakeProcessAt(4242, now.Add(-time.Minute))
	writeNextRuntime(t, adb.NextDiscoveryDir(m.Root), p.PID,
		fmt.Sprintf(nextRuntimeIni, 31181, 31180, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd"), 31182), now)

	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	booted := false
	info := m.instanceInfo(context.Background(), in, &p, &booted)
	if info.PID != 4242 || info.Ports != (Ports{Console: 31180, Adb: 31181, Grpc: 31182}) ||
		info.Serial != "emulator-31180" || info.AdbAddress != "127.0.0.1:31181" ||
		info.Screencap.Shm != "SHM_videmulator31180" {
		t.Fatalf("info = %+v", info)
	}
	if info.Engine != "next" || info.Window {
		t.Errorf("engine/window = %q/%v", info.Engine, info.Window)
	}
}

// TestStartNextAdoptsHeadless: a start of a running next instance adopts it,
// runs the next after-boot setup and reports that the window program could not
// be started (this root has no fishtank.exe): the instance stays up headless.
func TestStartNextAdoptsHeadless(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.ADB.Exec = fakeAdbInProcess
	ctx := context.Background()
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

	res, err := m.Start(ctx, i, StartOptions{Window: true, NoBridge: true, Timeout: time.Minute})
	if errs.CodeOf(err) == errs.Busy {
		t.Skipf("ports of instance %d are in use on this machine: %v", i, err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if res.Launched || res.Instance.Window {
		t.Errorf("adopted as launched/windowed: %+v", res)
	}
	warned := false
	for _, w := range res.Warnings {
		warned = warned || strings.Contains(w, "窗口程序")
	}
	if !warned {
		t.Errorf("no warning that the window program did not start: %q", res.Warnings)
	}
	if meta := m.Root.InstanceMeta(i); !jsonTruthy(meta.Get("initialized")) {
		t.Error("the next after-boot setup did not initialize the instance")
	}
}

// Exercise Stop with the new engine's runtime ports, a fake adb and a console
// that replies KO even when its kill succeeds. Only the process exit counts.
func TestStopNext(t *testing.T) {
	normal := []string{"get-state", guestHomeScript, "sync", guestShutdownCommand, guestShutdownProbe}
	for _, tc := range []struct {
		name, method   string
		commands       []string
		synced, resend bool
	}{
		{"Android shuts down", "graceful", normal, true, false},
		{"resend before shutdown", "graceful", append(slices.Clone(normal), guestShutdownCommand, guestShutdownProbe), true, true},
		{"Android hangs", "sync_kill", append(slices.Clone(normal), "sync"), true, false},
		{"both syncs and console fail", "sync_kill+terminate", append(slices.Clone(normal), "sync"), false, false},
		{"still launching", "launching_kill", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			i := nextInstance(t, m)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			console := ln.Addr().(*net.TCPAddr).Port
			p := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, console, false, "")
			writeNextRuntime(t, adb.NextDiscoveryDir(r), p.PID, fmt.Sprintf(nextRuntimeIni,
				console+1, console, filepath.Join(r.AvdHome(), root.AvdName(i)+".avd"), console+2), time.Now())
			proc, err := os.FindProcess(int(p.PID))
			if err != nil {
				t.Fatal(err)
			}
			defer proc.Release()
			terminate := tc.method == "sync_kill+terminate"
			killed := make(chan bool, 1)
			go func() { killed <- serveConsoleOnce(ln, !terminate, proc) }()

			launching := tc.method == "launching_kill"
			if launching {
				for _, kind := range []string{"start", "boot"} {
					l, ok, err := m.tryOperationLock(i, kind)
					if err != nil || !ok {
						t.Fatalf("lock %s: %v %v", kind, ok, err)
					}
					defer l.Unlock()
				}
			}
			savedScan, savedOps, savedWait := qemuScan, stopOpsOf, homeWait
			t.Cleanup(func() { qemuScan, stopOpsOf, homeWait = savedScan, savedOps, savedWait })
			homeWait = 20 * time.Millisecond
			setResend(t, 1, 10*time.Millisecond)
			qemuScan = func([]int) map[int]host.Process {
				if launching {
					launching = false // qemu appears during the wait for the start
					return nil
				}
				return map[int]host.Process{i: p}
			}
			// Shorten the waits for a hung guest and a console that cannot end it.
			if strings.HasPrefix(tc.method, "sync_kill") {
				stopOpsOf = func(mm *Manager, ctx context.Context, i int, q host.Process) stopOps {
					ops := savedOps(mm, ctx, i, q)
					graceful, kill := ops.Graceful, ops.ConsoleKill
					ops.Graceful = func(d time.Duration) string {
						started := time.Now()
						why := graceful(min(d, time.Second))
						if time.Since(started) < time.Second {
							t.Error("fell back before the shutdown window expired")
						}
						return why
					}
					if terminate {
						ops.ConsoleKill = func(d time.Duration) error { return kill(min(d, time.Second)) }
					}
					return ops
				}
			}

			var commands []string
			var homeAt time.Time
			probes := 0
			target := []string{"-P", strconv.Itoa(r.AdbServerPort()), "-s", fmt.Sprintf("emulator-%d", console)}
			t.Setenv(fakeAdbHomeEnv, "app")
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				if len(args) < 5 || !slices.Equal(args[:4], target) ||
					(args[4] != "get-state" && args[4] != "shell") {
					t.Fatalf("unexpected adb call: %q", args)
				}
				cmd := args[len(args)-1]
				commands = append(commands, cmd)
				switch cmd {
				case guestHomeScript:
					homeAt = time.Now()
				case "sync":
					if time.Since(homeAt) < homeWait {
						t.Error("did not wait for the foreground app")
					}
					if terminate {
						return 1
					}
				case guestShutdownProbe:
					probes++
					if tc.resend && probes == 1 {
						fmt.Fprint(out, probeOut("", "").Out)
						return 0
					}
					fmt.Fprint(out, probeOut("0userrequested", "").Out)
					if tc.method == "graceful" {
						// qemu is still alive after the probe. Stop must wait for it.
						time.AfterFunc(100*time.Millisecond, func() { proc.Kill() })
					}
					return 0
				}
				return fakeAdbInProcess(ctx, args, out, stderr)
			}

			w := windowProgramFor(i, time.Now())
			validWindowRecord(t, m, i, w, console, p)
			settled := false
			(&windowFakes{waited: func(got host.Process, d time.Duration) bool {
				settled = got == w && !p.Alive() && d == windowProgramExitWait
				return true
			}}).install(t)
			res, err := m.Stop(context.Background(), i, StopOptions{expect: &p})
			if err != nil || res.Method != tc.method || res.Synced != tc.synced || res.Process != p {
				t.Fatalf("Stop = %+v, %v", res, err)
			}
			if !slices.Equal(commands, tc.commands) {
				t.Errorf("adb commands = %q, want %q", commands, tc.commands)
			}
			ln.Close()
			if got := <-killed; got != (tc.method != "graceful") {
				t.Errorf("console kill = %v for %s", got, tc.method)
			}
			if _, ok := m.readWindowRecord(i); ok || !settled {
				t.Error("window program was not settled after qemu exited")
			}
		})
	}
}

// serveConsoleOnce plays the emulator console for one connection: OK banner,
// then a KO for "kill" (killing the process when end), OK for anything else.
func serveConsoleOnce(ln net.Listener, end bool, proc *os.Process) bool {
	conn, err := ln.Accept()
	if err != nil {
		return false
	}
	defer conn.Close()
	fmt.Fprint(conn, "Android Console: type 'help' for a list of commands\r\nOK\r\n")
	br := bufio.NewReader(conn)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return false
		}
		cmd := strings.TrimSpace(line)
		switch {
		case cmd == "kill":
			fmt.Fprint(conn, "KO: Deadline Exceeded\r\n")
			if end {
				proc.Kill()
			}
			return true
		case cmd == "quit":
			return false
		default: // auth <token>, help, ...
			fmt.Fprint(conn, "OK\r\n")
		}
	}
}

// ==================== error_details_windows_test.go ====================
func wantErrorDetails(t *testing.T, err error, want map[string]string) {
	t.Helper()
	got := errs.DetailsOf(err)
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %q, want %q; error %v, details %v", key, got[key], value, err, got)
		}
	}
}

func TestBusyLockDetails(t *testing.T) {
	m, _ := opsTestManager(t)
	i := 3
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"start", "stop", "boot", "bridge", "create", "disk"} {
		t.Run(kind, func(t *testing.T) {
			held, ok, err := win.TryLock(m.lockPath(i, kind))
			if err != nil || !ok {
				t.Fatalf("hold %s: %v %v", kind, ok, err)
			}
			defer held.Unlock()
			_, err = m.lock(context.Background(), i, kind, 0, "test lock")
			wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: kind})
			_, err = m.tryInstanceLock(i, kind, "test lock")
			wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: kind})
			if kind != "boot" {
				_, err = m.lockInstanceForCompact(i)
				wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: kind})
			}
			if kind == "bridge" {
				_, err = m.Bridge(context.Background(), i, "install")
				wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: "bridge"})
			}
			if kind == "create" {
				if err := m.creationAttempt().Set(i, creationCreating, "", ""); err != nil {
					t.Fatal(err)
				}
				wantErrorDetails(t, m.creationAttempt().RequireReady(i, "test"), map[string]string{errs.Reason: "locked", errs.Lock: "create"})
				_, err = m.Stop(context.Background(), i, StopOptions{})
				wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: "create"})
			}
		})
	}
	// A shared disk-info reader owns the same disk lock category as compact.
	reader, err := os.OpenFile(m.lockPath(i, "disk"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var overlap syscall.Overlapped
	lock := syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")
	if ok, _, err := lock.Call(reader.Fd(), 1, 0, 0xffffffff, 0xffffffff, uintptr(unsafe.Pointer(&overlap))); ok == 0 {
		t.Fatal(err)
	}

	_, err = m.lockInstanceForCompact(i)
	wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: "disk"})
}

func TestBusyPortDetails(t *testing.T) {
	m, _ := opsTestManager(t)
	i := 3
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	var listener net.Listener
	for base := 35000; base < 36000; base += 100 {
		var err error
		listener, err = net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", base+30))
		if err == nil {
			if err := m.Root.UpdateMetadata(func(meta *jsonord.Obj) error { meta.Set("portBase", jsonord.NewInt(int64(base))); return nil }); err != nil {
				listener.Close()
				t.Fatal(err)
			}
			break
		}
	}
	if listener == nil {
		t.Fatal("no test port available")
	}
	defer listener.Close()
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.launchPlanFor(context.Background(), in, instsettings.Defaults(), 6144, false)
	wantErrorDetails(t, err, map[string]string{errs.Reason: "port_in_use"})
}

func TestCreateFailureDetails(t *testing.T) {
	for _, stopState := range []string{"false", "true", unknownState} {
		t.Run(stopState, func(t *testing.T) {
			m, _ := opsTestManager(t)
			inner := errs.WithDetails(errs.New(errs.Canceled, "test interrupted boot"), map[string]string{
				errs.BootDiagDir: "saved-guest-state", errs.InstanceStatus: "starting", errs.QemuRunning: "true",
			})
			h := &createHooks{running: true}
			h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) { return nil, inner }
			if stopState != "false" {
				h.stopErr = errs.New(errs.Timeout, "test shutdown failed")
			}
			h.install(t)
			saved := errorRunning
			t.Cleanup(func() { errorRunning = saved })
			observations := 0
			errorRunning = func(m *Manager, i int) string {
				observations++
				if !m.lockHeld(i, "create") {
					t.Error("creation observation happened after releasing the create lock")
				}
				if stopState == unknownState {
					return unknownState
				}
				return strconv.FormatBool(h.running)
			}
			i := 6
			_, err := m.Create(context.Background(), CreateRequest{Index: &i, NoBridge: true})
			if errs.CodeOf(err) != errs.Canceled || !errors.Is(err, inner) || observations != 1 || h.stopped != 1 {
				t.Fatalf("create: %v, observations %d, stops %d", err, observations, h.stopped)
			}
			wantErrorDetails(t, err, map[string]string{errs.InstanceStatus: "create_failed", errs.InstanceExists: "true",
				errs.QemuRunning: stopState, errs.BootDiagDir: "saved-guest-state"})
			if inner.Details[errs.QemuRunning] != "true" || inner.Details[errs.InstanceStatus] != "starting" {
				t.Fatal("changed the wrapped boot error")
			}
		})
	}
}

func TestCreateFailureExistingAndMissing(t *testing.T) {
	m, _ := opsTestManager(t)
	saved := errorRunning
	t.Cleanup(func() { errorRunning = saved })
	errorRunning = func(*Manager, int) string { return "false" }
	i := 6
	bad := 1
	_, err := m.Create(context.Background(), CreateRequest{Index: &i, MemoryMB: &bad})
	wantErrorDetails(t, err, map[string]string{errs.InstanceExists: "false", errs.InstanceStatus: "not_found", errs.QemuRunning: "false"})
	_, err = m.Create(context.Background(), CreateRequest{MemoryMB: &bad})
	wantErrorDetails(t, err, map[string]string{errs.InstanceExists: unknownState, errs.InstanceStatus: unknownState, errs.QemuRunning: unknownState})
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	for _, req := range []CreateRequest{{Index: &i, filesOnly: true}, {Index: &i, MemoryMB: &bad}} {
		_, err := m.Create(context.Background(), req)
		wantErrorDetails(t, err, map[string]string{errs.InstanceExists: "true", errs.InstanceStatus: "offline", errs.QemuRunning: "false"})
		if _, err := avd.Get(m.Root, i); err != nil {
			t.Fatalf("existing instance changed: %v", err)
		}
	}
	if err := avd.Delete(m.Root, i, nil); err != nil {
		t.Fatal(err)
	}
	// Incomplete files still occupy the index; a lossy NotFound cannot prove whether the rest are missing or unreadable.
	writeTestFile(t, avd.IniPath(m.Root, i), "leftover")
	_, err = m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true})
	wantErrorDetails(t, err, map[string]string{errs.InstanceExists: "true", errs.InstanceStatus: unknownState})
	if err := os.Remove(avd.IniPath(m.Root, i)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.Root.MetadataPath(), []byte("unreadable json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true})
	wantErrorDetails(t, err, map[string]string{errs.InstanceExists: unknownState, errs.InstanceStatus: unknownState})
}

func TestCreateConcurrentFailureDetails(t *testing.T) {
	m, _ := opsTestManager(t)
	entered, release := make(chan struct{}), make(chan struct{})
	h := &createHooks{start: func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		close(entered)
		<-release
		return nil, errs.New(errs.Timeout, "test boot timed out")
	}}
	h.install(t)
	saved := errorRunning
	t.Cleanup(func() { errorRunning = saved })
	errorRunning = func(*Manager, int) string { return "false" }
	i := 6
	first := make(chan error, 1)
	go func() { _, err := m.Create(context.Background(), CreateRequest{Index: &i}); first <- err }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("creator did not enter setup")
	}
	_, second := m.Create(context.Background(), CreateRequest{Index: &i})
	wantErrorDetails(t, second, map[string]string{errs.Reason: "locked", errs.Lock: "create", errs.InstanceExists: "true", errs.InstanceStatus: unknownState})
	if !m.lockHeld(i, "create") || !fileOrDirExists(avd.ConfigPath(m.Root, i)) {
		t.Error("failed second creator disturbed the first")
	}
	close(release)
	wantErrorDetails(t, <-first, map[string]string{errs.InstanceExists: "true", errs.InstanceStatus: "create_failed", errs.QemuRunning: "false"})
}

func TestErrorObservationUnknown(t *testing.T) {
	m, _ := opsTestManager(t)
	snapshot := listQemuProcesses
	t.Cleanup(func() { listQemuProcesses = snapshot })
	for _, failure := range []error{errors.New("snapshot unavailable"), errs.New(errs.Unsupported, "unsupported snapshot")} {
		calls := injectQemuSnapshotError(t, failure)
		if got := errorRunning(m, 3); got != unknownState || *calls != 1 {
			t.Errorf("errorRunning = %s, calls %d", got, *calls)
		}
	}
	// Unreadable metadata cannot turn into a definite absence.
	if err := os.WriteFile(m.Root.MetadataPath(), []byte("invalid json"), 0o644); err != nil {
		t.Fatal(err)
	}
	listQemuProcesses = func() ([]win.Process, error) { return nil, nil }
	wantErrorDetails(t, m.withCreateErrorState(3, errs.New(errs.Internal, "original"), false), map[string]string{errs.InstanceExists: unknownState, errs.QemuRunning: unknownState})
	if err := os.WriteFile(m.Root.MetadataPath(), []byte(`{"portBase":"invalid"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := errorRunning(m, 3); got != unknownState {
		t.Fatalf("invalid port plan must not prove qemu absent: %s", got)
	}
}

func TestBusyRunningDetails(t *testing.T) {
	m, _ := opsTestManager(t)
	i := 3
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	diskBusyHeader(t, m.Root, i)
	saved := qemuScan
	t.Cleanup(func() { qemuScan = saved })
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{3: {PID: 4242}} }
	_, err := m.Delete(context.Background(), i)
	wantErrorDetails(t, err, map[string]string{errs.Reason: "running"})
	_, err = m.DiskCompact(context.Background(), i)
	wantErrorDetails(t, err, map[string]string{errs.Reason: "running"})
}

func TestCreateRollbackDetails(t *testing.T) {
	m, _ := opsTestManager(t)
	saved := errorRunning
	t.Cleanup(func() { errorRunning = saved })
	errorRunning = func(*Manager, int) string { return "false" }
	// avd.Create has made config.ini when the metadata write hits this directory and rolls it back.
	tmp := fmt.Sprintf("%s.modavd-%d.tmp", m.Root.MetadataPath(), os.Getpid())
	if err := os.MkdirAll(tmp+"/x", 0o755); err != nil {
		t.Fatal(err)
	}
	i := 3
	_, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true})
	if err == nil {
		t.Fatal("expected the metadata write to fail")
	}
	wantErrorDetails(t, err, map[string]string{errs.InstanceExists: "false", errs.InstanceStatus: "not_found", errs.QemuRunning: "false"})
	if len(provision.FilesOnDisk(m.Root, i)) != 0 {
		t.Fatal("rollback left files")
	}
}

func TestCreateRecordedStateAfterUnlock(t *testing.T) {
	m, _ := opsTestManager(t)
	saved := errorRunning
	t.Cleanup(func() { errorRunning = saved })
	errorRunning = func(*Manager, int) string { return "false" }
	i := 3
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.creationAttempt().Set(i, creationCreating, "", ""); err != nil {
		t.Fatal(err)
	}
	held, ok, err := win.TryLock(m.lockPath(i, "create"))
	if err != nil || !ok {
		t.Fatalf("hold create: %v %v", ok, err)
	}
	defer held.Unlock()
	base := errs.New(errs.Internal, "failed to persist final metadata")
	wantErrorDetails(t, m.withCreateErrorState(i, base, true), map[string]string{errs.InstanceExists: "true", errs.InstanceStatus: "create_failed"})
	wantErrorDetails(t, m.withCreateErrorState(i, base, false), map[string]string{errs.InstanceExists: "true", errs.InstanceStatus: unknownState})
	if !m.lockHeld(i, "create") {
		t.Fatal("observation disturbed the held lock")
	}
	held.Unlock()
	if state, _, _ := m.creationAttempt().State(i); state != creationFailed {
		t.Fatalf("after releasing own lock: %s", state)
	}
}

// avd.Get drops a failed config.ini Stat and returns NotFound. Existing files or metadata mean that result cannot
// prove absence. Inject exactly that lossy boundary result without depending on the host's ACL behavior.
func TestCreateFileObservationUnknown(t *testing.T) {
	m, _ := opsTestManager(t)
	i := 3
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	savedInstance, savedRunning := errorInstanceForState, errorRunning
	t.Cleanup(func() { errorInstanceForState, errorRunning = savedInstance, savedRunning })
	errorRunning = func(*Manager, int) string { return "false" }
	queries := 0
	errorInstanceForState = func(*root.Root, int) (*avd.Instance, error) {
		queries++
		return nil, errs.New(errs.NotFound, "instance lookup lost the config.ini attribute error")
	}
	original := errs.New(errs.InvalidArgument, "original create error").WithAdvice("original advice")
	observed := m.withCreateErrorState(i, original, false)
	wantErrorDetails(t, observed, map[string]string{errs.InstanceExists: "true", errs.InstanceStatus: unknownState, errs.QemuRunning: "false"})
	if queries != 1 || errs.CodeOf(observed) != original.Code || errs.As(observed).Message != original.Message || errs.As(observed).Advice != original.Advice || original.Details != nil {
		t.Fatalf("observation changed the original error: %v, queries %d", observed, queries)
	}
	if err := avd.Delete(m.Root, i, nil); err != nil {
		t.Fatal(err)
	}
	wantErrorDetails(t, m.withCreateErrorState(i, original, false), map[string]string{errs.InstanceExists: "false", errs.InstanceStatus: "not_found", errs.QemuRunning: "false"})
	if queries != 1 {
		t.Fatalf("absence was already established without an instance lookup, queries %d", queries)
	}
}

// A warning about a legacy plan prevents new boots, but does not make its port observation unreliable.
// A malformed value that fell back to the default plan must never scan that default segment as if it were ours.
func TestErrorObservationPortPlanTrust(t *testing.T) {
	for _, c := range []struct {
		raw, want string
		scans     int
	}{
		{`{}`, "false", 1},
		{`{"portBase":20000}`, "false", 1},
		{`{"portBase":21000}`, "false", 1},
		{`{"portBase":5500}`, "false", 1},
		{`{"portBase":"5500"}`, "false", 1},
		{`{"portBase":49100}`, "false", 1},
		{`{"portBase":49100.0}`, "false", 1},
		{`{"portBase":65400}`, "false", 1},
		{`{"portBase":"invalid"}`, unknownState, 0},
		{`{"portBase":21050}`, unknownState, 0},
		{`{"portBase":1000}`, unknownState, 0},
		{`{"portBase":65500}`, unknownState, 0},
		{`{"portBase":null}`, unknownState, 0},
		{`broken json`, unknownState, 0},
	} {
		t.Run(c.raw, func(t *testing.T) {
			m, _ := opsTestManager(t)
			if err := os.WriteFile(m.Root.MetadataPath(), []byte(c.raw), 0o644); err != nil {
				t.Fatal(err)
			}
			saved := listQemuProcesses
			t.Cleanup(func() { listQemuProcesses = saved })
			scans := 0
			listQemuProcesses = func() ([]win.Process, error) { scans++; return nil, nil }
			if got := errorRunning(m, 6); got != c.want || scans != c.scans {
				t.Fatalf("running=%s scans=%d, want %s/%d", got, scans, c.want, c.scans)
			}
		})
	}
}

func TestErrorObservationLockedMetadataDoesNotScan(t *testing.T) {
	m, _ := opsTestManager(t)
	if err := os.WriteFile(m.Root.MetadataPath(), []byte(`{"portBase":5500}`), 0o644); err != nil {
		t.Fatal(err)
	}
	path, err := syscall.UTF16PtrFromString(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	file, err := syscall.CreateFile(path, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(file)
	saved := listQemuProcesses
	t.Cleanup(func() { listQemuProcesses = saved })
	scans := 0
	listQemuProcesses = func() ([]win.Process, error) { scans++; return nil, nil }
	if got := errorRunning(m, 6); got != unknownState || scans != 0 {
		t.Fatalf("running=%s scans=%d with unreadable metadata", got, scans)
	}
}

// ==================== kernelsu_next_windows_test.go ====================
func TestNextModuleArchiveAndVersion(t *testing.T) {
	data := []byte("alias")
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("original")), FixSHA256: guestpatch.SHA256Hex(data)}
	b, err := nextModuleZip(rec, data, nil, noServices(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(z.File) != 5 {
		t.Fatal("unexpected zip", err)
	}
	read := func(name string) string {
		f, err := z.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if read("linker64.alias") != "alias" {
		t.Fatal("bad copy")
	}
	if read(nextSEPolicyFile) != nextSEPolicyRule {
		t.Fatal("bad sepolicy.rule")
	}
	script := read("post-fs-data.sh")
	_, afterLinker, found := strings.Cut(script, "\nbind_linker\n")
	if nextModuleVersion < 3 || !found || !strings.Contains(afterLinker, nextCPUInfo) ||
		!strings.Contains(script, "/system/etc/berberis/cpuinfo.arm64.txt") || !strings.Contains(script, nextCPUInfoSHA) {
		t.Fatal("missing pre-zygote ARM64 cpuinfo setup after the linker bind")
	}
	for _, s := range []string{rec.OrigSHA256, rec.FixSHA256, "/dev/kmsg", "system_linker_exec", "mount -o bind", "sha256sum", "[ ! -f"} {
		if !strings.Contains(script, s) {
			t.Fatal(s)
		}
	}
	if nextModuleVersion < 4 || read("boot-completed.sh") != nextBootCompleted ||
		!strings.Contains(nextBootCompleted, "echo 3 > /proc/sys/kernel/printk") ||
		strings.Contains(script, "/proc/sys/kernel/printk") || strings.Contains(script, "boot_completed") {
		t.Fatal("lower printk on boot completion, never before zygote")
	}
	for _, s := range []string{
		"\nbind_linker\n", "\nload_balloon\n", `[ "$id" = "0x0005" ] || continue`,
		"[ ! -d /sys/module/virtio_balloon ]", "insmod /system/lib/modules/virtio_balloon.ko",
		"/sys/bus/virtio/drivers/virtio_balloon/", "?????1*)", "/sys/module/page_reporting/parameters/page_reporting_order",
		fmt.Sprintf(`echo %d > "$order"`, guesttune.BalloonReportingOrder),
	} {
		if !strings.Contains(script, s) {
			t.Fatalf("boot script missing %q", s)
		}
	}
	if !strings.HasPrefix(afterLinker, nextCPUInfo+strings.ReplaceAll(nextBalloon, "@ORDER@", fmt.Sprint(guesttune.BalloonReportingOrder))) ||
		strings.Contains(script, "@ORDER@") || strings.Index(script, "0x0005") > strings.Index(script, "insmod ") {
		t.Fatal("unexpanded order or unconditional module load")
	}
	prop := read("module.prop")
	if nextModuleVersion <= 9 || !strings.Contains(prop, fmt.Sprintf("versionCode=%d\n", nextModuleVersion)) {
		t.Fatal("old installations would miss the module update")
	}
	state, err := readNextModule(guestIO{shell: func(string, time.Duration) adb.Result {
		return adb.Result{Out: "installed\n" + prop + rec.FixSHA256 + "  linker64.alias\n" + nextSEPolicySHA256 + "  " + nextSEPolicyFile}
	}})
	if err != nil || !state.matches(rec) {
		t.Fatal(state, err)
	}
	for _, field := range []*string{&state.version, &state.original, &state.alias, &state.actual, &state.sepolicy} {
		old := *field
		*field = "stale"
		if state.matches(rec) {
			t.Fatal("no reinstall")
		}
		*field = old
	}
	if _, err = nextModuleZip(rec, []byte("bad"), nil, noServices(t), nil); err == nil {
		t.Fatal("corrupt module accepted")
	}
}

func TestNextBootstrapSteps(t *testing.T) {
	for _, fail := range []string{"", "mkdir", "ksud", "zip", "install", "missing success", "upgrade"} {
		t.Run(fail, func(t *testing.T) {
			var calls []string
			result := func(step string) adb.Result {
				calls = append(calls, step)
				if fail == step {
					return adb.Result{Code: 1}
				}
				return adb.Result{}
			}
			daemon := "ksud"
			if fail == "upgrade" {
				daemon = ""
			}
			g := guestIO{shell: func(cmd string, _ time.Duration) adb.Result {
				if strings.HasPrefix(cmd, "mkdir ") {
					return result("mkdir")
				}
				if strings.HasPrefix(cmd, "rm -rf ") {
					return result("cleanup")
				}
				if daemon != "" {
					if !strings.Contains(cmd, " | /data/local/tmp/") || !strings.HasSuffix(cmd, "/ksud debug su") || strings.Contains(cmd, "su 0") || strings.Index(cmd, "ksud.new install") < 0 || strings.Index(cmd, "ksud.new install") > strings.Index(cmd, "ksud module install") {
						t.Fatal(cmd)
					}
				} else if !strings.HasPrefix(cmd, "su 0 sh -c '") || strings.Contains(cmd, "debug su") {
					t.Fatal(cmd)
				}
				r := result("install")
				if fail != "missing success" {
					r.Out = "MODAVD_MODULE_INSTALLED"
				}
				return r
			}, adb: func(_ time.Duration, args ...string) adb.Result {
				if args[0] != "push" {
					t.Fatal(args)
				}
				if strings.HasSuffix(args[2], "/ksud") {
					return result("ksud")
				}
				if b, err := os.ReadFile(args[1]); err != nil || string(b) != "module" {
					t.Fatal(args, err)
				}
				return result("zip")
			}}
			started, err := installNextModule(g, []byte(daemon), []byte("module"), nil)
			if started != slices.Contains(calls, "install") {
				t.Fatal("wrong install boundary", started, calls)
			}
			want := []string{"mkdir", "ksud", "zip", "install", "cleanup"}
			switch fail {
			case "mkdir":
				want = want[:1]
			case "ksud":
				want = []string{"mkdir", "ksud", "cleanup"}
			case "zip":
				want = []string{"mkdir", "ksud", "zip", "cleanup"}
			case "upgrade":
				want = []string{"mkdir", "zip", "install", "cleanup"}
			}
			if (err == nil) != (fail == "" || fail == "upgrade") || !slices.Equal(calls, want) {
				t.Fatal(calls, err)
			}
		})
	}
	if _, err := readNextModule(guestIO{shell: func(string, time.Duration) adb.Result { return adb.Result{Code: 1, Out: "device offline"} }}); err == nil {
		t.Fatal("adb failure treated as missing")
	}
}

func TestNextPlayBootAndAlias(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	i := nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 0x500)
	copy(header[0x202:], "HdrS")
	binary.LittleEndian.PutUint16(header[0x20e:], 0x100)
	copy(header[0x300:], "6.12.81-android16-6-test")
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), root.NextSystemImageTarget(), "kernel-ranchu"), string(header))
	original := kernelsu.WindowsX64API37Profile.Files
	t.Cleanup(func() { kernelsu.WindowsX64API37Profile.Files = original })
	files := slices.Clone(original)
	for j := range files {
		files[j].SHA256 = guestpatch.SHA256Hex([]byte("fake"))
		files[j].Size = 4
	}
	kernelsu.WindowsX64API37Profile.Files = files
	_, dir, err := m.nextKernelSU()
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(r.RuntimeSDK(), "emulator", root.NextEngineDir, "kernelsu", "3.3.2", "android16-6.12") {
		t.Fatal(dir)
	}
	for _, file := range files {
		writeTestFile(t, filepath.Join(m.kernelSUDir(), "next", "3.3.2", "android16-6.12", file.Name), "fake")
	}
	if r.NextKernelSUStatus().Installed {
		t.Fatal("accepted the old bundle directory")
	}
	for _, file := range files {
		if file.IsManager {
			continue
		}
		writeTestFile(t, filepath.Join(dir, file.Name), "fake")
	}
	if !r.NextKernelSUStatus().Installed {
		t.Fatal("bundled KernelSU missing")
	}
	writeTestFile(t, filepath.Join(dir, "ksud"), "oops")
	if r.NextKernelSUStatus().Installed {
		t.Fatal("same-size corruption accepted")
	}
	writeTestFile(t, filepath.Join(dir, "ksud"), "fake")
	orig := buildLinkerELF(t, api37Names...).data
	alias, _, err := lnkfix.Patch(orig)
	if err != nil {
		t.Fatal(err)
	}
	fix := guestpatch.SHA256Hex(alias)
	f := linkerBootFake{orig: orig, fix: fix}
	version := ""
	mounted := false
	shellMounted := false
	installs := 0
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(cmd, nextProbe):
			if version == "" {
				return 127
			}
			fakeModuleProbe(out, guestpatch.SHA256Hex(orig), fix, version)
		case strings.Contains(cmd, "MODAVD_MODULE_INSTALLED"):
			installs++
			fmt.Fprintln(out, "MODAVD_MODULE_INSTALLED")
		case strings.Contains(cmd, "sha256sum /proc/$1/root"):
			if mounted {
				fmt.Fprintln(out, fix)
			} else {
				fmt.Fprintln(out, guestpatch.SHA256Hex(orig))
			}
		case shellMounted && strings.HasSuffix(cmd, linkerStateScript):
			fmt.Fprintln(out, "orig="+fix)
		default:
			return f.exec(ctx, args, out, stderr)
		}
		return 0
	}
	run := func(restart bool, count int) {
		t.Helper()
		got, err := m.ensureNextKernelSU(t.Context(), in, setupLaunched, &progressor{}, true, true)
		if err != nil || got.restart != restart || installs != count {
			t.Fatal(got, err, installs, f.cmds)
		}
	}
	fakeNextQemu(t)
	var steps []string
	prog := &progressor{fn: func(ev Progress) { steps = append(steps, ev.Step) }}
	ab, err := m.afterBoot(t.Context(), in, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", prog)
	if err != nil || !ab.nextRestart || m.initialized(i) || installs != 1 || !slices.Equal(steps, []string{"ksu-install"}) || f.count("svc bluetooth disable") != 0 {
		t.Fatal(ab, err, steps, f.cmds)
	}
	if f.count(nextDiscardProbe) != 0 || f.count("sm idle-maint run") != 0 {
		t.Fatalf("trim attempted before KernelSU restart: %q", f.cmds)
	}
	version = fmt.Sprint(nextModuleVersion)
	mounted = true
	shellMounted = true
	run(false, 1)
	if m.EnsureLinkerAlias(t.Context(), in) != linkerAliasMounted || f.count("nsenter") != 0 {
		t.Fatal(f.cmds)
	}
	version = "old"
	mounted = false
	run(false, 2)
	if m.EnsureLinkerAlias(t.Context(), in) != linkerAliasMounted || f.count(" mount -o bind ") != 1 {
		t.Fatal(f.cmds)
	}
	// A new system image changes the original even though the old module
	// is still installed. Its script skips the bind, exposing the new ELF.
	shellMounted = false
	version = fmt.Sprint(nextModuleVersion)
	f.orig = buildLinkerELF(t, append(slices.Clone(api37Names), "another_symbol")...).data
	run(false, 3)
	rec, ok := readLinkerAliasRecord(filepath.Join(in.Dir, linkerAliasRecordName))
	if !ok || rec.OrigSHA256 != guestpatch.SHA256Hex(f.orig) || rec.FixSHA256 == fix {
		t.Fatal(rec)
	}
}

// This fake SDK has no eligible libraries. The live module already
// matches that fallback, but a pending translator must still be removed.
func TestNextLibraryPendingAdopt(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	f := &nextBootFake{}
	installs := 0
	oldLive, pendingNDK := true, true
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(cmd, nextProbe):
			orig, fix := guestpatch.SHA256Hex([]byte("stock")), guestpatch.SHA256Hex([]byte(fakeAliasData))
			if oldLive {
				fmt.Fprintf(out, "installed\noriginal=%s\nalias=%s\nversionCode=1\n%s  linker64.alias\n", orig, fix, fix)
			} else {
				fakeModuleProbe(out, orig, fix, fmt.Sprint(nextModuleVersion))
			}
			fmt.Fprintln(out, nextPendingMarker)
			fmt.Fprintf(out, "original=%s\nalias=%s\nversionCode=%d\n%s  linker64.alias\n%s  %s\n", orig, fix, nextModuleVersion, fix, nextSEPolicySHA256, nextSEPolicyFile)
			fmt.Fprintln(out, guestpatch.SHA256Hex([]byte(nextBootCompleted))+"  boot-completed.sh")
			if pendingNDK {
				fmt.Fprintln(out, guestpatch.SHA256Hex([]byte("old"))+"  libndk_translation.so")
			}
		case strings.Contains(cmd, "ksud module install"):
			installs++
			pendingNDK = false
			fmt.Fprintln(out, "MODAVD_MODULE_INSTALLED")
		default:
			return f.exec(ctx, args, out, stderr)
		}
		return 0
	}
	adopt := func() (nextModuleBoot, error) {
		return m.ensureNextKernelSU(t.Context(), in, setupAdopted, &progressor{}, true, true)
	}
	// Even a healthy old module cannot stand in for a pending change
	// that would contradict the setting on the next boot.
	f.fail = []string{"/modavd.zip"}
	if _, err := adopt(); err == nil || f.count("/modavd.zip") != 1 || installs != 0 {
		t.Fatalf("ignored stale pending selection: %v, %v", err, f.cmds)
	}
	f.fail = nil
	oldLive = false
	for range 2 {
		got, err := adopt()
		if err != nil || got.restart || installs != 1 {
			t.Fatalf("adopt: %+v, %v, installs=%d", got, err, installs)
		}
	}
}

func markNextBalloonSupported(t *testing.T, m *Manager) {
	t.Helper()
	dir := m.Root.EngineEmulatorDir()
	marker, status := root.ReadEngineMarker(dir)
	if status != root.EngineMarkerOK {
		t.Fatal(status)
	}
	const qemu = "MZ modavd:win32-balloon-report-v1"
	writeTestFile(t, filepath.Join(dir, root.NextEngineQemuRel), qemu)
	marker.SHA256[root.NextEngineQemuRel] = guestpatch.SHA256Hex([]byte(qemu))
	data, err := json.Marshal(marker)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, root.EngineMarkerFile), string(data))
	if !m.Root.NextBalloonSupported() {
		t.Fatal("balloon fixture not recognized")
	}
}

// The same instance may switch engine packages. Check the binary, not a
// version threshold, and keep alias repair independent of balloon support.
func TestNextModuleBalloonUpgrade(t *testing.T) {
	m := New(managerTestRoot(t), nil)
	spec, _ := engine.For(engine.Next)
	writeNextEngine(t, m.Root, spec)
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("stock")), FixSHA256: guestpatch.SHA256Hex([]byte(fakeAliasData))}
	services := noServices(t)
	live := nextModuleFiles{version: "8", original: rec.OrigSHA256, alias: rec.FixSHA256, actual: rec.FixSHA256, services: services.sums}
	state := nextModuleState{installed: true, nextModuleFiles: live}
	check := func(step string, wantMinitouch, match bool) {
		t.Helper()
		if state.nextBootMatches(rec, nil, services, nil, m.Root.NextBalloonSupported, wantMinitouch) != match {
			t.Fatalf("%s: expected match=%t, got %+v", step, match, state)
		}
	}
	check("old engine without minitouch", false, true)
	check("old engine with minitouch", true, false)
	state.actual = rec.OrigSHA256
	check("damaged alias", false, false)
	state.nextModuleFiles = live
	state.services = nil
	check("missing boot hook", false, false)
	state.nextModuleFiles = live
	state.pending = &live
	check("queued v8", false, false)
	state.pending = nil
	markNextBalloonSupported(t, m)
	check("new engine", false, false)
	state.version = "9"
	check("previous plain version", false, false)
	state.version = strconv.Itoa(nextModuleVersion)
	check("missing sepolicy", true, false)
	state.sepolicy = nextSEPolicySHA256
	check("shared version", true, true)
}

func TestNextPlayOff(t *testing.T) {
	fakeNextQemu(t)
	r, _ := portPlanRoot(t)
	var skips int
	m := New(r, logx.New(func(_ logx.Level, msg string) {
		if strings.Contains(msg, "没带 root 底座") {
			skips++
		}
	}))
	fastDebloatWait(t)
	i := nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	f := nextBootFake{}
	m.ADB.Exec = f.exec
	writeNextLauncherAPK(t, m)
	writeRegionalReceipts(t, m, i)
	s := instsettings.Defaults()
	s.NextKernelSU = "off"
	for j := 0; j < 2; j++ {
		got, err := m.afterBoot(t.Context(), in, s, setupLaunched, "", time.Time{}, "", "", &progressor{})
		if err != nil || got.nextRestart || got.FirstBoot != (j == 0) {
			t.Fatal(got, err, f.cmds)
		}
	}
	if skips != 2 || f.count("su 0") != 0 || f.count("ksud") != 0 || f.count("svc bluetooth disable") != 1 {
		t.Fatal(skips, f.cmds)
	}
}

func TestNextLegacyRefusesStart(t *testing.T) {
	m, _ := opsTestManager(t)
	i := legacyNextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{`system-images\android-37.0\google_apis\x86_64\`, "system-images/android-37.0/google_apis/x86_64/", "C:/sdk/system-images/Android-37.0/Google_APIs/x86_64"} {
		in.Config.Set("image.sysdir.1", dir)
		if !in.LegacyNext() || in.NextPlay() || errs.CodeOf(requireBootableEngine(in)) != errs.Unsupported {
			t.Fatal(dir)
		}
	}
	in.Engine = engine.Classic
	in.Config.Set("image.sysdir.1", avd.SystemImageSysdir)
	if in.LegacyNext() || in.NextPlay() || requireBootableEngine(in) != nil {
		t.Fatal("classic affected")
	}
	in.Engine = engine.Next
	if in.LegacyNext() {
		t.Fatal("wrong API")
	}
	m.ADB.Exec = func(context.Context, []string, io.Writer, io.Writer) int { t.Fatal("adb reached"); return 1 }
	_, err = m.Start(t.Context(), i, StartOptions{})
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "0.51") || !strings.Contains(errs.As(err).Advice, "614") {
		t.Fatal(err)
	}
	if _, err = m.Delete(t.Context(), i); err != nil {
		t.Fatal(err)
	}
}

func TestNextMissingBundle(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 0x500)
	copy(header[0x202:], "HdrS")
	binary.LittleEndian.PutUint16(header[0x20e:], 0x100)
	copy(header[0x300:], "6.12.81-android16-6-test")
	dir := filepath.Join(m.Root.RuntimeSDK(), root.NextSystemImageTarget())
	writeTestFile(t, filepath.Join(dir, "kernel-ranchu"), string(header))
	writeTestFile(t, filepath.Join(dir, "ramdisk.img"), "fake")
	for _, bad := range []bool{false, true} {
		if bad {
			writeTestFile(t, filepath.Join(kernelsu.WindowsX64API37Profile.NextDir(m.Root.EngineEmulatorDir()), "ksuinit"), "bad")
		}
		_, err := m.launchPlanFor(t.Context(), in, instsettings.Defaults(), 6144, false)
		if errs.CodeOf(err) != errs.NotReady || !strings.Contains(errs.As(err).Advice, "重新完整解压 ModAVD") || strings.Contains(errs.As(err).Advice, "fetch") {
			t.Fatal(err)
		}
	}
}

// ==================== kernelsu_test.go ====================
type ksuTestHooks struct {
	readyErr   error
	running    bool
	calls      []string
	installed  []string
	removed    []string
	statusMods []KernelSUModule
	statusErr  error
	installErr error
	retainMeta bool
	patchErr   error
}

func (h *ksuTestHooks) install(t *testing.T) {
	t.Helper()
	oFind, oStart, oStop, oReady, oPatch := ksuFindQemu, ksuStart, ksuStop, ksuFilesReady, ksuPatchRamdisk
	oInst, oStat, oPurge, oModInst, oModRem, oCheck := ksuGuestInstall, ksuGuestStatus, ksuGuestPurge, ksuGuestModInst, ksuGuestModRem, ksuGuestDataCheck
	t.Cleanup(func() {
		ksuFindQemu, ksuStart, ksuStop, ksuFilesReady, ksuPatchRamdisk = oFind, oStart, oStop, oReady, oPatch
		ksuGuestInstall, ksuGuestStatus, ksuGuestPurge, ksuGuestModInst, ksuGuestModRem, ksuGuestDataCheck = oInst, oStat, oPurge, oModInst, oModRem, oCheck
	})

	ksuFilesReady = func(dir, wantKernel string) error {
		h.calls = append(h.calls, "ready")
		return h.readyErr
	}
	ksuPatchRamdisk = func(stock, ksuinit, ko, out string) error {
		h.calls = append(h.calls, "patch")
		if h.patchErr != nil {
			return h.patchErr
		}
		return os.WriteFile(out, []byte("patched-ramdisk"), 0o644)
	}
	ksuFindQemu = func(*Manager, int) (host.Process, bool, error) {
		if h.running {
			return host.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe"}, true, nil
		}
		return host.Process{}, false, nil
	}
	ksuStart = func(_ *Manager, _ context.Context, _ int, _ StartOptions) (*StartResult, error) {
		h.calls = append(h.calls, "start")
		return &StartResult{}, nil
	}
	ksuStop = func(_ *Manager, _ context.Context, _ int) ([]string, error) {
		h.calls = append(h.calls, "stop")
		return nil, nil
	}
	ksuGuestDataCheck = func(_ *Manager, _ context.Context, _ int) error {
		h.calls = append(h.calls, "check-ownership")
		return nil
	}
	ksuGuestInstall = func(_ *Manager, _ context.Context, _ int, _ string) error {
		h.calls = append(h.calls, "guest-install")
		return h.installErr
	}
	ksuGuestStatus = func(_ *Manager, _ context.Context, _ int) (string, []KernelSUModule, error) {
		h.calls = append(h.calls, "guest-status")
		if h.statusErr != nil {
			return "", nil, h.statusErr
		}
		return "32680", h.statusMods, nil
	}
	ksuGuestPurge = func(_ *Manager, _ context.Context, _ int, metaOnly bool) (bool, error) {
		if metaOnly {
			h.calls = append(h.calls, "guest-purge-meta-only")
		} else {
			h.calls = append(h.calls, "guest-purge")
		}
		return h.retainMeta, nil
	}
	ksuGuestModInst = func(_ *Manager, _ context.Context, _ int, localZip string) error {
		h.calls = append(h.calls, "mod-install:"+filepath.Base(localZip))
		h.installed = append(h.installed, filepath.Base(localZip))
		return nil
	}
	ksuGuestModRem = func(_ *Manager, _ context.Context, _ int, id string) error {
		h.calls = append(h.calls, "mod-remove:"+id)
		h.removed = append(h.removed, id)
		return nil
	}
}

func makeTestModuleZip(t *testing.T, dir, filename, prop string) string {
	t.Helper()
	p := filepath.Join(dir, filename)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("module.prop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(prop)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestKernelSUInstallUninstallAndLaunchArgs(t *testing.T) {
	m, i := setupKernelSUTestInstance(t)
	ctx := context.Background()
	h := &ksuTestHooks{
		statusMods: []KernelSUModule{{ID: "meta-overlayfs", Name: "Meta OverlayFS", Version: "1.3.1", Enabled: true}},
	}
	h.install(t)

	// No -ramdisk before install.
	if got := kernelSUTestLaunchArgs(t, m, i); len(got) != 0 {
		t.Fatalf("expected no launch args before install, got %v", got)
	}

	// Install on offline instance: patches ramdisk, boots 1, guest-install, cold reboots 2, verifies, stops.
	res, err := m.KernelSU(ctx, i, "install", false)
	if err != nil || !res.Installed || !res.RamdiskPatched || !res.Restarted || !res.Stopped {
		t.Fatalf("install failed: %+v %v", res, err)
	}
	wantCalls := []string{"ready", "ready", "ready", "patch", "start", "check-ownership", "stop", "start", "guest-install", "stop", "start", "guest-status", "stop"}
	if !slices.Equal(h.calls, wantCalls) {
		t.Fatalf("install calls = %v, want %v", h.calls, wantCalls)
	}

	// Launch args now pass -ramdisk pointing to avd\mas_<i>.avd\modavd-ramdisk.img.
	gotArgs := kernelSUTestLaunchArgs(t, m, i)
	wantRamdisk := filepath.Join(avd.Dir(m.Root, i), kernelSURamdiskName)
	if !slices.Equal(gotArgs, []string{"-ramdisk", wantRamdisk}) {
		t.Fatalf("launch args = %v, want [-ramdisk %s]", gotArgs, wantRamdisk)
	}

	// InstanceInfo reflects KernelSU: true.
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	if info := m.instanceInfo(ctx, in, nil, nil); !info.KernelSU || !info.KernelSUData {
		t.Fatal("InstanceInfo.KernelSU and KernelSUData should be true after install")
	}

	// Uninstall removes ramdisk and clears metadata.
	h.calls = nil
	res, err = m.KernelSU(ctx, i, "uninstall", false)
	if err != nil || res.Installed || res.RamdiskPatched {
		t.Fatalf("uninstall failed: %+v %v", res, err)
	}
	if len(kernelSUTestLaunchArgs(t, m, i)) != 0 {
		t.Fatal("expected no -ramdisk after uninstall")
	}
	// what it put into the guest stays without --purge
	if info := m.instanceInfo(ctx, in, nil, nil); info.KernelSU || !info.KernelSUPartial || !info.KernelSUData {
		t.Fatal("InstanceInfo after uninstall should have only KernelSU's data")
	}
}

func TestKernelSUModuleBatchOrderAndRemove(t *testing.T) {
	m, i := setupKernelSUTestInstance(t)
	ctx := context.Background()
	h := &ksuTestHooks{
		running: true,
		statusMods: []KernelSUModule{
			{ID: "rezygisk", Name: "ReZygisk", Version: "v1.0.0", Enabled: true},
			{ID: "zygisk_vector", Name: "Vector", Version: "v2.2", Enabled: true},
		},
	}
	h.install(t)

	// Mark KernelSU enabled on instance.
	if _, err := m.KernelSU(ctx, i, "install", false); err != nil {
		t.Fatal(err)
	}

	zdir := t.TempDir()
	vecZip := makeTestModuleZip(t, zdir, "Vector-v2.2.zip", "id=zygisk_vector\nname=Vector\nversion=v2.2\n")
	rezZip := makeTestModuleZip(t, zdir, "ReZygisk-v1.0.0.zip", "id=rezygisk\nname=ReZygisk\nversion=v1.0.0\n")

	// Pass Vector BEFORE ReZygisk: installer must sort ReZygisk first!
	res, err := m.KernelSUInstallModules(ctx, i, []string{vecZip, rezZip}, true)
	if err != nil {
		t.Fatalf("KernelSUInstallModules: %v", err)
	}
	if !res.Restarted || res.Stopped {
		t.Fatalf("unexpected flags: %+v", res)
	}
	if !slices.Equal(h.installed, []string{"ReZygisk-v1.0.0.zip", "Vector-v2.2.zip"}) {
		t.Fatalf("install order = %v, want ReZygisk before Vector", h.installed)
	}

	// Remove invalid module ID is rejected.
	if _, err := m.KernelSURemoveModule(ctx, i, "../bad id", true); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("expected InvalidArgument, got %v", err)
	}
	rem, err := m.KernelSURemoveModule(ctx, i, "zygisk_vector", true)
	if err != nil || rem.ID != "zygisk_vector" || !slices.Equal(h.removed, []string{"zygisk_vector"}) {
		t.Fatalf("remove failed: %+v %v", rem, err)
	}
}

func TestParseKernelSUModuleList(t *testing.T) {
	raw := `warning: something
[
  {"id": "zygisk_vector", "name": "Vector", "version": "v2.2", "enabled": "true", "update": "false", "remove": "false"},
  {"id": "meta-overlayfs", "name": "Meta OverlayFS", "version": "1.3.1", "enabled": true, "metamodule": "1"}
]`
	mods, err := parseKernelSUModuleList(raw)
	if err != nil {
		t.Fatalf("parseKernelSUModuleList: %v", err)
	}
	if len(mods) != 2 || mods[0].ID != "meta-overlayfs" || !mods[0].Enabled || !mods[0].Metamodule || mods[1].ID != "zygisk_vector" || !mods[1].Enabled {
		t.Fatalf("unexpected modules: %+v", mods)
	}
	for _, reply := range []string{"device offline", "[invalid]"} {
		_, err := parseKernelSUModuleList(reply)
		if err == nil || strings.Contains(err.Error(), reply) || errs.OutputOf(err) != reply {
			t.Fatalf("unexpected module list error: %v, output: %q", err, errs.OutputOf(err))
		}
	}
	var _ = kernelsu.ComponentVersion
}

func setupKernelSUTestInstance(t *testing.T) (*Manager, int) {
	t.Helper()
	m, _ := opsTestManager(t)
	index := 0
	created, err := m.Create(context.Background(), CreateRequest{Index: &index, filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	kernel := make([]byte, 4096)
	copy(kernel[0x202:], "HdrS")
	binary.LittleEndian.PutUint16(kernel[0x20e:], 0x400)
	copy(kernel[0x600:], kernelsu.WindowsX64API34Profile.KernelRelease+"\x00")
	for path, data := range map[string][]byte{
		filepath.Join(m.Root.RuntimeSDK(), root.SystemImageDir, "kernel-ranchu"): kernel,
		filepath.Join(m.Root.RuntimeSDK(), root.SystemImageDir, "ramdisk.img"):   []byte("stock"),
		filepath.Join(m.kernelSUDir(), "ksuinit"):                                []byte("ksuinit"),
		filepath.Join(m.kernelSUDir(), "kernelsu.ko"):                            []byte("kernelsu.ko"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"ksud", "KernelSU.apk", "meta-overlayfs.zip", "source.properties"} {
		if err := os.WriteFile(filepath.Join(m.kernelSUDir(), name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return m, created.Index
}

func TestKernelSURestoresEarlierBootAndPreservesSourceOnFailure(t *testing.T) {
	m, i := setupKernelSUTestInstance(t)
	h := ksuTestHooks{running: true}
	h.install(t)
	path := kernelSURamdiskPath(m.Root, i)
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	var overrides []string
	ksuStart = func(_ *Manager, _ context.Context, _ int, options StartOptions) (*StartResult, error) {
		if (options.kernelSURamdisk != "") != options.NoBridge {
			t.Fatal("trial boots must defer bridge installation and its restart")
		}
		overrides = append(overrides, options.kernelSURamdisk)
		if len(overrides) == 2 {
			return nil, errs.New(errs.LaunchFailed, "second boot failed")
		}
		return &StartResult{}, nil
	}
	_, installErr := m.KernelSU(context.Background(), i, "install", false)
	if errs.CodeOf(installErr) != errs.LaunchFailed || errs.DetailsOf(installErr)["kernelsu_restored"] != "true" {
		t.Fatalf("install returned %v %v", installErr, errs.DetailsOf(installErr))
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "old" || len(overrides) != 3 || overrides[0] == "" || overrides[0] != overrides[1] || overrides[2] != "" {
		t.Fatalf("rollback: ramdisk %q, err %v, trial launches %v", got, err, overrides)
	}
	// a busy instance ends the install where it is: nothing was put back, and nothing may say so
	ksuStart = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return nil, errs.New(errs.Busy, "busy")
	}
	if _, err := m.KernelSU(context.Background(), i, "install", false); errs.CodeOf(err) != errs.Busy || errs.DetailsOf(err)["kernelsu_restored"] != "" {
		t.Fatalf("busy install returned %v %v", err, errs.DetailsOf(err))
	}
}

func TestKernelSUPurgeRequiresOwnershipAndBootsStock(t *testing.T) {
	m, i := setupKernelSUTestInstance(t)
	var h ksuTestHooks
	h.install(t)
	ctx := context.Background()
	if _, err := m.KernelSU(ctx, i, "uninstall", true); errs.CodeOf(err) != errs.NotReady || len(h.calls) != 0 {
		t.Fatalf("unmanaged purge: %v, calls %v", err, h.calls)
	}
	if _, err := m.KernelSU(ctx, i, "install", false); err != nil {
		t.Fatal(err)
	}
	ramdisk := kernelSURamdiskPath(m.Root, i)
	ksuStart = func(m *Manager, _ context.Context, _ int, o StartOptions) (*StartResult, error) {
		if o.kernelSURamdisk != "" || len(kernelSUTestLaunchArgs(t, m, i)) != 0 {
			t.Fatalf("cleanup attempted to boot the patched ramdisk")
		}
		if _, err := os.Stat(ramdisk); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ramdisk still present at purge boot: %v", err)
		}
		h.calls = append(h.calls, "stock-start")
		return &StartResult{}, nil
	}
	h.calls = nil
	h.retainMeta = true
	out, err := m.KernelSU(ctx, i, "uninstall", true)
	if err != nil || !out.Stopped || out.State != "partial" || kernelSUOwnsData(m.Root.InstanceMeta(i)) ||
		!kernelSUMetaPurgePending(m.Root.InstanceMeta(i)) || !slices.Equal(h.calls, []string{"stock-start", "guest-purge", "stop"}) {
		t.Fatalf("purge: %+v, %v, calls %v", out, err, h.calls)
	}
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "meta-overlayfs") {
		t.Fatalf("missing retention warning: %+v", out.Warnings)
	}
	if status, err := m.KernelSU(ctx, i, "status", false); err != nil || status.State != "partial" {
		t.Fatalf("pending purge status: %+v, %v", status, err)
	}

	h.calls = nil
	h.retainMeta = false
	out, err = m.KernelSU(ctx, i, "uninstall", true)
	if err != nil || !out.Stopped || out.State != "absent" || kernelSUHasGuestData(m.Root.InstanceMeta(i)) ||
		!slices.Equal(h.calls, []string{"stock-start", "guest-purge-meta-only", "stop"}) {
		t.Fatalf("purge retry: %+v, %v, calls %v", out, err, h.calls)
	}
}

func TestKernelSUKernelProbeNeedsLiveVersion(t *testing.T) {
	for _, text := range []string{"ksud 3.3.1 (uapi: 5)", "version: 0\nuapi_version: 0", "version: 32680\nuapi_version: 4"} {
		if _, ok := kernelSUProbeVersion(text); ok {
			t.Fatalf("accepted unavailable or incompatible kernel: %s", text)
		}
	}
	if version, ok := kernelSUProbeVersion("version: 32680\nuapi_version: 5\nlkm: true"); !ok || version != "32680" {
		t.Fatalf("live version not accepted: %q", version)
	}
}

func TestKernelSUPartialBatchReportsOnlySuccess(t *testing.T) {
	m, i := setupKernelSUTestInstance(t)
	h := ksuTestHooks{running: true}
	h.install(t)
	ctx := context.Background()
	if _, err := m.KernelSU(ctx, i, "install", false); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	first := makeTestModuleZip(t, dir, "first.zip", "id=first\n")
	second := makeTestModuleZip(t, dir, "second.zip", "id=second\n")
	ksuGuestModInst = func(_ *Manager, _ context.Context, _ int, path string) error {
		if path == second {
			return errs.New(errs.LaunchFailed, "second module failed")
		}
		return nil
	}
	res, err := m.KernelSUInstallModules(ctx, i, []string{first, second}, true)
	if errs.CodeOf(err) != errs.LaunchFailed || errs.DetailsOf(err)["kernelsu_written_modules"] != `["first"]` ||
		len(res.Installed) != 1 || res.Installed[0].ID != "first" || res.Restarted {
		t.Fatalf("partial batch: %+v, %v", res, err)
	}
}

func kernelSUTestLaunchArgs(t *testing.T, m *Manager, i int) []string {
	t.Helper()
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	return m.kernelSULaunchArgsFor(in)
}

func TestKernelSULaunchSkipsChangedRamdiskInputs(t *testing.T) {
	m, i := setupKernelSUTestInstance(t)
	var h ksuTestHooks
	h.install(t)
	if _, err := m.KernelSU(context.Background(), i, "install", false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.kernelSUDir(), "ksuinit"), []byte("replacement"), 0644); err != nil {
		t.Fatal(err)
	}
	if args := kernelSUTestLaunchArgs(t, m, i); len(args) != 0 {
		t.Fatalf("expected stock ramdisk after an input changed, got %v", args)
	}
}

func TestKernelSUInstallDoesNotClaimExistingGuestData(t *testing.T) {
	m, i := setupKernelSUTestInstance(t)
	var h ksuTestHooks
	h.install(t)
	ksuGuestDataCheck = func(*Manager, context.Context, int) error { return errs.New(errs.NotReady, "existing unmanaged data") }
	if _, err := m.KernelSU(context.Background(), i, "install", false); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("existing data check: %v", err)
	}
	if kernelSUOwnsData(m.Root.InstanceMeta(i)) || slices.Contains(h.calls, "guest-install") {
		t.Fatalf("claimed existing guest data: %v", h.calls)
	}
}

// ==================== logcat_test.go ====================
func readLogcatSegments(t *testing.T, dir string, i int) ([]byte, []string) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, fmt.Sprintf("logcat-mas_%d-*.txt", i)))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(paths)
	var all []byte
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > 0 && b[len(b)-1] != '\n' {
			t.Fatalf("record split across files: %s", path)
		}
		all = append(all, b...)
	}
	return all, paths
}

// Polling may overlap pruneLogDir's Windows delete-access probe or observe the middle of an adb write. Only the
// final comparison below treats a snapshot as a complete stream, once the producer is waiting at its gate.
func logcatTestContains(dir string, i int, marker string, minSegments int) bool {
	paths, _ := filepath.Glob(filepath.Join(dir, fmt.Sprintf("logcat-mas_%d-*.txt", i)))
	if len(paths) < minSegments {
		return false
	}
	for _, path := range paths {
		if b, err := os.ReadFile(path); err == nil && bytes.Contains(b, []byte(marker)) {
			return true
		}
	}
	return false
}

type logcatFailWriter struct{}

func (logcatFailWriter) Write([]byte) (int, error) { return 0, os.ErrPermission }

func TestLogcatWriteFailureEndsAdb(t *testing.T) {
	r, _ := portPlanRoot(t)
	t.Setenv(fakeLogcatStreamEnv, filepath.Join(r.Dir, "never-emit"))
	m := New(r, nil)
	done := make(chan error, 1)
	go func() {
		done <- captureLogcat(context.Background(), r.AdbExe(), logcatArgs(r.AdbServerPort(), r.Ports().Serial(6)), m.ADB.Env(), logcatFailWriter{})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrPermission) {
			t.Fatalf("write error lost: %v", err)
		}
	case <-time.After(5 * time.Second):
		clients, _ := m.findLogcatProcesses(r.Ports().Serial(6))
		endProcesses(clients, time.Second)
		t.Fatal("writer failure left adb running")
	}
	if clients, err := m.findLogcatProcesses(r.Ports().Serial(6)); err != nil || len(clients) != 0 {
		t.Fatalf("capture still active: %v, %v", clients, err)
	}
}

func TestLogcatCaptureRejectsBadArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"missing-index"}, {t.TempDir(), "5", "1", "1"},
		{t.TempDir(), "-1", "1", "1"}, {t.TempDir(), "not-a-number", "1", "1"},
		{t.TempDir(), "0", "0", "1"}, {t.TempDir(), "0", "1", "0"}} {
		if code := RunLogcatCapture(args, &bytes.Buffer{}); code != 2 {
			t.Errorf("args %q: exit %d", args, code)
		}
	}
	if code := RunLogcatCapture([]string{filepath.Join(t.TempDir(), "missing"), "0", "1", "1"}, &bytes.Buffer{}); code != 1 {
		t.Fatalf("missing root: exit %d", code)
	}
}

const (
	fakeLogcatStreamEnv = "MODAVD_TEST_LOGCAT_STREAM"
	fakeLogcatLaunchArg = "__test_logcat_launch"
)

func fakeLogcatStream(args []string) int {
	if path := os.Getenv("MODAVD_TEST_CAPTURE_ENV"); path != "" {
		exe, _ := os.Executable()
		b, _ := json.Marshal(map[string]any{"exe": exe, "args": args, "sdk": os.Getenv("ANDROID_SDK_ROOT"), "home": os.Getenv("ANDROID_HOME"), "avd": os.Getenv("ANDROID_AVD_HOME"), "server": os.Getenv("ANDROID_ADB_SERVER_PORT")})
		os.WriteFile(path, b, 0o644)
	}
	serial := args[slices.Index(args, "-s")+1]
	for n := 0; n < 15; n++ {
		fmt.Printf("%s sequence=%06d payload=abcdefghijk\n", serial, n)
		time.Sleep(20 * time.Millisecond)
	}
	// A new file from the test asks for more records after the launching CLI has exited and after rotation.
	gate := os.Getenv(fakeLogcatStreamEnv)
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(gate); err == nil {
			fmt.Printf("%s after-cli-exit\n", serial)
			for {
				time.Sleep(time.Second)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return 1
}

func TestLogcatOrphanSurvivesLauncherAndRestartsOnce(t *testing.T) {
	r, _ := portPlanRoot(t)
	copyTestExe(t, filepath.Join(r.Dir, "tools", "modavd.exe"))
	t.Setenv("LOCALAPPDATA", t.TempDir())
	q := fakeQemu(t, filepath.Join(r.RuntimeSDK(), "emulator", "qemu", "windows-x86_64"), 6, 21060, false, filepath.Join(r.AvdHome(), "mas_6.avd"))
	savedScan := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{6: q} }
	t.Cleanup(func() { qemuScan = savedScan })
	gate := filepath.Join(r.Dir, "emit-after-cli-exit")
	t.Setenv(fakeLogcatStreamEnv, gate)
	m := New(r, nil)
	t.Cleanup(func() {
		clients, _ := m.findLogcatProcesses(r.Ports().Serial(6))
		endProcesses(clients, time.Second)
		waitLogcatTest(t, func() bool { return !m.lockHeld(6, "logcat") })
	})
	self, _ := os.Executable()
	launch := func() {
		t.Helper()
		cmd := exec.Command(self, fakeLogcatLaunchArg, r.Dir, "6", strconv.FormatUint(uint64(q.PID), 10), strconv.FormatUint(q.Created, 10))
		win.HideConsoleCmd(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("launcher: %v, %s", err, out)
		}
	}
	launch() // the process that called ensureLogcat has now exited
	waitLogcatTest(t, func() bool {
		return logcatTestContains(r.LogsDir(), 6, "sequence=000014 payload=abcdefghijk\n", 3)
	})
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	waitLogcatTest(t, func() bool {
		return logcatTestContains(r.LogsDir(), 6, "after-cli-exit\n", 3)
	})
	got, _ := readLogcatSegments(t, r.LogsDir(), 6)
	var want strings.Builder
	for n := 0; n < 15; n++ {
		fmt.Fprintf(&want, "emulator-21060 sequence=%06d payload=abcdefghijk\n", n)
	}
	want.WriteString("emulator-21060 after-cli-exit\n")
	if string(got) != want.String() {
		t.Fatalf("orphan stream changed: %q", got)
	}
	clients, err := m.findLogcatProcesses(r.Ports().Serial(6))
	if err != nil || len(clients) != 1 {
		t.Fatalf("active clients: %v, %v", clients, err)
	}
	helper, ok := win.FindProcess(clients[0].PPID)
	if !ok {
		t.Fatal("cannot find logcat helper")
	}
	if path, err := helper.ImagePath(); err != nil || !strings.EqualFold(path, filepath.Join(r.Dir, "tools", "modavd.exe")) {
		t.Fatalf("capture did not use the root's CLI: %s, %v", path, err)
	}
	launch()                             // adopting the running capture must not start another helper/client
	endProcesses(clients, 2*time.Second) // same EOF as a stopped emulator or a stale-server client
	// Start immediately, while the old writer may still be draining and releasing its lock.
	launch()
	waitLogcatTest(t, func() bool {
		live, _ := m.findLogcatProcesses(r.Ports().Serial(6))
		return len(live) == 1 && live[0].PID != clients[0].PID
	})
	if path := m.ensureLogcat(context.Background(), 6); path == "" {
		t.Fatal("restarted capture did not expose its current file")
	}
}

func TestLogcatQemuExitEndsStubbornAdbAndReleasesFiles(t *testing.T) {
	r, _ := portPlanRoot(t)
	copyTestExe(t, filepath.Join(r.Dir, "tools", "modavd.exe"))
	t.Setenv("LOCALAPPDATA", t.TempDir())
	q := fakeQemu(t, filepath.Join(r.RuntimeSDK(), "emulator", "qemu", "windows-x86_64"), 6, 21060, false, filepath.Join(r.AvdHome(), "mas_6.avd"))
	gate := filepath.Join(r.Dir, "keep-adb-running")
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeLogcatStreamEnv, gate)
	m := New(r, nil)
	var helper win.Process
	t.Cleanup(func() {
		clients, _ := m.findLogcatProcesses(r.Ports().Serial(6))
		endProcesses(clients, time.Second)
		endProcesses([]win.Process{helper}, time.Second)
	})
	self, _ := os.Executable()
	cmd := exec.Command(self, fakeLogcatLaunchArg, r.Dir, "6", strconv.FormatUint(uint64(q.PID), 10), strconv.FormatUint(q.Created, 10))
	win.HideConsoleCmd(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launcher: %v, %s", err, out)
	}
	waitLogcatTest(t, func() bool { return logcatTestContains(r.LogsDir(), 6, "after-cli-exit\n", 3) })
	clients, err := m.findLogcatProcesses(r.Ports().Serial(6))
	if err != nil || len(clients) != 1 {
		t.Fatalf("active clients: %v, %v", clients, err)
	}
	var ok bool
	helper, ok = win.FindProcess(clients[0].PPID)
	if !ok {
		t.Fatal("cannot find logcat helper")
	}
	// The fake adb deliberately never observes qemu's exit: only the writer's qemu watch can end it.
	if err := q.Kill(); err != nil || !q.Wait(time.Second) {
		t.Fatalf("end fake qemu: %v", err)
	}
	if !helper.Wait(3 * time.Second) {
		t.Fatal("qemu exited but logcat helper kept running and blocking its executable")
	}
	if clients[0].Alive() || m.lockHeld(6, "logcat") {
		t.Fatal("qemu exit left adb or the capture lock alive")
	}
	_, paths := readLogcatSegments(t, r.LogsDir(), 6)
	for _, path := range paths {
		if busy, _ := fileInUse(path); busy {
			t.Fatalf("capture still holds %s", path)
		}
	}
	// A reused PID must not adopt a different boot, even when that PID is alive.
	selfProc, _ := win.FindProcess(uint32(os.Getpid()))
	if code := RunLogcatCapture([]string{r.Dir, "6", strconv.Itoa(os.Getpid()), strconv.FormatUint(selfProc.Created+1, 10)}, &bytes.Buffer{}); code != 0 {
		t.Fatalf("stale qemu identity: exit %d", code)
	}
	m.removeLockFiles(6)
	if _, err := os.Stat(m.lockPath(6, "logcat")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("delete left capture lock: %v", err)
	}
}

func waitLogcatTest(t *testing.T, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; {
		if check() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for logcat")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// ==================== logs_helpers_windows_test.go ====================
// Shared fixture helpers for Windows integration tests in package emu.
var logFixtureTime = time.Now().Add(-24 * time.Hour).Truncate(time.Minute)

func mkLog(t *testing.T, dir, name string, size int, minute int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	mt := logFixtureTime.Add(time.Duration(minute) * time.Minute)
	if err := os.Chtimes(path, mt, mt); err != nil {
		t.Fatal(err)
	}
	return path
}

func mkDiag(t *testing.T, dir, name string, minute int) {
	t.Helper()
	d := filepath.Join(dir, name)
	if err := os.Mkdir(d, 0o755); err != nil {
		t.Fatal(err)
	}
	mkLog(t, d, "logcat.txt", 25, minute)
	mkLog(t, d, "summary.txt", 25, minute)
	mt := logFixtureTime.Add(time.Duration(minute) * time.Minute)
	if err := os.Chtimes(d, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func endProcesses(procs []win.Process, timeout time.Duration) {
	for _, p := range procs {
		p.Kill()
	}
	deadline := time.Now().Add(timeout)
	for _, p := range procs {
		if left := time.Until(deadline); left > 0 {
			p.Wait(left)
		}
	}
}

// TestEndProcesses: processes already gone (or never there) neither fail nor make it wait.
func TestEndProcesses(t *testing.T) {
	start := time.Now()
	endProcesses([]win.Process{{PID: 0}, {PID: 0xFFFFFFF0, Created: 1}}, 5*time.Second)
	if time.Since(start) > 3*time.Second {
		t.Errorf("waited %v for processes that are gone", time.Since(start))
	}
}

// ==================== manager_test.go ====================
// managerTestRoot is a fresh root with the files avd.List needs for each of indexes (mas_<i>.ini and
// mas_<i>.avd\config.ini). Its private port is an unused one; nothing here runs adb.
func managerTestRoot(t testing.TB, indexes ...int) *root.Root {
	t.Helper()
	dir := opsTestTempDir(t)
	if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(`{"adbServerPort": 20391, "scriptAdbServerPort": 20392}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range indexes {
		avdDir := filepath.Join(r.AvdHome(), root.AvdName(i)+".avd")
		if err := os.MkdirAll(avdDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.AvdHome(), root.AvdName(i)+".ini"), []byte("path="+avdDir+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(avdDir, "config.ini"), []byte("hw.cpu.ncore=4\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestQemuScanHookAndStopTargets(t *testing.T) {
	m := New(managerTestRoot(t, 2, 3, 4), nil)
	fake := win.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe"}
	saved := qemuScan
	var asked [][]int
	qemuScan = func(indexes []int) map[int]win.Process {
		asked = append(asked, slices.Clone(indexes))
		out := map[int]win.Process{}
		for _, i := range indexes {
			if i == 3 || i == 4 || i == 7 {
				out[i] = fake
			}
		}
		return out
	}
	t.Cleanup(func() { qemuScan = saved })

	if p, ok, err := m.qemuOf(3); err != nil || !ok || p.PID != 4242 {
		t.Errorf("m.qemuOf(3) = %v %v %v", p, ok, err)
	}
	if _, ok, err := m.qemuOf(2); err != nil || ok {
		t.Errorf("m.qemuOf(2): found=%v err=%v", ok, err)
	}
	if p, ok, err := m.qemuOf(4); err != nil || !ok || p.PID != 4242 {
		t.Errorf("m.qemuOf(4) = %v %v %v", p, ok, err)
	}
	asked = nil
	running, err := m.StopTargets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 7 runs as far as the scan goes, but this root has no instance 7
	if !slices.Equal(running, []int{3, 4}) {
		t.Errorf("Running = %v, want [3 4]", running)
	}
	if len(asked) != 1 || !slices.Equal(asked[0], []int{2, 3, 4}) {
		t.Errorf("Running scanned %v, want one scan of [2 3 4]", asked)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.StopTargets(ctx); errs.CodeOf(err) != errs.Canceled {
		t.Errorf("Running canceled = %v", err)
	}
	empty, err := New(managerTestRoot(t), nil).StopTargets(context.Background())
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("Running without instances = %#v, %v (want an empty, non-nil list)", empty, err)
	}
}

// The real process scan on a fresh root finds nothing, whatever runs on this machine: a real mas_<i> of another
// root (the production D:\ModAVD, say) has the same name and ports but is not this root's. Only the process table,
// command lines and the emulator's runtime files (%LOCALAPPDATA%\Temp\avd\running) are read; no real qemu lies under
// the fresh root's SDK, so no run lock is probed.
func TestScanQemuFreshRoot(t *testing.T) {
	all := []int{}
	for i := 0; i <= root.MaxIndex; i++ {
		if root.ValidIndex(i) {
			all = append(all, i)
		}
	}
	m := New(managerTestRoot(t, all...), nil)
	if found, err := m.scanQemu(all); err != nil || len(found) != 0 {
		t.Errorf("scanQemu on a fresh root found %v, error=%v", found, err)
	}
	if _, ok, err := m.findQemu(0); err != nil || ok {
		t.Errorf("findQemu(0): found=%v, error=%v", ok, err)
	}
	saved := qemuScan
	qemuScan = nil // the real scan
	t.Cleanup(func() { qemuScan = saved })
	running, err := m.StopTargets(context.Background())
	if err != nil || len(running) != 0 {
		t.Errorf("Running on a fresh root = %v, %v", running, err)
	}
	if found, err := (&Manager{}).scanQemu(all); err != nil || len(found) != 0 {
		t.Errorf("scanQemu without a root found %v, error=%v", found, err)
	}
	if found, err := scanQemuOf(nil, all); err != nil || len(found) != 0 {
		t.Errorf("scanQemuOf without roots found %v, error=%v", found, err)
	}
}

// Every mas_<i> qemu running on this machine whose runtime file names its root is found for that root and for no
// other. Skipped when none runs. Read-only: no root here is written to, nothing is sent to any emulator.
func TestScanQemuRealInstances(t *testing.T) {
	// Looks at the emulators running on this machine (their lock / runtime files, a real adb server): opt in.
	if os.Getenv("MODAVD_TEST_LIVE") == "" {
		t.Skip("set MODAVD_TEST_LIVE=1 to run tests that look at live emulators or start a real adb server")
	}
	procs, err := win.ListProcesses()
	if err != nil {
		t.Fatal(err)
	}
	fresh := managerTestRoot(t)
	// where the emulator writes its runtime files, and adb.QemuBelongsTo reads them: %LOCALAPPDATA%\Temp\avd\running
	discovery := adb.EmulatorDiscoveryDir()
	checked := 0
	for _, p := range procs {
		if !emuboot.IsQemu(p.Name) {
			continue
		}
		cmdline, err := p.CommandLine()
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(discovery, "pid_"+strconv.FormatUint(uint64(p.PID), 10)+".ini"))
		if err != nil {
			continue
		}
		var avdDir string
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "avd.dir="); ok {
				avdDir = v
			}
		}
		base := filepath.Base(avdDir)
		i, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(base, root.AvdNamePrefix), ".avd"))
		owner := &root.Root{Dir: filepath.Dir(filepath.Dir(avdDir))} // <root>\avd\mas_<i>.avd
		if err != nil || !strings.HasPrefix(base, root.AvdNamePrefix) ||
			!emuboot.CommandNamesInstance(cmdline, root.AvdName(i), owner.Ports().Console(i)) {
			continue
		}
		if !adb.QemuBelongsTo(owner, p, i) {
			t.Errorf("qemu %d (%s) does not belong to its own root %s", p.PID, avdDir, owner.Dir)
		}
		found, err := scanQemuOf([]*root.Root{owner}, []int{i})
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := found[i]; !ok || got.PID != p.PID {
			// another qemu of the same root and index would be a broken machine state; report it all the same
			t.Errorf("scanQemuOf(%s, %d) = %v %v, want pid %d", owner.Dir, i, got, ok, p.PID)
		}
		if adb.QemuBelongsTo(fresh, p, i) {
			t.Errorf("qemu %d of %s counted for the fresh root %s", p.PID, owner.Dir, fresh.Dir)
		}
		checked++
	}
	if checked == 0 {
		t.Skip("no mas_<i> qemu with a runtime file runs on this machine")
	}
	t.Logf("checked %d running instance(s)", checked)
}

func TestManagerWaitAndWithLog(t *testing.T) {
	m := New(managerTestRoot(t), nil)
	start := time.Now()
	m.Wait(5 * time.Second) // nothing started: returns at once
	if d := time.Since(start); d > time.Second {
		t.Errorf("Wait without background work took %v", d)
	}
	(&Manager{}).Wait(time.Second) // no adb client: nothing to wait for, no panic

	c := &logx.Collector{}
	mm := m.withLog(c.Sink())
	if mm.ADB == m.ADB || mm.ADB.Root != m.Root || mm.ADB.Booting == nil || mm.ADB.OnReregistered == nil {
		t.Errorf("withLog's adb client: %+v", mm.ADB)
	}
	mm.ADB.Log.Warnf("x")
	if got := c.Messages(); len(got) != 1 || got[0] != "x" {
		t.Errorf("withLog's adb client does not log into the sink: %q", got)
	}
}

// ==================== ops_root_test.go ====================
// opsTestManager is a Manager on a fresh root (opsTestTempDir). The process scan is replaced by one that finds
// nothing: a real instance mas_<i> of another root on this machine has the same name and ports and would otherwise
// count as this root's instance (and get adb commands). Nothing here runs adb; the private port is set to an unused
// one all the same.
func opsTestManager(t *testing.T) (*Manager, *logx.Collector) {
	t.Helper()
	dir := opsTestTempDir(t)
	meta := `{"adbServerPort": 20391, "scriptAdbServerPort": 20392}`
	if err := os.WriteFile(filepath.Join(dir, "mas-avd.json"), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{} }
	t.Cleanup(func() { qemuScan = saved })
	c := &logx.Collector{}
	return New(r, logx.New(c.Sink())), c
}

// opsSkipIfNotImplemented: the packages below emu are written at the same time; skip until they are.
func opsSkipIfNotImplemented(t *testing.T, err error) {
	t.Helper()
	if errs.CodeOf(err) == errs.NotImplemented {
		t.Skipf("dependency not implemented yet: %v", err)
	}
}

// TestOpsFPSSteps: create and update take a frame rate that is not 15 / 30 / 60 to its step (ModAVD/ModAVD#286)
// without an error, so tools that still write 36 keep working: create says so in the log, update in the result's
// warnings (the --json shape stays). One of the steps says nothing; 0 stays refused.
func TestOpsFPSSteps(t *testing.T) {
	m, col := opsTestManager(t)
	ctx := context.Background()
	fps := 36
	created, err := m.Create(ctx, CreateRequest{filesOnly: true, FPS: &fps})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	if created.Config.FPS != 30 {
		t.Fatalf("created fps %d, want 30", created.Config.FPS)
	}
	in, err := avd.Get(m.Root, i)
	if err != nil {
		t.Fatal(err)
	}
	if v := in.Config.Value("hw.lcd.vsync"); v != "30" {
		t.Fatalf("hw.lcd.vsync %q", v)
	}
	if msgs := col.Messages(); len(msgs) != 1 || !strings.Contains(msgs[0], "帧率 36 已调整为 30") {
		t.Fatalf("create log: %q", msgs)
	}
	for v, want := range map[int]int{45: 30, 14: 15, 61: 60} {
		up, err := m.Update(ctx, i, UpdateRequest{FPS: &v})
		if err != nil {
			t.Fatalf("fps %d: %v", v, err)
		}
		if up.Applied["fps"] != want || up.Instance.Config.FPS != want || len(up.Warnings) != 1 ||
			up.Warnings[0] != avd.FPSAdjusted(v, want) {
			t.Fatalf("fps %d: %+v", v, up)
		}
	}
	thirty := 30
	if up, err := m.Update(ctx, i, UpdateRequest{FPS: &thirty}); err != nil || up.Applied["fps"] != 30 || len(up.Warnings) != 0 {
		t.Fatalf("fps 30: %+v %v", up, err)
	}
	zero := 0
	if _, err := m.Update(ctx, i, UpdateRequest{FPS: &zero}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("fps 0: %v", err)
	}
}

func TestOpsInstanceLifecycle(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()

	created, err := m.Create(ctx, CreateRequest{filesOnly: true, Title: "测试实例"})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	if !root.ValidIndex(i) || created.Title != "测试实例" || created.Status != StatusOffline || created.Running || created.PID != 0 {
		t.Fatalf("created = %+v", created)
	}
	want := InstanceConfig{MemoryMB: 6144, CPU: 6, FPS: 60, DataPartitionGB: 256, DataDiskMode: "auto", Resolution: 1080, Width: 1920, Height: 1080, DPI: 280, Orientation: "landscape", Sound: avd.SoundWindow}
	if created.Config != want {
		t.Fatalf("config = %+v, want %+v", created.Config, want)
	}
	def := root.PortPlan{Base: root.DefaultPortBase}
	if created.Serial != def.Serial(i) || created.AdbAddress != "127.0.0.1:"+strconv.Itoa(def.Adb(i)) ||
		created.Ports.Grpc != def.Grpc(i) || created.Screencap.Shm != emudiag.ScreenshotShmName(def.Console(i)) || created.Screencap.ShmReady {
		t.Fatalf("addresses = %+v", created)
	}
	if created.Initialized || !fileOrDirExists(created.Path) {
		t.Fatalf("initialized / path: %+v", created)
	}

	if _, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &i}); errs.CodeOf(err) != errs.AlreadyExists {
		t.Fatalf("same index again: %v", err)
	}
	five := 5
	if _, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &five}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("index 5: %v", err)
	}
	bad := 1000
	if _, err := m.Create(ctx, CreateRequest{filesOnly: true, MemoryMB: &bad}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("memory 1000: %v", err)
	}

	list, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Instances) != 1 || list.Instances[0].Index != i || list.Root != m.Root.Dir || list.AdbServerPort != 20391 {
		t.Fatalf("list = %+v", list)
	}

	mem, cpu, fps, resolution := 4096, 4, 30, 720
	up, err := m.Update(ctx, i, UpdateRequest{MemoryMB: &mem, CPU: &cpu, FPS: &fps, Resolution: &resolution})
	if err != nil {
		t.Fatal(err)
	}
	if up.AppliesNextBoot || up.Instance.Config.MemoryMB != 4096 || up.Instance.Config.CPU != 4 || up.Instance.Config.FPS != 30 || up.Instance.Config.Resolution != 720 || up.Instance.Config.Width != 1280 || up.Instance.Config.DPI != 240 {
		t.Fatalf("update = %+v", up)
	}
	if len(up.Applied) == 0 {
		t.Fatalf("applied empty: %+v", up)
	}
	// DPI and orientation (ModAVD/ModAVD#247): the setting is shown, the next boot's density follows it, and back
	dpi, portrait := 320, "portrait"
	up, err = m.Update(ctx, i, UpdateRequest{DPI: &dpi, Orientation: &portrait})
	if err != nil {
		t.Fatal(err)
	}
	if c := up.Instance.Config; c.DPISetting != 320 || c.DPI != 320 || c.Orientation != "portrait" ||
		c.Width != 1280 || c.Height != 720 || up.Applied["dpi"] != 320 || up.Applied["orientation"] != "portrait" {
		t.Fatalf("dpi/orientation = %+v", up)
	}
	auto, landscape := 0, "landscape"
	up, err = m.Update(ctx, i, UpdateRequest{DPI: &auto, Orientation: &landscape})
	if err != nil {
		t.Fatal(err)
	}
	if c := up.Instance.Config; c.DPISetting != 0 || c.DPI != 240 || c.Orientation != "landscape" ||
		m.Root.InstanceMeta(i).Has(avd.DPIKey) {
		t.Fatalf("dpi/orientation back = %+v", up)
	}

	// A start in progress (lock held, here by this process) shows as busy and blocks the delete.
	l, ok, err := win.TryLock(m.lockPath(i, "start"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	info, err := m.Info(ctx, i)
	if err != nil || info.Busy != "starting" {
		l.Unlock()
		t.Fatalf("info while starting: %+v %v", info, err)
	}
	if _, err := m.Delete(ctx, i); errs.CodeOf(err) != errs.Busy || !strings.Contains(err.Error(), "正在启动") {
		l.Unlock()
		t.Fatalf("delete while starting: %v", err)
	}
	l.Unlock()
	if info, _ := m.Info(ctx, i); info.Busy != "" {
		t.Fatalf("busy after unlock: %q", info.Busy)
	}

	st, err := m.Stop(ctx, i, StopOptions{})
	if err != nil || st.Method != "already_offline" || st.Warnings == nil {
		t.Fatalf("stop offline: %+v %v", st, err)
	}

	del, err := m.Delete(ctx, i)
	if err != nil {
		t.Fatal(err)
	}
	if del.Index != i || del.Name != root.AvdName(i) || fileOrDirExists(del.Path) {
		t.Fatalf("delete = %+v", del)
	}
	for _, kind := range []string{"start", "boot", "stop"} {
		if fileOrDirExists(m.lockPath(i, kind)) {
			t.Errorf("lock file %s left behind", kind)
		}
	}
	if _, err := m.Info(ctx, i); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("info after delete: %v", err)
	}
	if _, err := m.Stop(ctx, i, StopOptions{}); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("stop after delete: %v", err)
	}

	list, err = m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(list)
	if !strings.Contains(string(b), `"instances":[]`) {
		t.Fatalf("empty list must marshal instances as []: %s", b)
	}
}

func TestOpsCheckOnEmptyRoot(t *testing.T) {
	m, logs := opsTestManager(t)
	ctx := context.Background()
	if m.Root.Components() == nil {
		t.Skip("root.Components not implemented yet")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	defer precheck.SetVulkanProbeArgvForTest(func() ([]string, error) {
		return []string{exe, "-test.run=^TestVulkanProbeHelperProcess$"}, nil
	})()
	t.Setenv("MODAVD_TEST_VKPROBE_CHILD", "1")

	res, err := m.Check(ctx, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	byID := map[string]CheckItem{}
	for _, it := range res.Items {
		ids = append(ids, it.ID)
		byID[it.ID] = it
	}
	// no memory item: host memory is not checked before a boot
	if got := strings.Join(ids, ","); got != "path,components,emulator,acceleration,vulkan,disk" {
		t.Fatalf("items = %s", got)
	}
	if res.Ready {
		t.Fatal("an empty root is not ready")
	}
	if it := byID["components"]; it.OK == nil || *it.OK || it.Advice == "" {
		t.Fatalf("components = %+v", it)
	}
	if it := byID["emulator"]; it.OK == nil || *it.OK {
		t.Fatalf("emulator = %+v", it)
	}
	// The root's acceleration item is the new engine's probe (the only engine a
	// new instance can use); without its program it is an incomplete package.
	if it := byID["acceleration"]; it.OK == nil || *it.OK || !strings.Contains(it.Reason, "缺少检查硬件虚拟化所需的组件") {
		t.Fatalf("acceleration without the new engine: %+v", it)
	}
	// without a Vulkan driver (CI runners) the item is a non-blocking failure with advice
	if it := byID["vulkan"]; hostHasVulkan() && (it.OK == nil || !*it.OK) ||
		!hostHasVulkan() && (it.OK == nil || *it.OK || it.Blocking || it.Advice == "") {
		t.Fatalf("vulkan = %+v", it)
	}
	if it := byID["disk"]; it.OK == nil {
		t.Fatalf("disk = %+v", it)
	}
	if len(res.Components) == 0 {
		t.Fatal("components missing from the result")
	}
	b, _ := json.Marshal(res)
	if !strings.Contains(string(b), `"id":"acceleration","title":"硬件虚拟化","ok":false`) {
		t.Fatalf("a failed probe must marshal as false: %s", b)
	}
	t.Logf("check: %s", b)

	err = m.precheckBeforeLaunch(ctx, engine.Classic, m.diskItemNow)
	if errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("precheck on an empty root: %v (%s)", err, errs.CodeOf(err))
	}
	t.Logf("precheck: %v; log warnings: %q", err, logs.Messages())
}

// ==================== overlay_next_test.go ====================
// nextOverlayFixture is the overlay fixture of a new-engine instance whose window program is a stand-in process of
// its own (a Qt main window and a side toolbar, none of them the engine's).
func nextOverlayFixture(t *testing.T) (f *overlayFixture, wpProc host.Process, wp *wintest.Emulator) {
	t.Helper()
	f = newOverlayFixture(t)
	if err := f.m.Root.EditInstanceMeta(f.i, func(meta *jsonord.Obj) error {
		meta.Set("engine", jsonord.NewString(string(engine.Next)))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wp = wintest.Start(t)
	var ok bool
	wpProc, ok = host.FindProcess(wp.PID)
	if !ok {
		t.Fatal("the stand-in window program was not found")
	}
	rec := windowRecord{PID: wpProc.PID, Created: wpProc.Created, Engine: string(engine.Next),
		QemuPID: f.q.PID, QemuCreated: f.q.Created}
	if err := f.m.writeWindowRecord(f.i, rec); err != nil {
		t.Fatal(err)
	}
	console := f.m.windowProcess().Console(f.i, &f.q)
	withVar(t, &windowProgramImagePath, func(host.Process) (string, error) { return emuwindow.Exe(f.m.Root), nil })
	withVar(t, &windowProgramCommandLine, func(host.Process) ([]string, error) {
		return []string{"@" + root.AvdName(f.i), "-fishtank", strconv.Itoa(console)}, nil
	})
	f.run = f.newRun()
	return f, wpProc, wp
}

// The new engine's cover goes over its window program's windows (the main window; no side toolbar), and the mark keeps
// the qemu in its header (the boot watch that gives the windows back belongs to it) and the window program in each
// window entry. The windows are given back when the setup is done.
func TestOverlayRunCoversTheWindowProgramOfTheNewEngine(t *testing.T) {
	f, wpProc, wp := nextOverlayFixture(t)
	unlock := lockStart(t, f.m, f.i)
	defer unlock()
	f.start()
	f.waitFor("the window program's main window disabled", 10*time.Second, func() bool { return !win.IsWindowEnabled(wp.Main) })
	if !win.IsWindowEnabled(wp.Tool) {
		t.Error("the side toolbar of the window program was disabled")
	}
	mark, ok := f.m.readOverlayMark(f.i)
	if !ok || mark.QemuPID != f.q.PID || mark.QemuCreated != f.q.Created {
		t.Fatalf("mark %+v %v: the header must name the qemu", mark, ok)
	}
	if len(mark.Windows) != 1 || mark.Windows[0].QemuPID != wpProc.PID || mark.Windows[0].QemuCreated != wpProc.Created {
		t.Errorf("mark windows %+v: want the window program's main window", mark.Windows)
	}

	f.boot.Store(&[2]bool{true, true})
	f.record(func(r *readyRecord) { r.Done = true })
	if c := f.wait("setup done", 5*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if !win.IsWindowEnabled(wp.Main) {
		t.Error("the window program's main window was not given back")
	}
}

// The window program runs but its main window shows later: nothing is covered before, and the cover (and the disabled
// windows) come once it is there, within the limit.
func TestOverlayRunWaitsForTheWindowProgramWindow(t *testing.T) {
	f, _, wp := nextOverlayFixture(t)
	var there atomic.Bool
	withVar(t, &emuoverlay.WindowProgramWindows, func(pid uint32) ([]uintptr, error) {
		if !there.Load() {
			return nil, nil
		}
		return win.WindowProgramWindows(pid)
	})
	withVar(t, &emuoverlay.WindowWait, 5*time.Second)
	unlock := lockStart(t, f.m, f.i)
	f.start()
	time.Sleep(700 * time.Millisecond)
	early := !win.IsWindowEnabled(wp.Main) || f.ended.Load()
	there.Store(true)
	covered := false
	for deadline := time.Now().Add(5 * time.Second); !covered && time.Now().Before(deadline); {
		covered = !win.IsWindowEnabled(wp.Main)
		time.Sleep(20 * time.Millisecond)
	}
	unlock()
	code := f.wait("end", 8*time.Second)
	if early {
		t.Errorf("before the window: enabled %v ended %v", win.IsWindowEnabled(wp.Main), f.ended.Load())
	}
	if !covered {
		t.Error("the window was not covered after it appeared")
	}
	if code != 0 {
		t.Errorf("exit code %d", code)
	}
}

// A window program that never shows a window: one line, the overlay ends, the boot goes on (its start lock is still
// held, the window untouched, no mark written).
func TestOverlayRunWithoutAWindowGoesOnWithoutTheCover(t *testing.T) {
	f, _, wp := nextOverlayFixture(t)
	withVar(t, &emuoverlay.WindowProgramWindows, func(uint32) ([]uintptr, error) { return nil, nil })
	withVar(t, &emuoverlay.WindowWait, 1500*time.Millisecond)
	logs := &logx.Collector{}
	f.run.Log = logx.New(logs.Sink())
	unlock := lockStart(t, f.m, f.i)
	defer unlock()
	f.start()
	if c := f.wait("no window", 8*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if !win.IsWindowEnabled(wp.Main) {
		t.Error("a window was touched")
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("a mark was written")
	}
	if !f.m.lockHeld(f.i, "start") {
		t.Error("the boot's start lock was released")
	}
	warned := 0
	for _, msg := range logs.Messages() {
		if strings.Contains(msg, "没有出现窗口") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("%d warnings, want 1: %q", warned, logs.Messages())
	}
}

// A cover over the window program disables the window program's windows, asks the boot watch of the qemu (not of the
// window program) before it disables anything, and names both in the mark.
func TestKeeperCoversTheWindowProgramUnderTheQemusWatch(t *testing.T) {
	m, i := opsTestInstance(t)
	qemu, _ := startSleeper(t)
	wp, _ := startSleeper(t)
	me, _ := host.FindProcess(uint32(os.Getpid()))
	logs := &logx.Collector{}
	ops := newFakeOverlayWindows(wp.PID, 901, 902)
	for _, h := range []uintptr{901, 902} {
		ops.enabled[h] = true
	}
	var mu sync.Mutex
	var asked []host.Process
	k := newWindowKeeper(m, i, ops, logx.New(logs.Sink()), "round-1", me, func(q host.Process) bool {
		mu.Lock()
		asked = append(asked, q)
		mu.Unlock()
		return q.PID == qemu.PID
	})
	t.Cleanup(func() { k.Close("test end", time.Second) })
	k.Engine(qemu)
	k.Track(wp, handlesOf(901, 902))
	k.Decide()
	eventually(t, "both windows disabled", 3*time.Second, func() bool { return !ops.Enabled(901) && !ops.Enabled(902) })
	mu.Lock()
	if len(asked) == 0 {
		t.Error("the guardian was never asked")
	}
	for _, q := range asked {
		if q.PID != qemu.PID {
			t.Errorf("the guardian was asked about the process %d, not the qemu %d", q.PID, qemu.PID)
		}
	}
	mu.Unlock()
	mark, ok := m.readOverlayMark(i)
	if !ok || mark.QemuPID != qemu.PID || mark.QemuCreated != qemu.Created {
		t.Fatalf("mark %+v %v: the header must name the qemu", mark, ok)
	}
	if len(mark.Windows) != 2 {
		t.Fatalf("mark windows %+v", mark.Windows)
	}
	for _, w := range mark.Windows {
		if w.QemuPID != wp.PID || w.QemuCreated != wp.Created {
			t.Errorf("window entry %+v does not name the window program", w)
		}
	}
	k.Close("test", 2*time.Second)
	if !ops.Enabled(901) || !ops.Enabled(902) {
		t.Error("the windows were not given back")
	}
}

// A window program whose identity is not whole is not touched (no creation time): one warning of its own.
func TestKeeperNeedsTheWindowProgramsWholeIdentity(t *testing.T) {
	m, i := opsTestInstance(t)
	qemu, _ := startSleeper(t)
	wp, _ := startSleeper(t)
	me, _ := host.FindProcess(uint32(os.Getpid()))
	logs := &logx.Collector{}
	ops := newFakeOverlayWindows(wp.PID, 903)
	ops.enabled[903] = true
	k := newWindowKeeper(m, i, ops, logx.New(logs.Sink()), "round-1", me, nil)
	t.Cleanup(func() { k.Close("test end", time.Second) })
	k.Engine(qemu)
	k.Track(win.Process{PID: wp.PID}, handlesOf(903))
	k.Decide()
	time.Sleep(700 * time.Millisecond)
	if ops.calls != 0 || !ops.Enabled(903) {
		t.Fatalf("a window was disabled for a window program whose identity is not whole: %d calls", ops.calls)
	}
	warned := 0
	for _, msg := range logs.Messages() {
		if strings.Contains(msg, "读不到窗口程序进程的创建时间") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("%d warnings, want 1: %q", warned, logs.Messages())
	}
}

// A headless boot has no boot screen, but the computer's load is recorded for it as well, from the launch on; and so it is
// for an instance that an older manager started without a watch.
func TestStartNextHeadlessStartsTheWatch(t *testing.T) {
	m, _ := opsTestManager(t)
	m.ADB.Exec = fakeAdbInProcess
	i := nextInstance(t, m)
	launcher, _ := startSleeper(t)
	q, _ := startSleeper(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withVar(t, &startFindQemu, func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil })
	withVar(t, &startPrepareLaunch, func(_ *Manager, _ context.Context, in *avd.Instance, _ instsettings.Settings, window bool, _ ...string) (*launchPlan, error) {
		if window || in.Engine != engine.Next {
			t.Fatal("not a headless Next launch")
		}
		return &launchPlan{engine: engine.Next, args: []string{"-no-window"}, logPath: filepath.Join(m.Root.LogsDir(), "launch.log")}, nil
	})
	withVar(t, &spawnBootOverlay, func(*Manager, int, string) (host.Process, error) {
		t.Error("a headless boot got a boot screen")
		return host.Process{}, errors.New("no boot screen")
	})
	var watches [][]string
	withVar(t, &spawnBootProcess, func(exe string, args []string, _ host.StartOptions) (host.Process, error) {
		if exe == launcherExe(m.Root, engine.Next) {
			return launcher, nil
		}
		watches = append(watches, slices.Clone(args))
		return host.Process{}, nil
	})
	withVar(t, &waitBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
		cancel()
		return false, false
	})
	res, err := m.Start(ctx, i, StartOptions{NoBridge: true, Timeout: time.Second})
	if errs.CodeOf(err) != errs.Canceled || res == nil || !res.Launched {
		t.Fatalf("cold start: result %+v, error %v", res, err)
	}
	want := []string{BootWatchArg, m.Root.Dir, strconv.Itoa(i), strconv.FormatUint(uint64(q.PID), 10), strconv.FormatUint(q.Created, 10), "--overlay-only"}
	if len(watches) != 1 || !slices.Equal(watches[0], want) {
		t.Fatalf("watches %q, want one %q", watches, want)
	}
}

// Start with no running instance: the cover starts before the first observed
// qemu. End the start there, then lose the overlay too. Only the detached
// recovery watch remains to give the separate window program its input back.
func TestStartNextWindowedColdBootOnlyWatchesOverlay(t *testing.T) {
	m, _ := opsTestManager(t)
	m.ADB.Exec = fakeAdbInProcess
	i := nextInstance(t, m)
	launcher, _ := startSleeper(t)
	q, endQemu := startSleeper(t)
	cover, endCover := startSleeper(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withVar(t, &startFindQemu, func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil })
	withVar(t, &startPrepareLaunch, func(_ *Manager, _ context.Context, in *avd.Instance, _ instsettings.Settings, window bool, _ ...string) (*launchPlan, error) {
		if !window || in.Engine != engine.Next {
			t.Fatal("not a windowed Next launch")
		}
		return &launchPlan{engine: engine.Next, args: []string{"-no-window"}, logPath: filepath.Join(m.Root.LogsDir(), "launch.log")}, nil
	})
	var round string
	withVar(t, &spawnBootOverlay, func(_ *Manager, _ int, token string) (host.Process, error) {
		round = token
		return cover, nil
	})
	var watchArgs []string
	withVar(t, &spawnBootProcess, func(exe string, args []string, _ host.StartOptions) (host.Process, error) {
		if exe == launcherExe(m.Root, engine.Next) {
			return launcher, nil
		}
		if watchArgs != nil || len(args) == 0 || args[0] != BootWatchArg {
			t.Fatalf("unexpected boot child: %q", args)
		}
		watchArgs = slices.Clone(args[1:])
		return host.Process{}, nil
	})
	withVar(t, &waitBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
		cancel()
		return false, false
	})
	res, err := m.Start(ctx, i, StartOptions{Window: true, NoBridge: true, Timeout: time.Second})
	if errs.CodeOf(err) != errs.Canceled || res == nil || !res.Launched || round == "" {
		t.Fatalf("cold start: result %+v, round %q, error %v", res, round, err)
	}
	want := []string{m.Root.Dir, strconv.Itoa(i), strconv.FormatUint(uint64(q.PID), 10), strconv.FormatUint(q.Created, 10), "--overlay-only"}
	if !slices.Equal(watchArgs, want) {
		t.Fatalf("watch args = %q, want %q", watchArgs, want)
	}

	wp := wintest.Start(t)
	proc, ok := host.FindProcess(wp.PID)
	if !ok {
		t.Fatal("window program not found")
	}
	// A full watch would probe this completed boot on its next tick.
	m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA})
	withVar(t, &emuoverlay.WatchRecoverEvery, 50*time.Millisecond)
	withVar(t, &emuwatch.Interval, 5*time.Millisecond)
	withVar(t, &win.OrphanHelper, "")
	var probes atomic.Int32
	stubShareDefaultAdb(t, func(int) (bool, error) { probes.Add(1); return false, nil })
	withVar(t, &scriptServerUp, func(*Manager) (bool, error) { probes.Add(1); return false, nil })
	withVar(t, &guestBootRead, func(int, bool) (bool, string, bool) {
		probes.Add(1)
		return false, "", false
	})
	done := make(chan struct{})
	var code int
	var log bytes.Buffer // read after done
	go func() { code = RunBootWatch(watchArgs, &log); close(done) }()
	defer func() {
		endQemu()
		select {
		case <-done:
			if code != 0 || m.lockHeld(i, "watch") {
				t.Errorf("watch exit code %d or lock leaked", code)
			}
			// What the computer was doing is recorded, without a window state: qemu has none to read.
			if out := log.String(); !strings.Contains(out, fmt.Sprintf(`"%s":{"instance":%d,"qemu_pid":%d,`, hostmem.Field, i, q.PID)) ||
				!strings.Contains(out, "内存退出汇总") || strings.Contains(out, `"window"`) || strings.Contains(out, "无头") {
				t.Errorf("host usage record:\n%s", out)
			}
			if probes.Load() != 0 || win.OrphanHelper != "" {
				t.Error("the recovery watch started classic guest maintenance")
			}
		case <-time.After(5 * time.Second):
			t.Error("watch stayed after qemu exited")
		}
	}()
	eventually(t, "watch with this qemu identity", 3*time.Second, func() bool { return m.watchRunningFor(i, q) })
	pid, class := win.WindowIdentity(wp.Main)
	if pid != proc.PID || !win.SetWindowEnabled(wp.Main, false) {
		t.Fatal("could not disable the stand-in main window")
	}
	defer win.SetWindowEnabled(wp.Main, true)
	entry := overlayWin{H: uint64(wp.Main), QemuPID: proc.PID, QemuCreated: proc.Created, Class: class}
	putMark(t, m, i, markOf(round, cover, q, []overlayWin{entry}))
	endCover()
	eventually(t, "window program restored after losing the overlay", 3*time.Second, func() bool {
		_, marked := m.readOverlayMark(i)
		return win.IsWindowEnabled(wp.Main) && !marked
	})
}

// ==================== overlay_place_windows_test.go ====================
func rectAt(x, y, w, h int32) win.Rect { return win.Rect{Left: x, Top: y, Right: x + w, Bottom: y + h} }

// placeRestart is a bridge task whose first qemu is the fixture's stand-in: the old window is put at old (or
// minimized), the task restarts, the stand-in hides and goes, and a second stand-in comes with its window at first. It
// returns the second stand-in; the task ends with the test.
func placeRestart(t *testing.T, old [4]int, minimize bool, first [4]int) (*overlayFixture, *wintest.Emulator) {
	t.Helper()
	f := newOverlayFixture(t)
	lock, free, err := host.TryLock(f.m.lockPath(f.i, bridgeTaskLock))
	if err != nil || !free {
		t.Fatalf("startup task lock: %v %v", free, err)
	}
	t.Cleanup(lock.Unlock)
	var current atomic.Pointer[host.Process]
	q0 := f.q
	current.Store(&q0)
	withVar(t, &qemuScan, func([]int) map[int]win.Process {
		if q := current.Load(); q != nil {
			return map[int]win.Process{f.i: *q}
		}
		return nil
	})
	f.run.Find = func() (host.Process, bool, error) {
		if q := current.Load(); q != nil {
			return *q, true, nil
		}
		return host.Process{}, false, nil
	}
	job := f.m.newBridgeBoot(f.i, bridgeBootState{Round: testRound, Step: "bridge", Done: 600}, nil)
	job.Publish()
	f.emu.Move(old[0], old[1], old[2], old[3])
	f.start()
	f.waitFor("first window covered", placeLimit, f.covered)
	if minimize {
		g := win.GeometryOf(f.emu.Main)
		cover := topAt((g.Client.Left+g.Client.Right)/2, (g.Client.Top+g.Client.Bottom)/2)
		f.emu.Minimize()
		f.waitFor("minimized", 10*time.Second, func() bool { return win.GeometryOf(f.emu.Main).Minimized })
		// The overlay has looked at the minimized window once it has hidden the cover (the same look forgets the old
		// place). A fixed 300 ms was not always enough on a busy CI machine: the replacement was put at the old place
		// (ModAVD/ModAVD#403).
		f.waitFor("the cover hidden with the minimized window", 15*time.Second, func() bool { return !win.GeometryOf(cover).Visible })
	}
	if err := job.restart(); err != nil {
		t.Fatal(err)
	}
	f.emu.Hide()
	current.Store(nil)
	time.Sleep(300 * time.Millisecond)
	second := wintest.Start(t)
	second.Move(first[0], first[1], first[2], first[3])
	q, ok := host.FindProcess(second.PID)
	if !ok {
		t.Fatal("replacement process not found")
	}
	me := f.run.Watch
	f.m.writeWatchInfo(f.i, watchInfo{QemuPID: q.PID, QemuCreated: q.Created, WatchPID: me.PID, WatchCreated: me.Created})
	current.Store(&q)
	f.q = q
	// the end: the replacement is set up and the task ends, and the overlay has gone before the next test starts one
	// (one per process)
	t.Cleanup(func() {
		f.boot.Store(&[2]bool{true, true})
		f.record(func(r *readyRecord) { r.Done = true })
		job.finish(nil, nil)
		f.wait("the overlay's end", placeLimit)
	})
	return f, second
}

func frameOf(e *wintest.Emulator) win.Rect { return win.GeometryOf(e.Main).Frame }

// placeLimit is how long these tests wait for the overlay to put a window somewhere (or to end): it only has to be
// longer than anything that is not stuck. 3 and 5 s were not enough on a busy CI machine (ModAVD/ModAVD#403); a window
// that is never put there still fails, after this long, with where it is.
const placeLimit = 20 * time.Second

// waitFrame waits until the window of e has the frame want, and fails with where it is (and its state) if it has not
// within placeLimit.
func waitFrame(t *testing.T, e *wintest.Emulator, want win.Rect, what string) {
	t.Helper()
	deadline := time.Now().Add(placeLimit)
	for frameOf(e) != want {
		if time.Now().After(deadline) {
			t.Fatalf("%s: window %#x at %+v, want %v (after %v; foreground %#x)", what, e.Main, win.GeometryOf(e.Main), want,
				placeLimit, foregroundNow())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The replacement window moves itself back to its own place once after it was put (the emulator's own move to
// window.x/y): it is put again and ends at the old place. Once it has stayed there, a move from outside (the user's,
// with the windows given back) is not undone, even while the task still runs.
func TestOverlayRunPlacesTheReplacementAgain(t *testing.T) {
	x, y := wintest.X, wintest.Y
	_, second := placeRestart(t, [4]int{x + 40, y + 30, 640, 400}, false, [4]int{x + 300, y + 300, 640, 400})
	target := rectAt(int32(x+40), int32(y+30), 640, 400)
	waitFrame(t, second, target, "not put at the old place")
	second.Move(x+300, y+300, 640, 400) // the emulator's own move, right after
	waitFrame(t, second, target, "not put back")
	time.Sleep(placeSteady + 700*time.Millisecond) // steady there: the placing is done
	away := rectAt(int32(x+500), int32(y+120), 640, 400)
	second.Move(x+500, y+120, 640, 400)
	time.Sleep(1500 * time.Millisecond)
	if got := frameOf(second); got != away {
		t.Fatalf("moved after the placing was done: %v, want %v", got, away)
	}
}

// The old window was portrait, the replacement starts landscape: its size is left alone (its middle goes on the old
// window's middle) until it turns; then it gets the old place and size.
func TestOverlayRunPlacesTheReplacementAfterItTurns(t *testing.T) {
	x, y := wintest.X, wintest.Y
	_, second := placeRestart(t, [4]int{x + 100, y, 400, 700}, false, [4]int{x, y + 100, 700, 400})
	middle := rectAt(int32(x+100+200-350), int32(y+350-200), 700, 400)
	waitFrame(t, second, middle, "landscape replacement not at its own size and the old middle")
	time.Sleep(time.Second)
	if got := frameOf(second); got != middle {
		t.Fatalf("landscape replacement changed to %v before turning", got)
	}
	second.Move(x+250, y+120, 225, 400) // turned, smaller and elsewhere
	target := rectAt(int32(x+100), int32(y), 400, 700)
	waitFrame(t, second, target, "turned replacement not at the old place and size")
}

// The old window was minimized: the replacement keeps the place the emulator gives it.
func TestOverlayRunLeavesTheReplacementOfAMinimizedWindow(t *testing.T) {
	x, y := wintest.X, wintest.Y
	f, second := placeRestart(t, [4]int{x + 40, y + 30, 640, 400}, true, [4]int{x + 300, y + 300, 640, 400})
	own := rectAt(int32(x+300), int32(y+300), 640, 400)
	f.waitFor("replacement disabled", placeLimit, func() bool { return !win.IsWindowEnabled(second.Main) })
	time.Sleep(time.Second)
	if got := frameOf(second); got != own {
		t.Fatalf("the replacement of a minimized window was moved to %v", got)
	}
}

// ==================== overlay_test.go ====================
const fakeClass = "Qt653QWindowIcon"

// fakeOverlayWindows is overlayWindows on made-up handles: who owns each, its class, whether each takes input; and
// the failures a real window can have: a call that does not return (hang), one that does not take effect (fail).
type fakeOverlayWindows struct {
	mu       sync.Mutex
	owner    map[uintptr]uint32
	class    map[uintptr]string
	enabled  map[uintptr]bool
	toolbar  map[uintptr]bool
	hang     map[uintptr]chan struct{} // SetEnabled on it waits until the channel is closed
	fail     map[uintptr]bool          // SetEnabled on it leaves it as it is and says no
	setCalls map[uintptr]int
	calls    int
	onSet    func(h uintptr, on bool) // called before the state changes (not under the lock)
}

func newFakeOverlayWindows(owner uint32, handles ...uintptr) *fakeOverlayWindows {
	f := &fakeOverlayWindows{owner: map[uintptr]uint32{}, class: map[uintptr]string{}, enabled: map[uintptr]bool{},
		toolbar: map[uintptr]bool{}, hang: map[uintptr]chan struct{}{}, fail: map[uintptr]bool{}, setCalls: map[uintptr]int{}}
	for _, h := range handles {
		f.owner[h], f.enabled[h] = owner, false // as an overlay left them
	}
	return f
}

func (f *fakeOverlayWindows) Windows(pid uint32) ([]uintptr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []uintptr
	for h, p := range f.owner {
		if p == pid {
			out = append(out, h)
		}
	}
	return out, nil
}
func (f *fakeOverlayWindows) IsToolbar(h uintptr) bool { return f.toolbar[h] }
func (f *fakeOverlayWindows) SetEnabled(h uintptr, on bool) bool {
	f.mu.Lock()
	f.calls++
	f.setCalls[h]++
	_, exists := f.owner[h]
	ch, hang, fail, onSet := f.hang[h], f.hang[h] != nil, f.fail[h], f.onSet
	f.mu.Unlock()
	if !exists {
		return false
	}
	if hang {
		<-ch
	}
	if onSet != nil {
		onSet(h, on)
	}
	if fail {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enabled[h] = on
	return true
}
func (f *fakeOverlayWindows) Enabled(h uintptr) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enabled[h]
}
func (f *fakeOverlayWindows) Identity(h uintptr) (uint32, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.owner[h]
	if !ok {
		return 0, ""
	}
	if c := f.class[h]; c != "" {
		return p, c
	}
	return p, fakeClass
}
func (f *fakeOverlayWindows) setEnabled(h uintptr, on bool) {
	f.mu.Lock()
	f.enabled[h] = on
	f.mu.Unlock()
}
func (f *fakeOverlayWindows) setCallsOf(h uintptr) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.setCalls[h]
}
func (f *fakeOverlayWindows) reown(h uintptr, pid uint32) {
	f.mu.Lock()
	f.owner[h] = pid
	f.mu.Unlock()
}

func withOverlayOS(t *testing.T, ops overlayWindows) {
	t.Helper()
	saved := emuoverlay.OS
	emuoverlay.OS = ops
	t.Cleanup(func() { emuoverlay.OS = saved })
}

// deadProcess is a process that has exited; sleeper one that runs until the test ends.
func deadProcess(t *testing.T) win.Process {
	t.Helper()
	p, kill := startSleeper(t)
	kill()
	return p
}

func withVar[T any](t testing.TB, v *T, val T) {
	t.Helper()
	saved := *v
	*v = val
	t.Cleanup(func() { *v = saved })
}

// shortReplaceRetry: a replace meant to keep failing (a folder where the file goes, the target held open) gives up
// after a moment instead of root's 3 s.
func shortReplaceRetry(t *testing.T) {
	t.Cleanup(root.SetReplaceRetryForTest(200 * time.Millisecond))
}

// winsOf names windows as an overlay's mark does: of qemu q, with the class the fake gives.
func winsOf(q win.Process, hs ...uint64) []overlayWin {
	var out []overlayWin
	for _, h := range hs {
		out = append(out, overlayWin{H: h, QemuPID: q.PID, QemuCreated: q.Created, Class: fakeClass})
	}
	return out
}

func markOf(round string, overlay, q win.Process, ws []overlayWin) overlayMark {
	return overlayMark{Round: round, OverlayPID: overlay.PID, OverlayCreated: overlay.Created, QemuPID: q.PID, QemuCreated: q.Created, Windows: ws}
}

func putMark(t *testing.T, m *Manager, i int, k overlayMark) {
	t.Helper()
	if err := m.writeOverlayMark(i, k); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func markHas(m *Manager, i int, h uintptr) bool {
	k, ok := m.readOverlayMark(i)
	if !ok {
		return false
	}
	for _, w := range k.Windows {
		if w.H == uint64(h) {
			return true
		}
	}
	return false
}

// ---- giving the windows back ---------------------------------------------------------------------------------------

// A mark of an overlay that is gone gives the windows back and is deleted; a handle that another process's window or a
// window of another class has now is left alone; nothing happens while the overlay lives, without a mark, or when the
// qemu is gone too.
func TestRecoverOverlay(t *testing.T) {
	m := markerTestManager(t)
	const i = 3
	qemu, _ := startSleeper(t)
	other, _ := startSleeper(t)
	dead := deadProcess(t)
	live, _ := startSleeper(t)
	ops := newFakeOverlayWindows(qemu.PID, 101, 102, 104)
	ops.owner[103] = other.PID        // a handle that was reused by somebody else's window
	ops.class[104] = "SomeOtherClass" // a handle that is another kind of window of the same process now
	withOverlayOS(t, ops)

	if m.RecoverOverlay(i) {
		t.Error("recovered with no mark")
	}
	// the overlay lives: left alone
	putMark(t, m, i, markOf("r", live, qemu, winsOf(qemu, 101, 102)))
	if m.RecoverOverlay(i) || ops.Enabled(101) {
		t.Error("windows were enabled under a live overlay")
	}
	if _, ok := m.readOverlayMark(i); !ok {
		t.Error("the mark of a live overlay was deleted")
	}
	// the overlay is gone
	putMark(t, m, i, markOf("r", dead, qemu, winsOf(qemu, 101, 102, 103, 104)))
	if !m.RecoverOverlay(i) {
		t.Fatal("nothing recovered")
	}
	if !ops.Enabled(101) || !ops.Enabled(102) {
		t.Error("the windows of the qemu were not enabled")
	}
	if ops.Enabled(103) || ops.setCallsOf(103) != 0 {
		t.Error("a window of another process was touched")
	}
	if ops.Enabled(104) || ops.setCallsOf(104) != 0 {
		t.Error("a window of another class was touched")
	}
	if _, ok := m.readOverlayMark(i); ok {
		t.Error("the mark stays")
	}
	// the qemu is gone too: the mark goes, nothing is touched
	calls := ops.calls
	putMark(t, m, i, markOf("r", dead, deadProcess(t), winsOf(deadProcess(t), 101)))
	if m.RecoverOverlay(i) || ops.calls != calls {
		t.Error("windows of a qemu that is gone were touched")
	}
	if _, ok := m.readOverlayMark(i); ok {
		t.Error("the mark of a gone qemu stays")
	}
	// a torn mark is none
	if err := os.WriteFile(m.overlayMarkPath(i), []byte(`{"overlay_pid":12`), 0o644); err != nil {
		t.Fatal(err)
	}
	if m.RecoverOverlay(i) {
		t.Error("recovered from a torn mark")
	}
}

// A window that still exists and does not take the enable stays in the mark for the next try; a window that is gone
// counts as done.
func TestRecoverOverlayKeepsWhatCouldNotBeEnabled(t *testing.T) {
	m := markerTestManager(t)
	const i = 3
	qemu, _ := startSleeper(t)
	dead := deadProcess(t)
	ops := newFakeOverlayWindows(qemu.PID, 501, 502)
	ops.fail[501] = true
	withOverlayOS(t, ops)
	putMark(t, m, i, markOf("r", dead, qemu, winsOf(qemu, 501, 502, 503))) // 503 does not exist: gone
	if n, done := m.recoverOverlayMark(i, "", ops); n != 1 || done {
		t.Fatalf("recovered %d, done %v: want 1 and not done", n, done)
	}
	k, ok := m.readOverlayMark(i)
	if !ok || len(k.Windows) != 1 || k.Windows[0].H != 501 {
		t.Fatalf("the mark after the first try: %+v %v", k, ok)
	}
	ops.mu.Lock()
	ops.fail[501] = false
	ops.mu.Unlock()
	if n, done := m.recoverOverlayMark(i, "", ops); n != 1 || !done || !ops.Enabled(501) {
		t.Fatalf("second try: %d %v enabled %v", n, done, ops.Enabled(501))
	}
	if _, ok := m.readOverlayMark(i); ok {
		t.Error("the mark stays after everything was given back")
	}
}

// A recovery only touches the mark of the round it is for, and a mark is changed under its lock: a recovery that cannot
// have the lock leaves everything as it is.
func TestRecoverOverlayIsPerRoundAndUnderTheLock(t *testing.T) {
	m := markerTestManager(t)
	const i = 3
	qemu, _ := startSleeper(t)
	dead := deadProcess(t)
	ops := newFakeOverlayWindows(qemu.PID, 601)
	putMark(t, m, i, markOf("round-A", dead, qemu, winsOf(qemu, 601)))
	if n, done := m.recoverOverlayMark(i, "round-B", ops); n != 0 || !done || ops.Enabled(601) {
		t.Fatalf("a recovery for another round touched the mark: %d %v enabled %v", n, done, ops.Enabled(601))
	}
	if _, ok := m.readOverlayMark(i); !ok {
		t.Fatal("the mark of round A was deleted by a recovery of round B")
	}
	withVar(t, &emuoverlay.MarkLockWait, 100*time.Millisecond)
	l, ok := m.overlayMarkLock(i)
	if !ok {
		t.Fatal("cannot take the mark lock")
	}
	begin := time.Now()
	if n, done := m.recoverOverlayMark(i, "", ops); n != 0 || done || ops.Enabled(601) {
		t.Fatalf("recovered without the lock: %d %v", n, done)
	}
	if d := time.Since(begin); d < 90*time.Millisecond || d > time.Second {
		t.Errorf("waited %v for the lock", d)
	}
	l.Unlock()
	if n, done := m.recoverOverlayMark(i, "round-A", ops); n != 1 || !done || !ops.Enabled(601) {
		t.Fatalf("recovery of round A: %d %v", n, done)
	}
}

// A lifecycle command never waits for a window that does not answer: RecoverOverlay gives up after its budget, the
// mark stays, and the work goes on in the background and finishes when the window answers.
func TestRecoverOverlayDoesNotWaitForAHungWindow(t *testing.T) {
	m := markerTestManager(t)
	const i = 3
	qemu, _ := startSleeper(t)
	dead := deadProcess(t)
	ops := newFakeOverlayWindows(qemu.PID, 701, 702)
	hang := make(chan struct{})
	ops.hang[701] = hang
	withOverlayOS(t, ops)
	withVar(t, &emuoverlay.RecoverBudget, 200*time.Millisecond)
	putMark(t, m, i, markOf("r", dead, qemu, winsOf(qemu, 701, 702)))
	begin := time.Now()
	if m.RecoverOverlay(i) {
		t.Error("reported a recovery that was not done in time")
	}
	if d := time.Since(begin); d > time.Second {
		t.Fatalf("RecoverOverlay waited %v for a window that does not answer", d)
	} else {
		t.Logf("RecoverOverlay returned after %v with a window that does not answer", d.Round(10*time.Millisecond))
	}
	eventually(t, "the window that answers is enabled", 2*time.Second, func() bool { return ops.Enabled(702) })
	close(hang) // the window answers at last
	eventually(t, "the mark is gone after the window answered", 5*time.Second, func() bool {
		_, ok := m.readOverlayMark(i)
		return !ok
	})
	if !ops.Enabled(701) {
		t.Error("the window that answered late was not enabled")
	}
}

// ---- the keeper of the windows ---------------------------------------------------------------------------------------

type keeperFixture struct {
	t    *testing.T
	m    *Manager
	i    int
	q    win.Process
	ops  *fakeOverlayWindows
	k    *windowKeeper
	logs *logx.Collector
}

func newKeeperFixture(t *testing.T, self *win.Process, handles ...uintptr) *keeperFixture {
	t.Helper()
	m, i := opsTestInstance(t)
	q, _ := startSleeper(t)
	logs := &logx.Collector{}
	ops := newFakeOverlayWindows(q.PID, handles...)
	for _, h := range handles {
		ops.enabled[h] = true
	}
	me, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("cannot read self")
	}
	if self != nil {
		me = *self
	}
	k := newWindowKeeper(m, i, ops, logx.New(logs.Sink()), "round-1", me, nil)
	k.Engine(q)
	t.Cleanup(func() { k.Close("test end", time.Second) })
	return &keeperFixture{t: t, m: m, i: i, q: q, ops: ops, k: k, logs: logs}
}

func handlesOf(hs ...uint64) []uintptr {
	var out []uintptr
	for _, h := range hs {
		out = append(out, uintptr(h))
	}
	return out
}

// The windows are named in the mark before they are disabled, with who they are; they are given back and the mark is
// deleted at the end.
func TestKeeperNamesTheWindowsBeforeDisablingThem(t *testing.T) {
	f := newKeeperFixture(t, nil, 301, 302)
	var mu sync.Mutex
	named := map[uintptr]bool{}
	f.ops.onSet = func(h uintptr, on bool) {
		if !on {
			mu.Lock()
			named[h] = markHas(f.m, f.i, h)
			mu.Unlock()
		}
	}
	f.k.Track(f.q, handlesOf(301, 302))
	f.k.Decide()
	eventually(t, "both windows disabled", 3*time.Second, func() bool { return !f.ops.Enabled(301) && !f.ops.Enabled(302) })
	mu.Lock()
	defer mu.Unlock()
	if !named[301] || !named[302] {
		t.Errorf("a window was disabled before the mark named it: %v", named)
	}
	k, ok := f.m.readOverlayMark(f.i)
	if !ok || k.Round != "round-1" || k.QemuPID != f.q.PID || len(k.Windows) != 2 {
		t.Fatalf("mark %+v %v", k, ok)
	}
	for _, w := range k.Windows {
		if w.QemuPID != f.q.PID || w.QemuCreated != f.q.Created || w.Class != fakeClass {
			t.Errorf("window entry %+v does not say who it is", w)
		}
	}
	f.k.Close("test", 2*time.Second)
	if !f.ops.Enabled(301) || !f.ops.Enabled(302) {
		t.Error("the windows were not given back")
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("the mark stays")
	}
}

// When the mark cannot be written nothing is disabled (the cover still keeps the mouse out): one warning, no calls to
// the windows; when it can be written again the windows are disabled.
func TestKeeperDisablesNothingWhenTheMarkCannotBeWritten(t *testing.T) {
	f := newKeeperFixture(t, nil, 311, 312)
	var fail atomic.Bool
	fail.Store(true)
	saved := overlayMarkWrite
	t.Cleanup(func() { overlayMarkWrite = saved })
	overlayMarkWrite = func(m *Manager, i int, k overlayMark) error {
		if fail.Load() {
			return errors.New("disk full")
		}
		return saved(m, i, k)
	}
	f.k.Track(f.q, handlesOf(311, 312))
	f.k.Decide()
	time.Sleep(1300 * time.Millisecond) // a few turns of the worker
	if f.ops.calls != 0 || !f.ops.Enabled(311) || !f.ops.Enabled(312) {
		t.Fatalf("windows were disabled without a mark: calls %d", f.ops.calls)
	}
	warned := 0
	for _, msg := range f.logs.Messages() {
		if strings.Contains(msg, "记不下遮罩禁用的窗口") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("%d warnings, want 1: %q", warned, f.logs.Messages())
	}
	fail.Store(false)
	eventually(t, "the windows disabled once the mark can be written", 3*time.Second, func() bool {
		return !f.ops.Enabled(311) && !f.ops.Enabled(312)
	})
}

// Nothing is disabled before the first look at the instance (the instance may be ready already), and nothing after an
// end was asked for, not even by a step that is under way.
func TestKeeperWaitsForTheFirstLookAndHonoursStop(t *testing.T) {
	f := newKeeperFixture(t, nil, 321, 322)
	f.k.Track(f.q, handlesOf(321, 322))
	time.Sleep(700 * time.Millisecond)
	if f.ops.calls != 0 {
		t.Fatal("a window was disabled before the first look")
	}
	// the end is asked for while the first disable does not answer: the second window is never disabled
	hang := make(chan struct{})
	f.ops.hang[321] = hang
	f.k.Decide()
	eventually(t, "the call into the first window", 3*time.Second, func() bool { return f.ops.setCallsOf(321) == 1 })
	f.k.Stop()
	close(hang)
	time.Sleep(700 * time.Millisecond)
	if f.ops.setCallsOf(322) != 0 || !f.ops.Enabled(322) {
		t.Error("a window was disabled after the end was asked for")
	}
	f.k.Close("test", 2*time.Second)
	if !f.ops.Enabled(321) || !f.ops.Enabled(322) {
		t.Error("the windows are not back")
	}
}

// A handle that is another process's window now (the window was destroyed and the number reused) is dropped: not
// disabled again, not enabled at the end.
func TestKeeperDropsAHandleThatIsAnotherWindowNow(t *testing.T) {
	f := newKeeperFixture(t, nil, 331, 332)
	other, _ := startSleeper(t)
	f.k.Track(f.q, handlesOf(331, 332))
	f.k.Decide()
	eventually(t, "both disabled", 3*time.Second, func() bool { return !f.ops.Enabled(331) && !f.ops.Enabled(332) })
	f.ops.reown(331, other.PID) // somebody else's window has that handle now, and it takes input
	f.ops.setEnabled(331, true)
	f.ops.setEnabled(332, true) // Qt enabled ours again: disabled again at once
	eventually(t, "the window that is ours is disabled again", 3*time.Second, func() bool { return !f.ops.Enabled(332) })
	calls := f.ops.setCallsOf(331)
	time.Sleep(600 * time.Millisecond)
	if f.ops.setCallsOf(331) != calls || !f.ops.Enabled(331) {
		t.Error("the other process's window was touched again")
	}
	f.k.Close("test", 2*time.Second)
	if f.ops.setCallsOf(331) != calls {
		t.Error("the other process's window was enabled at the end")
	}
	if !f.ops.Enabled(332) {
		t.Error("our window is not back")
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("the mark stays")
	}
}

// The calls into windows that do not answer are the keeper's, not the caller's: Release returns at once, Close is back
// within its limit, the mark keeps the window that did not answer, and the boot watch's recovery gives it back once it
// answers.
func TestKeeperDoesNotWaitForAWindowThatDoesNotAnswer(t *testing.T) {
	withVar(t, &emuoverlay.EnableDeadline, 300*time.Millisecond)
	dead := deadProcess(t) // as the overlay that owns the mark once it is gone
	f := newKeeperFixture(t, &dead, 341, 342)
	f.k.Track(f.q, handlesOf(341, 342))
	f.k.Decide()
	eventually(t, "both disabled", 20*time.Second, func() bool { return !f.ops.Enabled(341) && !f.ops.Enabled(342) })
	hang := make(chan struct{})
	f.ops.hang[342] = hang
	begin := time.Now()
	f.k.Release()
	// one that waited for the window would take overlayEnableDeadline (300 ms here) or not return at all; a busy CI
	// machine may hold up a goroutine for some tens of milliseconds (ModAVD/ModAVD#403)
	if d := time.Since(begin); d > 250*time.Millisecond {
		t.Errorf("Release took %v", d)
	}
	eventually(t, "the window that answers is enabled", 20*time.Second, func() bool { return f.ops.Enabled(341) })
	begin = time.Now()
	f.k.Close("test", 900*time.Millisecond)
	if d := time.Since(begin); d > 2*time.Second {
		t.Errorf("Close took %v with a window that does not answer", d)
	}
	if !markHas(f.m, f.i, 342) || markHas(f.m, f.i, 341) {
		k, ok := f.m.readOverlayMark(f.i)
		t.Fatalf("the mark after the close: %+v %v (want only window 342)", k, ok)
	}
	close(hang)
	// The keeper's own call into 342, stuck until now, may enable the window by itself right after this; a recovery that
	// ran while that call was still under way skips the window (one call per window) and keeps the mark for the next try,
	// as the boot watch would a second later. So the later layer is done when the mark is gone, not as soon as the window
	// is enabled (ModAVD/ModAVD#403: "the mark stays" after one such recovery).
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, done := f.m.recoverOverlayMark(f.i, "", f.ops)
		if done && f.ops.Enabled(342) {
			break
		}
		if time.Now().After(deadline) {
			k, ok := f.m.readOverlayMark(f.i)
			t.Fatalf("the later layer did not give it back: done %v, 342 enabled %v, mark %+v %v", done, f.ops.Enabled(342), k, ok)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("the mark stays")
	}
}

// A keeper only changes or deletes a mark that is its own: the mark of another round (or overlay) is left.
func TestKeeperOnlyDeletesItsOwnMark(t *testing.T) {
	f := newKeeperFixture(t, nil, 351)
	other, _ := startSleeper(t)
	putMark(t, f.m, f.i, markOf("round-2", other, f.q, winsOf(f.q, 351)))
	f.k.Close("test", time.Second)
	if k, ok := f.m.readOverlayMark(f.i); !ok || k.Round != "round-2" {
		t.Errorf("the mark of another round after Close: %+v %v", k, ok)
	}
}

// The boot watch looks for orphan marks and recovers them within about a second, with nobody asking for the status.
func TestBootWatchRecoversAnOrphanMark(t *testing.T) {
	m := markerTestManager(t)
	const i = 3
	qemu, _ := startSleeper(t)
	dead := deadProcess(t)
	ops := newFakeOverlayWindows(qemu.PID, 801, 802)
	withOverlayOS(t, ops)
	w := &bootWatch{m: m, i: i, q: qemu}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.watchOverlayMarks(ctx, 100*time.Millisecond); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	time.Sleep(250 * time.Millisecond)
	killed := time.Now()
	putMark(t, m, i, markOf("r", dead, qemu, winsOf(qemu, 801, 802)))
	eventually(t, "the watch gives the windows back", 3*time.Second, func() bool { return ops.Enabled(801) && ops.Enabled(802) })
	t.Logf("the watch gave the windows back %v after the mark was left (look every 100 ms in this test, every %v in the product)",
		time.Since(killed).Round(10*time.Millisecond), emuoverlay.WatchRecoverEvery)
	if emuoverlay.WatchRecoverEvery > time.Second {
		t.Errorf("the product looks every %v", emuoverlay.WatchRecoverEvery)
	}
	if _, ok := m.readOverlayMark(i); ok {
		t.Error("the mark stays")
	}
}

// The boot watch of a qemu only gives back the marks of that qemu (process and creation time): the mark of another qemu of
// the same instance (an earlier or a later boot) is not its business, whoever left it.
func TestBootWatchLeavesTheMarkOfAnotherQemu(t *testing.T) {
	m := markerTestManager(t)
	const i = 3
	qemu, _ := startSleeper(t)
	other, _ := startSleeper(t)
	sameNumber := win.Process{PID: qemu.PID, Created: qemu.Created + 1} // the same PID with another creation time: a reused PID
	dead := deadProcess(t)
	ops := newFakeOverlayWindows(other.PID, 811, 812)
	withOverlayOS(t, ops)
	w := &bootWatch{m: m, i: i, q: qemu}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.watchOverlayMarks(ctx, 50*time.Millisecond); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	for _, q := range []win.Process{other, sameNumber} {
		putMark(t, m, i, markOf("r", dead, q, winsOf(q, 811, 812)))
		time.Sleep(400 * time.Millisecond)
		if ops.calls != 0 || ops.Enabled(811) {
			t.Fatalf("the watch of another qemu gave back windows of %+v: %d calls", q, ops.calls)
		}
		if _, ok := m.readOverlayMark(i); !ok {
			t.Fatal("the mark of another qemu was deleted")
		}
	}
}

// ---- the start's side: the guard and the check at the end ----------------------------------------------------------------

// Layer 2: the start's guard waits on a handle to the overlay's process and gives the windows back the moment it ends,
// however it ended; only its own round's mark. It does nothing while the process lives, and ends with the start.
func TestGuardGivesTheWindowsBackWhenTheOverlayIsKilled(t *testing.T) {
	m, i := opsTestInstance(t)
	qemu, _ := startSleeper(t)
	overlayProc, kill := startSleeper(t)
	ops := newFakeOverlayWindows(qemu.PID, 201, 202)
	withOverlayOS(t, ops)
	saved := spawnBootOverlay
	t.Cleanup(func() { spawnBootOverlay = saved })
	spawnBootOverlay = func(*Manager, int, string) (host.Process, error) { return overlayProc, nil }
	putMark(t, m, i, markOf("R1", overlayProc, qemu, winsOf(qemu, 201, 202)))

	h := m.startBootOverlay(i, "R1")
	if h == nil {
		t.Fatal("no handle")
	}
	time.Sleep(700 * time.Millisecond)
	if ops.Enabled(201) {
		t.Fatal("the guard enabled windows under a live overlay")
	}
	killed := time.Now()
	kill()
	eventually(t, "the windows given back", 5*time.Second, func() bool { return ops.Enabled(201) && ops.Enabled(202) })
	if d := time.Since(killed); d > time.Second {
		t.Errorf("the windows came back %v after the overlay was killed", d)
	} else {
		t.Logf("windows back %v after the overlay process ended", d.Round(10*time.Millisecond))
	}
	if _, ok := m.readOverlayMark(i); ok {
		t.Error("the mark stays")
	}
	h.Release()
	h.Release()

	// another round's mark is not this start's to recover
	other, killOther := startSleeper(t)
	spawnBootOverlay = func(*Manager, int, string) (host.Process, error) { return other, nil }
	ops.setEnabled(201, false)
	putMark(t, m, i, markOf("R2", other, qemu, winsOf(qemu, 201)))
	h2 := m.startBootOverlay(i, "R1")
	killOther()
	time.Sleep(700 * time.Millisecond)
	if ops.Enabled(201) {
		t.Error("a guard of one round gave back the windows of another round")
	}
	h2.Release()

	// a start that ends before its overlay does leaves the overlay alone
	live, _ := startSleeper(t)
	spawnBootOverlay = func(*Manager, int, string) (host.Process, error) { return live, nil }
	putMark(t, m, i, markOf("R1", live, qemu, winsOf(qemu, 201)))
	m.startBootOverlay(i, "R1").Release()
	time.Sleep(700 * time.Millisecond)
	if ops.Enabled(201) {
		t.Error("a released guard touched the windows of a live overlay")
	}
}

// A start that is done waits (briefly) until its overlay has given the windows back, and ends an overlay that holds
// them for too long.
func TestOverlayHandleConfirm(t *testing.T) {
	m, i := opsTestInstance(t)
	qemu, _ := startSleeper(t)
	live, _ := startSleeper(t)
	ops := newFakeOverlayWindows(qemu.PID, 211)
	withOverlayOS(t, ops)
	saved := spawnBootOverlay
	t.Cleanup(func() { spawnBootOverlay = saved })
	spawnBootOverlay = func(*Manager, int, string) (host.Process, error) { return live, nil }

	// the overlay gives them back after a moment (its mark goes): confirm returns then
	putMark(t, m, i, markOf("R1", live, qemu, winsOf(qemu, 211)))
	h := m.startBootOverlay(i, "R1")
	defer h.Release()
	time.AfterFunc(150*time.Millisecond, func() { m.removeOverlayMark(i) })
	begin := time.Now()
	h.Confirm(3 * time.Second)
	if d := time.Since(begin); d < 100*time.Millisecond || d > time.Second {
		t.Errorf("confirm waited %v", d)
	}
	if h.Proc().Alive() == false {
		t.Error("an overlay that gave the windows back was ended")
	}

	// it holds them: ended after the limit, windows given back by the start
	putMark(t, m, i, markOf("R1", live, qemu, winsOf(qemu, 211)))
	ops.setEnabled(211, false)
	begin = time.Now()
	h.Confirm(300 * time.Millisecond)
	if d := time.Since(begin); d > 3*time.Second {
		t.Errorf("confirm waited %v", d)
	}
	if h.Proc().Alive() {
		t.Error("the overlay that did not give the windows back is still running")
	}
	if !ops.Enabled(211) {
		t.Error("the windows were not given back")
	}
	if _, ok := m.readOverlayMark(i); ok {
		t.Error("the mark stays")
	}
	// nil handle: nothing
	(*overlayHandle)(nil).Confirm(time.Second)
}

// An overlay that cannot start is a warning and a boot without the cover.
func TestStartBootOverlayFailureIsOnlyAWarning(t *testing.T) {
	logs := &logx.Collector{}
	m := markerTestManager(t)
	m.Log = logx.New(logs.Sink())
	withOverlayOS(t, newFakeOverlayWindows(1))
	saved := spawnBootOverlay
	t.Cleanup(func() { spawnBootOverlay = saved })
	spawnBootOverlay = func(*Manager, int, string) (host.Process, error) { return host.Process{}, errors.New("boom") }
	if h := m.startBootOverlay(3, "r"); h != nil {
		t.Error("a handle for an overlay that did not start")
	}
	var warned bool
	for _, msg := range logs.Messages() {
		warned = warned || strings.Contains(msg, "开机画面没起来")
	}
	if !warned {
		t.Errorf("no warning in %q", logs.Messages())
	}
	withOverlayOS(t, nil)
	if h := m.startBootOverlay(3, "r"); h != nil {
		t.Error("an overlay without window operations")
	}
}

// ---- Start starts it ----------------------------------------------------------------------------------------------

// Start starts the boot screen for a boot that has a window and is set up here (launched, owed, or a take-over that is
// about to do real work), once; never for a headless one, and never for a take-over that only checks. The round is
// published (in the setup marker, or the setup record) before the overlay starts.
func TestStartStartsTheOverlayOnlyForAWindowedBoot(t *testing.T) {
	setCap(t, time.Hour)
	withOverlayOS(t, newFakeOverlayWindows(1))
	for _, c := range []struct {
		name          string
		windowed      bool
		owed          bool
		uninitialized bool
		want          int32
	}{
		{"owed, windowed", true, true, false, 1},
		{"owed, headless", false, true, false, 0},
		{"plain take-over, windowed", true, false, false, 0},
		{"take-over with first-boot setup to do, windowed", true, false, true, 1},
		{"take-over with first-boot setup to do, headless", false, false, true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			sleeper, _ := startSleeper(t) // before the fake adb is in the environment: it would run as that
			s := newStartRun(t)
			var spawned atomic.Int32
			var published atomic.Bool
			saved := spawnBootOverlay
			t.Cleanup(func() { spawnBootOverlay = saved })
			spawnBootOverlay = func(m *Manager, i int, round string) (host.Process, error) {
				spawned.Add(1)
				mk, ok := m.readSetupMarker(i)
				rec, rok := m.readiness().Read(i)
				published.Store(round != "" && (ok && mk.Round == round || rok && rec.Round == round))
				return sleeper, nil
			}
			if c.windowed {
				q := s.q
				q.Name = "qemu-system-x86_64.exe" // the windowed build
				startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
				waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
			}
			switch {
			case c.owed:
				s.owedMarker()
			case c.uninitialized:
				if err := s.m.Root.EditInstanceMeta(s.i, func(meta *jsonord.Obj) error {
					meta.Set("initialized", jsonord.NewBool(false))
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			default:
				s.m.writeBootRecord(s.i, bootRecord{QemuPID: s.q.PID, QemuCreated: s.q.Created, BootID: testBootA})
			}
			if _, err := s.start(context.Background(), nil); err != nil {
				t.Fatal(err)
			}
			if n := spawned.Load(); n != c.want {
				t.Errorf("overlay started %d times, want %d", n, c.want)
			}
			if c.want > 0 && !published.Load() {
				t.Error("the round was not in the marker or the record when the overlay was started")
			}
		})
	}
}

// A start that sets up a boot again after a guest reboot starts its overlay with a round of its own: the "done" record of
// the boot before (same qemu) is gone before the overlay starts, and a setup record of another round is no record for it.
func TestOldDoneRecordNeverReleasesALaterRound(t *testing.T) {
	sleeper, _ := startSleeper(t) // before the fake adb is in the environment: it would run as that
	s := newStartRun(t)
	setCap(t, time.Hour)
	withOverlayOS(t, newFakeOverlayWindows(1))
	q := s.q
	q.Name = "qemu-system-x86_64.exe"
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	s.m.writeBootRecord(s.i, bootRecord{QemuPID: s.q.PID, QemuCreated: s.q.Created, BootID: testBootA})
	s.guestBoot(testBootB) // the guest restarted by itself
	putRecord(t, s.m, s.i, s.q, func(r *readyRecord) { r.Done, r.Percent, r.Step, r.Round = true, 100, "sdcard", "old-round" })
	var recordAtSpawn atomic.Bool
	var roundSeen atomic.Value
	saved := spawnBootOverlay
	t.Cleanup(func() { spawnBootOverlay = saved })
	spawnBootOverlay = func(m *Manager, i int, round string) (host.Process, error) {
		_, ok := m.readiness().Read(i)
		recordAtSpawn.Store(ok)
		roundSeen.Store(round)
		return sleeper, nil
	}
	if _, err := s.start(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if recordAtSpawn.Load() {
		t.Error("the done record of the boot before was still there when the overlay started")
	}
	if r, _ := roundSeen.Load().(string); r == "" || r == "old-round" {
		t.Errorf("round %q", r)
	}

	// the readers of a given round: the old record does not count, whatever it says
	m := s.m
	putRecord(t, m, s.i, s.q, func(r *readyRecord) { r.Done, r.Round = true, "old-round" })
	unlock := lockStart(t, m, s.i)
	defer unlock()
	// the start of the new round has published its marker (the round, and a fresh heartbeat) and has no record yet
	m.writeSetupMarker(s.i, setupMarker{QemuPID: s.q.PID, QemuCreated: s.q.Created, ValidUntil: time.Now().Add(time.Hour).Unix(),
		AliveMS: readyClockMS(), Round: "new-round"})
	if st := m.readiness().State(s.i, s.q, true, time.Now(), nil, "new-round"); st.Ready || st.Step != readyStepBoot {
		t.Errorf("a done record of another round released the round: %+v", st)
	}
	putRecord(t, m, s.i, s.q, func(r *readyRecord) { r.Done, r.Round = true, "new-round" })
	if st := m.readiness().State(s.i, s.q, true, time.Now(), nil, "new-round"); !st.Ready {
		t.Error("the round's own done record did not release it")
	}
	// status: the round of the start that holds the lock is the one its marker names
	m.writeSetupMarker(s.i, setupMarker{QemuPID: s.q.PID, QemuCreated: s.q.Created, ValidUntil: time.Now().Add(time.Hour).Unix(),
		AliveMS: readyClockMS(), Round: "newer-round"})
	if st := m.readiness().State(s.i, s.q, true, time.Now(), nil, ""); st.Ready || st.Step != readyStepBoot {
		t.Errorf("status read an old round's done record while a newer start holds the lock: %+v", st)
	}
}

// ---- the record that cannot be written ---------------------------------------------------------------------------------

// "Done" cannot be written (only that write fails): the readers do not go on reading the step before it; the instance
// reads online at once and the start returns.
func TestStartDoneRecordWriteFailureIsStillOnline(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.owedMarker()
	withVar(t, &readyWrite, func(path string, data []byte, tag string) error {
		if bytes.Contains(data, []byte(`"done":true`)) {
			return errors.New("disk full")
		}
		return writeFileReplace(path, data, tag)
	})
	seen := map[string]InstanceInfo{}
	res, err := s.start(context.Background(), func(step string, in InstanceInfo) { seen[step] = in })
	if err != nil {
		t.Fatal(err)
	}
	if in := seen["tune"]; in.Status != StatusStarting {
		t.Errorf("at tune: %s", in.Status)
	}
	if in := seen["done"]; in.Status != StatusOnline {
		t.Errorf("at done, the done record could not be written: %s step %q", in.Status, in.SetupStep)
	}
	if res.Instance.Status != StatusOnline {
		t.Errorf("result %s", res.Instance.Status)
	}
	if in := infoOf(t, s.m, s.i, &s.q); in.Status != StatusOnline || in.Busy != "" {
		t.Errorf("after: %s busy %q", in.Status, in.Busy)
	}
}

// Neither the record nor the marker can be written or removed at the end: the start returning (its lock released) is
// the release; it is never "starting" with nobody working on it.
func TestStartRecordAndMarkerBothFailingStillEndsOnline(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.owedMarker()
	var obstacle sync.Once
	withVar(t, &readyWrite, func(path string, data []byte, tag string) error {
		if bytes.Contains(data, []byte(`"done":true`)) {
			// the marker's place becomes a folder with a file in it: it can be neither rewritten nor removed
			obstacle.Do(func() {
				mp := s.m.setupMarkerPath(s.i)
				os.Remove(mp)
				os.MkdirAll(mp, 0o755)
				os.WriteFile(filepath.Join(mp, "x"), []byte("x"), 0o644)
			})
			return errors.New("disk full")
		}
		return writeFileReplace(path, data, tag)
	})
	if _, err := s.start(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if in := infoOf(t, s.m, s.i, &s.q); in.Status != StatusOnline || in.Busy != "" || in.SetupStep != "" {
		t.Errorf("after the start: %s busy %q step %q", in.Status, in.Busy, in.SetupStep)
	}
}

// ---- the overlay process itself, on windows of a stand-in emulator ------------------------------------------------

const testRound = "round-test"

// record writes the setup record of the round the overlay is of, naming the stand-in qemu.
func (f *overlayFixture) record(mut func(*readyRecord)) readyRecord {
	f.t.Helper()
	return putRecord(f.t, f.m, f.i, f.q, func(r *readyRecord) {
		r.Round = testRound
		if mut != nil {
			mut(r)
		}
	})
}

// guardian makes the boot watch of the stand-in qemu present: its info names the qemu and a live process, and the instance's
// watch lock is held.
func (f *overlayFixture) guardian() {
	f.t.Helper()
	me, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok {
		f.t.Fatal("cannot read self")
	}
	f.m.writeWatchInfo(f.i, watchInfo{QemuPID: f.q.PID, QemuCreated: f.q.Created, WatchPID: me.PID, WatchCreated: me.Created})
	l, free, err := host.TryLock(f.m.lockPath(f.i, "watch"))
	if err != nil || !free {
		f.t.Fatalf("watch lock: %v %v", free, err)
	}
	f.t.Cleanup(l.Unlock)
}

type overlayFixture struct {
	t     *testing.T
	m     *Manager
	i     int
	emu   *wintest.Emulator
	q     host.Process
	run   *overlayRun
	boot  atomic.Pointer[[2]bool] // booted, answered
	code  chan int
	ended atomic.Bool
}

func newOverlayFixture(t *testing.T) *overlayFixture {
	t.Helper()
	setCap(t, time.Minute)
	m, i := opsTestInstance(t)
	e := wintest.Start(t)
	q, ok := host.FindProcess(e.PID)
	if !ok {
		t.Fatal("stand-in emulator not found")
	}
	f := &overlayFixture{t: t, m: m, i: i, emu: e, q: q, code: make(chan int, 1)}
	f.boot.Store(&[2]bool{false, false})
	// the start of this round has published its marker, and the boot watch of the qemu is there (what the overlay looks for
	// before it disables anything)
	m.writeSetupMarker(i, setupMarker{QemuPID: q.PID, QemuCreated: q.Created, ValidUntil: time.Now().Add(time.Hour).Unix(),
		AliveMS: readyClockMS(), Round: testRound})
	f.guardian()
	f.run = f.newRun()
	return f
}

// newRun makes the overlay run of the fixture's instance as it is now (again, for a test that changed the instance
// after the fixture was made).
func (f *overlayFixture) newRun() *overlayRun {
	me, _ := host.FindProcess(uint32(os.Getpid()))
	run := newOverlayRun(f.m, f.i, logx.Nop(), me, testRound)
	run.BootID = func(context.Context) string { return "" }
	run.WorkAreas = func() []win.Rect { return nil } // the stand-in's windows are off every display on purpose
	run.Find = func() (host.Process, bool, error) { return f.q, true, nil }
	run.Probe = func(context.Context) (bool, bool) { b := f.boot.Load(); return b[0], b[1] }
	return run
}

func (f *overlayFixture) start() {
	go func() { f.code <- f.run.Run(); f.ended.Store(true) }()
}

func (f *overlayFixture) waitFor(what string, d time.Duration, ok func() bool) {
	f.t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out after %v: %s (%s)", d, what, f.windowState())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// windowState describes the stand-in emulator's windows for a failure message: where the main window is and what state
// it is in, what is on top in the middle of it, and which window has the foreground.
func (f *overlayFixture) windowState() string {
	g := win.GeometryOf(f.emu.Main)
	top := topAt((g.Client.Left+g.Client.Right)/2, (g.Client.Top+g.Client.Bottom)/2)
	return fmt.Sprintf("main %#x %+v enabled %v; on top in the middle %#x; foreground %#x; overlay ended %v",
		f.emu.Main, g, win.IsWindowEnabled(f.emu.Main), top, foregroundNow(), f.ended.Load())
}

// foregroundNow is the window that has the foreground.
func foregroundNow() uintptr {
	r, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("GetForegroundWindow").Call()
	return r
}

func (f *overlayFixture) windowsEnabled() (bool, bool) {
	return win.IsWindowEnabled(f.emu.Main), win.IsWindowEnabled(f.emu.Tool)
}

func (f *overlayFixture) covered() bool {
	g := win.GeometryOf(f.emu.Main)
	x, y := (g.Client.Left+g.Client.Right)/2, (g.Client.Top+g.Client.Bottom)/2
	top := topAt(x, y)
	return top != 0 && top != f.emu.Main && top != f.emu.Sub
}

var (
	procChildWindowFromPointEx = syscall.NewLazyDLL("user32.dll").NewProc("ChildWindowFromPointEx")
	procScreenToClient         = syscall.NewLazyDLL("user32.dll").NewProc("ScreenToClient")
)

// topAt is the window on top at screen point (x, y) as it shows: the top-level window there (WindowFromPoint), then down
// through its child windows that are visible, enabled and not transparent to the mouse. The cover of an emulator window is
// a child window of it, and WindowFromPoint does not look into the children of a disabled window (the overlay disables
// the emulator windows of a QEMU that does not block the guest input itself).
func topAt(x, y int32) uintptr {
	w := win.WindowFromPoint(x, y)
	for w != 0 {
		pt := [2]int32{x, y}
		procScreenToClient.Call(w, uintptr(unsafe.Pointer(&pt[0])))
		// CWP_SKIPINVISIBLE | CWP_SKIPDISABLED | CWP_SKIPTRANSPARENT; POINT is passed by value as one 64-bit argument
		c, _, _ := procChildWindowFromPointEx.Call(w, uintptr(uint64(uint32(pt[0]))|uint64(uint32(pt[1]))<<32), 0x1|0x2|0x4)
		if c == 0 || c == w {
			return w
		}
		w = c
	}
	return 0
}

func (f *overlayFixture) wait(what string, d time.Duration) int {
	f.t.Helper()
	select {
	case c := <-f.code:
		return c
	case <-time.After(d):
		f.t.Fatalf("the overlay did not end within %v: %s (%s)", d, what, f.windowState())
		return -1
	}
}

// The whole run: the cover goes up over the picture area and the toolbar and the windows take no input (mark on disk);
// it stays while Android boots and the setup runs; the moment the setup is done the windows are back, the mark is gone
// and the overlay ends. All read with queries.
func TestOverlayRunCoversUntilTheInstanceIsOnline(t *testing.T) {
	f := newOverlayFixture(t)
	unlock := lockStart(t, f.m, f.i)
	defer unlock()
	f.start()
	f.waitFor("the windows disabled", 10*time.Second, func() bool { a, b := f.windowsEnabled(); return !a && !b })
	if !f.covered() {
		t.Error("the middle of the picture area is not covered")
	}
	// the cover is over the picture area (the client area), not the title bar around it
	g := win.GeometryOf(f.emu.Main)
	cx, cy := (g.Client.Left+g.Client.Right)/2, (g.Client.Top+g.Client.Bottom)/2
	if cover := topAt(cx, cy); win.GeometryOf(cover).Frame != g.Client {
		t.Errorf("cover at %+v, want the client area %+v", win.GeometryOf(cover).Frame, g.Client)
	}
	if top := topAt(cx, g.Frame.Top+4); top != f.emu.Main {
		t.Errorf("the title bar is covered (top window %#x)", top)
	}
	k, ok := f.m.readOverlayMark(f.i)
	if !ok || len(k.Windows) != 2 || k.QemuPID != f.q.PID || k.OverlayPID != uint32(os.Getpid()) || k.Round != testRound {
		t.Errorf("mark %+v %v", k, ok)
	}
	for _, w := range k.Windows {
		if pid, class := win.WindowIdentity(uintptr(w.H)); pid != f.q.PID || class != w.Class || w.QemuPID != f.q.PID || w.QemuCreated != f.q.Created {
			t.Errorf("mark entry %+v does not say who the window is (%d %q)", w, pid, class)
		}
	}
	tg := win.GeometryOf(f.emu.Tool)
	if top := topAt((tg.Frame.Left+tg.Frame.Right)/2, (tg.Frame.Top+tg.Frame.Bottom)/2); top == f.emu.Tool || top == 0 {
		t.Error("the toolbar is not covered")
	}

	// Android booted, the setup is running: still covered
	f.boot.Store(&[2]bool{true, true})
	f.record(nil)
	time.Sleep(900 * time.Millisecond)
	if a, b := f.windowsEnabled(); a || b || !f.covered() || f.ended.Load() {
		t.Fatalf("while the setup runs: enabled %v %v covered %v ended %v", a, b, f.covered(), f.ended.Load())
	}

	// a window that enables itself again (Qt does, on a restore) is disabled again while the cover is up
	win.SetWindowEnabled(f.emu.Main, true)
	f.waitFor("the window disabled again", 2*time.Second, func() bool { return !win.IsWindowEnabled(f.emu.Main) })

	// done: the windows are back at once and the overlay ends
	done := time.Now()
	f.record(func(r *readyRecord) { r.Done = true })
	if c := f.wait("setup done", 5*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if a, b := f.windowsEnabled(); !a || !b {
		t.Errorf("the windows were not given back: %v %v", a, b)
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("the mark stays")
	}
	if f.covered() {
		t.Error("still covered")
	}
	t.Logf("windows back and cover gone %v after the setup was recorded as done", time.Since(done).Round(10*time.Millisecond))
}

func TestOverlayRunHoldsItsPlaceBetweenBridgeBoots(t *testing.T) {
	f := newOverlayFixture(t)
	var onDesktop atomic.Bool
	onDesktop.Store(true)
	// Stand-in windows are off-screen and the test does not change the real desktop or foreground.
	f.run.DesktopForeground = func(syscall.GUID) uintptr {
		if onDesktop.Load() {
			return f.emu.Main
		}
		return 0
	}
	f.run.StillForeground = func(hwnd uintptr) bool { return hwnd == f.emu.Main && onDesktop.Load() }
	lock, free, err := host.TryLock(f.m.lockPath(f.i, bridgeTaskLock))
	if err != nil || !free {
		t.Fatalf("startup task lock: %v %v", free, err)
	}
	defer lock.Unlock()
	var current atomic.Pointer[host.Process]
	first := f.q
	current.Store(&first)
	// the instance's qemu as the process scan sees it (the task's restart checks that the old boot still runs)
	withVar(t, &qemuScan, func([]int) map[int]win.Process {
		if q := current.Load(); q != nil {
			return map[int]win.Process{f.i: *q}
		}
		return nil
	})
	f.run.Find = func() (host.Process, bool, error) {
		if q := current.Load(); q != nil {
			return *q, true, nil
		}
		return host.Process{}, false, nil
	}
	job := f.m.newBridgeBoot(f.i, bridgeBootState{Round: testRound, Step: "bridge", Done: 600}, nil)
	job.Publish()
	f.start()
	f.waitFor("first window covered", 5*time.Second, f.covered)
	frame := win.GeometryOf(f.emu.Main).Frame
	if err := job.restart(); err != nil {
		t.Fatal(err)
	}
	// a failure below must not leave the restart lock held (the temporary root could not be removed)
	defer job.finish(nil, nil)
	f.emu.Hide()
	current.Store(nil)
	detached := func() bool {
		h := topAt((frame.Left+frame.Right)/2, (frame.Top+frame.Bottom)/2)
		return h != 0 && h != f.emu.Main && win.GeometryOf(h).Frame == frame
	}
	f.waitFor("stand-alone cover at the original frame", 5*time.Second, detached)
	onDesktop.Store(false)
	f.waitFor("stand-alone cover hidden after leaving its desktop", 2*time.Second, func() bool { return !detached() })
	onDesktop.Store(true)
	f.waitFor("stand-alone cover back on its desktop", 2*time.Second, detached)
	if f.ended.Load() {
		t.Fatal("overlay exited during the restart")
	}
	second := wintest.Start(t)
	second.Move(int(frame.Left)+60, int(frame.Top)+60, frame.Width(), frame.Height())
	q, ok := host.FindProcess(second.PID)
	if !ok {
		t.Fatal("replacement process not found")
	}
	me := f.run.Watch
	f.m.writeWatchInfo(f.i, watchInfo{QemuPID: q.PID, QemuCreated: q.Created, WatchPID: me.PID, WatchCreated: me.Created})
	current.Store(&q)
	f.waitFor("replacement window positioned and disabled", 5*time.Second, func() bool {
		return win.GeometryOf(second.Main).Frame == frame && !win.IsWindowEnabled(second.Main)
	})
	f.q = q
	f.boot.Store(&[2]bool{true, true})
	f.record(func(r *readyRecord) { r.Done = true })
	job.finish(nil, nil)
	if code := f.wait("final setup done", 5*time.Second); code != 0 || !win.IsWindowEnabled(second.Main) {
		t.Fatalf("replacement window was not restored: exit %d", code)
	}
}

// What the overlay does not own it does not touch: Qt's hidden helper window stays hidden, enabled and where it was, and a
// window that was disabled before the overlay came is left disabled when the windows are given back (only what the
// overlay disabled is given back, to the state it had).
func TestOverlayRunTouchesOnlyWhatItDisabled(t *testing.T) {
	f := newOverlayFixture(t)
	unlock := lockStart(t, f.m, f.i)
	defer unlock()
	helperBefore := win.GeometryOf(f.emu.Helper)
	if helperBefore.Visible || !win.IsWindowEnabled(f.emu.Helper) {
		t.Fatalf("the stand-in helper window: %+v", helperBefore)
	}
	win.SetWindowEnabled(f.emu.Tool, false) // disabled before the overlay comes
	f.start()
	f.waitFor("the main window disabled", 10*time.Second, func() bool { return !win.IsWindowEnabled(f.emu.Main) })
	k, ok := f.m.readOverlayMark(f.i)
	if !ok || len(k.Windows) != 1 || k.Windows[0].H != uint64(f.emu.Main) {
		t.Errorf("mark %+v: want the main window only", k)
	}
	f.boot.Store(&[2]bool{true, true})
	f.record(func(r *readyRecord) { r.Done = true })
	if c := f.wait("done", 5*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if !win.IsWindowEnabled(f.emu.Main) {
		t.Error("the main window was not given back")
	}
	if win.IsWindowEnabled(f.emu.Tool) {
		t.Error("a window that was disabled before was enabled")
	}
	if g := win.GeometryOf(f.emu.Helper); g != helperBefore || !win.IsWindowEnabled(f.emu.Helper) {
		t.Errorf("the helper window changed: %+v", g)
	}
}

// The start is cancelled or killed (nobody holds the start lock any more): the windows are back within 1.5 s plus a
// look, whatever the instance is doing.
func TestOverlayRunEndsWhenTheStartIsGone(t *testing.T) {
	f := newOverlayFixture(t)
	unlock := lockStart(t, f.m, f.i)
	f.start()
	f.waitFor("the windows disabled", 10*time.Second, func() bool { a, b := f.windowsEnabled(); return !a && !b })
	gone := time.Now()
	unlock()
	if c := f.wait("start gone", 8*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if a, b := f.windowsEnabled(); !a || !b {
		t.Errorf("windows not back: %v %v", a, b)
	}
	if d := time.Since(gone); d > 3*time.Second {
		t.Errorf("back after %v", d)
	} else {
		t.Logf("windows back %v after the start lock was released", d.Round(10*time.Millisecond))
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("the mark stays")
	}
}

// The process that started it is gone.
func TestOverlayRunEndsWhenItsStarterIsGone(t *testing.T) {
	f := newOverlayFixture(t)
	unlock := lockStart(t, f.m, f.i)
	defer unlock()
	starter, kill := startSleeper(t)
	f.run.Watch = starter
	f.start()
	f.waitFor("the windows disabled", 10*time.Second, func() bool { a, b := f.windowsEnabled(); return !a && !b })
	gone := time.Now()
	kill()
	if c := f.wait("starter gone", 8*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if a, b := f.windowsEnabled(); !a || !b {
		t.Errorf("windows not back: %v %v", a, b)
	}
	t.Logf("windows back %v after the starting process was killed", time.Since(gone).Round(10*time.Millisecond))
}

// The cap: the windows come back as soon as the setup is past its deadline, the cover goes on for the note, then ends.
func TestOverlayRunCapPutsTheWindowsBackAndKeepsANote(t *testing.T) {
	f := newOverlayFixture(t)
	saved := emuoverlay.CapNote
	emuoverlay.CapNote = 800 * time.Millisecond
	t.Cleanup(func() { emuoverlay.CapNote = saved })
	unlock := lockStart(t, f.m, f.i)
	defer unlock()
	f.boot.Store(&[2]bool{true, true})
	f.record(nil)
	f.start()
	f.waitFor("the windows disabled", 10*time.Second, func() bool { a, b := f.windowsEnabled(); return !a && !b })
	gm := win.GeometryOf(f.emu.Main)
	cover := topAt((gm.Client.Left+gm.Client.Right)/2, (gm.Client.Top+gm.Client.Bottom)/2)
	coverVisible := func() bool { return cover != 0 && cover != f.emu.Main && win.GeometryOf(cover).Visible }
	at := time.Now()
	f.record(func(r *readyRecord) { r.DeadlineMS = readyClockMS() - 1; r.Step = "ime" })
	f.waitFor("the windows back at the cap", 5*time.Second, func() bool { a, b := f.windowsEnabled(); return a && b })
	if f.ended.Load() {
		t.Error("the cover went with the windows: no time to read the note")
	}
	// the picture stays up for the note, but it no longer takes the mouse: what is at the middle of the picture area is the
	// emulator window again (the cover is a layer that only shows)
	g := win.GeometryOf(f.emu.Main)
	cx, cy := (g.Client.Left+g.Client.Right)/2, (g.Client.Top+g.Client.Bottom)/2
	if top := topAt(cx, cy); top != f.emu.Main {
		t.Errorf("after the cap the mouse still lands on %#x, not on the emulator window %#x", top, f.emu.Main)
	}
	if !coverVisible() {
		t.Error("the note is not on the cover")
	}
	t.Logf("windows back %v after the cap", time.Since(at).Round(10*time.Millisecond))
	if c := f.wait("cap note", 5*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if f.covered() {
		t.Error("still covered after the note")
	}
}

// Layer 4 on real windows: windows an overlay disabled and left (it and its starter are gone) are enabled by the next
// look at the instance.
func TestRecoverOverlayOnRealWindows(t *testing.T) {
	f := newOverlayFixture(t)
	dead := deadProcess(t)
	for _, h := range []uintptr{f.emu.Main, f.emu.Tool} {
		if !win.SetWindowEnabled(h, false) {
			t.Fatal("cannot disable")
		}
	}
	var ws []overlayWin
	for _, h := range []uintptr{f.emu.Main, f.emu.Tool} {
		_, class := win.WindowIdentity(h)
		ws = append(ws, overlayWin{H: uint64(h), QemuPID: f.q.PID, QemuCreated: f.q.Created, Class: class})
	}
	putMark(t, f.m, f.i, markOf("r", dead, f.q, ws))
	// what status, list and info do for a running instance
	savedScan, savedBooted := qemuScan, statusBooted
	t.Cleanup(func() { qemuScan, statusBooted = savedScan, savedBooted })
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{f.i: f.q} }
	statusBooted = func(*Manager, context.Context, int) (bool, bool) { return true, true }
	start := time.Now()
	if _, err := f.m.Info(context.Background(), f.i); err != nil {
		t.Fatal(err)
	}
	if a, b := f.windowsEnabled(); !a || !b {
		t.Errorf("windows not recovered by a status look: %v %v", a, b)
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("the mark stays")
	}
	t.Logf("recovered by one Info call in %v", time.Since(start).Round(time.Millisecond))
}

// An end asked for before the loop has begun is not lost: nothing is disabled, no mark is written, the overlay ends.
func TestOverlayRunEndAskedForBeforeTheLoopBegins(t *testing.T) {
	f := newOverlayFixture(t)
	unlock := lockStart(t, f.m, f.i)
	defer unlock()
	f.run.QuitReq.Store(true)
	f.start()
	if c := f.wait("end", 5*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if a, b := f.windowsEnabled(); !a || !b {
		t.Errorf("windows disabled by an overlay that was told to end first: %v %v", a, b)
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("a mark was written")
	}
}

// What the poller decides never waits for adb: a getprop that does not return does not hold up the end of the overlay
// when the start is gone (the windows are back within the start-lock grace plus a look).
func TestOverlayRunDoesNotWaitForADBToEnd(t *testing.T) {
	f := newOverlayFixture(t)
	f.run.Probe = func(context.Context) (bool, bool) { time.Sleep(8 * time.Second); return false, false }
	unlock := lockStart(t, f.m, f.i)
	f.start()
	f.waitFor("the windows disabled", 10*time.Second, func() bool { a, b := f.windowsEnabled(); return !a && !b })
	gone := time.Now()
	unlock()
	if c := f.wait("start gone with a probe that hangs", 6*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if a, b := f.windowsEnabled(); !a || !b {
		t.Errorf("windows not back: %v %v", a, b)
	}
	t.Logf("windows back %v after the start lock was released, with a getprop that never returns", time.Since(gone).Round(10*time.Millisecond))
}

// Without the boot watch of the qemu the cover goes up and keeps the mouse out, but the windows are not disabled; they are
// once the watch is there.
func TestOverlayRunDisablesNothingBeforeTheBootWatchIsThere(t *testing.T) {
	f := newOverlayFixture(t)
	os.Remove(f.m.watchInfoPath(f.i))
	unlock := lockStart(t, f.m, f.i)
	defer unlock()
	f.start()
	f.waitFor("covered", 10*time.Second, func() bool { return f.covered() })
	time.Sleep(1300 * time.Millisecond)
	if a, b := f.windowsEnabled(); !a || !b {
		t.Fatalf("windows disabled with no boot watch: %v %v", a, b)
	}
	me, _ := host.FindProcess(uint32(os.Getpid()))
	f.m.writeWatchInfo(f.i, watchInfo{QemuPID: f.q.PID, QemuCreated: f.q.Created, WatchPID: me.PID, WatchCreated: me.Created})
	f.waitFor("disabled once the watch is there", 5*time.Second, func() bool { a, b := f.windowsEnabled(); return !a && !b })
	unlock()
	f.wait("end", 8*time.Second) // one overlay per process: the next test starts its own
}

// A round nobody tracks (no marker, no record of it) ends within the grace without having disabled anything.
func TestOverlayRunUntrackedRoundEndsWithoutDisabling(t *testing.T) {
	f := newOverlayFixture(t)
	f.m.removeSetupMarker(f.i)
	unlock := lockStart(t, f.m, f.i)
	defer unlock()
	f.start()
	if c := f.wait("untracked", 8*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if a, b := f.windowsEnabled(); !a || !b {
		t.Errorf("windows disabled by an overlay of a round nobody tracks: %v %v", a, b)
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("a mark was written")
	}
}

func TestBootOverlayArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"x"}, {"root", "3", "1", "2"}, {"root", "99", "1", "2", "r"}, {"root", "3", "0", "2", "r"},
		{"root", "x", "1", "2", "r"}, {"root", "3", "1", "2", ""}} {
		if code := RunBootOverlay(args, discard{}); code != 2 {
			t.Errorf("args %q: exit code %d, want 2", slices.Clone(args), code)
		}
	}
}

// ---- the second review: what must not be disabled, and what must be known first --------------------------------------------

// An overlay that cannot read its own process identity (or a qemu whose identity is not whole) disables nothing: the
// recovery could not tell its mark from another's.
func TestKeeperNeedsWholeIdentities(t *testing.T) {
	zero := win.Process{}
	f := newKeeperFixture(t, &zero, 361, 362)
	f.k.Track(f.q, handlesOf(361, 362))
	f.k.Decide()
	time.Sleep(900 * time.Millisecond)
	if f.ops.calls != 0 || !f.ops.Enabled(361) {
		t.Fatalf("windows were disabled by an overlay that does not know who it is: %d calls", f.ops.calls)
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("a mark was written")
	}
	warned := 0
	for _, msg := range f.logs.Messages() {
		if strings.Contains(msg, "读不到遮罩进程自己的创建时间") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("%d warnings, want 1", warned)
	}
	// a qemu with no creation time
	g := newKeeperFixture(t, nil, 363)
	half := win.Process{PID: g.q.PID}
	g.k.Engine(half)
	g.k.Track(half, handlesOf(363))
	g.k.Decide()
	time.Sleep(700 * time.Millisecond)
	if g.ops.calls != 0 {
		t.Error("a window was disabled for a qemu whose identity is not whole")
	}
	warned = 0
	for _, msg := range g.logs.Messages() {
		if strings.Contains(msg, "读不到模拟器进程的创建时间") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("%d warnings about the qemu's identity, want 1: %q", warned, g.logs.Messages())
	}
}

// The boot watch that was found is the one of that qemu: when the instance is started again (another qemu) and the overlay
// goes on, nothing of the new qemu is disabled before the boot watch of the new qemu is there, and the new qemu has the whole
// wait (the time already spent on the first one does not count), also after the first one was given up on.
func TestKeeperWaitsForTheBootWatchOfTheNewQemu(t *testing.T) {
	withVar(t, &emuoverlay.GuardianWait, 800*time.Millisecond)
	f := newKeeperFixture(t, nil, 421, 422)
	q2, _ := startSleeper(t)
	f.ops.reown(422, q2.PID)
	var up2 atomic.Bool
	f.k.Guardian = func(q host.Process) bool {
		if q.PID == f.q.PID {
			return true
		}
		return q.PID == q2.PID && up2.Load()
	}
	f.k.Track(f.q, handlesOf(421))
	f.k.Decide()
	eventually(t, "the first qemu's window is disabled", 3*time.Second, func() bool { return !f.ops.Enabled(421) })
	time.Sleep(1100 * time.Millisecond) // longer than the wait: it must not count against the new qemu
	f.k.Engine(q2)
	f.k.Track(q2, handlesOf(422))
	time.Sleep(450 * time.Millisecond)
	if f.ops.setCallsOf(422) != 0 || !f.ops.Enabled(422) {
		t.Fatal("a window of the new qemu was disabled before its boot watch was there")
	}
	up2.Store(true)
	eventually(t, "disabled once the new qemu's watch is there", 3*time.Second, func() bool { return !f.ops.Enabled(422) })

	// the first qemu's watch never came: given up on; the new qemu is another wait
	g := newKeeperFixture(t, nil, 423, 424)
	r2, _ := startSleeper(t)
	g.ops.reown(424, r2.PID)
	g.k.Guardian = func(q host.Process) bool { return q.PID == r2.PID }
	g.k.Track(g.q, handlesOf(423))
	g.k.Decide()
	time.Sleep(1500 * time.Millisecond)
	if g.ops.calls != 0 {
		t.Fatal("a window was disabled although the boot watch never came")
	}
	g.k.Engine(r2)
	g.k.Track(r2, handlesOf(424))
	eventually(t, "the new qemu is not given up on with the first", 3*time.Second, func() bool { return !g.ops.Enabled(424) })
}

// A mark that is there and is not a file that can be read (a directory, say) is not "no mark" either.
func TestKeeperDoesNotDisableWhenTheMarkIsNotAReadableFile(t *testing.T) {
	f := newKeeperFixture(t, nil, 431)
	if err := os.MkdirAll(f.m.overlayMarkPath(f.i), 0o755); err != nil {
		t.Fatal(err)
	}
	f.k.Track(f.q, handlesOf(431))
	f.k.Decide()
	time.Sleep(900 * time.Millisecond)
	if f.ops.calls != 0 || !f.ops.Enabled(431) {
		t.Fatal("a window was disabled although the mark that is there could not be read")
	}
}

// Release in the middle of a step (the instance became ready while the keeper was disabling the covered windows): the
// windows that are not disabled yet are never disabled.
func TestKeeperStopsDisablingWhenReleasedInTheMiddleOfAStep(t *testing.T) {
	f := newKeeperFixture(t, nil, 441, 442)
	var second atomic.Bool
	f.ops.onSet = func(h uintptr, on bool) {
		if h == 441 && !on {
			f.k.Release()
		}
		if h == 442 && !on {
			second.Store(true)
		}
	}
	f.k.Track(f.q, handlesOf(441, 442))
	f.k.Decide()
	eventually(t, "the first window is disabled", 3*time.Second, func() bool { return f.ops.setCallsOf(441) > 0 })
	time.Sleep(900 * time.Millisecond)
	if second.Load() {
		t.Error("the second window was disabled after Release")
	}
	eventually(t, "everything is given back", 3*time.Second, func() bool { return f.ops.Enabled(441) && f.ops.Enabled(442) })
}

// A mark that is there and cannot be read is not "no mark": nothing is disabled, and the file is left as it was.
func TestKeeperDoesNotDisableOverAnUnreadableMark(t *testing.T) {
	f := newKeeperFixture(t, nil, 371)
	if err := os.WriteFile(f.m.overlayMarkPath(f.i), []byte(`{"overlay_pid":12`), 0o644); err != nil {
		t.Fatal(err)
	}
	f.k.Track(f.q, handlesOf(371))
	f.k.Decide()
	time.Sleep(900 * time.Millisecond)
	if f.ops.calls != 0 || !f.ops.Enabled(371) {
		t.Fatal("a window was disabled although the mark that is there could not be read")
	}
	if b, _ := os.ReadFile(f.m.overlayMarkPath(f.i)); string(b) != `{"overlay_pid":12` {
		t.Errorf("the unreadable mark was overwritten: %q", b)
	}
}

// What an earlier overlay could not give back is not lost when a new overlay writes its own mark: the old entries are
// carried into it, given back at once, and kept in the mark until they answer.
func TestKeeperCarriesWhatTheOverlayBeforeLeft(t *testing.T) {
	dead := deadProcess(t)
	f := newKeeperFixture(t, &dead, 381, 382) // 381 is the new overlay's, 382 an old one's that did not answer
	f.ops.setEnabled(382, false)              // left disabled by the old overlay
	f.ops.fail[382] = true
	old, _ := startSleeper(t)
	putMark(t, f.m, f.i, markOf("round-old", old, f.q, winsOf(f.q, 382)))
	f.k.Track(f.q, handlesOf(381))
	f.k.Decide()
	eventually(t, "the new window disabled", 3*time.Second, func() bool { return !f.ops.Enabled(381) })
	k, ok := f.m.readOverlayMark(f.i)
	if !ok || k.Round != "round-1" || !markHas(f.m, f.i, 381) || !markHas(f.m, f.i, 382) {
		t.Fatalf("the mark after the new overlay wrote it: %+v %v (want both windows, the old one carried)", k, ok)
	}
	f.ops.mu.Lock()
	f.ops.fail[382] = false
	f.ops.mu.Unlock()
	eventually(t, "the carried window given back", 3*time.Second, func() bool { return f.ops.Enabled(382) })
	eventually(t, "the carried window leaves the mark", 3*time.Second, func() bool { return !markHas(f.m, f.i, 382) })
	if f.ops.Enabled(381) {
		t.Error("the new overlay's own window was given back with the old one's")
	}
	f.k.Close("test", 2*time.Second)
	if !f.ops.Enabled(381) {
		t.Error("the window is not back at the end")
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("the mark stays")
	}
}

// The window is checked on the goroutine that makes the call, right before it: a handle that became another window after
// the earlier looks is never touched.
func TestSetEnabledCheckedLooksRightBeforeTheCall(t *testing.T) {
	qemu, _ := startSleeper(t)
	other, _ := startSleeper(t)
	ops := newFakeOverlayWindows(qemu.PID, 391)
	ops.setEnabled(391, true)
	w := winsOf(qemu, 391)[0]
	ops.reown(391, other.PID)
	if ok, timedOut, skipped := setEnabledChecked(ops, w, false, time.Second); ok || timedOut || !skipped || ops.setCallsOf(391) != 0 {
		t.Fatalf("a window that is another's now: ok %v timedOut %v skipped %v calls %d", ok, timedOut, skipped, ops.setCallsOf(391))
	}
	ops.reown(391, qemu.PID)
	if ok, timedOut, skipped := setEnabledChecked(ops, w, false, time.Second); !ok || skipped || ops.Enabled(391) {
		t.Fatalf("its own window: ok %v timedOut %v skipped %v enabled %v calls %d", ok, timedOut, skipped, ops.Enabled(391), ops.setCallsOf(391))
	}
	// An answered call is over: the next one for the same window is never taken for a call still in flight.
	for n := range 500 {
		on := n%2 == 0
		if ok, timedOut, skipped := setEnabledChecked(ops, w, on, 10*time.Second); !ok || timedOut || skipped || ops.Enabled(391) != on {
			t.Fatalf("call %d right after an answer: ok %v timedOut %v skipped %v enabled %v", n, ok, timedOut, skipped, ops.Enabled(391))
		}
	}
}

// Nothing is disabled before the boot watch of this qemu is running; after overlayGuardianWait without it the keeper gives
// up for this run.
func TestKeeperWaitsForTheBootWatch(t *testing.T) {
	withVar(t, &emuoverlay.GuardianWait, 700*time.Millisecond)
	f := newKeeperFixture(t, nil, 401)
	var up atomic.Bool
	f.k.Guardian = func(host.Process) bool { return up.Load() }
	f.k.Track(f.q, handlesOf(401))
	f.k.Decide()
	time.Sleep(450 * time.Millisecond)
	if f.ops.calls != 0 {
		t.Fatal("a window was disabled before the boot watch was there")
	}
	up.Store(true)
	eventually(t, "disabled once the watch is there", 3*time.Second, func() bool { return !f.ops.Enabled(401) })

	// never there: given up, and not disabled later either
	g := newKeeperFixture(t, nil, 402)
	var up2 atomic.Bool
	g.k.Guardian = func(host.Process) bool { return up2.Load() }
	g.k.Track(g.q, handlesOf(402))
	g.k.Decide()
	time.Sleep(1700 * time.Millisecond)
	up2.Store(true)
	time.Sleep(900 * time.Millisecond)
	if g.ops.calls != 0 {
		t.Error("a window was disabled after the keeper gave up waiting for the boot watch")
	}
	warned := 0
	for _, msg := range g.logs.Messages() {
		if strings.Contains(msg, "开机守护") && strings.Contains(msg, "没就位") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("%d warnings, want 1: %q", warned, g.logs.Messages())
	}
}

// The boot watch of exactly this qemu: its info names the qemu, its process is alive and the watch lock is held.
func TestWatchRunningFor(t *testing.T) {
	m := markerTestManager(t)
	const i = 3
	qemu, _ := startSleeper(t)
	watchProc, killWatch := startSleeper(t)
	other := win.Process{PID: qemu.PID, Created: qemu.Created + 1}
	if m.watchRunningFor(i, qemu) {
		t.Fatal("running with no info")
	}
	m.writeWatchInfo(i, watchInfo{QemuPID: qemu.PID, QemuCreated: qemu.Created, WatchPID: watchProc.PID, WatchCreated: watchProc.Created})
	if m.watchRunningFor(i, qemu) {
		t.Error("running while the watch lock is not held")
	}
	l, free, err := host.TryLock(m.lockPath(i, "watch"))
	if err != nil || !free {
		t.Fatal(err)
	}
	defer l.Unlock()
	if !m.watchRunningFor(i, qemu) {
		t.Error("not running with info, a live process and the lock")
	}
	if m.watchRunningFor(i, other) {
		t.Error("the watch of another qemu (same pid, another creation time) counted")
	}
	killWatch()
	if m.watchRunningFor(i, qemu) {
		t.Error("a watch process that is gone counted")
	}
}

// The boot watch only looks at marks of its own qemu (process and creation time).
func TestBootWatchIgnoresTheMarkOfAnotherQemu(t *testing.T) {
	m := markerTestManager(t)
	const i = 3
	qemu, _ := startSleeper(t)
	other, _ := startSleeper(t)
	dead := deadProcess(t)
	ops := newFakeOverlayWindows(other.PID, 811)
	withOverlayOS(t, ops)
	putMark(t, m, i, markOf("r", dead, other, winsOf(other, 811)))
	w := &bootWatch{m: m, i: i, q: qemu}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.watchOverlayMarks(ctx, 50*time.Millisecond); close(done) }()
	time.Sleep(400 * time.Millisecond)
	cancel()
	<-done
	if ops.Enabled(811) {
		t.Error("the watch of one qemu gave back the windows of another's mark")
	}
}

// The same windows not answering is not rewritten into the mark and not warned about again at every look.
func TestRecoverOverlayDoesNotRewriteOrRepeatWhenNothingChanged(t *testing.T) {
	logs := &logx.Collector{}
	m := markerTestManager(t)
	m.Log = logx.New(logs.Sink())
	const i = 3
	qemu, _ := startSleeper(t)
	dead := deadProcess(t)
	ops := newFakeOverlayWindows(qemu.PID, 821)
	ops.fail[821] = true
	putMark(t, m, i, markOf("r", dead, qemu, winsOf(qemu, 821)))
	m.recoverOverlayMark(i, "", ops)
	st1, err := os.Stat(m.overlayMarkPath(i))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	for n := 0; n < 3; n++ {
		m.recoverOverlayMark(i, "", ops)
	}
	st2, _ := os.Stat(m.overlayMarkPath(i))
	if !st2.ModTime().Equal(st1.ModTime()) {
		t.Error("the mark was written again with nothing changed")
	}
	warned := 0
	for _, msg := range logs.Messages() {
		if strings.Contains(msg, "没应答") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("%d warnings for four looks at the same state, want 1", warned)
	}
}

// A start that cannot publish its round (the marker cannot be written) starts no boot screen.
func TestStartWithoutAPublishedRoundHasNoOverlay(t *testing.T) {
	setCap(t, time.Hour)
	withOverlayOS(t, newFakeOverlayWindows(1))
	sleeper, _ := startSleeper(t)
	s := newStartRun(t)
	q := s.q
	q.Name = "qemu-system-x86_64.exe"
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	s.owedMarker()
	var spawned atomic.Int32
	saved := spawnBootOverlay
	t.Cleanup(func() { spawnBootOverlay = saved })
	spawnBootOverlay = func(*Manager, int, string) (host.Process, error) { spawned.Add(1); return sleeper, nil }
	withVar(t, &setupMarkerWrite, func(string, []byte, string) error { return errors.New("disk full") })
	if _, err := s.start(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if spawned.Load() != 0 {
		t.Error("a boot screen was started for a round that could not be published")
	}
	warned := false
	for _, msg := range s.logs.Messages() {
		warned = warned || strings.Contains(msg, "这次不起开机遮罩")
	}
	if !warned {
		t.Errorf("no warning in %q", s.logs.Messages())
	}
}

// After the windows are given back (Release) nothing is disabled again, whatever is still told about covers.
func TestKeeperNeverDisablesAfterRelease(t *testing.T) {
	f := newKeeperFixture(t, nil, 411, 412)
	f.k.Release()
	f.k.Track(f.q, handlesOf(411, 412))
	f.k.Decide()
	time.Sleep(900 * time.Millisecond)
	if f.ops.calls != 0 || !f.ops.Enabled(411) || !f.ops.Enabled(412) {
		t.Fatalf("windows were disabled after Release: %d calls", f.ops.calls)
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("a mark was written after Release")
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// TestOverlayPreview writes pictures of the cover (the window read back with PrintWindow, text and all) when
// MODAVD_OVERLAY_PREVIEW names a folder: the states the screen has, at the shapes a window has. For looking at; the
// stand-in windows are far off the screen.
func TestOverlayPreview(t *testing.T) {
	dir := os.Getenv("MODAVD_OVERLAY_PREVIEW")
	if dir == "" {
		t.Skip("set MODAVD_OVERLAY_PREVIEW to a folder")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	type shot struct {
		name string
		out  overlayOut
	}
	shots := []shot{
		{"launch-indeterminate", overlayOut{Stage: "launch", Percent: -1}},
		{"tune-40", overlayOut{Stage: "tune", Percent: 0.40}},
		{"ime-80", overlayOut{Stage: "ime", Percent: 0.80}},
		{"cap-note", overlayOut{Stage: "ime", Percent: 1, Note: "ime"}},
	}
	for _, size := range [][2]int{{1280, 720}, {960, 720}, {720, 1280}} {
		for _, sh := range shots {
			f := newOverlayFixture(t)
			unlock := lockStart(t, f.m, f.i)
			f.emu.Move(wintest.X, wintest.Y, size[0]+16, size[1]+39)
			out := sh.out
			f.run.Fixed.Store(&out)
			f.start()
			f.waitFor("covered", 10*time.Second, func() bool { return f.covered() })
			time.Sleep(700 * time.Millisecond)
			cover := topAt(int32(wintest.X+size[0]/2), int32(wintest.Y+size[1]/2+30))
			img, ok := win.CapturePixels(cover, false)
			if !ok {
				t.Fatalf("cannot read the cover back")
			}
			name := filepath.Join(dir, fmt.Sprintf("%dx%d-%s.png", img.Bounds().Dx(), img.Bounds().Dy(), sh.name))
			var b bytes.Buffer
			if err := png.Encode(&b, img); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, b.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			f.run.Fixed.Store(&overlayOut{Exit: true, Reason: "test", Release: true})
			unlock()
			if c := f.wait("end", 8*time.Second); c != 0 {
				t.Errorf("exit code %d", c)
			}
		}
	}
}

// ==================== portplan_test.go ====================
// The fake adb and qemu of the port plan tests (ModAVD/ModAVD#75): this test binary copied as adb.exe or as
// qemu-system-x86_64-headless.exe. MODAVD_EMU_FAKE_ADB=server listens on MODAVD_EMU_FAKE_ADB_PORT, which is all
// EnsureServer looks for (a listening adb.exe); =client appends its arguments to MODAVD_EMU_FAKE_ADB_LOG and answers
// as a guest that has booted; =qemu just runs with a qemu's command line (-avd mas_<i> -ports <console>,<adb>),
// listening on MODAVD_EMU_FAKE_ADB_PORT when that is set, as qemu does on its adb port.
const (
	fakeAdbEnv           = "MODAVD_EMU_FAKE_ADB"
	fakeAdbLogEnv        = "MODAVD_EMU_FAKE_ADB_LOG"
	fakeAdbPortEnv       = "MODAVD_EMU_FAKE_ADB_PORT"
	fakeAdbForegroundEnv = "MODAVD_EMU_FAKE_ADB_FOREGROUND"
)

func TestMain(m *testing.M) {
	if wintest.IsChild() {
		os.Exit(wintest.ChildMain()) // the stand-in for the emulator's windows (overlay_test.go)
	}
	// no test starts a real boot screen process or real Vulkan probe child
	spawnBootOverlay = func(*Manager, int, string) (host.Process, error) {
		return host.Process{}, errors.New("no boot overlay in tests")
	}
	precheck.SetVulkanProbeArgvForTest(func() ([]string, error) {
		return nil, errors.New("no vulkan probe child in tests")
	})
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case LogcatCaptureArg:
			limit := logcatSegmentBytes
			if os.Getenv(fakeLogcatStreamEnv) != "" {
				limit = 128
			}
			os.Exit(runLogcatCapture(os.Args[2:], os.Stderr, limit))
		case DiagnosticArchiveArg:
			configureCrashTestCopyGate()
			os.Exit(RunDiagnosticArchive(os.Args[2:], os.Stderr))
		case crashTestLaunchArg:
			os.Exit(runCrashTestLauncher(os.Args[2:]))
		case win.SpawnHelperArg:
			os.Exit(win.SpawnHelperMain(os.Args[2:], os.Stdout))
		case fakeLogcatLaunchArg:
			r, err := root.New(os.Args[2])
			if err != nil {
				os.Exit(1)
			}
			i, _ := strconv.Atoi(os.Args[3])
			pid, _ := strconv.ParseUint(os.Args[4], 10, 32)
			created, _ := strconv.ParseUint(os.Args[5], 10, 64)
			qemuScan = func([]int) map[int]win.Process {
				return map[int]win.Process{i: {PID: uint32(pid), Created: created}}
			}
			win.OrphanHelper, _ = os.Executable()
			path := New(r, nil).ensureLogcat(context.Background(), i)
			fmt.Println(path)
			if path == "" {
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	switch os.Getenv(fakeAdbEnv) {
	case "server", "qemu":
		os.Exit(fakeAdbServerMain())
	case "client":
		os.Exit(fakeAdbClientMain(os.Args[1:]))
	case "failed-import-stat":
		fmt.Fprint(os.Stdout, os.Getenv("MODAVD_FAKE_IMPORT_STDOUT"))
		fmt.Fprint(os.Stderr, os.Getenv("MODAVD_FAKE_IMPORT_STDERR"))
		os.Exit(1)
	}
	// No test may reach the machine's default adb server (5037): boot watches registering there are faked.
	shareDefaultAdbServer = func(context.Context, int) (bool, error) { return false, nil }
	os.Exit(testutil.RunWithTempUserDirs(m))
}

// fakeAdbServerMain listens on MODAVD_EMU_FAKE_ADB_PORT (if set) and waits, at most 2 minutes, until it is ended.
func fakeAdbServerMain() int {
	time.AfterFunc(2*time.Minute, func() { os.Exit(0) }) // never outlives a test that could not end it
	port := os.Getenv(fakeAdbPortEnv)
	if port == "" {
		select {}
	}
	ln, err := listenFakeAdb(port)
	if err != nil {
		return 1
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			return 0
		}
		c.Close()
	}
}

// copyTestExe copies this test binary to path (the fake adb / qemu).
func copyTestExe(t *testing.T, path string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

// startFake starts a copy of this binary and ends it by PID after the test.
// A server with port zero binds an ephemeral port, discovered by startPrivateAdb.
func startFake(t *testing.T, exe, mode string, listen int, args ...string) win.Process {
	t.Helper()
	env := append(os.Environ(), fakeAdbEnv+"="+mode)
	if listen != 0 {
		if _, up, _ := win.ListenerPID(listen); up {
			t.Skipf("port %d is in use on this machine", listen)
		}
	}
	if listen != 0 || mode == "server" {
		env = append(env, fakeAdbPortEnv+"="+strconv.Itoa(listen))
	}
	p, err := win.StartDetached(exe, args, win.StartOptions{Env: env})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if proc, err := os.FindProcess(int(p.PID)); err == nil {
			proc.Kill()
			proc.Wait()
		}
	})
	if listen != 0 {
		for deadline := time.Now().Add(10 * time.Second); ; {
			if pid, up, _ := win.ListenerPID(listen); up && pid == p.PID {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the fake %s does not listen on %d", mode, listen)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	return p
}

func fakeAdbClientMain(args []string) int { return fakeAdbClient(args, os.Stdout) }

// fakeAdbInProcess is fakeAdbClient as adb.Client.Exec: the same answers without a process per command.
func fakeAdbInProcess(_ context.Context, args []string, stdout, _ io.Writer) int {
	return fakeAdbClient(args, stdout)
}

// fakeAdbClient is the fake adb client: it logs args and writes the guest's answer to out.
func fakeAdbClient(args []string, out io.Writer) int {
	if slices.Contains(args, "logcat") && os.Getenv(fakeLogcatStreamEnv) != "" {
		return fakeLogcatStream(args)
	}
	line, _ := json.Marshal(args)
	if f, err := os.OpenFile(os.Getenv(fakeAdbLogEnv), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644); err == nil {
		f.Write(append(line, '\n'))
		f.Close()
	}
	if handled, code := fakeProxyGuest(args, out); handled {
		return code
	}
	all := strings.Join(args, " ")
	switch {
	case strings.Contains(all, "wm user-rotation lock ") && os.Getenv("MODAVD_EMU_FAKE_ORIENTATION_FAIL") == "1":
		return 1
	case strings.Contains(all, sdcardProbeMarker) && os.Getenv(fakeAdbSdcardFailEnv) != "":
		return 1 // /sdcard never accepts a file
	case strings.Contains(all, "org.modavd.regional.Regional"):
		fmt.Fprint(out, os.Getenv(fakeAdbRegionalAppliedEnv))
		code, _ := strconv.Atoi(os.Getenv(fakeAdbRegionalExitEnv))
		return code
	case strings.Contains(all, "getprop persist.sys.locale"):
		fmt.Fprint(out, os.Getenv(fakeAdbRegionalPropertiesEnv))
		code, _ := strconv.Atoi(os.Getenv(fakeAdbRegionalExitEnv))
		return code
	case strings.HasSuffix(all, "pm list packages --user 0"):
		// A complete package list (Settings and enough packages): the next engine's debloat step waits for one and
		// counts a short list as a failure. None of the fillers is on the debloat manifest.
		fmt.Fprintln(out, "package:"+guesttune.SettingsPackage)
		for n := 1; n <= nextPreinstalledPolicy.MinLines; n++ {
			fmt.Fprintf(out, "package:com.modavd.filler%03d\n", n)
		}
	case strings.Contains(all, "get-state"):
		fmt.Fprintln(out, "device")
	case strings.Contains(all, "sys.boot_completed"):
		if os.Getenv(fakeAdbNoBootEnv) == "" {
			fmt.Fprintln(out, "1")
		}
	case strings.Contains(all, "topResumedActivity") && os.Getenv(fakeAdbForegroundEnv) != "":
		fmt.Fprintln(out, os.Getenv(fakeAdbForegroundEnv))
	case strings.Contains(all, "KEYCODE_HOME"): // guestHomeScript: what is in front
		fmt.Fprintln(out, cmp.Or(os.Getenv(fakeAdbHomeEnv), "home"))
	case strings.Contains(all, guestShutdownCommand):
		code, _ := strconv.Atoi(os.Getenv(fakeAdbSvcExitEnv))
		return code
	case strings.Contains(all, shutdownProbeEnd): // guestShutdownProbe
		if probe, ok := os.LookupEnv(fakeAdbProbeEnv); ok {
			fmt.Fprint(out, probe)
		} else {
			fmt.Fprintln(out, "req=\nctl=\n"+shutdownProbeEnd)
		}
		code, _ := strconv.Atoi(os.Getenv(fakeAdbProbeExitEnv))
		return code
	case strings.Contains(all, "logcat -d -b all"): // bootdiag.go
		fmt.Fprintln(out, "11-04 10:00:00.000 E zygote: fake")
	case strings.HasSuffix(all, "shell getprop"):
		fmt.Fprintln(out, "[sys.boot_completed]: []")
	}
	return 0
}

// The fake adb client's answers for the stop tests: what guestHomeScript prints ("app" / "home", default "home"), the
// exit code of the shutdown command (default 0), and what guestShutdownProbe prints (default: neither property set)
// and its exit code (default 0).
const (
	fakeAdbHomeEnv               = "MODAVD_EMU_FAKE_ADB_HOME"
	fakeAdbSvcExitEnv            = "MODAVD_EMU_FAKE_ADB_SVC_EXIT"
	fakeAdbProbeEnv              = "MODAVD_EMU_FAKE_ADB_PROBE"
	fakeAdbProbeExitEnv          = "MODAVD_EMU_FAKE_ADB_PROBE_EXIT"
	fakeAdbNoBootEnv             = "MODAVD_EMU_FAKE_ADB_NOBOOT"      // set: sys.boot_completed stays empty (a boot that never ends)
	fakeAdbSdcardFailEnv         = "MODAVD_EMU_FAKE_ADB_SDCARD_FAIL" // set: the /sdcard write probe fails
	sdcardProbeMarker            = ".modavd-sdcard-check"
	fakeAdbRegionalPropertiesEnv = "MODAVD_EMU_FAKE_REGIONAL_PROPERTIES"
	fakeAdbRegionalAppliedEnv    = "MODAVD_EMU_FAKE_REGIONAL_APPLIED"
	fakeAdbRegionalExitEnv       = "MODAVD_EMU_FAKE_REGIONAL_EXIT"
)

// Let the child bind :0 itself. A port reserved and closed in the parent could
// be taken by a concurrent test binary before the child starts.
func startPrivateAdb(t *testing.T, exe string) int {
	t.Helper()
	copyTestExe(t, exe)
	return fakeServerPort(t, startFake(t, exe, "server", 0))
}

// Only filter ephemeral ports. A fixed port belongs to an explicit test scenario.
func listenFakeAdb(port string) (net.Listener, error) {
	for {
		ln, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil || port != "0" || !fakeAdbPortBlocked(ln.Addr().(*net.TCPAddr).Port) {
			return ln, err
		}
		// Keep rejected ports bound only until the OS hands out a different one.
		defer ln.Close()
	}
}

// Windows' dynamic range is configurable. A root rejects the default servers
// and production instance ports, and ignores a server on its own instance ports.
// TestLegacyPortPlanNormalShutdown switches the test plan from 21000 to either legacy base.
func fakeAdbPortBlocked(port int) bool {
	if port == 5037 || port == root.DefaultAdbServerPort || port == root.DefaultScriptAdbServerPort {
		return true
	}
	for _, base := range []int{root.DefaultPortBase, 21000, 5500, 49100} {
		plan := root.PortPlan{Base: base}
		if port >= base && port <= plan.Last() && plan.InstancePorts()[port] {
			return true
		}
	}
	return false
}

func TestFakeAdbPortBlocked(t *testing.T) {
	for _, port := range []int{5037, 20049, 20050} {
		if !fakeAdbPortBlocked(port) {
			t.Errorf("accepted default server port %d", port)
		}
	}
	for _, base := range []int{20000, 21000, 5500, 49100} {
		for i := 0; i <= root.MaxIndex; i++ {
			if !root.ValidIndex(i) {
				continue
			}
			for offset := range 3 {
				if port := base + root.PortStep*i + offset; !fakeAdbPortBlocked(port) {
					t.Errorf("accepted instance port %d", port)
				}
			}
		}
	}
	// Keep gaps between instances and the unused index 5 on the test plan available.
	for _, port := range []int{5036, 5038, 20093, 21003, 21050, 21098, 21099, 5593, 49193} {
		if fakeAdbPortBlocked(port) {
			t.Errorf("rejected available port %d", port)
		}
	}
}

func fakeServerPort(t *testing.T, p win.Process) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		listeners, err := win.Listeners()
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range listeners {
			// The child may still hold a rejected candidate while binding the next one.
			if l.PID == p.PID && !fakeAdbPortBlocked(l.Port) {
				return l.Port
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("fake adb %d did not listen", p.PID)
	return 0
}

func startFakePrivateServer(t *testing.T, m *Manager) {
	t.Helper()
	port := startPrivateAdb(t, m.Root.AdbExe())
	if err := m.Root.UpdateMetadata(func(meta *jsonord.Obj) error {
		meta.Set("adbServerPort", jsonord.NewInt(int64(port)))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if m.Root.AdbServerPort() != port {
		t.Fatal("private adb test port was not applied")
	}
}

// portPlanRoot is a root with portBase 21000 whose SDK (sdkRoot) holds the fake adb.exe, its private server
// listening; adb clients started from here on log their arguments to the returned file.
func portPlanRoot(t *testing.T) (*root.Root, string) {
	t.Helper()
	dir := opsTestTempDir(t)
	adbExe := filepath.Join(dir, "dev-sdk", "platform-tools", "adb.exe")
	server := startPrivateAdb(t, adbExe)
	// The script port is metadata only. No process rebinds it.
	ln, err := listenFakeAdb("0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	script := ln.Addr().(*net.TCPAddr).Port
	sdk, _ := json.Marshal(filepath.Dir(filepath.Dir(adbExe)))
	meta := fmt.Sprintf(`{"portBase": 21000, "adbServerPort": %d, "scriptAdbServerPort": %d, "sdkRoot": %s}`,
		server, script, sdk)
	if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.AdbExe() != adbExe || r.AdbServerPort() != server || r.Ports().Base != 21000 || r.CheckPorts() != nil {
		t.Fatalf("root: adb %s, server %d, plan %d, check %v", r.AdbExe(), r.AdbServerPort(), r.Ports().Base,
			r.CheckPorts())
	}

	log := filepath.Join(dir, "fake-adb.log")
	t.Setenv(fakeAdbEnv, "client")
	t.Setenv(fakeAdbLogEnv, log)
	return r, log
}

// TestPortPlanReachesEveryAdbCall: on a root with portBase 21000, everything that names instance 6 to adb names it
// emulator-21060, never emulator-200xx (the default plan's, i.e. the production root's instance of the same number).
// What status reports follows too.
func TestPortPlanReachesEveryAdbCall(t *testing.T) {
	r, log := portPlanRoot(t)
	copyTestExe(t, filepath.Join(r.Dir, "tools", "modavd.exe"))
	ctx := context.Background()
	m := New(r, logx.Nop())
	six := 6
	if _, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	// The helper independently verifies qemu ownership, so use a real inert process with this root's runtime record.
	t.Setenv("LOCALAPPDATA", t.TempDir())
	q := fakeQemu(t, filepath.Join(r.RuntimeSDK(), "emulator", "qemu", "windows-x86_64"), 6, 21060, false, filepath.Join(r.AvdHome(), "mas_6.avd"))
	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{6: q} }
	t.Cleanup(func() { qemuScan = saved })

	info, err := m.Info(ctx, 6)
	if err != nil {
		t.Fatal(err)
	}
	if info.Serial != "emulator-21060" || info.AdbAddress != "127.0.0.1:21061" ||
		info.Ports != (Ports{Console: 21060, Adb: 21061, Grpc: 21062}) || info.Screencap.Shm != "SHM_videmulator21060" ||
		!info.Booted {
		t.Fatalf("info = %+v", info)
	}
	list, err := m.List(ctx)
	if err != nil || list.PortBase != 21000 || len(list.Instances) != 1 || list.Instances[0].Serial != "emulator-21060" {
		t.Fatalf("list = %+v, %v", list, err)
	}

	calls := 0
	call := func(name string, f func()) { f(); calls++ }
	call("Shell", func() {
		if _, err := m.Shell(ctx, 6, "echo hi", 10*time.Second); err != nil {
			t.Errorf("Shell: %v", err)
		}
	})
	call("AdbPassthrough", func() {
		if _, err := m.AdbPassthrough(ctx, 6, []string{"get-serialno"}, nil, io.Discard, io.Discard); err != nil {
			t.Errorf("AdbPassthrough: %v", err)
		}
	})
	call("bootCompleted", func() { m.bootCompleted(ctx, 6, 10*time.Second, false) })
	call("guestBoot", func() { m.guestBoot(ctx, 6, false) })
	call("guestIO", func() { m.guestIO(ctx, 6).adb(10*time.Second, "get-state") })
	local := filepath.Join(r.Dir, "push-me.txt")
	if err := os.WriteFile(local, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	call("push", func() { m.push(ctx, 6, local, "/data/local/tmp/push-me.txt") })
	testutil.WriteLauncherFixture(t, r.Dir, []byte("not really an apk"))
	call("installLauncher", func() { m.guestHome().Install(ctx, 6, engine.Classic, true) })
	call("ensureLogcat", func() { m.ensureLogcat(ctx, 6) })

	// the logcat capture is started detached: give it a moment to write its line
	var lines []string
	for deadline := time.Now().Add(10 * time.Second); ; {
		b, _ := os.ReadFile(log)
		lines = strings.Split(strings.TrimSpace(string(b)), "\n")
		if strings.Contains(string(b), "logcat") || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	serials := map[string]int{}
	for _, line := range lines {
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			t.Fatalf("fake adb log line %q: %v", line, err)
		}
		if len(args) < 2 || args[0] != "-P" || args[1] != strconv.Itoa(r.AdbServerPort()) {
			t.Errorf("adb %q: not on the private server %d", args, r.AdbServerPort())
		}
		for k := 0; k+1 < len(args); k++ {
			if args[k] == "-s" {
				serials[args[k+1]]++
			}
			if strings.HasPrefix(args[k], "emulator-200") || strings.HasPrefix(args[k+1], "emulator-200") {
				t.Errorf("adb %q names the default plan's instance", args)
			}
		}
	}
	if len(serials) != 1 || serials["emulator-21060"] < calls {
		t.Fatalf("serials %v after %d calls (log: %q)", serials, calls, lines)
	}
	t.Logf("%d adb runs, serials %v", len(lines), serials)
	if !strings.Contains(strings.Join(lines, "\n"), "logcat") {
		t.Errorf("no logcat capture was started: %q", lines)
	}
}

// Legacy plans may not start another instance, but status and a normal shutdown must still reach private adb.
// Only qemu discovery and its exit are simulated; prepare, HOME, sync and shutdown run the real adb client path.
func TestLegacyPortPlanNormalShutdown(t *testing.T) {
	for _, base := range []int{5500, 49100} {
		t.Run(strconv.Itoa(base), func(t *testing.T) {
			r, log := portPlanRoot(t)
			m := New(r, logx.Nop())
			six := 6
			ctx := context.Background()
			if _, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &six}); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(r.MetadataPath())
			if err != nil {
				t.Fatal(err)
			}
			raw = []byte(strings.ReplaceAll(string(raw), `"portBase": 21000`, fmt.Sprintf(`"portBase": %d`, base)))
			if err := os.WriteFile(r.MetadataPath(), raw, 0o644); err != nil {
				t.Fatal(err)
			}
			if r.Ports().Base != base || r.CheckPorts() == nil || r.CheckAdbPorts() != nil {
				t.Fatalf("legacy plan: %d, start %v, adb %v", r.Ports().Base, r.CheckPorts(), r.CheckAdbPorts())
			}
			self, ok := win.FindProcess(uint32(os.Getpid()))
			if !ok {
				t.Fatal("cannot read self")
			}
			savedScan, savedOps := qemuScan, stopOpsOf
			qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{6: self} }
			stopOpsOf = func(mm *Manager, ctx context.Context, i int, _ win.Process) stopOps {
				ops := mm.stopOpsFor(ctx, i, win.Process{PID: 0xFFFFFFFC})
				ops.ConsoleKill = func(time.Duration) error { t.Fatal("unexpected console kill"); return nil }
				ops.ForceKill = func(time.Duration) error { t.Fatal("unexpected force kill"); return nil }
				return ops
			}
			t.Cleanup(func() { qemuScan, stopOpsOf = savedScan, savedOps })
			info, err := m.Info(ctx, 6)
			if err != nil || !info.Booted || info.Serial != fmt.Sprintf("emulator-%d", base+60) {
				t.Fatalf("Info = %+v, %v", info, err)
			}
			res, err := m.Stop(ctx, 6, StopOptions{})
			if err != nil || res.Method != "graceful" || !res.Synced {
				t.Fatalf("Stop = %+v, %v", res, err)
			}
			b, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			var commands []string
			for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				var args []string
				if err := json.Unmarshal([]byte(line), &args); err != nil {
					t.Fatal(err)
				}
				if len(args) < 4 || args[0] != "-P" || args[1] != strconv.Itoa(r.AdbServerPort()) ||
					args[2] != "-s" || args[3] != fmt.Sprintf("emulator-%d", base+60) {
					t.Fatalf("wrong adb target: %q", args)
				}
				if n := slices.Index(args, "shell"); n >= 0 {
					commands = append(commands, strings.Join(args[n+1:], " "))
				}
			}
			if !slices.Equal(commands[len(commands)-3:], []string{guestHomeScript, "sync", guestShutdownCommand}) {
				t.Fatalf("shutdown commands = %q", commands)
			}
		})
	}
}

// TestPortBaseRefused: an invalid portBase, or a plan of one's own still on the production adb servers, starts
// nothing: create refuses before writing a file, picking an index refuses, and so does a boot.
func TestPortBaseRefused(t *testing.T) {
	ctx := context.Background()
	for _, meta := range []string{
		`{"portBase": 21050, "adbServerPort": 21099, "scriptAdbServerPort": 21098}`,
		`{"portBase": "abc", "adbServerPort": 21099, "scriptAdbServerPort": 21098}`,
		`{"portBase": 21000}`,
		`{"portBase": 21000, "adbServerPort": 21099, "scriptAdbServerPort": 20049}`,
	} {
		dir := opsTestTempDir(t)
		if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(meta), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := root.New(dir)
		if err != nil {
			t.Fatal(err)
		}
		m := New(r, logx.Nop())
		six := 6
		if _, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &six}); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("%s: Create = %v", meta, err)
		}
		if left := provision.FilesOnDisk(r, 6); len(left) > 0 {
			t.Errorf("%s: Create left %v", meta, left)
		}
		if _, err := m.FreeIndex(); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("%s: FreeIndex = %v", meta, err)
		}
	}

	// a boot: the instance was made while mas-avd.json was fine
	dir := opsTestTempDir(t)
	write := func(meta string) {
		if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(meta), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"portBase": 21000, "adbServerPort": 21099, "scriptAdbServerPort": 21098}`)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := New(r, logx.Nop())
	six := 6
	if _, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	inst, err := m.instance(6)
	if err != nil {
		t.Fatal(err)
	}
	write(`{"portBase": 21000, "adbServerPort": 20050, "scriptAdbServerPort": 21098}`)
	if _, err := m.prepareLaunch(ctx, inst, instsettings.Defaults(), false); errs.CodeOf(err) != errs.InvalidArgument {
		t.Errorf("prepareLaunch = %v", err)
	}
	// nor does anything else that would start or use an adb server: the production one, here
	if _, err := m.EnsureServers(ctx); errs.CodeOf(err) != errs.InvalidArgument {
		t.Errorf("EnsureServers = %v", err)
	}
	if _, err := m.AdbPassthrough(ctx, 6, []string{"devices"}, nil, io.Discard, io.Discard); errs.CodeOf(err) != errs.InvalidArgument {
		t.Errorf("AdbPassthrough = %v", err)
	}
}

// portPlanTestRoot is a root with portBase 21000 (servers 21099 / 21098) and the given instances (files only).
// Nothing here runs adb.
func portPlanTestRoot(t *testing.T, indexes ...int) (*Manager, *root.Root) {
	t.Helper()
	dir := opsTestTempDir(t)
	meta := `{"portBase": 21000, "adbServerPort": 21099, "scriptAdbServerPort": 21098}`
	if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := New(r, logx.Nop())
	for _, i := range indexes {
		if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &i}); err != nil {
			t.Fatal(err)
		}
	}
	return m, r
}

// fakeQemu starts a fake qemu of instance i on console (listening on its adb port console+1 when listen) from exeDir.
// When avdDir is not "", it also writes the qemu's emulator runtime file naming avdDir, which is what
// adb.QemuBelongsTo goes by (the test points LOCALAPPDATA, under which that file lives, at a directory of its own).
func fakeQemu(t *testing.T, exeDir string, i, console int, listen bool, avdDir string) win.Process {
	t.Helper()
	exe := filepath.Join(exeDir, "qemu-system-x86_64-headless.exe")
	if _, err := os.Stat(exe); err != nil {
		copyTestExe(t, exe)
	}
	adbPort := 0
	if listen {
		adbPort = console + 1
	}
	p := startFake(t, exe, "qemu", adbPort, "-avd", root.AvdName(i), "-ports", fmt.Sprintf("%d,%d", console, console+1),
		"-grpc", strconv.Itoa(console+2))
	if avdDir != "" {
		ini := filepath.Join(adb.EmulatorDiscoveryDir(), fmt.Sprintf("pid_%d.ini", p.PID))
		if err := os.MkdirAll(filepath.Dir(ini), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ini, []byte("avd.dir="+avdDir+"\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// TestLaunchPlanPorts: a boot of instance 6 on a root with portBase 21000 gives the emulator -ports 21060,21061 and
// -grpc 21062: on the default plan's 20060 it would sit on the production root's ports, the very thing portBase is for.
func TestLaunchPlanPorts(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, logx.Nop())
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	inst, err := m.instance(6)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := m.launchPlanFor(context.Background(), inst, instsettings.Defaults(), 3072, false)
	if errs.CodeOf(err) == errs.Busy {
		t.Skipf("ports of instance 6 in use on this machine: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	args := " " + strings.Join(plan.args, " ") + " "
	if !strings.Contains(args, " -ports 21060,21061 ") || !strings.Contains(args, " -grpc 21062 ") {
		t.Errorf("emulator arguments: %s", args)
	}
}

// TestLaunchPlanFPS: a frame rate from before the three steps (ModAVD/ModAVD#286; here 36, as 1–60 allowed) is
// written as its step into config.ini before the emulator starts, with one line in the log; the next boot finds 30
// and says nothing, and the instance shows 30 throughout.
func TestLaunchPlanFPS(t *testing.T) {
	r, _ := portPlanRoot(t)
	var logBuf strings.Builder
	m := New(r, logx.New(logx.TextSink(&logBuf, logx.Info)))
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	path := avd.ConfigPath(r, 6)
	cfg, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(cfg), "hw.lcd.vsync=60", "hw.lcd.vsync=36", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	inst, err := m.instance(6)
	if err != nil {
		t.Fatal(err)
	}
	if inst.FPS() != 30 {
		t.Fatalf("FPS before the boot %d, want 30", inst.FPS())
	}
	boot := func() {
		t.Helper()
		inst, err := m.instance(6)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.launchPlanFor(context.Background(), inst, instsettings.Defaults(), 3072, false); errs.CodeOf(err) == errs.Busy {
			t.Skipf("ports of instance 6 in use on this machine: %v", err)
		} else if err != nil {
			t.Fatal(err)
		}
	}
	adjusted := func() int {
		return strings.Count(logBuf.String(), "实例 6 的帧率 36 已调整为 30")
	}
	boot()
	in, err := avd.Get(r, 6)
	if err != nil {
		t.Fatal(err)
	}
	if v := in.Config.Value("hw.lcd.vsync"); v != "30" {
		t.Fatalf("hw.lcd.vsync after the boot %q, want 30", v)
	}
	if adjusted() != 1 {
		t.Fatalf("log: %s", logBuf.String())
	}
	boot()
	if adjusted() != 1 {
		t.Fatalf("second boot logged the change again: %s", logBuf.String())
	}
	list, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Instances) != 1 || list.Instances[0].Config.FPS != 30 {
		t.Fatalf("list: %+v", list.Instances)
	}
}

// TestLaunchPlanSound: a boot follows the instance's sound mode (ModAVD/ModAVD#226, #373) as set through Update and
// the way it runs: "always" gives every boot a sound card, "window" only a windowed one, "off" none; the boot writes
// config.ini's hw.audio* to match, and the instance's info shows the mode. Every boot gets
// -save-path <Pictures>\ModAVD, made first (ModAVD/ModAVD#231).
func TestLaunchPlanSound(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, logx.Nop())
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	pictures := testutil.TempDir(t)
	usePictures(t, pictures)
	shots := filepath.Join(pictures, "ModAVD")
	boot := func(mode avd.SoundMode, window, want bool) {
		t.Helper()
		inst, err := m.instance(6)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := m.launchPlanFor(context.Background(), inst, instsettings.Defaults(), 3072, window)
		if errs.CodeOf(err) == errs.Busy {
			t.Skipf("ports of instance 6 in use on this machine: %v", err)
		}
		if err != nil {
			t.Fatal(err)
		}
		args := " " + strings.Join(plan.args, " ") + " "
		muted := strings.Contains(args, " -audio none ")
		card := !strings.Contains(args, " -feature -VirtioSndCard ")
		if muted == want || card != want {
			t.Errorf("sound %s, window %v: emulator arguments %s", mode, window, args)
		}
		if !strings.Contains(args, " -save-path "+shots+" ") {
			t.Errorf("no -save-path %s: %s", shots, args)
		}
		if st, err := os.Stat(shots); err != nil || !st.IsDir() {
			t.Errorf("%s not made before the boot: %v", shots, err)
		}
		in, err := m.instance(6)
		if err != nil {
			t.Fatal(err)
		}
		v := "no"
		if want {
			v = "yes"
		}
		if in.Config.Value("hw.audioInput") != v || in.Config.Value("hw.audioOutput") != v {
			t.Errorf("sound %s, window %v: config.ini hw.audioInput=%q hw.audioOutput=%q", mode, window,
				in.Config.Value("hw.audioInput"), in.Config.Value("hw.audioOutput"))
		}
		if got := m.mustInfo(t, 6).Config.Sound; got != mode {
			t.Errorf("info config.sound = %q, want %q", got, mode)
		}
	}
	// a new instance: sound in its window, no sound card when headless
	boot(avd.SoundWindow, true, true)
	boot(avd.SoundWindow, false, false)
	for _, c := range []struct {
		mode             avd.SoundMode
		window, headless bool
	}{
		{avd.SoundAlways, true, true},
		{avd.SoundWindow, true, false},
		{avd.SoundOff, false, false},
	} {
		mode := c.mode
		res, err := m.Update(context.Background(), 6, UpdateRequest{Sound: &mode})
		if err != nil {
			t.Fatal(err)
		}
		if res.Applied["sound"] != string(mode) || res.Instance.Config.Sound != mode {
			t.Errorf("Update sound %s: applied %v, info %q", mode, res.Applied, res.Instance.Config.Sound)
		}
		// windowed, headless, windowed again: each boot writes config.ini for itself
		boot(mode, true, c.window)
		boot(mode, false, c.headless)
		boot(mode, true, c.window)
	}
	// an instance from before ModAVD/ModAVD#373 with the boolean true: always
	if err := r.EditInstanceMeta(6, func(meta *jsonord.Obj) error {
		meta.Set(avd.SoundKey, jsonord.NewBool(true))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	boot(avd.SoundAlways, false, true)
	// one that never had the key: still off
	if err := r.EditInstanceMeta(6, func(meta *jsonord.Obj) error {
		meta.Delete(avd.SoundKey)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	boot(avd.SoundOff, true, false)
}

// TestQemuMatchedByPortPlan: on a root with portBase 21000, this root's qemu of instance 6 is the one on -ports 21060
// (and listening on 21061), not one of mas_6 on the default plan's 20060; a qemu of another root's mas_7 on 21070 is
// that other root's instance on our ports; the host tuning counts our qemu's vCPUs from our instance.
func TestQemuMatchedByPortPlan(t *testing.T) {
	t.Setenv("LOCALAPPDATA", testutil.TempDir(t)) // the fakes' emulator runtime files
	m, r := portPlanTestRoot(t, 6, 7)
	exeDir := testutil.TempDir(t)
	ours := fakeQemu(t, exeDir, 6, 21060, true, filepath.Join(r.AvdHome(), "mas_6.avd"))
	fakeQemu(t, exeDir, 6, 20060, false, "") // a mas_6 on the default plan's ports, not under our SDK: not ours
	other := fakeQemu(t, exeDir, 7, 21070, true, filepath.Join(testutil.TempDir(t), "avd", "mas_7.avd"))

	if found, err := scanQemuOf([]*root.Root{r}, []int{6, 7}); err != nil || found[6].PID != ours.PID || found[7].PID != 0 {
		t.Errorf("scanQemuOf = %v, error=%v, want 6 -> pid %d and no 7", found, err, ours.PID)
	}
	if p, ok := adb.QemuOnAdbPort(r, 21060); !ok || p.PID != ours.PID {
		t.Errorf("QemuOnAdbPort(21060) = %v %v, want pid %d", p, ok, ours.PID)
	}
	if p, where, found := m.otherRootInstance(r.Ports(), 7); !found || p.PID != other.PID || !strings.HasSuffix(where, `\mas_7.avd`) {
		t.Errorf("otherRootInstance(7) = %v %q %v, want pid %d", p, where, found, other.PID)
	}
	if p, _, found := m.otherRootInstance(r.Ports(), 6); found {
		t.Errorf("otherRootInstance(6) = pid %d: our own qemu taken for another root's", p.PID)
	}
	counted := 0
	for _, q := range hostsched.OtherProcesses(m.Root, win.Process{}, 2, emuboot.IsQemu, emuboot.CommandNamesInstance) {
		if q.Cores == avd.DefaultCPU {
			counted++
		}
	}
	if counted == 0 {
		t.Errorf("otherQemus did not count our qemu's %d vCPUs from instance 6", avd.DefaultCPU)
	}
}

// TestBootingPortPlan: the adb client's "is it booting" hook maps emulator-21060 to instance 6 of a root with portBase
// 21000 (and emulator-20060, the default plan's, to none of its instances).
func TestBootingPortPlan(t *testing.T) {
	m, _ := portPlanTestRoot(t, 6)
	l, ok, err := win.TryLock(m.lockPath(6, "boot"))
	if err != nil || !ok {
		t.Fatalf("boot lock: %v %v", ok, err)
	}
	defer l.Unlock()
	if !m.ADB.Booting("emulator-21060") {
		t.Error("emulator-21060 not booting while instance 6 boots")
	}
	if m.ADB.Booting("emulator-20060") {
		t.Error("emulator-20060 (the default plan's) taken for instance 6")
	}
}

// TestWindowOfInstanceQemu: showing or hiding the window acts on the qemu process of that instance, nothing else
// (the windows are no longer looked up by a title with the console port in it).
func TestWindowOfInstanceQemu(t *testing.T) {
	m, _ := portPlanTestRoot(t, 6)
	self, ok := win.FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("cannot read our own process")
	}
	saved, savedSet := qemuScan, setEmulatorWindowsVisible
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{6: self} }
	var pids []uint32
	setEmulatorWindowsVisible = func(pid uint32, visible bool) (int, error) {
		pids = append(pids, pid)
		return 1, nil
	}
	t.Cleanup(func() { qemuScan, setEmulatorWindowsVisible = saved, savedSet })
	if res, err := m.SetWindowVisible(context.Background(), 6, false); err != nil || res.Windows != 1 {
		t.Fatalf("SetWindowVisible = %+v, %v", res, err)
	}
	if len(pids) != 1 || pids[0] != self.PID {
		t.Errorf("windows looked for in processes %v, want [%d]", pids, self.PID)
	}
}

// TestBridgeScriptPortPlan: the bridge script gets instance 6's serial in the root's plan, and the root's server.
func TestBridgeScriptPortPlan(t *testing.T) {
	m, r := portPlanTestRoot(t, 6)
	script := filepath.Join(r.Dir, "tools", bridgeScriptName)
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := "param([Parameter(Position=0)][string]$Action, [string]$Serial, [int]$AdbPort, [string]$Adb, [string]$Payload, [switch]$Reboot)\r\n" +
		"\"$Action $Serial $AdbPort\"\r\n"
	if err := os.WriteFile(script, []byte(fake), 0o644); err != nil {
		t.Fatal(err)
	}
	run, err := m.runBridgeScript(context.Background(), 6, "verify", false)
	if err != nil || run.Code != 0 || run.Last != "verify emulator-21060 21099" {
		t.Errorf("runBridgeScript = %+v, %v", run, err)
	}
}

// ==================== precheck_helper_windows_test.go ====================
func checkOK(b bool) *bool { return &b }

// TestVulkanProbeHelperProcess stands in for `modavd __vkprobe` when package emu's Windows
// integration tests exercise Manager.Check.
func TestVulkanProbeHelperProcess(t *testing.T) {
	if os.Getenv("MODAVD_TEST_VKPROBE_CHILD") != "1" {
		t.Skip("helper process only")
	}
	os.Exit(RunVulkanProbe(os.Stdout))
}

// hostHasVulkan mirrors precheck's check so ops_root_test can judge the Vulkan item
// consistently on machines with or without a Vulkan driver.
func hostHasVulkan() bool {
	var buf bytes.Buffer
	RunVulkanProbe(&buf)
	var out struct {
		Loaded  bool  `json:"loaded"`
		Result  int32 `json:"result"`
		Devices []any `json:"devices"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &out); err != nil {
		return true
	}
	return out.Loaded && out.Result == 0 && len(out.Devices) > 0
}

// ==================== prefetch_next_windows_test.go ====================
type prefetchLogs struct {
	mu   sync.Mutex
	msgs []string
}

func (c *prefetchLogs) sink() logx.Sink {
	return func(_ logx.Level, msg string) {
		c.mu.Lock()
		c.msgs = append(c.msgs, msg)
		c.mu.Unlock()
	}
}

func (c *prefetchLogs) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string{}, c.msgs...)
}

func waitLog(t *testing.T, logs *prefetchLogs, sub string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range logs.all() {
			if strings.Contains(m, sub) {
				return m
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no log line with %q in %q", sub, logs.all())
	return ""
}

func elfHeader(class elf.Class, machine elf.Machine, typ elf.Type) []byte {
	var b bytes.Buffer
	b.Write([]byte{0x7f, 'E', 'L', 'F', byte(class), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT), 0})
	b.Write(make([]byte, 8))
	le := binary.LittleEndian
	binary.Write(&b, le, uint16(typ))
	binary.Write(&b, le, uint16(machine))
	binary.Write(&b, le, uint32(elf.EV_CURRENT))
	if class == elf.ELFCLASS32 {
		binary.Write(&b, le, [3]uint32{})
		binary.Write(&b, le, uint32(0))
		binary.Write(&b, le, [6]uint16{52})
		return b.Bytes()
	}
	binary.Write(&b, le, [3]uint64{}) // entry, phoff, shoff
	binary.Write(&b, le, uint32(0))   // flags
	binary.Write(&b, le, [6]uint16{64})
	return b.Bytes()
}

func TestNextLaunchPrefetchAfterBoot(t *testing.T) {
	r, _ := portPlanRoot(t)
	logs := &prefetchLogs{}
	m := New(r, logx.New(logs.sink()))
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fakeNextQemu(t)
	fastDebloatWait(t)
	local := filepath.Join(r.RuntimeSDK(), "emulator", "resources", "modavd", "modavd-prefetch")
	writeTestFile(t, local, string(elfHeader(elf.ELFCLASS64, elf.EM_X86_64, elf.ET_DYN)))
	const tool = "/data/local/tmp/modavd-prefetch"
	const script = "su 0 sh " + tool + ".sh "
	// Even a failed trim must leave the completed boot and prefetch intact.
	f := &nextBootFake{discard: 4096, fail: []string{"sm idle-maint run"}}
	m.ADB.Exec = func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
		code := f.exec(ctx, args, stdout, stderr)
		if strings.HasSuffix(strings.Join(args, " "), " "+script+"status") {
			fmt.Fprintln(stdout, "watchers: 42\nboot: replaying com.example.game")
		}
		return code
	}
	settings := instsettings.Defaults()
	run := func(mode bootSetup) {
		t.Helper()
		if _, err := m.afterBoot(context.Background(), inst, settings, mode, "", time.Time{}, "", "com.example.game", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}
	run(setupLaunched)
	for _, cmd := range []string{
		"push " + local + " " + tool + ".new",
		"chmod 755 " + tool + ".new && mv -f " + tool + ".new " + tool,
		script + "daemon com.example.game",
		script + "status",
	} {
		if f.countExact(cmd) != 1 {
			t.Fatalf("want %q once, got %q", cmd, f.cmds)
		}
	}
	waitLog(t, logs, "启动预读: 守护已起（pid 42）；本次开机在后台回放 com.example.game")
	if f.count("sm idle-maint run") != 0 {
		t.Fatalf("the first setup trimmed: %q", f.cmds)
	}

	// The first setup leaves the trim out; the next boot of the initialized
	// instance makes it, still after the prefetch status.
	f.cmds = nil
	run(setupLaunched)
	if f.index(nextDiscardProbe) <= f.index(script+"status") || f.index("sm idle-maint run") <= f.index(nextDiscardProbe) {
		t.Fatalf("want prefetch status before discard probe and trim: %q", f.cmds)
	}
	waitLog(t, logs, "开机后自动回收磁盘空间失败")
	if meta := r.InstanceMeta(inst.Index); !jsonTruthy(meta.Get("initialized")) || !meta.Has(diskTrimAtKey) {
		t.Fatal("failed trim lost initialization or its retry timestamp")
	}

	settings.LaunchPrefetch = false
	run(setupAdopted)
	if f.countExact(script+"off") != 1 || f.count(script+"daemon") != 1 {
		t.Fatalf("disabled prefetch: %q", f.cmds)
	}
}

// ==================== start_test.go ====================
// filetimeOf is t as a process creation time (win.Process.Created: FILETIME, 100 ns since 1601).
func filetimeOf(t time.Time) uint64 {
	ft := syscall.NsecToFiletime(t.UnixNano())
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

// TestBootSetupZero: a mode left unset is the safe one (an ordinary adopt: the Vulkan fix is only checked).
func TestBootSetupZero(t *testing.T) {
	var unset bootSetup
	if unset != setupAdopted || setupLaunched == setupAdopted || setupOwed == setupAdopted {
		t.Errorf("bootSetup values: %d %d %d", setupAdopted, setupLaunched, setupOwed)
	}
}

func markerTestManager(t *testing.T) *Manager {
	t.Helper()
	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Manager{Root: r, Log: logx.Nop(), ADB: adb.New(r, logx.Nop())}
}

func TestSetupMarkerFile(t *testing.T) {
	m := markerTestManager(t)
	path := m.setupMarkerPath(3)
	if filepath.Dir(path) != m.Root.AvdHome() || filepath.Base(path) != ".mas_3.setup" {
		t.Fatalf("marker path = %s", path)
	}
	if _, ok := m.readSetupMarker(3); ok {
		t.Fatal("a missing marker was read")
	}

	mk := setupMarker{EmulatorPID: 3000, EmulatorCreated: 1_000_000, LogFile: `D:\r\logs\mas_3-20261028-150405.log`,
		ValidUntil: time.Date(2026, 10, 28, 18, 15, 0, 0, time.UTC).Unix()}
	m.writeSetupMarker(3, mk)
	got, ok := m.readSetupMarker(3)
	if !ok || got != mk {
		t.Fatalf("read back %+v %v, want %+v", got, ok, mk)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), `"valid_until":`) {
		t.Errorf("marker file = %s", b)
	}
	mk.QemuPID, mk.QemuCreated = 4000, 1_000_500
	mk.ValidUntil += 2
	m.writeSetupMarker(3, mk)
	if got, ok = m.readSetupMarker(3); !ok || got != mk {
		t.Fatalf("after the qemu update %+v %v, want %+v", got, ok, mk)
	}
	// a marker of an older modavd has no valid_until
	if err := os.WriteFile(path, []byte(`{"qemu_pid":4000,"qemu_created":1000500}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := m.readSetupMarker(3); !ok || got.ValidUntil != 0 || got.QemuPID != 4000 {
		t.Errorf("older marker read as %+v %v", got, ok)
	}
	entries, _ := os.ReadDir(m.Root.AvdHome())
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}
	if _, ok := m.readSetupMarker(4); ok {
		t.Error("another instance's marker was read")
	}

	// a torn or foreign file counts as no marker
	for _, text := range []string{`{"qemu_pid": 40`, `{}`, `[1, 2]`, ``} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, ok := m.readSetupMarker(3); ok {
			t.Errorf("%q read as %+v", text, got)
		}
	}

	m.removeSetupMarker(3)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("marker still there: %v", err)
	}
	m.removeSetupMarker(3) // already gone: nothing to warn about

	// removeLockFiles (after Delete) takes the marker along
	m.writeSetupMarker(3, mk)
	m.removeLockFiles(3)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("removeLockFiles left the marker: %v", err)
	}
}

func TestStartStopsWhenQemuExitsDuringSetup(t *testing.T) {
	testStartInterrupted(t, false)
}

func TestStartCancelsOnWindowClose(t *testing.T) {
	testStartInterrupted(t, true)
}

func testStartInterrupted(t *testing.T, closing bool) {
	steps := []string{"vulkan_fix", "sdcard"}
	if closing {
		steps = append(steps, "boot-probe")
	}
	for _, step := range steps {
		t.Run(step, func(t *testing.T) {
			s := newStartRun(t)
			s.owedMarker()
			t.Setenv(fakeAdbSdcardFailEnv, "1")
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			// The fake adb can still report a booted Android while the real
			// process exits or its window has requested shutdown.
			interrupt := s.q.Kill
			wantCode := errs.LaunchFailed
			if closing {
				interrupt = testBootCloseEvent(t, s.q)
				wantCode = errs.Canceled
			}
			stopped := make(chan time.Time, 1)
			stop := sync.OnceFunc(func() {
				stopped <- time.Now()
				if err := interrupt(); err != nil {
					t.Errorf("interrupt test boot: %v", err)
				}
			})
			if step == "boot-probe" {
				saved := waitBootProbe
				t.Cleanup(func() { waitBootProbe = saved })
				waitBootProbe = func(_ *Manager, ctx context.Context, _ int, _ time.Duration, _ bool) (bool, bool) {
					stop()
					<-ctx.Done()
					return true, true
				}
			}
			if step == "sdcard" {
				go func() {
					for sleepOrDone(ctx, 20*time.Millisecond) {
						rec, ok := s.m.readiness().Read(s.i)
						if ok && rec.Step == step {
							stop()
							return
						}
					}
				}()
			}
			result, err := s.m.Start(ctx, s.i, StartOptions{NoBridge: true, Progress: func(p Progress) {
				if step != "sdcard" && p.Step == step {
					stop()
				}
			}})
			if result != nil || errs.CodeOf(err) != wantCode {
				t.Fatalf("interrupted start: result %+v, error %v, want %s", result, err, wantCode)
			}
			if closing && !s.q.Alive() {
				t.Fatal("cancelled only after QEMU exited")
			}
			select {
			case when := <-stopped:
				if elapsed := time.Since(when); elapsed > 5*time.Second {
					t.Errorf("start kept waiting for %s after exit", elapsed)
				}
			default:
				t.Fatal("start failed before the test ended QEMU")
			}
			if rec, ok := s.m.readiness().Read(s.i); ok && rec.Done {
				t.Error("marked the exited boot as ready")
			}
			if _, ok := s.m.readBootRecord(s.i); ok {
				t.Error("recorded setup completion for the exited QEMU")
			}
		})
	}
}

func TestWindowCloseAfterReadyLeavesStartComplete(t *testing.T) {
	s := newStartRun(t)
	s.owedMarker()
	signalClosing := testBootCloseEvent(t, s.q)
	save := readyWrite
	withVar(t, &readyWrite, func(path string, data []byte, tag string) error {
		if err := save(path, data, tag); err != nil {
			return err
		}
		var rec readyRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			return err
		}
		if rec.Done {
			return signalClosing()
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := s.m.Start(ctx, s.i, StartOptions{NoBridge: true})
	if err != nil || result == nil || !emuwindow.BootWindowClosing(s.q) {
		t.Fatalf("window closed after ready: result %+v, error %v", result, err)
	}
}

func testBootCloseEvent(t *testing.T, q win.Process) func() error {
	t.Helper()
	api := syscall.NewLazyDLL("kernel32.dll")
	name, _ := syscall.UTF16PtrFromString(fmt.Sprintf("Local\\ModAVD.BootClosing.%d.%d", q.PID, q.Created))
	event, _, err := api.NewProc("CreateEventW").Call(0, 1, 0, uintptr(unsafe.Pointer(name)))
	if event == 0 {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.CloseHandle(syscall.Handle(event)) })
	if emuwindow.BootWindowClosing(q) {
		t.Fatal("unsignaled close event cancelled the boot")
	}
	return func() error {
		if ok, _, err := api.NewProc("SetEvent").Call(event); ok == 0 {
			return err
		}
		other := q
		other.Created++
		if emuwindow.BootWindowClosing(other) {
			return errors.New("close event matched another creation time")
		}
		return nil
	}
}

// TestProgressor: MCP requires progress to grow strictly, whatever the steps report; only "done" reaches the total.
func TestProgressor(t *testing.T) {
	var got []Progress
	p := &progressor{fn: func(pr Progress) { got = append(got, pr) }}
	p.emit("launch", "a", progressLaunch)
	p.emit("boot", "b", bootProgressFrom)
	p.emit("boot", "c", bootProgressFrom) // same value again
	p.emit("tune", "d", 10)               // lower than before
	p.emit("vulkan_fix", "e", progressTotal+5)
	p.emit("done", "f", progressTotal)
	want := []int{progressLaunch, bootProgressFrom, bootProgressFrom + 1, bootProgressFrom + 2, progressTotal - 1,
		progressTotal}
	if len(got) != len(want) {
		t.Fatalf("got %d notifications, want %d", len(got), len(want))
	}
	for k, pr := range got {
		if pr.Done != want[k] || pr.Total != progressTotal {
			t.Errorf("#%d %s: %d/%d, want %d/%d", k, pr.Step, pr.Done, pr.Total, want[k], progressTotal)
		}
	}
	if got[0].Step != "launch" || got[0].Message != "a" || got[5].Step != "done" {
		t.Errorf("steps / messages: %+v", got)
	}

	// no callback, no progressor: nothing happens
	(&progressor{}).emit("boot", "x", 1)
	var none *progressor
	none.emit("boot", "x", 1)
}

func TestProgressOrder(t *testing.T) {
	order := []int{progressLaunch, bootProgressFrom, bootProgressTo, progressBooted, progressVulkanFix, progressTune,
		progressIme, progressFirstBoot, progressTotal}
	for k := 1; k < len(order); k++ {
		if order[k] <= order[k-1] {
			t.Errorf("progress constants out of order at %d: %v", k, order)
		}
	}
}

func TestSleepOrDone(t *testing.T) {
	if !sleepOrDone(context.Background(), time.Millisecond) {
		t.Error("an uncanceled sleep reported done")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if sleepOrDone(ctx, time.Minute) || time.Since(start) > 5*time.Second {
		t.Error("a canceled sleep waited")
	}
	if err := ctxErr(ctx); errs.As(err) == nil || errs.As(err).Code != errs.Canceled {
		t.Errorf("ctxErr = %v", err)
	}
}

// TestPollUntil: the /sdcard wait's loop. Stops at the first true; gives up after its limit (a timeout is only a
// warning for start); a canceled start does not probe at all.
func TestPollUntil(t *testing.T) {
	ctx := context.Background()
	n := 0
	if !pollUntil(ctx, time.Second, time.Millisecond, func() bool { n++; return n == 3 }) || n != 3 {
		t.Fatalf("true on the third probe: n = %d", n)
	}
	n = 0
	t0 := time.Now()
	if pollUntil(ctx, 30*time.Millisecond, 5*time.Millisecond, func() bool { n++; return false }) {
		t.Fatal("never true, yet reported true")
	}
	if d := time.Since(t0); d < 30*time.Millisecond || d > 2*time.Second || n < 2 {
		t.Fatalf("gave up after %v and %d probes", d, n)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	n = 0
	if pollUntil(cctx, time.Second, time.Millisecond, func() bool { n++; return true }) || n != 0 {
		t.Fatalf("canceled: probed %d times", n)
	}
}

// TestPoweringOff: only a power-off makes a start wait for qemu to exit; a reboot keeps qemu.
func TestPoweringOff(t *testing.T) {
	for v, want := range map[string]bool{
		"shutdown": true, "shutdown\r\n": true, "shutdown,userrequested": true, " shutdown,thermal\n": true,
		"": false, "reboot": false, "reboot,shutdown": false, "reboot,userspace": false, "shutdownx": false,
	} {
		if got := poweringOff(v); got != want {
			t.Errorf("poweringOff(%q) = %v, want %v", v, got, want)
		}
	}
}

// startSleeper runs this test binary as a process that sleeps a minute (TestBootWatchHelperSleeper) and returns it;
// kill ends it (also at cleanup).
func startSleeper(t *testing.T) (q win.Process, kill func()) {
	t.Helper()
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
	kill = func() { cmd.Process.Kill(); <-exited }
	t.Cleanup(kill)
	q, ok := win.FindProcess(uint32(cmd.Process.Pid))
	if !ok {
		t.Fatal("child not found")
	}
	return q, kill
}

// TestWaitShutdown: a start waits for the qemu of a guest that is powering off to exit and then boots; Busy when it
// is still there after shutdownExitWait, Canceled on a cancel.
func TestWaitShutdown(t *testing.T) {
	saved := shutdownExitWait
	t.Cleanup(func() { shutdownExitWait = saved })
	m, _ := opsTestManager(t)
	q, kill := startSleeper(t)

	shutdownExitWait = 300 * time.Millisecond
	if _, _, err := m.waitShutdown(context.Background(), 3, q, &progressor{}); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("qemu still running: %v, want busy", err)
	} else {
		wantErrorDetails(t, err, map[string]string{errs.Reason: "stopping"})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := m.waitShutdown(ctx, 3, q, &progressor{}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("canceled: %v", err)
	}

	shutdownExitWait = 30 * time.Second
	time.AfterFunc(300*time.Millisecond, kill)
	t0 := time.Now()
	if _, found, err := m.waitShutdown(context.Background(), 3, q, &progressor{}); err != nil || found {
		t.Fatalf("qemu exited: found=%v err=%v", found, err)
	}
	if d := time.Since(t0); d > 10*time.Second {
		t.Fatalf("returned %v after the exit", d)
	}
}

// TestStartNoSwitchWhileRunning: a start that finds the instance running headless (the -headless build of qemu) and
// is asked for the window fails with busy before it adopts anything; without a mode, or asking for headless, it goes
// on to adopt it.
func TestStartNoSwitchWhileRunning(t *testing.T) {
	m, i := opsTestInstance(t)
	saved := startFindQemu
	t.Cleanup(func() { startFindQemu = saved })
	startFindQemu = func(*Manager, int) (win.Process, bool, error) {
		return win.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe"}, true, nil
	}
	ctx := context.Background()
	_, err := m.Start(ctx, i, StartOptions{Window: true, Timeout: time.Second})
	if errs.CodeOf(err) != errs.Busy || !strings.Contains(err.Error(), "正在后台运行，不能直接切换为带窗口运行") {
		t.Fatalf("--window on a headless qemu: %v", err)
	}
	for _, opt := range []StartOptions{{}, {Headless: true}} {
		opt.Timeout = time.Second
		if _, err := m.Start(ctx, i, opt); errs.CodeOf(err) == errs.Busy {
			t.Errorf("%+v did not adopt: %v", opt, err)
		}
	}
}

// TestWaitBootAdoptedGone: an adopted qemu that exits during the boot wait is errAdoptedGone (the start may then boot
// the instance once more); an emulator.exe this start launched that exits is a plain launch failure. A stop of the
// instance holding its lock during the wait is reported (stopSeen), and only for an adopted qemu.
func TestWaitBootAdoptedGone(t *testing.T) {
	withVar(t, &bootPollInterval, 100*time.Millisecond)
	m, _ := opsTestManager(t)
	q, kill := startSleeper(t)
	kill()
	stopSeen := false
	_, err := m.waitBoot(context.Background(), 3, 10*time.Second, nil, &q, "", &progressor{}, nil, &stopSeen, nil, nil)
	if !errors.Is(err, errAdoptedGone) || errs.CodeOf(err) != errs.LaunchFailed || stopSeen {
		t.Fatalf("adopted qemu gone: %v, stopSeen %v", err, stopSeen)
	}
	_, err = m.waitBoot(context.Background(), 3, 10*time.Second, &q, nil, "", &progressor{}, nil, &stopSeen, nil, nil)
	if errors.Is(err, errAdoptedGone) || errs.CodeOf(err) != errs.LaunchFailed {
		t.Fatalf("launched emulator gone: %v", err)
	}

	l, ok, err := win.TryLock(m.lockPath(3, "stop"))
	if err != nil || !ok {
		t.Fatalf("stop lock: %v %v", ok, err)
	}
	defer l.Unlock()
	// a launched emulator.exe that still runs: the wait polls (and times out) without looking at the stop lock
	live, _ := startSleeper(t)
	_, err = m.waitBoot(context.Background(), 3, 1500*time.Millisecond, &live, nil, "", &progressor{}, nil, &stopSeen, nil, nil)
	if errs.CodeOf(err) != errs.Timeout || stopSeen {
		t.Fatalf("launched emulator during a stop: %v, stopSeen %v", err, stopSeen)
	}
	_, err = m.waitBoot(context.Background(), 3, 10*time.Second, nil, &q, "", &progressor{}, nil, &stopSeen, nil, nil)
	if !errors.Is(err, errAdoptedGone) || !stopSeen {
		t.Fatalf("adopted qemu gone during a stop: %v, stopSeen %v", err, stopSeen)
	}
	bootAdbFakes(t, live, true)
	_, err = m.waitBoot(context.Background(), 3, time.Second, nil, &q, "", &progressor{}, func(win.Process) {
		t.Error("the old boot took over the replacement QEMU")
	}, nil, nil, nil)
	if !errors.Is(err, errAdoptedGone) {
		t.Fatalf("replaced QEMU: %v", err)
	}
}

func TestWaitBootSeesStopDuringAdbProbe(t *testing.T) {
	withVar(t, &bootPollInterval, 100*time.Millisecond)
	m, _ := opsTestManager(t)
	q, kill := startSleeper(t)
	var stop *win.FileLock
	withVar(t, &waitBootFindQemu, func(*Manager, int) (win.Process, bool, error) {
		if stop != nil {
			stop.Unlock()
			stop = nil
			return win.Process{}, false, nil
		}
		return q, true, nil
	})
	withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
		var ok bool
		var err error
		stop, ok, err = win.TryLock(m.lockPath(3, "stop"))
		if err != nil || !ok {
			t.Fatalf("stop lock: %v, %v", ok, err)
		}
		kill()
		return false, false
	})
	defer func() {
		if stop != nil {
			stop.Unlock()
		}
	}()
	stopSeen := false
	_, err := m.waitBoot(context.Background(), 3, 10*time.Second, nil, &q, "", &progressor{}, nil, &stopSeen, nil, nil)
	if !stopSeen || !errors.Is(err, errAdoptedGone) {
		t.Fatalf("stop during probe: stopSeen=%v, err=%v", stopSeen, err)
	}
}

// ==================== status_test.go ====================
func TestStatusRenderSettingOnlyForNext(t *testing.T) {
	m := New(managerTestRoot(t, 1), nil)
	in, err := m.instance(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"host", "software"} {
		in.Config.Set("hw.gpu.mode", mode)
		in.Engine = engine.Classic
		if got := m.instanceInfo(context.Background(), in, nil, nil); got.GpuMode != "" || got.RendererStale {
			t.Errorf("classic with %q: gpu_mode=%q, stale=%t", mode, got.GpuMode, got.RendererStale)
		}
		in.Engine = engine.Next
		if got := m.instanceInfo(context.Background(), in, nil, nil).GpuMode; got != mode {
			t.Errorf("next with %q: gpu_mode=%q", mode, got)
		}
	}
}

// TestBridgeStateWithoutGuest: what info / list say about the bridge of an instance that is off or still booting
// (no guest to ask). Only a turned-off bridge is certain; the marker, which stays while the bridge is installed,
// means unknown once the first boot has run.
func TestBridgeStateWithoutGuest(t *testing.T) {
	r := managerTestRoot(t, 1)
	m := New(r, nil)
	ctx := context.Background()
	in, err := m.instance(1)
	if err != nil {
		t.Fatal(err)
	}
	check := func(label string, initialized bool, want string) {
		t.Helper()
		if got := m.bridgeState(ctx, 1, in.Config, r.InstanceMeta(1), false, initialized); got != want {
			t.Errorf("%s: bridge = %q, want %q", label, got, want)
		}
	}
	check("no marker", false, "pending")
	check("no marker, first boot done elsewhere", true, "pending")
	if err := writeBridgeMarker(r, 1); err != nil {
		t.Fatal(err)
	}
	check("marker, first boot not run", false, "pending")
	check("marker after the first boot", true, "unknown")
	if err := m.setBridgeWanted(1, false); err != nil {
		t.Fatal(err)
	}
	check("turned off", true, "off")
	check("turned off before the first boot", false, "off")
}

func TestPollRefreshesInstanceSettings(t *testing.T) {
	r := managerTestRoot(t, 1, 3, 6)
	m := New(r, nil)
	withVar(t, &qemuScan, func([]int) map[int]win.Process { return nil })
	check := func(memory int, key string, base int) {
		t.Helper()
		list, err := m.List(t.Context())
		if err != nil || len(list.Instances) != 3 {
			t.Fatalf("list: %v %v", list, err)
		}
		keys, err := m.BossKeyTargets(t.Context())
		if err != nil || len(keys) != 3 {
			t.Fatalf("keys: %v %v", keys, err)
		}
		for k, row := range list.Instances {
			if keys[k].Index != row.Index || keys[k].BossKey != row.BossKey || row.Ports.Console != base+10*row.Index {
				t.Fatalf("inconsistent row %d: key=%q, target=%+v, ports=%+v", row.Index, row.BossKey, keys[k], row.Ports)
			}
			single, err := m.Info(t.Context(), row.Index)
			if err != nil {
				t.Fatal(err)
			}
			row.DataSpace.HostFreeBytes, single.DataSpace.HostFreeBytes = 0, 0
			a, _ := json.Marshal(row)
			b, _ := json.Marshal(single)
			if !bytes.Equal(a, b) {
				t.Fatalf("list and info differ for %d:\n%s\n%s", row.Index, a, b)
			}
		}
		one, three, six := list.Instances[0], list.Instances[1], list.Instances[2]
		if one.Config.MemoryMB != memory || one.BossKey != key || !one.Initialized || one.Creation != "" || !one.Config.SmartMemoryOptimization {
			t.Fatalf("first row: %+v", one)
		}
		if three.BossKey != "" || three.Creation != creationFailed || three.CreationError != "sample" || three.Initialized || three.Bridge != bridgeStateOff {
			t.Fatalf("second row: %+v", three)
		}
		if six.BossKey != "Ctrl+Alt+Shift+6" || six.Creation != "" || six.Initialized {
			t.Fatalf("missing record: %+v", six)
		}
	}
	for _, tc := range []struct {
		mb, base int
		key      string
	}{{6144, 31700, "Ctrl+F8"}, {8192, 31800, "Alt+F9"}} {
		data := fmt.Sprintf(`{"portBase":%d,"adbServerPort":31998,"scriptAdbServerPort":31999,"instances":{"1":{"engine":"next","memoryMb":%d,"bossKey":%q,"initialized":true,"smartMemoryOptimization":true},"3":{"bossKey":"","creationState":"failed","creationError":"sample","bridge":false}}}`, tc.base, tc.mb, tc.key)
		if err := os.WriteFile(r.MetadataPath(), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
		check(tc.mb, tc.key, tc.base)
	}
	if err := os.WriteFile(r.MetadataPath(), []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	list, err := m.List(t.Context())
	if err != nil || len(list.Instances) != 3 || list.Instances[0].Initialized || list.Instances[0].BossKey != "Ctrl+Alt+Shift+1" || list.PortBase != root.DefaultPortBase {
		t.Fatalf("broken metadata reused the last poll: %+v %v", list, err)
	}
}

// BenchmarkIdlePoll keeps the cost of the Windows process snapshot but
// discards its results. Only the offline instances in the temporary root
// participate, regardless of other emulator installations on the host.
func BenchmarkIdlePoll(b *testing.B) {
	scan := listQemuProcesses
	listQemuProcesses = func() ([]host.Process, error) { _, err := scan(); return nil, err }
	b.Cleanup(func() { listQemuProcesses = scan })
	for _, n := range []int{1, 5, 9} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			indexes := []int{0, 1, 2, 3, 4, 6, 7, 8, 9}[:n]
			r := managerTestRoot(b, indexes...)
			for _, i := range indexes {
				cfg := "hw.cpu.ncore=6\nhw.lcd.width=1920\nhw.lcd.height=1080\nimage.sysdir.1=system-images/android-37.0/google_apis_playstore/x86_64/\nhw.gpu.mode=auto\n"
				if err := os.WriteFile(avd.ConfigPath(r, i), []byte(cfg), 0644); err != nil {
					b.Fatal(err)
				}
				if err := r.UpdateInstanceMeta(i, map[string]*jsonord.Value{
					root.InstanceEngineKey:    jsonord.NewString(string(engine.Next)),
					"memoryMb":                jsonord.NewInt(6144),
					"initialized":             jsonord.NewBool(true),
					"launcher":                jsonord.NewString("com.modavd.applist"),
					"renderer":                jsonord.NewString("Vulkan"),
					"gpuMode":                 jsonord.NewString("auto"),
					"bossKey":                 jsonord.NewString("Ctrl+Alt+F8"),
					"smartMemoryOptimization": jsonord.NewBool(true),
				}); err != nil {
					b.Fatal(err)
				}
			}
			m := New(r, nil)
			b.Run("list", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					l, err := m.List(b.Context())
					if err != nil || len(l.Instances) != n || !l.Instances[n-1].Initialized {
						b.Fatalf("list: %v %v", l, err)
					}
				}
			})
			b.Run("keys", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					keys, err := m.BossKeyTargets(b.Context())
					if err != nil || len(keys) != n || keys[n-1].BossKey != "Ctrl+Alt+F8" {
						b.Fatalf("keys: %v %v", keys, err)
					}
				}
			})
		})
	}
}

// TestPollTakesGuestArchFromListedConfig: status / info / list decide whether the guest is arm64 (bridge off) from
// the config.ini that avd.List already read with delete sharing, and open nothing of their own for it. A handle with
// delete access on config.ini (what a delete holds) makes every open without FILE_SHARE_DELETE fail; the results must
// be the same as without it.
func TestPollTakesGuestArchFromListedConfig(t *testing.T) {
	r := managerTestRoot(t, 1)
	m := New(r, nil)
	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{} }
	t.Cleanup(func() { qemuScan = saved })
	ctx := context.Background()
	cfgPath := avd.ConfigPath(r, 1)

	poll := func(label string) (bridge string, out []byte) {
		t.Helper()
		info, err := m.Info(ctx, 1)
		if err != nil {
			t.Fatalf("%s: info: %v", label, err)
		}
		list, err := m.List(ctx)
		if err != nil || len(list.Instances) != 1 {
			t.Fatalf("%s: list: %+v %v", label, list, err)
		}
		// host_free_bytes is the host disk's free space at that moment: anything writing to the disk between two
		// reads changes it (CI failed on it), and it has nothing to do with what this test compares
		in, li := *info, list.Instances[0]
		in.DataSpace.HostFreeBytes, li.DataSpace.HostFreeBytes = 0, 0
		a, _ := json.Marshal(in)
		b, _ := json.Marshal(li)
		if string(a) != string(b) {
			t.Fatalf("%s: info and list differ:\n%s\n%s", label, a, b)
		}
		return info.Bridge, a
	}
	holdDelete := func() func() {
		t.Helper()
		p, _ := syscall.UTF16PtrFromString(cfgPath)
		const deleteAccess = 0x00010000
		h, err := syscall.CreateFile(p, deleteAccess,
			syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil,
			syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadFile(cfgPath); err == nil {
			syscall.CloseHandle(h)
			t.Fatal("os.ReadFile shares delete on this Go version: the test no longer shows anything")
		}
		released := false
		release := func() {
			if !released {
				syscall.CloseHandle(h)
				released = true
			}
		}
		t.Cleanup(release)
		return release
	}

	for _, c := range []struct{ name, cfg, want string }{
		{"x86_64", "hw.cpu.ncore=4\r\nabi.type=x86_64\r\nhw.cpu.arch=x86_64\r\n", bridgeStatePending},
		{"no arch keys", "hw.cpu.ncore=4\r\n", bridgeStatePending},
		{"arm64-v8a", "hw.cpu.ncore=4\r\nabi.type=arm64-v8a\r\nhw.cpu.arch=arm64\r\n", bridgeStateOff},
		{"aarch64, spaced", "hw.cpu.ncore=4\r\nhw.cpu.arch = AArch64 \r\n", bridgeStateOff},
	} {
		if err := os.WriteFile(cfgPath, []byte(c.cfg), 0o644); err != nil {
			t.Fatal(err)
		}
		bridge, free := poll(c.name)
		if bridge != c.want {
			t.Errorf("%s: bridge = %q, want %q", c.name, bridge, c.want)
		}
		release := holdDelete()
		_, held := poll(c.name + ", delete handle held")
		release()
		if string(held) != string(free) {
			t.Errorf("%s: with a delete handle on config.ini the poll says\n%s\nwithout\n%s", c.name, held, free)
		}
	}
}

// TestInstanceInfoStartedAtMS: started_at_ms is started_at's moment in Unix milliseconds; both empty when off.
func TestInstanceInfoStartedAtMS(t *testing.T) {
	m := New(managerTestRoot(t, 1), nil)
	const created = "2026-10-27T09:00:00"
	if err := m.Root.UpdateInstanceMeta(1, map[string]*jsonord.Value{"createdAt": jsonord.NewString(created)}); err != nil {
		t.Fatal(err)
	}
	in, err := m.instance(1)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	at := time.Date(2026, 10, 28, 15, 4, 5, 123_000_000, time.Local)
	booted := false
	info := m.instanceInfo(ctx, in, &win.Process{PID: 4242, Created: filetimeOf(at)}, &booted)
	if info.StartedAtMS != at.UnixMilli() || info.StartedAt != at.Format(time.RFC3339) || info.PID != 4242 {
		t.Fatalf("running: started_at %q, started_at_ms %d (want %d)", info.StartedAt, info.StartedAtMS, at.UnixMilli())
	}
	off := m.instanceInfo(ctx, in, nil, nil)
	if info.CreatedAt != created || off.CreatedAt != created {
		t.Errorf("creation marker changed with power state: running %q, off %q", info.CreatedAt, off.CreatedAt)
	}
	if off.StartedAtMS != 0 || off.StartedAt != "" || off.Bridge != "pending" {
		t.Fatalf("off: %+v", off)
	}
}

// TestRendererRecordStale (ModAVD/ModAVD#612): the renderer record is stale when it was made with another render
// setting than config.ini has now, but only where the engine reads that setting; a record without a renderer is
// never stale.
func TestMetaTruthy(t *testing.T) {
	v, err := jsonord.Parse([]byte(`{"t":true,"f":false,"one":1,"zero":0,"fz":0.0,"fx":0.5,"s":"x","e":"","a":[1],"ea":[],"o":{"k":1},"eo":{},"n":null}`))
	if errs.CodeOf(err) == errs.NotImplemented {
		t.Skip("jsonord not implemented yet")
	}
	if err != nil {
		t.Fatal(err)
	}
	o := v.Obj()
	want := map[string]bool{"t": true, "f": false, "one": true, "zero": false, "fz": false, "fx": true, "s": true, "e": false,
		"a": true, "ea": false, "o": true, "eo": false, "n": false, "missing": false}
	for k, w := range want {
		if got := metaTruthy(o.Get(k)); got != w {
			t.Errorf("metaTruthy(%s) = %v, want %v", k, got, w)
		}
	}
	if metaText(o.Get("s")) != "x" || metaText(o.Get("one")) != "" || metaText(o.Get("missing")) != "" {
		t.Error("metaText")
	}
}

func TestFormatApplied(t *testing.T) {
	if got := formatApplied(map[string]any{"memory_mb": 4096, "cpu": 4, "title": "主号"}); got != "cpu=4, memory_mb=4096, title=主号" {
		t.Fatalf("formatApplied = %q", got)
	}
	if got := formatApplied(nil); got != "无改动" {
		t.Fatalf("empty = %q", got)
	}
}

// opsTestTempDir is a fresh directory, removed after the test: under $MODAVD_TEST_TMP\emu-ops when that is set (to keep
// test data on a chosen drive), otherwise the default OS temporary directory.
func opsTestTempDir(t testing.TB) string {
	t.Helper()
	env := os.Getenv("MODAVD_TEST_TMP")
	if env == "" {
		return testutil.TempDir(t)
	}
	base := filepath.Join(env, "emu-ops")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	return testutil.MkdirTemp(t, base, "t-")
}

// ==================== stop_create_test.go ====================
func TestStopCreationPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, state       string
		locked, running   bool
		opt               StopOptions
		busy, interrupted bool
	}{
		{name: "creating", state: creationCreating, locked: true, running: true, busy: true},
		{name: "force does not cancel", state: creationCreating, locked: true, running: true, opt: StopOptions{Force: true}, busy: true},
		{name: "before qemu", state: creationCreating, locked: true, busy: true},
		{name: "explicit cancel", state: creationCreating, locked: true, running: true, opt: StopOptions{CancelCreate: true}, interrupted: true},
		{name: "explicit force cancel", state: creationCreating, locked: true, running: true, opt: StopOptions{CancelCreate: true, Force: true}, interrupted: true},
		{name: "own shutdown", state: creationCreating, locked: true, running: true, opt: StopOptions{creating: true}},
		{name: "ready", running: true},
		{name: "failed", state: creationFailed, running: true},
		{name: "abandoned create", state: creationCreating, running: true},
		{name: "offline"},
		{name: "cancel offline", state: creationCreating, locked: true, opt: StopOptions{CancelCreate: true}, interrupted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(managerTestRoot(t, 3), nil)
			if err := m.creationAttempt().Set(3, tc.state, "", ""); err != nil {
				t.Fatal(err)
			}
			if tc.locked {
				l, ok, err := win.TryLock(m.lockPath(3, "create"))
				if err != nil || !ok {
					t.Fatalf("create lock: %v %v", ok, err)
				}
				t.Cleanup(l.Unlock)
			}
			// A fresh manager, as in another CLI / MCP / GUI process, must see the protection too.
			m = New(m.Root, nil)
			f := &stopFake{syncOK: true}
			savedScan, savedOps := qemuScan, stopOpsOf
			t.Cleanup(func() { qemuScan, stopOpsOf = savedScan, savedOps })
			scans := 0
			qemuScan = func([]int) map[int]win.Process {
				scans++
				if tc.running {
					return map[int]win.Process{3: {PID: 4242}}
				}
				return map[int]win.Process{}
			}
			stopOpsOf = func(*Manager, context.Context, int, win.Process) stopOps { return f.ops() }
			r, err := m.Stop(context.Background(), 3, tc.opt)
			if tc.busy {
				if r != nil || errs.CodeOf(err) != errs.Busy || scans != 0 || len(f.calls) != 0 {
					t.Fatalf("rejected stop: %+v %v, scans %d, calls %v", r, err, scans, f.calls)
				}
				for _, text := range []string{"等新建做完", "modavd status", "--cancel-create"} {
					if !strings.Contains(errs.As(err).Advice, text) {
						t.Errorf("advice %q lacks %q", errs.As(err).Advice, text)
					}
				}
			} else {
				if err != nil || r.InterruptedCreate != tc.interrupted {
					t.Fatalf("stop: %+v %v", r, err)
				}
				want := []string(nil)
				method := "already_offline"
				if tc.running {
					want, method = []string{"prepare", "home", "sync", "graceful"}, "graceful"
					if tc.opt.Force {
						want, method = []string{"prepare", "sync", "force_kill"}, "force"
					}
				}
				if !slices.Equal(f.calls, want) || r.Method != method {
					t.Fatalf("method %s, calls %v, want %s %v", r.Method, f.calls, method, want)
				}
			}
			if got := m.creationAttempt().Recorded(3); got != tc.state {
				t.Fatalf("stop changed creation metadata: %q", got)
			}
		})
	}
}

// The real shutdown used by create must pass its own guard, without marking the boot as interrupted.
func TestCreateOwnStop(t *testing.T) {
	m, _ := opsTestManager(t)
	h := &createHooks{}
	h.install(t)
	running := true
	createRunning = func(*Manager, int) (bool, error) { return running, nil }
	savedOps := stopOpsOf
	t.Cleanup(func() { stopOpsOf = savedOps })
	qemuScan = func([]int) map[int]win.Process {
		if running {
			return map[int]win.Process{6: {PID: 4242}}
		}
		return map[int]win.Process{}
	}
	f := &stopFake{syncOK: true, onGraceful: func() { running = false }}
	stopOpsOf = func(*Manager, context.Context, int, win.Process) stopOps { return f.ops() }
	createStop = (*Manager).stopAndWait
	i := 6
	info, err := m.Create(context.Background(), CreateRequest{Index: &i, NoBridge: true})
	if err != nil || info.Status != StatusOffline || info.Creation != "" {
		t.Fatalf("create: %+v %v", info, err)
	}
	if !slices.Equal(f.calls, []string{"prepare", "home", "sync", "graceful"}) {
		t.Fatalf("shutdown calls %v", f.calls)
	}
}

func TestCancelCreateCanResume(t *testing.T) {
	m, _ := opsTestManager(t)
	h := &createHooks{}
	h.install(t)
	var stopped *StopResult
	savedOps := stopOpsOf
	t.Cleanup(func() { stopOpsOf = savedOps })
	f := &stopFake{syncOK: true}
	stopOpsOf = func(*Manager, context.Context, int, win.Process) stopOps { return f.ops() }
	h.start = func(m *Manager, ctx context.Context, i int, _ StartOptions) (*StartResult, error) {
		qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{i: {PID: 4242}} }
		var err error
		stopped, err = New(m.Root, nil).Stop(ctx, i, StopOptions{CancelCreate: true})
		if err != nil {
			return nil, err
		}
		qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{} }
		// The boot wait notices that its qemu exited during initialization.
		return nil, errs.New(errs.LaunchFailed, "模拟器在初始化时退出了")
	}
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, NoBridge: true}); errs.CodeOf(err) != errs.LaunchFailed {
		t.Fatalf("interrupted create: %v", err)
	}
	if stopped == nil || !stopped.InterruptedCreate || stopped.Method != "graceful" || !stopped.Synced {
		t.Fatalf("interruption result: %+v", stopped)
	}
	if info, err := m.Info(context.Background(), i); err != nil || info.Status != StatusCreateFailed {
		t.Fatalf("after interruption: %+v %v", info, err)
	}
	h.start = nil
	info, err := m.Create(context.Background(), CreateRequest{Index: &i, Resume: true})
	if err != nil || info.Status != StatusOffline || info.Creation != "" {
		t.Fatalf("resume: %+v %v", info, err)
	}
}

func TestCreateCancellationBetweenBootsAndAtCompletion(t *testing.T) {
	for _, phase := range []string{"before next boot", "final shutdown"} {
		t.Run(phase, func(t *testing.T) {
			m, _ := opsTestManager(t)
			h := &createHooks{}
			h.install(t)
			var stopped *StopResult
			interrupt := func(m *Manager, i int) {
				var err error
				other := New(m.Root, nil)
				targets, err := other.StopTargets(context.Background())
				if err != nil || !slices.Equal(targets, []int{i}) {
					t.Fatalf("targets between boots: %v %v", targets, err)
				}
				stopped, err = other.Stop(context.Background(), targets[0], StopOptions{CancelCreate: true})
				if err != nil {
					t.Fatal(err)
				}
			}
			if phase == "before next boot" {
				h.start = func(m *Manager, ctx context.Context, i int, _ StartOptions) (*StartResult, error) {
					interrupt(m, i)
					// No QEMU is running between bridge boots. A new internal boot must also honor cancellation.
					if _, err := m.Start(ctx, i, StartOptions{creating: true}); errs.CodeOf(err) != errs.Canceled {
						t.Fatalf("another boot after cancellation: %v", err)
					}
					select {
					case <-ctx.Done():
						return nil, ctxErr(ctx)
					case <-time.After(2 * time.Second):
						t.Fatal("creator did not receive cancellation")
					}
					return nil, nil
				}
			} else {
				// The setup / verification succeeded; only its final shutdown is left. It must not erase a late cancel.
				h.onStop = interrupt
			}
			i := 6
			if _, err := m.Create(context.Background(), CreateRequest{Index: &i, NoBridge: true}); errs.CodeOf(err) != errs.Canceled {
				t.Fatalf("create: %v", err)
			}
			if stopped == nil || !stopped.InterruptedCreate || stopped.Method != "already_offline" {
				t.Fatalf("cancel without qemu: %+v", stopped)
			}
			if info, err := m.Info(context.Background(), i); err != nil || info.Status != StatusCreateFailed {
				t.Fatalf("canceled status: %+v %v", info, err)
			}
			if m.creationAttempt().Canceled(i) {
				t.Fatal("cancellation file left after the creator exited")
			}
			// Also recover a file left by a creator that was killed before cleanup.
			if err := os.WriteFile(m.creationAttempt().CancelPath(i), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			h.start, h.onStop = nil, nil
			if info, err := m.Create(context.Background(), CreateRequest{Index: &i, Resume: true}); err != nil || info.Status != StatusOffline {
				t.Fatalf("resume after cancel: %+v %v", info, err)
			}
		})
	}
}

func TestResumePublishedBeforeQemuProbe(t *testing.T) {
	m, _ := opsTestManager(t)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.creationAttempt().Set(i, creationFailed, "old failure", ""); err != nil {
		t.Fatal(err)
	}
	h := &createHooks{}
	h.install(t)
	// Start's own process scan is a real one (qemuScan does not reach it); a real mas_6 on this machine must not be
	// found. The boot is canceled before it would look, so the scan is never asked for.
	savedFind := startFindQemu
	t.Cleanup(func() { startFindQemu = savedFind })
	probed := false
	startFindQemu = func(*Manager, int) (win.Process, bool, error) {
		probed = true
		return win.Process{}, false, nil
	}
	// The error details read the process list too (errorRunning); no real process may change them.
	savedRunning := errorRunning
	t.Cleanup(func() { errorRunning = savedRunning })
	errorRunning = func(*Manager, int) string { return "false" }
	// Only the final idle check may request a snapshot, after the
	// shutdown and the release of the create lock. Keep the scan fake.
	idleScans := 0
	savedList := listQemuProcesses
	t.Cleanup(func() { listQemuProcesses = savedList })
	listQemuProcesses = func() ([]host.Process, error) {
		if h.stopped != 1 || m.lockHeld(i, "create") {
			t.Error("process scan before the canceled resume finished")
		}
		idleScans++
		return nil, errors.New("process snapshot unavailable")
	}
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		// No watcher scheduling is needed: the next boot must synchronously see the marker.
		return m.Start(ctx, i, opt)
	}
	createRunning = func(m *Manager, i int) (bool, error) {
		other := New(m.Root, nil)
		targets, err := other.StopTargets(context.Background())
		if err != nil || !slices.Equal(targets, []int{i}) {
			t.Errorf("resume targets before qemu probe: %v %v", targets, err)
			return false, nil
		}
		stopped, err := other.Stop(context.Background(), i, StopOptions{CancelCreate: true})
		if err != nil || !stopped.InterruptedCreate || stopped.Method != "already_offline" {
			t.Errorf("cancel resume: %+v %v", stopped, err)
		}
		return false, nil
	}
	_, err := m.Create(context.Background(), CreateRequest{Index: &i, Resume: true})
	if errs.CodeOf(err) != errs.Canceled || errs.DetailsOf(err)[errs.InstanceStatus] != "create_failed" ||
		errs.DetailsOf(err)[errs.QemuRunning] != "false" || m.creationAttempt().Canceled(i) {
		t.Fatalf("canceled resume: %v, details %v, marker %v", err, errs.DetailsOf(err), m.creationAttempt().Canceled(i))
	}
	if probed {
		t.Fatal("the boot looked for a qemu before it saw the cancellation")
	}
	if idleScans != 1 {
		t.Fatalf("idle checks after canceled resume: %d, want 1", idleScans)
	}
}

func TestCreatingStartRechecksCancelAfterStopLock(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	stop, ok, err := win.TryLock(m.lockPath(3, "stop"))
	if err != nil || !ok {
		t.Fatalf("stop lock: %v %v", ok, err)
	}
	t.Cleanup(stop.Unlock)
	waiting := make(chan struct{}, 1)
	m.Log = logx.New(func(_ logx.Level, message string) {
		if strings.Contains(message, "正在关机") && strings.Contains(message, "等它做完再继续") {
			select {
			case waiting <- struct{}{}:
			default:
			}
		}
	})
	saved := startFindQemu
	t.Cleanup(func() { startFindQemu = saved })
	probed := false
	startFindQemu = func(*Manager, int) (win.Process, bool, error) {
		probed = true
		return win.Process{}, false, errs.New(errs.Internal, "must not reach qemu probe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := m.Start(ctx, 3, StartOptions{creating: true, NoBridge: true})
		done <- err
	}()
	select {
	case <-waiting:
	case err := <-done:
		t.Fatalf("start did not wait for stop: %v", err)
	case <-ctx.Done():
		t.Fatal("start never reached stop lock")
	}
	// A stop publishes cancellation after Start's entry check. Keep the context
	// live and omit the watcher so the post-lock check must enforce the request.
	if err := os.WriteFile(m.creationAttempt().CancelPath(3), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stop.Unlock()
	if err := <-done; errs.CodeOf(err) != errs.Canceled || probed {
		t.Fatalf("start after cancellation: %v, probed qemu %v", err, probed)
	}
}

func TestCreationBridgeRestartPassesStopGuard(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	if err := m.creationAttempt().Set(3, creationCreating, "", ""); err != nil {
		t.Fatal(err)
	}
	l, ok, err := win.TryLock(m.lockPath(3, "create"))
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	t.Cleanup(l.Unlock)
	savedOps, savedScan := stopOpsOf, qemuScan
	t.Cleanup(func() { stopOpsOf, qemuScan = savedOps, savedScan })
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{3: {PID: 4242}} }
	f := &stopFake{syncOK: true}
	stopOpsOf = func(*Manager, context.Context, int, win.Process) stopOps { return f.ops() }
	// This minimal root has no SDK for the subsequent Start. The shutdown must pass first.
	_, err = m.bridgeRestart(context.Background(), 3, StartOptions{creating: true})
	if err == nil || errs.CodeOf(err) == errs.Busy || !slices.Equal(f.calls, []string{"prepare", "home", "sync", "graceful"}) {
		t.Fatalf("bridge restart: %v, calls %v", err, f.calls)
	}
	if m.creationAttempt().Canceled(3) {
		t.Fatal("internal bridge restart requested external cancellation")
	}
}

func TestFinishCreationWaitsForCancellation(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	if err := m.creationAttempt().Set(3, creationCreating, "", ""); err != nil {
		t.Fatal(err)
	}
	stop, ok, err := win.TryLock(m.lockPath(3, "stop"))
	if err != nil || !ok {
		t.Fatalf("stop lock: %v %v", ok, err)
	}
	t.Cleanup(stop.Unlock)
	waiting := make(chan struct{}, 1)
	m.Log = logx.New(func(_ logx.Level, message string) {
		if strings.Contains(message, "等它做完再继续") {
			waiting <- struct{}{}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- m.creationAttempt().Finish(ctx, 3) }()
	select {
	case <-waiting:
	case err := <-done:
		t.Fatalf("completion passed a running stop: %v", err)
	case <-ctx.Done():
		t.Fatal("completion never tried the stop lock")
	}
	if err := os.WriteFile(m.creationAttempt().CancelPath(3), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stop.Unlock()
	if err := <-done; errs.CodeOf(err) != errs.Canceled || m.creationAttempt().Recorded(3) != creationCreating {
		t.Fatalf("late cancellation erased by completion: %v, state %q", err, m.creationAttempt().Recorded(3))
	}
}

func TestDeleteClearsStaleCancelAndLocks(t *testing.T) {
	const index = 3
	m := New(managerTestRoot(t, index), nil)
	staleFiles := []string{
		m.creationAttempt().CancelPath(index),
		m.lockPath(index, "overlaymark"),
		m.lockPath(index, "crash-copy"),
	}
	for _, path := range staleFiles {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Delete(context.Background(), index); err != nil {
		t.Fatal(err)
	}
	for _, path := range staleFiles {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("stat %s after deletion: got %v, want not exist", path, err)
		}
	}
}

func TestStopTargetsIncludesOnlyActiveCreationsAndQemu(t *testing.T) {
	m := New(managerTestRoot(t, 0, 1, 2, 3, 4, 6, 7), nil)
	for i, state := range map[int]string{1: creationCreating, 2: creationCreating, 3: creationFailed, 4: creationCreating, 6: creationFailed} {
		if err := m.creationAttempt().Set(i, state, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	// 1 is between boots; 2 is also running; 4 is a killed creator's stale state.
	// A create lock without creating metadata (7) does not publish an attempt.
	for _, i := range []int{1, 2, 7} {
		l, ok, err := win.TryLock(m.lockPath(i, "create"))
		if err != nil || !ok {
			t.Fatalf("create lock %d: %v %v", i, ok, err)
		}
		t.Cleanup(l.Unlock)
	}
	savedScan, savedBooted := qemuScan, statusBooted
	t.Cleanup(func() { qemuScan, statusBooted = savedScan, savedBooted })
	scans := 0
	qemuScan = func(indexes []int) map[int]win.Process {
		scans++
		if !slices.Equal(indexes, []int{0, 1, 2, 3, 4, 6, 7}) {
			t.Errorf("scan indexes %v", indexes)
		}
		return map[int]win.Process{2: {PID: 4242}, 3: {PID: 4243}, 9: {PID: 4249}}
	}
	statusBooted = func(*Manager, context.Context, int) (bool, bool) {
		t.Fatal("stop target discovery called adb")
		return false, false
	}
	targets, err := m.StopTargets(context.Background())
	if err != nil || !slices.Equal(targets, []int{1, 2, 3}) || scans != 1 {
		t.Fatalf("targets %v, scans %d, error %v", targets, scans, err)
	}
}

// A launcher that is still alive without a registered qemu makes the instance a stop target: stop --all must report
// the same uncertain shutdown as a single stop instead of skipping it. This test process stands in for the launcher.
func TestStopTargetsIncludesUnregisteredLiveLauncher(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	me, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Skip("cannot find this process")
	}
	saved := qemuScan
	qemuScan = func([]int) map[int]host.Process { return nil }
	t.Cleanup(func() { qemuScan = saved })

	if err := m.writeSetupMarker(3, setupMarker{EmulatorPID: me.PID, EmulatorCreated: me.Created}); err != nil {
		t.Fatal(err)
	}
	if targets, err := m.StopTargets(context.Background()); err != nil || !slices.Equal(targets, []int{3}) {
		t.Fatalf("live launcher: targets %v, error %v", targets, err)
	}
	if _, err := m.Stop(context.Background(), 3, StopOptions{}); errs.CodeOf(err) != errs.Timeout {
		t.Fatalf("single stop with a live launcher: %v", err)
	}

	// Without the creation time the marker is not an identity to act on.
	if err := m.writeSetupMarker(3, setupMarker{EmulatorPID: me.PID}); err != nil {
		t.Fatal(err)
	}
	if targets, err := m.StopTargets(context.Background()); err != nil || len(targets) != 0 {
		t.Fatalf("launcher without creation time: targets %v, error %v", targets, err)
	}

	// Gone: not a target either.
	if err := m.writeSetupMarker(3, setupMarker{EmulatorPID: 0xFFFFFFF0, EmulatorCreated: 1}); err != nil {
		t.Fatal(err)
	}
	if targets, err := m.StopTargets(context.Background()); err != nil || len(targets) != 0 {
		t.Fatalf("launcher gone: targets %v, error %v", targets, err)
	}
}

func TestStopTargetCreationEndsBeforeStop(t *testing.T) {
	for _, state := range []string{"ready", "failed", "exited"} {
		t.Run(state, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := 3
			if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
				t.Fatal(err)
			}
			if err := m.creationAttempt().Set(i, creationCreating, "", ""); err != nil {
				t.Fatal(err)
			}
			l, ok, err := win.TryLock(m.lockPath(i, "create"))
			if err != nil || !ok {
				t.Fatalf("create lock: %v %v", ok, err)
			}
			t.Cleanup(l.Unlock)
			targets, err := m.StopTargets(context.Background())
			if err != nil || !slices.Equal(targets, []int{i}) {
				t.Fatalf("active target: %v %v", targets, err)
			}
			switch state {
			case "ready":
				err = m.creationAttempt().Finish(context.Background(), i)
			case "failed":
				err = m.creationAttempt().Set(i, creationFailed, "setup failed", "")
			}
			l.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			stopped, err := m.Stop(context.Background(), targets[0], StopOptions{CancelCreate: true})
			if err != nil || stopped.InterruptedCreate || stopped.Method != "already_offline" || m.creationAttempt().Canceled(i) {
				t.Fatalf("stale creation target: %+v %v, marker %v", stopped, err, m.creationAttempt().Canceled(i))
			}
		})
	}
}

// ==================== stop_record_windows_test.go ====================
// withBeforeShutdown is f's side effects plus a beforeShutdown that is recorded in f.calls (as "before_shutdown") and
// then runs step (nil: returns at once); budget receives its budget. entered is closed once that record is written.
// With a step (one that may hang and be left behind), HOME first waits for entered: the record is written on the
// step's goroutine, and without that sync the fake's later writes and the test's reads would race with it (go test
// -race). A test that reads f after a stop that sent no HOME waits for entered itself.
func withBeforeShutdown(f *stopFake, budget *time.Duration, step func()) (ops stopOps, entered <-chan struct{}) {
	ops = f.ops()
	in := make(chan struct{})
	ops.BeforeShutdown = func(b time.Duration) {
		f.calls = append(f.calls, "before_shutdown")
		if f.at == nil {
			f.at = map[string]time.Time{}
		}
		f.at["before_shutdown"] = time.Now()
		*budget = b
		close(in)
		if step != nil {
			step()
		}
	}
	if step != nil {
		home := ops.Home
		ops.Home = func(d time.Duration) (bool, string) {
			<-in
			return home(d)
		}
	}
	return ops, in
}

// waitEntered fails the test when the step was not entered within a second.
func waitEntered(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("beforeShutdown was not called")
	}
}

func runStopOps(ctx context.Context, force bool, ops stopOps) (string, bool, error, []string) {
	c := &logx.Collector{}
	method, synced, err := runStop(ctx, logx.New(c.Sink()), 3, force, time.Now(), ops)
	return method, synced, err, c.Messages()
}

// The normal path records before HOME (the game still in front), with the budget for a prepare that took no time;
// Force, an unusable private adb and the launching path never do.
func TestRunStopBeforeShutdownPaths(t *testing.T) {
	var budget time.Duration
	f := &stopFake{syncOK: true}
	ops, _ := withBeforeShutdown(f, &budget, nil)
	method, synced, err, warns := runStopOps(context.Background(), false, ops)
	if err != nil || method != "graceful" || !synced || len(warns) != 0 {
		t.Fatalf("normal: %s %v %v %q", method, synced, err, warns)
	}
	if got := strings.Join(f.calls, ","); got != "prepare,before_shutdown,home,sync,graceful" {
		t.Fatalf("normal: calls %s", got)
	}
	if budget > emudiag.BeforeShutdownMax || budget < emudiag.BeforeShutdownMax-500*time.Millisecond {
		t.Fatalf("normal: budget %v", budget)
	}

	f = &stopFake{syncOK: true}
	ops, _ = withBeforeShutdown(f, &budget, nil)
	if _, _, err, _ := runStopOps(context.Background(), true, ops); err != nil || slices.Contains(f.calls, "before_shutdown") {
		t.Fatalf("force: %v %v", err, f.calls)
	}

	f = &stopFake{problem: "私有 adb server（端口 20050）4 秒内没起来"}
	ops, _ = withBeforeShutdown(f, &budget, nil)
	if _, _, err, _ := runStopOps(context.Background(), false, ops); err != nil || slices.Contains(f.calls, "before_shutdown") {
		t.Fatalf("console: %v %v", err, f.calls)
	}

	f = &stopFake{}
	ops, _ = withBeforeShutdown(f, &budget, nil)
	if _, _, err := runLaunchingStop(context.Background(), logx.Nop(), 3, 13*time.Second, ops); err != nil ||
		slices.Contains(f.calls, "before_shutdown") {
		t.Fatalf("launching: %v %v", err, f.calls)
	}
}

// A step that hangs costs at most its budget + grace: the stop goes on with HOME, the sync and the shutdown, the same
// method and no warning, and Android's window is shorter only by that.
func TestRunStopBeforeShutdownHangs(t *testing.T) {
	savedMax, savedGrace := emudiag.BeforeShutdownMax, emudiag.BeforeShutdownGrace
	t.Cleanup(func() { emudiag.BeforeShutdownMax, emudiag.BeforeShutdownGrace = savedMax, savedGrace })
	emudiag.BeforeShutdownMax, emudiag.BeforeShutdownGrace = 1100*time.Millisecond, 200*time.Millisecond

	release := make(chan struct{})
	defer close(release)
	var budget time.Duration
	f := &stopFake{syncOK: true}
	ops, _ := withBeforeShutdown(f, &budget, func() { <-release })
	started := time.Now()
	method, synced, err, warns := runStopOps(context.Background(), false, ops)
	if err != nil || method != "graceful" || !synced || len(warns) != 0 {
		t.Fatalf("got %s %v %v %q", method, synced, err, warns)
	}
	if got := strings.Join(f.calls, ","); got != "prepare,before_shutdown,home,sync,graceful" {
		t.Fatalf("calls %s", got)
	}
	if d := f.at["home"].Sub(started); d < 1300*time.Millisecond || d > 2500*time.Millisecond {
		t.Fatalf("HOME %v after the first look", d)
	}
	if f.window > gracefulDeadline-1300*time.Millisecond || f.window < gracefulDeadline-3*time.Second {
		t.Fatalf("graceful window %v", f.window)
	}

	// a cancel while it runs: no HOME, no shutdown
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	f = &stopFake{syncOK: true}
	ops, entered := withBeforeShutdown(f, &budget, func() { <-release })
	_, _, err, _ = runStopOps(ctx, false, ops)
	waitEntered(t, entered)
	if err == nil || strings.Join(f.calls, ",") != "prepare,before_shutdown" {
		t.Fatalf("canceled: %v %v", err, f.calls)
	}
}

// The real side effects send the two fixed command lines to the instance on the private server.
func TestStopOpsBeforeShutdownCommands(t *testing.T) {
	r, log := portPlanRoot(t)
	m := New(r, logx.Nop())
	m.ADB.Exec = fakeAdbInProcess // as in TestStopOpsShutdownCommands: both commands share 3 s
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	ops := m.stopOpsFor(context.Background(), 6, win.Process{PID: 0xFFFFFFFC})
	ops.BeforeShutdown(3 * time.Second)
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var cmds []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			t.Fatalf("fake adb log line %q: %v", line, err)
		}
		all := strings.Join(args, " ")
		if !strings.Contains(all, "-s emulator-21060 ") || !strings.HasPrefix(all, fmt.Sprintf("-P %d ", r.AdbServerPort())) {
			t.Errorf("adb %q: not instance 6 on the private server", args)
		}
		if i := slices.Index(args, "shell"); i >= 0 {
			cmds = append(cmds, strings.Join(args[i+1:], " "))
		}
	}
	if !slices.Equal(cmds, []string{hgDownloadCommand, clocksourceKernelCommand}) {
		t.Fatalf("shell commands %q", cmds)
	}
}

// ==================== stop_test.go ====================
// stopFake records the steps runStop takes.
type stopFake struct {
	problem      string // prepare's answer
	adbState     string // prepare's state
	homeApp      bool   // home sent an app home
	homeFailure  string // home's command failed
	gracefulWhy  string // graceful's answer
	syncOK       bool
	syncOKs      []bool // the answers of successive syncs, when they differ (the last one repeats); else syncOK
	killErr      error
	aliveAfter   bool  // qemu still runs after the console kill
	forceKillErr error // forceKill's answer (qemu still runs after the terminate)
	onGraceful   func()
	onSync       func()
	onKill       func() // runs inside consoleKill
	calls        []string
	syncTimeout  time.Duration   // the last sync's
	syncTimeouts []time.Duration // every sync's, in order
	window       time.Duration   // graceful's
	homeTimeout  time.Duration
	at           map[string]time.Time // when each step was called (the last time)
	killTimeout  time.Duration
	forceKillFor time.Duration
}

func (f *stopFake) ops() stopOps {
	call := func(name string) {
		f.calls = append(f.calls, name)
		if f.at == nil {
			f.at = map[string]time.Time{}
		}
		f.at[name] = time.Now()
	}
	return stopOps{
		Prepare: func() (string, string) { call("prepare"); return f.adbState, f.problem },
		Home: func(d time.Duration) (bool, string) {
			call("home")
			f.homeTimeout = d
			return f.homeApp && f.homeFailure == "", f.homeFailure
		},
		Graceful: func(window time.Duration) string {
			call("graceful")
			f.window = window
			if f.onGraceful != nil {
				f.onGraceful()
			}
			return f.gracefulWhy
		},
		Sync: func(d time.Duration) (bool, string) {
			call("sync")
			f.syncTimeout = d
			f.syncTimeouts = append(f.syncTimeouts, d)
			if f.onSync != nil {
				f.onSync()
			}
			ok := f.syncOK
			if len(f.syncOKs) > 0 {
				ok = f.syncOKs[0]
				if len(f.syncOKs) > 1 {
					f.syncOKs = f.syncOKs[1:]
				}
			}
			if ok {
				return true, ""
			}
			return false, "error: closed"
		},
		ConsoleKill: func(d time.Duration) error {
			f.calls = append(f.calls, "console_kill")
			f.killTimeout = d
			if f.onKill != nil {
				f.onKill()
			}
			return f.killErr
		},
		Alive: func() bool { f.calls = append(f.calls, "alive"); return f.aliveAfter },
		ForceKill: func(d time.Duration) error {
			f.calls = append(f.calls, "force_kill")
			f.forceKillFor = d
			return f.forceKillErr
		},
	}
}

func runStopFake(t *testing.T, ctx context.Context, force bool, f *stopFake) (string, bool, error, []string) {
	t.Helper()
	return runStopFakeAt(t, ctx, force, time.Now(), f)
}

// runStopFakeAt is runStopFake with the first look for qemu at started (the graceful path's limits count from it).
func runStopFakeAt(t *testing.T, ctx context.Context, force bool, started time.Time, f *stopFake) (string, bool, error, []string) {
	t.Helper()
	c := &logx.Collector{}
	method, synced, err := runStop(ctx, logx.New(c.Sink()), 3, force, started, f.ops())
	return method, synced, err, c.Messages()
}

// The graceful path syncs before the shutdown command (ModAVD/ModAVD#88: once Android shuts down, adbd is gone and a
// later sync gets "device offline"), and Android then has until gracefulDeadline after the first look.
func TestRunStopGraceful(t *testing.T) {
	f := &stopFake{syncOK: true}
	method, synced, err, warns := runStopFake(t, context.Background(), false, f)
	if err != nil || method != "graceful" || !synced || len(warns) != 0 {
		t.Fatalf("got %s %v %v %v", method, synced, err, warns)
	}
	if got := strings.Join(f.calls, ","); got != "prepare,home,sync,graceful" {
		t.Fatalf("calls = %s", got)
	}
	if !slices.Equal(f.syncTimeouts, []time.Duration{shutdownSyncTimeout}) {
		t.Fatalf("sync timeouts %v", f.syncTimeouts)
	}
	if f.window > gracefulDeadline || f.window < gracefulDeadline-time.Second {
		t.Fatalf("graceful window %v, want about %v", f.window, gracefulDeadline)
	}
	// the window counts from the first look: 5 s spent before the command (starting the private server, the sync)
	// leave Android 5 s less
	f = &stopFake{syncOK: true}
	if _, _, err, _ := runStopFakeAt(t, context.Background(), false, time.Now().Add(-5*time.Second), f); err != nil ||
		f.window > gracefulDeadline-5*time.Second || f.window < gracefulDeadline-6*time.Second {
		t.Fatalf("graceful window %v 5 s after the first look (%v)", f.window, err)
	}
	if f.homeTimeout != homeTimeout {
		t.Fatalf("home timeout %v", f.homeTimeout)
	}
}

// An app in the foreground goes home before the sync and gets homeWait first, which Android's window then lacks; the
// home screen in front costs no wait; a failed HOME is a warning; a cancel during the wait sends no shutdown.
func TestRunStopSendsAppHome(t *testing.T) {
	saved := homeWait
	t.Cleanup(func() { homeWait = saved })
	homeWait = 300 * time.Millisecond

	f := &stopFake{homeApp: true, syncOK: true}
	method, _, err, warns := runStopFake(t, context.Background(), false, f)
	if err != nil || method != "graceful" || len(warns) != 0 || strings.Join(f.calls, ",") != "prepare,home,sync,graceful" {
		t.Fatalf("app: %s %v %q %v", method, err, warns, f.calls)
	}
	if d := f.at["sync"].Sub(f.at["home"]); d < homeWait {
		t.Fatalf("app: synced %v after HOME, want at least %v", d, homeWait)
	}
	if f.window > gracefulDeadline-homeWait {
		t.Fatalf("app: graceful window %v after waiting %v", f.window, homeWait)
	}

	f = &stopFake{syncOK: true}
	if _, _, err, _ := runStopFake(t, context.Background(), false, f); err != nil || f.at["sync"].Sub(f.at["home"]) >= homeWait {
		t.Fatalf("home screen: waited %v (%v)", f.at["sync"].Sub(f.at["home"]), err)
	}

	f = &stopFake{homeFailure: "返回码 1: error: closed", syncOK: true}
	method, _, err, warns = runStopFake(t, context.Background(), false, f)
	if err != nil || method != "graceful" || len(warns) != 1 ||
		warns[0] != "ModAVD 实例 3 关机前按 HOME 失败，照常关机: 返回码 1: error: closed" ||
		f.at["sync"].Sub(f.at["home"]) >= homeWait {
		t.Fatalf("failed: %s %v %q", method, err, warns)
	}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	f = &stopFake{homeApp: true, syncOK: true}
	if _, _, err, _ := runStopFake(t, ctx, false, f); errs.CodeOf(err) != errs.Canceled || strings.Join(f.calls, ",") != "prepare,home" {
		t.Fatalf("canceled: %v %v", err, f.calls)
	}
}

func TestRunStopDownloadDiskRelease(t *testing.T) {
	saved := homeWait
	t.Cleanup(func() { homeWait = saved })
	homeWait = 20 * time.Millisecond
	f := &stopFake{homeApp: true, syncOK: true, gracefulWhy: "timeout"}
	ops := f.ops()
	ops.ReleaseDownloadDisk = func(timeout time.Duration) {
		if timeout != 2*time.Second || time.Since(f.at["home"]) < homeWait {
			t.Fatalf("release timeout %v, %v after HOME", timeout, time.Since(f.at["home"]))
		}
		f.calls = append(f.calls, "release")
	}
	method, synced, err, _ := runStopOps(context.Background(), false, ops)
	if err != nil || method != "sync_kill" || !synced ||
		strings.Join(f.calls, ",") != "prepare,home,release,sync,graceful,sync,console_kill,alive" {
		t.Fatalf("fallback: %s %v %v %v", method, synced, err, f.calls)
	}

	short, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	canceled, stop := context.WithCancel(context.Background())
	stop()
	for _, tc := range []struct {
		ctx     context.Context
		elapsed time.Duration
		force   bool
	}{
		{context.Background(), 7 * time.Second, false},
		{context.Background(), 0, true},
		{short, 0, false},
		{canceled, 0, false},
	} {
		f = &stopFake{syncOK: true}
		ops = f.ops()
		ops.ReleaseDownloadDisk = func(time.Duration) { t.Fatalf("unexpected release: %+v", tc) }
		_, _, err = runStop(tc.ctx, logx.Nop(), 3, tc.force, time.Now().Add(-tc.elapsed), ops)
		if !slices.Contains(f.calls, "sync") || (err != nil) != (tc.ctx.Err() != nil) {
			t.Fatalf("stop %+v: %v %v", tc, f.calls, err)
		}
	}
}

// A failed sync before the shutdown command is a warning; the shutdown goes ahead.
func TestRunStopSyncBeforeShutdownFails(t *testing.T) {
	f := &stopFake{}
	method, synced, err, warns := runStopFake(t, context.Background(), false, f)
	if err != nil || method != "graceful" || !synced {
		t.Fatalf("got %s %v %v", method, synced, err)
	}
	if got := strings.Join(f.calls, ","); got != "prepare,home,sync,graceful" {
		t.Fatalf("calls = %s", got)
	}
	if len(warns) != 1 || warns[0] != "ModAVD 实例 3 发关机命令前 sync 失败，照常关机: error: closed" {
		t.Fatalf("warnings = %q", warns)
	}
}

func TestRunStopFallbackSyncKill(t *testing.T) {
	f := &stopFake{gracefulWhy: "24 秒内没有自己退出", syncOK: true}
	// the graceful shutdown ran until its deadline
	method, synced, err, warns := runStopFakeAt(t, context.Background(), false, time.Now().Add(-gracefulDeadline), f)
	if err != nil || method != "sync_kill" || !synced {
		t.Fatalf("got %s %v %v", method, synced, err)
	}
	if got := strings.Join(f.calls, ","); got != "prepare,home,sync,graceful,sync,console_kill,alive" {
		t.Fatalf("calls = %s", got)
	}
	if !slices.Equal(f.syncTimeouts, []time.Duration{shutdownSyncTimeout, fallbackSyncTimeout}) {
		t.Fatalf("sync timeouts %v", f.syncTimeouts)
	}
	// what stopBudget leaves after the deadline and the terminate wait: 28 - 24 - 1
	if want := stopBudget - gracefulDeadline - fallbackForceKillWait; f.killTimeout > want || f.killTimeout < want-time.Second {
		t.Fatalf("kill timeout %v, want about %v", f.killTimeout, want)
	}
	if len(warns) != 1 || warns[0] != "ModAVD 实例 3 正常关机没成（24 秒内没有自己退出），退回 sync + 控制台 kill" {
		t.Fatalf("warnings = %q", warns)
	}
}

// Synced on the fallback: the sync before the shutdown command counts, so a fallback whose own sync only gets "device
// offline" (adbd gone, ModAVD/ModAVD#88) still reports synced.
func TestRunStopFallbackSynced(t *testing.T) {
	for _, c := range []struct {
		name    string
		oks     []bool // the sync before the shutdown command, the fallback's
		synced  bool
		warning string
	}{
		{"before the command only", []bool{true, false}, true, "关机前 sync 失败，照常关机: error: closed"},
		{"the fallback's only", []bool{false, true}, true, "发关机命令前 sync 失败，照常关机: error: closed"},
		{"neither", []bool{false, false}, false, "发关机命令前 sync 失败"},
	} {
		f := &stopFake{gracefulWhy: "24 秒内没有自己退出", syncOKs: c.oks}
		method, synced, err, warns := runStopFakeAt(t, context.Background(), false, time.Now().Add(-gracefulDeadline), f)
		if err != nil || method != "sync_kill" || synced != c.synced || !strings.Contains(strings.Join(warns, "\n"), c.warning) {
			t.Errorf("%s: %s synced %v %v %q", c.name, method, synced, err, warns)
		}
	}
}

func TestRunStopFallbackTerminate(t *testing.T) {
	f := &stopFake{gracefulWhy: "24 秒内没有自己退出", killErr: errors.New("连不上控制台 20030"), aliveAfter: true}
	method, synced, err, warns := runStopFakeAt(t, context.Background(), false, time.Now().Add(-gracefulDeadline), f)
	if err != nil || method != "sync_kill+terminate" || synced {
		t.Fatalf("got %s %v %v", method, synced, err)
	}
	if got := strings.Join(f.calls, ","); got != "prepare,home,sync,graceful,sync,console_kill,alive,force_kill" {
		t.Fatalf("calls = %s", got)
	}
	if f.forceKillFor != fallbackForceKillWait {
		t.Fatalf("force kill wait %v", f.forceKillFor)
	}
	// sync before the command failed, graceful failed, sync failed, console kill failed, did not exit
	if len(warns) != 5 || !strings.Contains(warns[0], "发关机命令前 sync 失败，照常关机: error: closed") ||
		!strings.Contains(warns[2], "关机前 sync 失败，照常关机: error: closed") ||
		warns[3] != "实例 3 控制台 kill 失败，改为强制结束: 连不上控制台 20030" ||
		warns[4] != "ModAVD 实例 3 未在 3 秒内退出，强制结束" {
		t.Fatalf("warnings = %q", warns)
	}
}

// The graceful path's limits stay within stopBudget, whatever starting the private server, HOME (and the wait after
// it) and the sync before the shutdown command take (at most adbServerStartOnClose, homeTimeout + homeWait,
// shutdownSyncTimeout): Android gets until gracefulDeadline, at least 14 s, and the fallback (sync, console kill,
// terminate wait) fits in the rest.
func TestGracefulBudget(t *testing.T) {
	if homeWait != 2*time.Second {
		t.Fatalf("homeWait = %v; check the shutdown constants in manager.go", homeWait)
	}
	for _, c := range []struct{ elapsed, want time.Duration }{
		{0, gracefulDeadline},
		{6 * time.Second, 18 * time.Second},
		{10 * time.Second, 14 * time.Second},
		{gracefulDeadline + time.Second, 0},
	} {
		if got := gracefulWindow(c.elapsed); got != c.want {
			t.Errorf("gracefulWindow(%v) = %v, want %v", c.elapsed, got, c.want)
		}
	}
	for _, c := range []struct{ elapsed, want time.Duration }{
		{0, fallbackKillMax},
		{gracefulDeadline, 3 * time.Second},                       // its sync failed at once (adbd gone)
		{gracefulDeadline + fallbackSyncTimeout, fallbackKillMin}, // its sync took all its time
		{stopBudget, fallbackKillMin},
	} {
		if got := fallbackKillTimeout(c.elapsed); got != c.want {
			t.Errorf("fallbackKillTimeout(%v) = %v, want %v", c.elapsed, got, c.want)
		}
	}
	worstBefore := adbServerStartOnClose + homeTimeout + homeWait + shutdownSyncTimeout
	for before := time.Duration(0); before <= worstBefore; before += 250 * time.Millisecond {
		window := gracefulWindow(before)
		if window < 14*time.Second {
			t.Errorf("%v before the shutdown command: Android gets %v", before, window)
		}
		for sync := time.Duration(0); sync <= fallbackSyncTimeout; sync += 250 * time.Millisecond {
			fallback := before + window + sync
			if total := fallback + fallbackKillTimeout(fallback) + fallbackForceKillWait; total > stopBudget {
				t.Errorf("%v before the command, fallback sync %v: %v in all", before, sync, total)
			}
		}
	}
}

// The real side effects send what the graceful path is about: HOME (guestHomeScript), `sync`, then svc power shutdown
// (Android's own shutdown, as shell; not su + sys.powerctl), all to the instance on the private server.
func TestStopOpsShutdownCommands(t *testing.T) {
	r, log := portPlanRoot(t)
	m := New(r, logx.Nop())
	m.ADB.Exec = fakeAdbInProcess // HOME and sync have 2 s each, which starting a process can use up on a busy machine
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	gone := win.Process{PID: 0xFFFFFFFC} // an unused PID: qemu has exited
	ops := m.stopOpsFor(context.Background(), 6, gone)
	if sent, failure := ops.Home(homeTimeout); sent || failure != "" {
		t.Fatalf("home screen in front: sent %v, %q", sent, failure)
	}
	ops.ReleaseDownloadDisk(downloadDiskReleaseTimeout) // no disk: no extra command
	t.Setenv(fakeAdbHomeEnv, "dldisk\r\napp")
	if sent, failure := ops.Home(homeTimeout); !sent || failure != "" {
		t.Fatalf("app in front: sent %v, %q", sent, failure)
	}
	// An old script or a busy disk may reject release. The original sync and shutdown must still work.
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		code := fakeAdbInProcess(ctx, args, out, stderr)
		if slices.Contains(args, downloadDiskReleaseCommand()) {
			return 2
		}
		return code
	}
	ops.ReleaseDownloadDisk(downloadDiskReleaseTimeout)
	m.ADB.Exec = fakeAdbInProcess
	if ok, out := ops.Sync(shutdownSyncTimeout); !ok {
		t.Fatalf("sync: %s", out)
	}
	if why := ops.Graceful(5 * time.Second); why != "" {
		t.Fatalf("graceful: %s", why)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var cmds []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			t.Fatalf("fake adb log line %q: %v", line, err)
		}
		all := strings.Join(args, " ")
		if !strings.Contains(all, "-s emulator-21060 ") || !strings.HasPrefix(all, fmt.Sprintf("-P %d ", r.AdbServerPort())) {
			t.Errorf("adb %q: not instance 6 on the private server", args)
		}
		if i := slices.Index(args, "shell"); i >= 0 {
			cmds = append(cmds, strings.Join(args[i+1:], " "))
		}
	}
	if !slices.Equal(cmds, []string{guestHomeScript, guestHomeScript, downloadDiskReleaseCommand(), "sync", "svc power shutdown"}) {
		t.Fatalf("shell commands %q", cmds)
	}
}

// The new engine has a download disk too: HOME probes it, the release goes out before sync when there is one, and a
// release the guest rejects does not keep sync and the shutdown from going out.
func TestStopOpsShutdownCommandsNext(t *testing.T) {
	r, log := portPlanRoot(t)
	m := New(r, logx.Nop())
	m.ADB.Exec = fakeAdbInProcess // as in TestStopOpsShutdownCommands
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	markInstanceEngine(t, m, six, engine.Next)
	gone := win.Process{PID: 0xFFFFFFFC} // an unused PID: qemu has exited
	ops := m.stopOpsFor(context.Background(), six, gone)
	if sent, failure := ops.Home(homeTimeout); sent || failure != "" {
		t.Fatalf("home screen in front: sent %v, %q", sent, failure)
	}
	ops.ReleaseDownloadDisk(downloadDiskReleaseTimeout) // no disk: no extra command
	t.Setenv(fakeAdbHomeEnv, "dldisk\r\napp")
	if sent, failure := ops.Home(homeTimeout); !sent || failure != "" {
		t.Fatalf("app in front: sent %v, %q", sent, failure)
	}
	ops.ReleaseDownloadDisk(downloadDiskReleaseTimeout)
	// An old script or a busy disk may reject release. The original sync and shutdown must still work.
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		code := fakeAdbInProcess(ctx, args, out, stderr)
		if slices.Contains(args, downloadDiskReleaseCommand()) {
			return 2
		}
		return code
	}
	ops.ReleaseDownloadDisk(downloadDiskReleaseTimeout)
	m.ADB.Exec = fakeAdbInProcess
	if ok, out := ops.Sync(shutdownSyncTimeout); !ok {
		t.Fatalf("sync: %s", out)
	}
	if why := ops.Graceful(5 * time.Second); why != "" {
		t.Fatalf("graceful: %s", why)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var cmds []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			t.Fatalf("fake adb log line %q: %v", line, err)
		}
		all := strings.Join(args, " ")
		if !strings.Contains(all, "-s emulator-21060 ") || !strings.HasPrefix(all, fmt.Sprintf("-P %d ", r.AdbServerPort())) {
			t.Errorf("adb %q: not instance 6 on the private server", args)
		}
		if i := slices.Index(args, "shell"); i >= 0 {
			cmds = append(cmds, strings.Join(args[i+1:], " "))
		}
	}
	if !slices.Equal(cmds, []string{guestHomeScript, guestHomeScript, downloadDiskReleaseCommand(), downloadDiskReleaseCommand(), "sync", "svc power shutdown"}) {
		t.Fatalf("shell commands %q", cmds)
	}
}

// svc power shutdown's exit code (measured: adb exits 255 about 2.4 s after it, when the shutdown ends adbd): anything
// but 0 waits for qemu to the end of the window; 0 is followed by the probe, and only a guest that answers it normally
// without a shutdown property starts the fallback at once (ModAVD/ModAVD#291). Through the real side effects and the
// fake adb: the probe goes to the instance on the private server.
func TestStopOpsShutdownExitCode(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, logx.Nop())
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	running, ok := win.FindProcess(uint32(os.Getpid())) // a qemu that does not exit
	if !ok {
		t.Fatal("cannot read our own process")
	}
	ops := m.stopOpsFor(context.Background(), 6, running)
	const window = 800 * time.Millisecond // four of the five calls wait it out

	// 255: adbd goes away with the shutdown, so the probe fails too, and qemu is waited for to the end of the window
	t.Setenv(fakeAdbSvcExitEnv, "255")
	t.Setenv(fakeAdbProbeEnv, "error: closed\n")
	t.Setenv(fakeAdbProbeExitEnv, "255")
	began := time.Now()
	why := ops.Graceful(window)
	if took := time.Since(began); took < window || why != "1 秒内没有自己退出" {
		t.Errorf("exit 255: %q after %v, want the whole %v", why, took, window)
	}

	// 0, and the guest answers the probe normally: no shutdown under way; the window (800 ms) has no room for a resend
	// pause (shutdownResendGap), so the fallback starts at once
	t.Setenv(fakeAdbSvcExitEnv, "0")
	t.Setenv(fakeAdbProbeEnv, "req=\nctl=\n"+shutdownProbeEnd+"\n")
	t.Setenv(fakeAdbProbeExitEnv, "0")
	began = time.Now()
	why = ops.Graceful(window)
	if took := time.Since(began); took >= window || !strings.HasPrefix(why, "关机命令自己返回了，客体照常应答、没有关机的迹象，安卓没有开始关机") {
		t.Errorf("exit 0, guest not shutting down: %q after %v, want it at once", why, took)
	}

	// exit 0 while Android is in its low-level shutdown: wait for qemu as for any other code
	for name, probe := range map[string]struct{ out, code string }{
		"powerctl set":   {"req=0userrequested\nctl=shutdown,userrequested\n" + shutdownProbeEnd + "\n", "0"},
		"adbd gone":      {"error: closed\n", "255"},
		"cut short":      {"req=\n", "0"},
		"device offline": {"error: device offline\n", "1"},
	} {
		t.Setenv(fakeAdbProbeEnv, probe.out)
		t.Setenv(fakeAdbProbeExitEnv, probe.code)
		began = time.Now()
		why = ops.Graceful(window)
		if took := time.Since(began); took < window || why != "1 秒内没有自己退出" {
			t.Errorf("exit 0, %s: %q after %v, want the whole %v", name, why, took, window)
		}
	}
}

func probeOut(req, ctl string) adb.Result {
	return adb.Result{Out: "req=" + req + "\nctl=" + ctl + "\n" + shutdownProbeEnd}
}

// setResend sets shutdownResends / shutdownResendGap for the test.
func setResend(t *testing.T, resends int, gap time.Duration) {
	t.Helper()
	oldResends, oldGap := shutdownResends, shutdownResendGap
	shutdownResends, shutdownResendGap = resends, gap
	t.Cleanup(func() { shutdownResends, shutdownResendGap = oldResends, oldGap })
}

// The real side effects send it again too: a command that the guest killed at once (rc 137, fake adb exit code) is
// followed by the probe and the same command again, all to the instance on the private server.
func TestStopOpsShutdownResend(t *testing.T) {
	r, log := portPlanRoot(t)
	m := New(r, logx.Nop())
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	running, ok := win.FindProcess(uint32(os.Getpid())) // a qemu that does not exit
	if !ok {
		t.Fatal("cannot read our own process")
	}
	setResend(t, 2, 50*time.Millisecond)
	t.Setenv(fakeAdbSvcExitEnv, "137")
	ops := m.stopOpsFor(context.Background(), 6, running)
	if err := os.Remove(log); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	// The last resend requires shutdownResendMinLeft after four real adb
	// process launches and two pauses. Give those launches their own budget.
	// TestGracefulShutdownResendNeedsRoom covers an exhausted budget.
	window := shutdownResendMinLeft + 4*time.Second
	began := time.Now()
	why := ops.Graceful(window)
	if took := time.Since(began); took > window-100*time.Millisecond || !strings.HasPrefix(why, "关机命令自己返回了") ||
		!strings.Contains(why, "关机命令一共发了 3 次") {
		t.Errorf("after %v: %q", took, why)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var cmds []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			t.Fatalf("fake adb log line %q: %v", line, err)
		}
		if !strings.Contains(strings.Join(args, " "), "-s emulator-21060 ") || args[0] != "-P" || args[1] != fmt.Sprint(r.AdbServerPort()) {
			t.Errorf("adb %q: not instance 6 on the private server", args)
		}
		if i := slices.Index(args, "shell"); i >= 0 {
			cmds = append(cmds, strings.Join(args[i+1:], " "))
		}
	}
	if len(cmds) != 6 || cmds[0] != "svc power shutdown" || cmds[2] != "svc power shutdown" || cmds[4] != "svc power shutdown" ||
		cmds[1] != guestShutdownProbe || cmds[3] != guestShutdownProbe || cmds[5] != guestShutdownProbe {
		t.Errorf("shell commands %q", cmds)
	}
}

func TestRunStopConsoleOnly(t *testing.T) {
	f := &stopFake{problem: "私有 adb server（端口 20050）4 秒内没起来", aliveAfter: true}
	method, synced, err, warns := runStopFake(t, context.Background(), false, f)
	if err != nil || method != "console_kill+terminate" || synced {
		t.Fatalf("got %s %v %v", method, synced, err)
	}
	// No graceful shutdown and no sync without the private adb.
	if got := strings.Join(f.calls, ","); got != "prepare,console_kill,alive,force_kill" {
		t.Fatalf("calls = %s", got)
	}
	if f.killTimeout != consoleKillTimeout+closeTimeout || f.forceKillFor != forceKillWait {
		t.Fatalf("timeouts kill %v force %v", f.killTimeout, f.forceKillFor)
	}
	if !strings.HasPrefix(warns[0], "ModAVD 实例 3 私有 adb 用不了，不能正常关机也不能 sync，直接用控制台关: 私有 adb server") {
		t.Fatalf("warnings = %q", warns)
	}
	f = &stopFake{problem: "x"}
	if method, _, _, _ := runStopFake(t, context.Background(), false, f); method != "console_kill" {
		t.Fatalf("exited after the console kill: %s", method)
	}
}

func TestRunStopForce(t *testing.T) {
	f := &stopFake{syncOK: true}
	method, synced, err, _ := runStopFake(t, context.Background(), true, f)
	if err != nil || method != "force" || !synced {
		t.Fatalf("got %s %v %v", method, synced, err)
	}
	if got := strings.Join(f.calls, ","); got != "prepare,sync,force_kill" {
		t.Fatalf("calls = %s", got)
	}
	if f.syncTimeout != syncTimeout || f.forceKillFor != forceKillWait {
		t.Fatalf("timeouts sync %v force %v", f.syncTimeout, f.forceKillFor)
	}
	// Private adb unusable: no sync attempt, still killed.
	f = &stopFake{problem: "adb 端口 20031 上不是这台实例的模拟器，不替它登记"}
	method, synced, err, warns := runStopFake(t, context.Background(), true, f)
	if err != nil || method != "force" || synced || strings.Join(f.calls, ",") != "prepare,force_kill" {
		t.Fatalf("got %s %v %v %v", method, synced, err, f.calls)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "关机前 sync 失败，照常关机: adb 端口 20031") {
		t.Fatalf("warnings = %q", warns)
	}
}

// A cancel during the graceful shutdown must not escalate to a kill without sync.
func TestRunStopCancelNeverEscalates(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &stopFake{gracefulWhy: "24 秒内没有自己退出", onGraceful: cancel}
	_, _, err, _ := runStopFake(t, ctx, false, f)
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(f.calls, ","); got != "prepare,home,sync,graceful" {
		t.Fatalf("calls = %s", got)
	}

	// canceled during the sync before the shutdown command: the command is not sent
	ctx, cancel = context.WithCancel(context.Background())
	f = &stopFake{syncOK: true, onSync: cancel}
	if _, _, err, _ := runStopFake(t, ctx, false, f); errs.CodeOf(err) != errs.Canceled || strings.Join(f.calls, ",") != "prepare,home,sync" {
		t.Fatalf("canceled during the sync: err %v calls %v", err, f.calls)
	}

	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	f = &stopFake{problem: "已取消"}
	if _, _, err, _ := runStopFake(t, ctx, false, f); errs.CodeOf(err) != errs.Canceled || strings.Join(f.calls, ",") != "prepare" {
		t.Fatalf("console path: err %v calls %v", err, f.calls)
	}
	f = &stopFake{}
	if _, _, err, _ := runStopFake(t, ctx, true, f); errs.CodeOf(err) != errs.Canceled || strings.Contains(fmt.Sprint(f.calls), "force_kill") {
		t.Fatalf("force path: err %v calls %v", err, f.calls)
	}
}

// A terminate Windows refuses is an error on every path, never a success result: AUTO-MAS's close raises then
// (psutil.AccessDenied), and a success would report a qemu that keeps running as stopped. A terminated qemu that is
// merely still exiting is a success (forceKill returns nil then, see TestQemuKillRun).
func TestRunStopQemuStillRunning(t *testing.T) {
	denied := qemuNotEnded(3, 4242, errors.New("Access is denied."))
	f := &stopFake{syncOK: true, forceKillErr: denied}
	method, synced, err, _ := runStopFake(t, context.Background(), true, f)
	if err != denied || method != "force" || !synced || strings.Join(f.calls, ",") != "prepare,sync,force_kill" {
		t.Fatalf("force: %s %v %v %v", method, synced, err, f.calls)
	}

	f = &stopFake{gracefulWhy: "15 秒内没有自己退出", syncOK: true, aliveAfter: true, forceKillErr: denied}
	method, synced, err, _ = runStopFake(t, context.Background(), false, f)
	if err != denied || method != "sync_kill+terminate" || !synced {
		t.Fatalf("sync_kill: %s %v %v", method, synced, err)
	}

	f = &stopFake{problem: "x", aliveAfter: true, forceKillErr: denied}
	if method, _, err, _ := runStopFake(t, context.Background(), false, f); err != denied || method != "console_kill+terminate" {
		t.Fatalf("console_kill: %s %v", method, err)
	}

	// still exiting after the terminate: forceKill succeeded, so the stop did
	f = &stopFake{gracefulWhy: "15 秒内没有自己退出", syncOK: true, aliveAfter: true}
	if method, _, err, _ := runStopFake(t, context.Background(), false, f); err != nil || method != "sync_kill+terminate" {
		t.Fatalf("still exiting: %s %v", method, err)
	}
}

func TestQemuNotEnded(t *testing.T) {
	cause := errors.New("Access is denied.")
	err := qemuNotEnded(3, 4242, cause)
	if errs.CodeOf(err) != errs.Internal || errs.ExitCode(err) != 1 || !errors.Is(err, cause) ||
		!strings.Contains(err.Error(), "实例 3 的模拟器仍未退出") || strings.Contains(err.Error(), "4242") || !strings.Contains(errs.OutputOf(err), "4242") || !strings.Contains(errs.OutputOf(err), cause.Error()) ||
		!strings.Contains(err.Error(), "以管理员身份") {
		t.Fatalf("denied: %v (%s)", err, errs.CodeOf(err))
	}
}

// killScript drives qemuKill.run: the answers of successive alive() calls (the last one repeats), KillTree's error,
// whether qemu exits within the wait and whether Windows refuses to open it for terminating.
type killScript struct {
	alive   []bool
	killErr error
	exits   bool
	refused bool
	calls   []string
	waited  time.Duration
}

func (k *killScript) run(t *testing.T, ctx context.Context, wait time.Duration) ([]string, error) {
	t.Helper()
	c := &logx.Collector{}
	q := qemuKill{
		alive: func() bool {
			k.calls = append(k.calls, "alive")
			a := k.alive[0]
			if len(k.alive) > 1 {
				k.alive = k.alive[1:]
			}
			return a
		},
		kill:     func() error { k.calls = append(k.calls, "kill"); return k.killErr },
		waitExit: func(d time.Duration) bool { k.calls = append(k.calls, "wait"); k.waited = d; return k.exits },
		refused:  func() bool { k.calls = append(k.calls, "refused"); return k.refused },
	}
	err := q.run(ctx, logx.New(c.Sink()), 3, 4242, wait)
	return c.Messages(), err
}

// AUTO-MAS _force_kill: only a qemu Windows will not even open for terminating, still running after the wait, is an
// error; terminated-but-still-exiting is a warning, and a kill error from a qemu already exiting is a success.
func TestQemuKillRun(t *testing.T) {
	ctx := context.Background()
	denied := errors.New("结束qemu-system-x86_64.exe（PID 4242）失败: Access is denied.")
	stillExiting := "ModAVD 实例 3 的 qemu（pid 4242）已强制结束，还在退出（等了 2 秒）；稍后用 modavd status 3 确认它已退出"
	cases := []struct {
		name   string
		script killScript
		calls  string
		code   string // errs code of the result, "" for success
		warns  []string
	}{
		{"already gone", killScript{alive: []bool{false}}, "alive", "", nil},
		{"terminated, exits", killScript{alive: []bool{true}, exits: true}, "alive,kill,wait", "", nil},
		{"terminated, still exiting", killScript{alive: []bool{true}}, "alive,kill,wait", "", []string{stillExiting}},
		{"kill error, exits within the wait", killScript{alive: []bool{true}, killErr: denied, exits: true},
			"alive,kill,wait", "", nil},
		// STATUS_PROCESS_IS_TERMINATING: we may open it for terminating, so it is on its way out
		{"kill error, already terminating", killScript{alive: []bool{true}, killErr: denied},
			"alive,kill,wait,refused", "", []string{stillExiting}},
		{"refused, still running", killScript{alive: []bool{true}, killErr: denied, refused: true},
			"alive,kill,wait,refused,alive", errs.Internal, nil},
		{"refused, gone meanwhile", killScript{alive: []bool{true, false}, killErr: denied, refused: true},
			"alive,kill,wait,refused,alive", "", nil},
	}
	for _, c := range cases {
		k := c.script
		warns, err := k.run(t, ctx, 2*time.Second)
		if errs.CodeOf(err) != c.code || strings.Join(k.calls, ",") != c.calls || !slices.Equal(warns, c.warns) {
			t.Errorf("%s: err %v (%q) calls %v warns %q", c.name, err, errs.CodeOf(err), k.calls, warns)
		}
		if slices.Contains(k.calls, "wait") && k.waited != 2*time.Second {
			t.Errorf("%s: waited %v", c.name, k.waited)
		}
		if c.code == errs.Internal && (!errors.Is(err, denied) || !strings.Contains(err.Error(), "管理员")) {
			t.Errorf("%s: %v", c.name, err)
		}
	}

	// A cancel during the wait is a cancel, whatever the kill did.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	k := killScript{alive: []bool{true}, killErr: denied, refused: true}
	if _, err := k.run(t, cctx, forceKillWait); errs.CodeOf(err) != errs.Canceled || strings.Join(k.calls, ",") != "alive,kill,wait" {
		t.Fatalf("canceled: %v %v", err, k.calls)
	}
}

func TestTerminateRefused(t *testing.T) {
	if terminateRefused(win.Process{}) {
		t.Error("PID 0")
	}
	if terminateRefused(win.Process{PID: uint32(os.Getpid())}) {
		t.Error("this very process can be opened for terminating")
	}
	// PIDs are multiples of 4 well below this one: ERROR_INVALID_PARAMETER, gone.
	if terminateRefused(win.Process{PID: 0xFFFFFFFC}) {
		t.Error("an unused PID")
	}
	// System (PID 4) refuses PROCESS_TERMINATE unless SeDebugPrivilege is enabled. Only opened, never terminated.
	if h, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE, false, 4); err == nil {
		syscall.CloseHandle(h)
		t.Skip("this process may open System for terminating (SeDebugPrivilege enabled)")
	}
	if !terminateRefused(win.Process{PID: 4}) {
		t.Error("System")
	}
	// With a creation time: a system process that refuses PROCESS_TERMINATE but whose creation time is readable
	// (services.exe, lsass.exe ...). Again only opened.
	procs, err := win.ListProcesses()
	if err != nil {
		t.Fatal(err)
	}
	var denied win.Process
	for _, p := range procs {
		if p.PID == 0 || p.Created == 0 {
			continue
		}
		h, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE, false, p.PID)
		if err == nil {
			syscall.CloseHandle(h)
			continue
		}
		if err == syscall.ERROR_ACCESS_DENIED {
			denied = p
			break
		}
	}
	if denied.PID == 0 {
		t.Skip("no process here refuses PROCESS_TERMINATE with a readable creation time")
	}
	if !terminateRefused(denied) {
		t.Errorf("%s (pid %d) with its creation time", denied.Name, denied.PID)
	}
	// Another creation time: the process we meant is gone, the PID names a newer one.
	if terminateRefused(win.Process{PID: denied.PID, Created: denied.Created + 1}) {
		t.Errorf("%s (pid %d) as a reused PID", denied.Name, denied.PID)
	}
}

// TestStopHelperSleeper is the child process TestForceKillRealProcess terminates, not a test of its own.
func TestStopHelperSleeper(t *testing.T) {
	if os.Getenv("MODAVD_TEST_STOP_SLEEPER") != "1" {
		t.Skip("helper process")
	}
	time.Sleep(time.Minute)
}

// The real forceKill on a child of this test (never an emulator): terminated and gone, no warning.
func TestForceKillRealProcess(t *testing.T) {
	m, logs := opsTestManager(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestStopHelperSleeper$")
	cmd.Env = append(os.Environ(), "MODAVD_TEST_STOP_SLEEPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { cmd.Process.Kill(); <-done })
	p, ok := win.FindProcess(uint32(cmd.Process.Pid))
	if !ok {
		t.Fatal("child not found")
	}
	ops := m.stopOpsFor(context.Background(), 3, p)
	if err := ops.ForceKill(forceKillWait); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		done <- nil // for the cleanup
	case <-time.After(5 * time.Second):
		t.Fatal("child still running after forceKill")
	}
	if ops.Alive() {
		t.Fatal("alive after forceKill")
	}
	if err := ops.ForceKill(forceKillWait); err != nil {
		t.Fatalf("forceKill of a gone process: %v", err)
	}
	if w := logs.Messages(); len(w) != 0 {
		t.Fatalf("warnings: %q", w)
	}
}

func TestLaunchingKillTimeout(t *testing.T) {
	for _, c := range []struct{ elapsed, want time.Duration }{
		{0, consoleKillTimeout + closeTimeout},
		{8 * time.Second, consoleKillTimeout + closeTimeout},
		{9 * time.Second, 14 * time.Second},
		{10 * time.Second, 13 * time.Second},
		{25 * time.Second, consoleKillTimeout},
	} {
		if got := launchingKillTimeout(c.elapsed); got != c.want {
			t.Errorf("launchingKillTimeout(%v) = %v, want %v", c.elapsed, got, c.want)
		}
	}
	// The whole launching path stays within the budget for every wait the default startingQemuWait allows (plus
	// the time to take the lock back and look once more).
	const wait = 10 * time.Second
	if startingQemuWait != wait {
		t.Fatalf("startingQemuWait = %v; check the formula in stop.go's header", startingQemuWait)
	}
	for w := time.Duration(0); w <= wait+time.Second; w += 250 * time.Millisecond {
		if total := w + launchingKillTimeout(w) + forceKillWait; total > stopBudget {
			t.Errorf("wait %v: %v in all", w, total)
		}
	}
}

// The launching path: no private adb, no graceful shutdown, no sync, Force or not; straight to the console kill, under
// its own method name (console_kill means a booted guest whose private adb was unusable).
func TestRunLaunchingStop(t *testing.T) {
	f := &stopFake{}
	c := &logx.Collector{}
	method, synced, err := runLaunchingStop(context.Background(), logx.New(c.Sink()), 3, 13*time.Second, f.ops())
	if err != nil || method != "launching_kill" || synced || strings.Join(f.calls, ",") != "console_kill,alive" ||
		f.killTimeout != 13*time.Second || len(c.Messages()) != 0 {
		t.Fatalf("exits: %s %v %v %v %v %q", method, synced, err, f.calls, f.killTimeout, c.Messages())
	}

	f = &stopFake{killErr: errors.New("连不上控制台 20030"), aliveAfter: true}
	method, _, err = runLaunchingStop(context.Background(), logx.Nop(), 3, 15*time.Second, f.ops())
	if err != nil || method != "launching_kill+terminate" || strings.Join(f.calls, ",") != "console_kill,alive,force_kill" ||
		f.forceKillFor != forceKillWait {
		t.Fatalf("terminate: %s %v %v %v", method, err, f.calls, f.forceKillFor)
	}
	// Windows refuses the terminate: an error, never a success.
	denied := qemuNotEnded(3, 4242, errors.New("Access is denied."))
	f = &stopFake{aliveAfter: true, forceKillErr: denied}
	if method, _, err := runLaunchingStop(context.Background(), logx.Nop(), 3, 15*time.Second, f.ops()); err != denied ||
		method != "launching_kill+terminate" {
		t.Fatalf("refused: %s %v", method, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f = &stopFake{}
	if _, _, err := runLaunchingStop(ctx, logx.Nop(), 3, 15*time.Second, f.ops()); errs.CodeOf(err) != errs.Canceled || len(f.calls) != 0 {
		t.Fatalf("canceled: %v %v", err, f.calls)
	}
}

// stopTestSetup is a Manager with instance i, a start lock held by the test (returned, so a test can let go of it
// like a start that failed; Unlock is idempotent), short waits, and stopOpsOf answering with f (no emulator, no adb).
// scan replaces the process scan.
func stopTestSetup(t *testing.T, f *stopFake, scan func() map[int]win.Process) (*Manager, int, *win.FileLock) {
	t.Helper()
	m, _ := opsTestManager(t)
	created, err := m.Create(context.Background(), CreateRequest{filesOnly: true})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	savedWait, savedPoll, savedScan, savedOps := startingQemuWait, startingQemuPoll, qemuScan, stopOpsOf
	t.Cleanup(func() {
		startingQemuWait, startingQemuPoll, qemuScan, stopOpsOf = savedWait, savedPoll, savedScan, savedOps
	})
	startingQemuWait, startingQemuPoll = 3*time.Second, 20*time.Millisecond
	qemuScan = func([]int) map[int]win.Process { return scan() }
	stopOpsOf = func(_ *Manager, _ context.Context, _ int, _ win.Process) stopOps { return f.ops() }
	l, ok, err := win.TryLock(m.lockPath(i, "start"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	t.Cleanup(l.Unlock)
	return m, i, l
}

// A qemu that appears while the stop waits for the start goes straight to the console kill: no private adb, no
// graceful shutdown and no sync (adbd is not up yet), even with Force. Method launching_kill, the stop lock held
// through the wait, and the result names that qemu.
func TestStopKillsQemuLaunchedDuringWait(t *testing.T) {
	var looks atomic.Int32
	var heldDuringWait atomic.Bool
	var m *Manager
	var i int
	// The qemu is created when it appears, during the wait of each Stop below, as a start's would be. One created once
	// for both Stops was older than the second Stop's wait by the time the first Stop took, and on a busy CI machine
	// more than justLaunched's 2 s of slack: the second Stop rightly took it for one that was there all along and
	// shut it down gracefully (ModAVD/ModAVD#403).
	var qemu atomic.Pointer[win.Process]
	f := &stopFake{}
	m, i, _ = stopTestSetup(t, f, func() map[int]win.Process {
		// 1: Stop's first look; 2, 3: the wait; 4: it appears
		n := looks.Add(1)
		if n == 2 {
			heldDuringWait.Store(m.lockHeld(i, "stop"))
		}
		if n == 4 {
			qemu.Store(&win.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe", Created: filetimeOf(time.Now())})
		}
		if n >= 4 {
			return map[int]win.Process{i: *qemu.Load()}
		}
		return map[int]win.Process{}
	})
	st, err := m.Stop(context.Background(), i, StopOptions{Force: true})
	if err != nil || st.Method != "launching_kill" || st.Synced || len(st.Warnings) != 0 {
		t.Fatalf("stop: %+v %v", st, err)
	}
	if st.PID != 4242 || qemu.Load() == nil || st.Process != *qemu.Load() {
		t.Fatalf("qemu of the result: pid %d process %+v", st.PID, st.Process)
	}
	if got := strings.Join(f.calls, ","); got != "console_kill,alive" {
		t.Fatalf("calls = %s", got)
	}
	// a quick wait leaves the console path its full share
	if f.killTimeout != consoleKillTimeout+closeTimeout {
		t.Fatalf("kill timeout %v", f.killTimeout)
	}
	if !heldDuringWait.Load() {
		t.Fatal("the stop lock was let go while waiting for the start's qemu")
	}
	if m.lockHeld(i, "stop") {
		t.Fatal("stop lock still held")
	}

	// It had to be terminated in the end (stopOpsOf answers with *f, so change it in place).
	looks.Store(0)
	*f = stopFake{aliveAfter: true}
	st, err = m.Stop(context.Background(), i, StopOptions{})
	if err != nil || st.Method != "launching_kill+terminate" || strings.Join(f.calls, ",") != "console_kill,alive,force_kill" ||
		f.forceKillFor != forceKillWait {
		t.Fatalf("terminate: %+v %v %v %v", st, err, f.calls, f.forceKillFor)
	}
}

// The first look finds nothing (a process snapshot can fail), the start lock is held, and the wait then finds a qemu
// that was running long before: that may be a booted guest, so it must get the normal path with prepare / graceful /
// sync, never the sync-less launching_kill.
func TestStopQemuFoundDuringWaitButOldGetsNormalPath(t *testing.T) {
	var looks atomic.Int32
	old := win.Process{PID: 4343, Name: "qemu-system-x86_64-headless.exe", Created: filetimeOf(time.Now().Add(-time.Hour))}
	f := &stopFake{gracefulWhy: ""}
	m, i, _ := stopTestSetup(t, f, func() map[int]win.Process {
		if looks.Add(1) >= 2 {
			return map[int]win.Process{0: old, 1: old, 2: old, 3: old, 4: old, 6: old, 7: old, 8: old, 9: old}
		}
		return map[int]win.Process{}
	})
	st, err := m.Stop(context.Background(), i, StopOptions{})
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if strings.HasPrefix(st.Method, "launching_kill") {
		t.Fatalf("an old qemu went without a sync: %+v", st)
	}
	if len(f.calls) == 0 || f.calls[0] != "prepare" {
		t.Fatalf("calls = %v, want the normal path starting with prepare", f.calls)
	}
}

// A second stop that comes while the first waits for the start's qemu waits for the first one's lock instead of
// slipping in between: the first ends the qemu (launching_kill; the start then fails and lets go), and the second then
// finds the instance offline.
func TestStopWaitingForStartBlocksOtherStops(t *testing.T) {
	var looks atomic.Int32
	var appeared atomic.Pointer[win.Process]
	var ended atomic.Bool
	var m *Manager
	var i int
	var startLock *win.FileLock
	f := &stopFake{onKill: func() {
		ended.Store(true)
		startLock.Unlock() // its qemu is gone: the start fails and lets go
	}}
	m, i, startLock = stopTestSetup(t, f, func() map[int]win.Process {
		looks.Add(1)
		if q := appeared.Load(); q != nil && !ended.Load() {
			return map[int]win.Process{i: *q}
		}
		return map[int]win.Process{}
	})
	type outcome struct {
		st   *StopResult
		err  error
		done time.Time
	}
	second := make(chan outcome, 1)
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for looks.Load() < 2 { // the first stop is waiting
			if time.Now().After(deadline) {
				second <- outcome{err: errors.New("the first stop never waited")}
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		go func() {
			time.Sleep(300 * time.Millisecond) // the second stop is blocked on the lock by now
			// Timestamp the launch here: fixture setup can take longer than justLaunched allows.
			appeared.Store(&win.Process{PID: 4242, Created: filetimeOf(time.Now())})
		}()
		st, err := m.Stop(context.Background(), i, StopOptions{})
		second <- outcome{st, err, time.Now()}
	}()
	st, err := m.Stop(context.Background(), i, StopOptions{})
	firstDone := time.Now()
	o := <-second
	if err != nil || st.Method != "launching_kill" || st.PID != 4242 {
		t.Fatalf("first stop: %+v %v", st, err)
	}
	if o.err != nil || o.st.Method != "already_offline" || o.st.PID != 0 || o.st.Process != (win.Process{}) {
		t.Fatalf("second stop: %+v %v", o.st, o.err)
	}
	if o.done.Before(firstDone.Add(-50 * time.Millisecond)) {
		t.Fatalf("the second stop finished %v before the first", firstDone.Sub(o.done))
	}
	if got := strings.Join(f.calls, ","); got != "console_kill,alive" {
		t.Fatalf("calls = %s", got)
	}
}

// A qemu that runs at the first look takes the normal path, and the result names it: the PID in JSON, the process
// (with its creation time) only for callers in this process.
func TestStopReportsItsQemu(t *testing.T) {
	var i int
	qemu := win.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe", Created: 77}
	f := &stopFake{syncOK: true}
	m, i, _ := stopTestSetup(t, f, func() map[int]win.Process { return map[int]win.Process{i: qemu} })
	st, err := m.Stop(context.Background(), i, StopOptions{})
	if err != nil || st.Method != "graceful" || !st.Synced || st.PID != 4242 || st.Process != qemu {
		t.Fatalf("stop: %+v %v", st, err)
	}
	if got := strings.Join(f.calls, ","); got != "prepare,home,sync,graceful" {
		t.Fatalf("calls = %s", got)
	}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); !strings.Contains(s, `"pid":4242`) || strings.Contains(s, "Created") || strings.Contains(s, `"process"`) {
		t.Fatalf("json: %s", s)
	}
}

// The result says what the private adb server had of the instance before the shutdown (ModAVD/ModAVD#292), so a
// problem report shows why a stop ended in sync_kill or console_kill. Absent when prepare did not run.
func TestStopReportsAdbState(t *testing.T) {
	var i int
	qemu := win.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe", Created: 77}
	for _, c := range []struct {
		f      stopFake
		method string
	}{
		{stopFake{adbState: "offline", gracefulWhy: "24 秒内没有自己退出"}, "sync_kill"},
		{stopFake{adbState: "recovered", syncOK: true}, "graceful"},
		{stopFake{adbState: "server_down", problem: "私有 adb server（端口 20050）4 秒内没起来"}, "console_kill"},
		{stopFake{adbState: "registered"}, "force"},
	} {
		f := c.f
		m, idx, l := stopTestSetup(t, &f, func() map[int]win.Process { return map[int]win.Process{i: qemu} })
		i = idx
		l.Unlock()
		st, err := m.Stop(context.Background(), i, StopOptions{Force: c.method == "force"})
		if err != nil || st.Method != c.method || st.AdbState != c.f.adbState {
			t.Fatalf("%s: stop %+v %v", c.f.adbState, st, err)
		}
		if b, _ := json.Marshal(st); !strings.Contains(string(b), `"adb_state":"`+c.f.adbState+`"`) {
			t.Errorf("json: %s", b)
		}
	}
	b, _ := json.Marshal(StopResult{Method: "already_offline"})
	if strings.Contains(string(b), "adb_state") {
		t.Errorf("already_offline: %s", b)
	}
}

// A stop while a start holds the start lock but has no qemu yet is Busy, not already_offline (the start would boot
// the instance right after); it holds the stop lock all the while, so a start that has not got past its stop-lock
// check cannot launch before the stop is over. Offline once the start lets go without a qemu.
func TestStopWhileStartHasNotLaunched(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	created, err := m.Create(ctx, CreateRequest{filesOnly: true})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	savedWait, savedPoll := startingQemuWait, startingQemuPoll
	startingQemuWait, startingQemuPoll = 400*time.Millisecond, 20*time.Millisecond
	defer func() { startingQemuWait, startingQemuPoll = savedWait, savedPoll }()

	l, ok, err := win.TryLock(m.lockPath(i, "start"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	defer l.Unlock()
	// What a start that comes after the stop does before it launches (Start: m.lock(i, "stop", ...)): it gets the
	// stop lock only once the stop's whole wait is over.
	type lateStart struct {
		heldMidWait bool
		got         time.Time
		err         error
	}
	late := make(chan lateStart, 1)
	go func() {
		time.Sleep(200 * time.Millisecond) // the stop is waiting by now
		held := m.lockHeld(i, "stop")
		sl, ok, err := win.Lock(m.lockPath(i, "stop"), 5*time.Second)
		if err != nil || !ok {
			late <- lateStart{held, time.Time{}, fmt.Errorf("stop lock: %v %v", ok, err)}
			return
		}
		got := time.Now()
		sl.Unlock()
		late <- lateStart{held, got, nil}
	}()
	began := time.Now()
	_, err = m.Stop(ctx, i, StopOptions{})
	if errs.CodeOf(err) != errs.Busy || !strings.Contains(err.Error(), "正在开机，模拟器还没起来，稍后再关") {
		t.Fatalf("stop while starting: %v", err)
	}
	wantErrorDetails(t, err, map[string]string{errs.Reason: "starting"})
	ls := <-late
	if ls.err != nil {
		t.Fatal(ls.err)
	}
	if !ls.heldMidWait {
		t.Fatal("the stop lock was not held while waiting for the start's qemu")
	}
	if d := ls.got.Sub(began); d < startingQemuWait {
		t.Fatalf("a later start got past the stop lock %v into the stop's %v wait", d, startingQemuWait)
	}

	go func() { time.Sleep(100 * time.Millisecond); l.Unlock() }()
	st, err := m.Stop(ctx, i, StopOptions{})
	if err != nil || st.Method != "already_offline" || st.PID != 0 || st.Process != (win.Process{}) {
		t.Fatalf("after the start let go: %+v %v", st, err)
	}
}

// No qemu is registered, but the launch marker of this round names a launcher (PID and creation time) that is
// still alive: its qemu may register yet, so the stop reports an unknown shutdown state, not already_offline.
// Once that process is gone the stop says offline as before. This test process stands in for the launcher.
func TestStopUnregisteredLauncherIsUncertain(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	created, err := m.Create(ctx, CreateRequest{filesOnly: true})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	me, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Skip("cannot find this process")
	}
	if err := m.writeSetupMarker(i, setupMarker{EmulatorPID: me.PID, EmulatorCreated: me.Created}); err != nil {
		t.Fatal(err)
	}
	_, err = m.Stop(ctx, i, StopOptions{})
	if errs.CodeOf(err) != errs.Timeout || !strings.Contains(err.Error(), "未能确认是否已关机") {
		t.Fatalf("stop with a live launcher: %v", err)
	}
	// A marker without the creation time is not an identity to act on: offline.
	if err := m.writeSetupMarker(i, setupMarker{EmulatorPID: me.PID}); err != nil {
		t.Fatal(err)
	}
	if st, err := m.Stop(ctx, i, StopOptions{}); err != nil || st.Method != "already_offline" {
		t.Fatalf("stop without the launcher's creation time: %+v %v", st, err)
	}
	// The launcher is gone: offline.
	if err := m.writeSetupMarker(i, setupMarker{EmulatorPID: 0xFFFFFFF0, EmulatorCreated: 1}); err != nil {
		t.Fatal(err)
	}
	if st, err := m.Stop(ctx, i, StopOptions{}); err != nil || st.Method != "already_offline" {
		t.Fatalf("stop with the launcher gone: %+v %v", st, err)
	}
}

// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
// Stop with expect only ends that qemu: a restart of the same instance is left running.
func TestStopKeepsAnotherBoot(t *testing.T) {
	saved := qemuScan
	t.Cleanup(func() { qemuScan = saved })
	m := New(managerTestRoot(t, 3), nil)
	now := host.Process{PID: 30, Created: 300}
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: now} }
	other := host.Process{PID: 31, Created: 301}
	res, err := m.Stop(context.Background(), 3, StopOptions{expect: &other})
	if err != nil {
		t.Fatal(err)
	}
	if res.Method != "kept" || res.PID != 0 {
		t.Fatalf("stopped another boot: %+v", res)
	}
}

// ==================== stop_trace_windows_test.go ====================
// The shutdown timing of a windowed next instance records the wait for the
// window program as its own phase, and "stop return" comes after it: the total
// elapsed time includes that wait.
func TestStopNextWindowTimingTraced(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(4242, time.Now().Add(-time.Minute))
	f := &stopFake{syncOK: true}
	savedScan, savedOps := qemuScan, stopOpsOf
	t.Cleanup(func() { qemuScan, stopOpsOf = savedScan, savedOps })
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	stopOpsOf = func(*Manager, context.Context, int, host.Process) stopOps { return f.ops() }

	w := windowProgramFor(i, time.Now())
	validWindowRecord(t, m, i, w, m.Root.Ports().Console(i), q)
	const settle = 40 * time.Millisecond
	(&windowFakes{waited: func(got host.Process, d time.Duration) bool {
		if got != w || d != windowProgramExitWait {
			t.Errorf("waited for %v %v, want %v %v", got, d, w, windowProgramExitWait)
		}
		time.Sleep(settle)
		return true
	}}).install(t)

	res, err := m.Stop(context.Background(), i, StopOptions{expect: &q})
	if err != nil || res.Method != "graceful" {
		t.Fatalf("Stop = %+v, %v", res, err)
	}

	data, err := os.ReadFile(filepath.Join(m.Root.LogsDir(), root.AvdName(i)+"-shutdown-timing.log"))
	if err != nil {
		t.Fatal(err)
	}
	elapsed := map[string][]int64{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		head := strings.Fields(line)
		if len(head) < 5 {
			t.Fatalf("bad trace line %q", line)
		}
		var ms int64
		if _, err := fmt.Sscanf(head[1], "elapsed_ms=%d", &ms); err != nil {
			t.Fatalf("bad trace line %q", line)
		}
		key := strings.TrimPrefix(head[3], "phase=") + " " + head[4]
		elapsed[key] = append(elapsed[key], ms)
	}
	start, done, stop := elapsed["window start"], elapsed["window done"], elapsed["stop return"]
	if len(start) != 1 || len(done) != 1 || len(stop) != 1 {
		t.Fatalf("window/stop marks missing or repeated: %v", elapsed)
	}
	if wait := done[0] - start[0]; wait < int64(settle/time.Millisecond)-10 {
		t.Errorf("the window phase took %d ms, want about %d", wait, settle.Milliseconds())
	}
	if stop[0] < done[0] {
		t.Errorf("stop return (%d ms) was written before the window was settled (%d ms)", stop[0], done[0])
	}
}
