//go:build windows

// 合并自：app_root_status_windows_test.go、app_root_windows_test.go、appproxy_fake_test.go、appproxy_test.go、apps_windows_test.go、captive_portal_windows_test.go、capture_runtime_windows_test.go、gles32_test.go、guestbake_windows_test.go、guestfix_test.go、ime_test.go、installerx_windows_test.go、instsettings_windows_test.go、nosigsegv_windows_test.go、playstore_next_windows_test.go、playstore_test.go、qemu_img_lifetime_windows_test.go、regional_guest_windows_test.go、regional_windows_test.go

package emu

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"modavd/internal/adb"
	"modavd/internal/appproxy"
	"modavd/internal/appproxy/testproxy"
	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/guestfix"
	"modavd/internal/emu/guestime"
	"modavd/internal/emu/guesttune"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/guestpatch"
	"modavd/internal/hmfix"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/kernelsu"
	"modavd/internal/logx"
	"modavd/internal/ndkfix"
	"modavd/internal/regional"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"modavd/internal/vkfix"
	"modavd/internal/win"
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
	"syscall"
	"testing"
	"time"
)

// ==================== app_root_status_windows_test.go ====================
// Even an explicit request skips the guest for an untouched switch.
func TestAppRootStatusProbesOnlyWhenRelevant(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	ctx := t.Context()
	queries := 0
	m.ADB.Exec = func(_ context.Context, args []string, out, stderr io.Writer) int {
		if strings.HasSuffix(strings.Join(args, " "), managerList) {
			queries++
			return 0
		}
		t.Errorf("unexpected adb %q", args)
		return 1
	}
	p := &host.Process{PID: 10, Created: 20}
	if a := m.appRootStatus(ctx, in, p, true); queries != 0 || a.ManagerInstalled != nil {
		t.Fatalf("off with no state asked the guest: %+v, %d queries", a, queries)
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = true\n")
	if a := m.appRootStatus(ctx, in, p, true); queries != 1 || a.ManagerInstalled == nil {
		t.Fatalf("on did not ask the guest: %+v, %d queries", a, queries)
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = false\n")
	if err := markAppRoot(in, appRootPending); err != nil {
		t.Fatal(err)
	}
	if a := m.appRootStatus(ctx, in, p, true); queries != 2 || a.ManagerInstalled == nil || !a.CleanupPending {
		t.Fatalf("pending did not ask the guest: %+v, %d queries", a, queries)
	}
	// A bad value blocks automatic action but cannot clear a prior revocation.
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = \"yes\"\n")
	if a := m.appRootStatus(ctx, in, p, true); queries != 3 || !a.CleanupPending || !a.SettingsInvalid {
		t.Fatalf("invalid value hid a pending cleanup: %+v, %d queries", a, queries)
	}
}

// blocked covers modavd.toml and the boot that runs; boot_blocked tells them apart: only a boot without KernelSU is
// not restarted to take grants back.
func TestAppRootStatusBootBlocked(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	p := &host.Process{PID: 10, Created: 20}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_kernelsu = \"off\"\n")
	if a := m.appRootStatus(t.Context(), in, p, false); !a.Blocked || a.BootBlocked {
		t.Fatalf("modavd.toml alone: %+v", a)
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\n")
	m.writeBootRecord(in.Index, bootRecord{QemuPID: p.PID, QemuCreated: p.Created, NextRootOff: true})
	if a := m.appRootStatus(t.Context(), in, p, false); !a.Blocked || !a.BootBlocked {
		t.Fatalf("this boot is without KernelSU: %+v", a)
	}
	if a := m.appRootStatus(t.Context(), in, nil, false); a.Blocked || a.BootBlocked {
		t.Fatalf("off: %+v", a)
	}
}

// A manual status query asks the guest even when the switch is off and no
// state is recorded, unlike the periodic poll above. With adb answering
// normally that gives true or false; a shut-down instance stays unknown.
func TestAppRootStatusQueryProbesManager(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	i := in.Index
	ctx := t.Context()
	savedScan, savedBooted := qemuScan, statusBooted
	t.Cleanup(func() { qemuScan, statusBooted = savedScan, savedBooted })
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: {PID: 10, Created: 20}} }
	statusBooted = func(*Manager, context.Context, int) (bool, bool) { return true, true }
	present := true
	queries := 0
	m.ADB.Exec = func(_ context.Context, args []string, out, stderr io.Writer) int {
		if strings.HasSuffix(strings.Join(args, " "), managerList) {
			queries++
			if present {
				io.WriteString(out, "package:"+managerPackage+"\n")
			}
			return 0
		}
		t.Errorf("unexpected adb %q", args)
		return 1
	}
	for _, want := range []bool{true, false} {
		present = want
		a, err := m.AppRoot(ctx, i, "status")
		if err != nil || a == nil || a.ManagerInstalled == nil || *a.ManagerInstalled != want {
			t.Fatalf("manager present = %t: %+v, %v", want, a, err)
		}
	}
	if queries != 2 {
		t.Fatalf("the manual queries asked the guest %d times, want 2", queries)
	}
	// Shut down: no guest to ask, the answer stays unknown.
	qemuScan = func([]int) map[int]host.Process { return nil }
	if a, err := m.AppRoot(ctx, i, "status"); err != nil || a.ManagerInstalled != nil {
		t.Fatalf("offline query: %+v, %v", a, err)
	}
	if queries != 2 {
		t.Fatal("the offline query asked the guest")
	}
}

func TestAppRootStatusUnreadableSettings(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	if err := markAppRoot(in, appRootPending); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest\n")
	for _, state := range []string{appRootPending, appRootCleared + "10:20", appRootActive, ""} {
		if err := markAppRoot(in, state); err != nil {
			t.Fatal(err)
		}
		want := state != appRootActive && state != ""
		if a := m.appRootStatus(t.Context(), in, nil, false); a.Unreadable || !a.SettingsInvalid || a.CleanupPending != want {
			t.Fatalf("invalid config changed the obligation for %q: %+v", state, a)
		}
	}
	if err := markAppRoot(in, appRootActive); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = false\n")
	if a := m.appRootStatus(t.Context(), in, nil, false); a.Unreadable || a.SettingsInvalid || !a.CleanupPending {
		t.Fatalf("readable settings did not restore pending cleanup: %+v", a)
	}
}

// An unreadable state file does not prove that grants are gone: report it and
// offer no switch-off, which could only fail.
func TestAppRootStatusUnreadableState(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	if err := os.Mkdir(appRootPath(in), 0o755); err != nil {
		t.Fatal(err)
	}
	a := m.appRootStatus(t.Context(), in, nil, false)
	if !a.Unreadable || a.CleanupPending {
		t.Fatalf("%+v", a)
	}
}

func TestAppRootPollingDoesNotQueryPackages(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = true\n")
	q := host.Process{PID: 10, Created: 20}
	withVar(t, &qemuScan, func([]int) map[int]host.Process { return map[int]host.Process{in.Index: q} })
	withVar(t, &statusBooted, func(*Manager, context.Context, int) (bool, bool) { return true, true })
	queries := 0
	m.ADB.Exec = func(_ context.Context, args []string, out, stderr io.Writer) int {
		if strings.HasSuffix(strings.Join(args, " "), managerList) {
			queries++
			_, _ = io.WriteString(out, "package:"+managerPackage+"\n")
			return 0
		}
		t.Errorf("unexpected adb %q", args)
		return 1
	}
	// The List worker and Info use this same constructor. No real server.
	info := m.instanceInfo(t.Context(), in, &q, nil)
	if a := info.NextAppRoot; !info.Booted || a == nil || !a.Enabled || a.ManagerInstalled != nil || queries != 0 {
		t.Fatalf("list worker: %+v, queries=%d", a, queries)
	}
	got, err := m.Info(t.Context(), in.Index)
	if err != nil || !got.Booted || got.NextAppRoot.ManagerInstalled != nil || queries != 0 {
		t.Fatalf("info: %+v, err=%v queries=%d", got, err, queries)
	}
	a, err := m.AppRoot(t.Context(), in.Index, "status")
	if err != nil || a.ManagerInstalled == nil || !*a.ManagerInstalled || queries != 1 {
		t.Fatalf("explicit status: %+v, err=%v queries=%d", a, err, queries)
	}
}

// ==================== app_root_windows_test.go ====================
// Revoking grants must reach the real cold restart and Start admission while
// AppRoot still holds the bridge operation lock. Only the stop side effects
// and launch boundary are faked; no emulator or adb executable can start.
func TestAppRootColdRestartKeepsBridgeLock(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	in := nextBootInstance(t, m, CreateRequest{})
	i := in.Index
	p := fakeProcessAt(4242, time.Now().Add(-time.Minute))
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = true\n")
	if err := markAppRoot(in, appRootActive); err != nil {
		t.Fatal(err)
	}
	savedScan, savedStop, savedLaunch := qemuScan, stopOpsOf, startPrepareLaunch
	t.Cleanup(func() { qemuScan, stopOpsOf, startPrepareLaunch = savedScan, savedStop, savedLaunch })
	running := true
	qemuScan = func([]int) map[int]host.Process {
		if running {
			return map[int]host.Process{i: p}
		}
		return nil
	}
	m.ADB.Exec = func(_ context.Context, args []string, out, _ io.Writer) int {
		switch args[len(args)-1] {
		case "sys.boot_completed":
			fmt.Fprintln(out, "1")
		case managerList:
			fmt.Fprintln(out, "package:"+managerPackage)
		case managerUninstall:
			fmt.Fprintln(out, "Success")
		case clearAppGrants:
		default:
			t.Fatalf("unexpected adb command: %q", args)
		}
		return 0
	}
	fake := &stopFake{syncOK: true, onGraceful: func() { running = false }}
	stopOpsOf = func(_ *Manager, _ context.Context, index int, got host.Process) stopOps {
		if index != i || got != p {
			t.Fatalf("shutdown target: %d %+v", index, got)
		}
		return fake.ops()
	}
	boundary := errors.New("stop at the fake launch boundary")
	startPrepareLaunch = func(mm *Manager, _ context.Context, got *avd.Instance, _ instsettings.Settings, _ bool, _ ...string) (*launchPlan, error) {
		if got.Index != i || running || !mm.lockHeld(i, "bridge") {
			t.Fatal("cold launch lost the app-root lock or still has the old guest")
		}
		return nil, boundary
	}
	if _, err := m.AppRoot(t.Context(), i, "off"); !errors.Is(err, boundary) {
		t.Fatalf("AppRoot(off) did not pass real Start admission: %v", err)
	}
}

func TestAppRootLifecycle(t *testing.T) {
	for _, offline := range []bool{false, true} {
		t.Run(fmt.Sprintf("offline=%t", offline), func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			noQemuProcesses(t)
			fakeNextQemu(t)
			in := nextBootInstance(t, m, CreateRequest{})
			i := in.Index
			ctx := t.Context()
			oldScan, oldRestart := qemuScan, appRootRestart
			t.Cleanup(func() { qemuScan, appRootRestart = oldScan, oldRestart })
			p, _, _ := afterBootFindQemu(m, i)
			running := false
			qemuScan = func([]int) map[int]host.Process {
				if running {
					return map[int]host.Process{i: p}
				}
				return nil
			}
			path := instsettings.Path(in.Dir)
			writeTestFile(t, path, "[guest]\nnext_kernelsu = \"off\"\n")
			if _, err := m.AppRoot(ctx, i, "on"); errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "需要 KernelSU") {
				t.Fatal(err)
			}
			writeTestFile(t, path, "[guest]\n# keep\n")
			if a, err := m.AppRoot(ctx, i, "status"); err != nil || a.Enabled || a.ManagerInstalled != nil || a.Setting != "auto" {
				t.Fatal(a, err)
			}

			apk, digest := fakeAppRootAPK(t, m)
			present := false
			var steps []string
			boot := &nextBootFake{}
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				if !running {
					t.Fatal("offline adb", args)
				}
				cmd := args[len(args)-1]
				switch {
				case cmd == "sys.boot_completed":
					fmt.Fprintln(out, "1")
				case cmd == managerList:
					if present {
						fmt.Fprintln(out, "package:"+managerPackage)
					}
				case cmd == managerHash:
					fmt.Fprintln(out, digest, "/data/app/base.apk")
				case slices.Contains(args, "push") && strings.HasSuffix(cmd, ".apk"):
					b, err := os.ReadFile(args[len(args)-2])
					if err != nil || string(b) != "test" {
						t.Fatal(args, err)
					}
					steps = append(steps, "push")
				case strings.HasPrefix(cmd, "pm install -r "):
					present = true
					steps = append(steps, "install")
					fmt.Fprintln(out, "Success")
				case cmd == managerUninstall:
					present = false
					steps = append(steps, "uninstall")
					fmt.Fprintln(out, "Success")
				case cmd == clearAppGrants:
					steps = append(steps, "clear")
				case strings.HasPrefix(cmd, "rm -f "):
				default:
					return boot.exec(ctx, args, out, stderr)
				}
				return 0
			}
			finish := func() {
				steps = append(steps, "restart")
				p.Created++
				if again, err := m.syncAppRoot(ctx, in, p, false, true); err != nil || again {
					t.Fatal(again, err)
				}
			}
			appRootRestart = func(_ *Manager, _ context.Context, index int, opt StartOptions, expected *host.Process) (*StartResult, error) {
				if offline || index != i || expected == nil || expected.PID != p.PID || !opt.bridgeLocked || !m.lockHeld(i, "bridge") || m.lockHeld(i, "start") {
					t.Fatal("unexpected restart", index, expected)
				}
				finish()
				return &StartResult{}, nil
			}
			running = !offline
			a, err := m.AppRoot(ctx, i, "on")
			if err != nil || !a.Enabled || a.Setting != "on" {
				t.Fatal(a, err)
			}
			if offline {
				running = true
				fastDebloatWait(t)
				result, err := m.afterBoot(ctx, in, m.bootSettings(in), setupLaunched, "", time.Time{}, "", "", &progressor{})
				if err != nil || result.nextRestart || !present {
					t.Fatal(result, err, present)
				}
			} else if a.ManagerInstalled == nil || !*a.ManagerInstalled {
				t.Fatal(a)
			}
			writeTestFile(t, apk, "oops")
			if restart, err := m.syncAppRoot(ctx, in, p, true, true); err != nil || restart {
				t.Fatal(restart, err)
			}
			if !slices.Equal(steps, []string{"push", "install"}) {
				t.Fatal(steps)
			}
			running = !offline
			a, err = m.AppRoot(ctx, i, "off")
			if err != nil || a.Enabled || a.CleanupPending != offline {
				t.Fatal(a, err)
			}
			if offline {
				if len(steps) != 2 {
					t.Fatal(steps)
				}
				running = true
				result, err := m.afterBoot(ctx, in, m.bootSettings(in), setupLaunched, "", time.Time{}, "", "", &progressor{})
				if err != nil || !result.nextRestart {
					t.Fatal(result, err)
				}
				finish()
			}
			if present || !slices.Equal(steps, []string{"push", "install", "uninstall", "clear", "restart"}) {
				t.Fatal(steps)
			}
			if _, err = m.AppRoot(ctx, i, "on"); errs.CodeOf(err) != errs.NotReady || present {
				t.Fatal("corrupt apk accepted", err)
			}
		})
	}
}

func TestAppRootRestoresModule(t *testing.T) {
	r, _ := portPlanRoot(t)
	var warnings []string
	m := New(r, logx.New(func(_ logx.Level, msg string) {
		if strings.Contains(msg, "已恢复") {
			warnings = append(warnings, msg)
		}
	}))
	noQemuProcesses(t)
	in := nextBootInstance(t, m, CreateRequest{})
	boot := &nextBootFake{}
	var commands []string
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := args[len(args)-1]
		if cmd == nextProbe {
			fmt.Fprintln(out, "removed\ndisabled")
		}
		if strings.HasPrefix(cmd, "su 0 /data/adb/ksud module ") {
			commands = append(commands, cmd)
			return 0
		}
		return boot.exec(ctx, args, out, stderr)
	}
	got, err := m.ensureNextKernelSU(t.Context(), in, setupLaunched, &progressor{}, true, true)
	if err != nil || got.restart || len(warnings) != 1 || !slices.Equal(commands, []string{"su 0 /data/adb/ksud module undo-uninstall modavd", "su 0 /data/adb/ksud module enable modavd"}) {
		t.Fatal(got, err, commands, warnings)
	}
}

func TestAppRootCleanupRetry(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	in := nextBootInstance(t, m, CreateRequest{})
	// A hand edit back to auto must revoke even when the user has
	// already uninstalled the manager or the first attempt failed.
	if err := markAppRoot(in, appRootActive); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = \"auto\"\n")
	p := host.Process{PID: 123, Created: 456}
	calls := 0
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		switch args[len(args)-1] {
		case managerList:
			return 0
		case clearAppGrants:
			calls++
			if calls == 1 {
				return 1
			}
			return 0
		default:
			t.Errorf("unexpected adb %v", args)
			return 1
		}
	}
	ctx := t.Context()
	s := m.bootSettings(in)
	if reboot, err := m.syncAppRoot(ctx, in, p, s.NextAppRoot, true); err == nil || reboot {
		t.Fatal(reboot, err)
	}
	if a := m.appRootStatus(ctx, in, nil, false); !a.CleanupPending {
		t.Fatal(a)
	}
	if reboot, err := m.syncAppRoot(ctx, in, p, false, true); err != nil || !reboot || calls != 2 {
		t.Fatal(reboot, err, calls)
	}
	if a := m.appRootStatus(ctx, in, nil, false); !a.CleanupPending {
		t.Fatal("reported success before restart")
	}
	// Retrying off after a canceled restart must not clear the grants again.
	if reboot, err := m.syncAppRoot(ctx, in, p, false, true); err != nil || !reboot || calls != 2 {
		t.Fatal(reboot, err, calls)
	}
	p.Created++
	if reboot, err := m.syncAppRoot(ctx, in, p, false, true); err != nil || reboot || calls != 2 {
		t.Fatal(reboot, err, calls)
	}
	if a := m.appRootStatus(ctx, in, nil, false); a.CleanupPending {
		t.Fatal(a)
	}
}

// A take-over of a running instance must not consume a pending revocation or
// restart it: somebody may be using it, a foreground app included. The record
// stays pending, nothing is uninstalled, and the user is told that a restart
// applies it (Start restarts only when afterBoot asks for it, start.go).
func TestAppRootTakeoverKeepsPending(t *testing.T) {
	r, _ := portPlanRoot(t)
	var warnings []string
	m := New(r, logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn && strings.Contains(msg, "应用 root") {
			warnings = append(warnings, msg)
		}
	}))
	noQemuProcesses(t)
	fakeNextQemu(t)
	fastDebloatWait(t)
	in := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := in.Index
	if err := writeInitMetaFixture(m.Root, i, true, "pixel", "", false, "", nil); err != nil {
		t.Fatal(err)
	}
	m.guestTune().RecordPreinstalledVersion(i)
	if err := markAppRoot(in, appRootPending); err != nil {
		t.Fatal(err)
	}
	f := &nextBootFake{}
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		switch cmd := args[len(args)-1]; {
		case cmd == managerList, cmd == managerUninstall, cmd == clearAppGrants:
			t.Errorf("a take-over ran the revocation: %q", cmd)
		}
		return f.exec(ctx, args, out, stderr)
	}
	result, err := m.afterBoot(t.Context(), in, instsettings.Defaults(), setupAdopted, "", time.Time{}, "", "", &progressor{})
	if err != nil || result.nextRestart {
		t.Fatalf("take-over asked for a restart: %+v, %v", result, err)
	}
	if state, _ := readAppRoot(in); state != appRootPending {
		t.Fatalf("pending revocation was consumed: %q", state)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "重启") {
		t.Fatalf("warnings = %q", warnings)
	}
}

// The cleared record may only be dropped when both identities are complete and
// differ: a partial one differs as a string but proves no restart, and it must
// never overwrite the recorded one.
func TestAppRootRestartNeedsCompleteIdentity(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	in := nextBootInstance(t, m, CreateRequest{})
	ctx := t.Context()
	const rec = appRootCleared + "123:456"
	if err := markAppRoot(in, rec); err != nil {
		t.Fatal(err)
	}
	m.ADB.Exec = func(context.Context, []string, io.Writer, io.Writer) int {
		t.Error("adb reached with a record to keep")
		return 1
	}
	same := host.Process{PID: 123, Created: 456}
	for _, tc := range []struct {
		p                           host.Process
		on, mayRestart, wantRestart bool
	}{
		{host.Process{PID: 123}, false, true, false},
		{host.Process{Created: 456}, false, true, false},
		{host.Process{}, false, true, false},
		{same, false, true, true},   // retry off after a failed or canceled restart
		{same, false, false, false}, // take-over
		{same, true, true, false},   // turning on cannot complete the revocation
	} {
		reboot, err := m.syncAppRoot(ctx, in, tc.p, tc.on, tc.mayRestart)
		if err != nil || reboot != tc.wantRestart {
			t.Fatalf("%+v: reboot = %v, %v", tc, reboot, err)
		}
		if state, _ := readAppRoot(in); state != rec {
			t.Fatalf("%+v: record rewritten to %q", tc, state)
		}
	}
	// Two missing identities must not count as a match.
	if err := markAppRoot(in, appRootCleared); err != nil {
		t.Fatal(err)
	}
	if reboot, err := m.syncAppRoot(ctx, in, host.Process{}, false, true); err != nil || reboot {
		t.Fatal(reboot, err)
	}
	// A recorded identity without both parts cannot confirm a restart either.
	if err := markAppRoot(in, appRootCleared+"0:0"); err != nil {
		t.Fatal(err)
	}
	if reboot, err := m.syncAppRoot(ctx, in, host.Process{PID: 123, Created: 457}, false, true); err != nil || reboot {
		t.Fatal(reboot, err)
	}
	if state, _ := readAppRoot(in); state != appRootCleared+"0:0" {
		t.Fatalf("incomplete record dropped: %q", state)
	}
	// A complete identity of a later process confirms the restart: the record goes.
	if err := markAppRoot(in, rec); err != nil {
		t.Fatal(err)
	}
	if reboot, err := m.syncAppRoot(ctx, in, host.Process{PID: 123, Created: 457}, false, true); err != nil || reboot {
		t.Fatal(reboot, err)
	}
	if state, _ := readAppRoot(in); state != "" {
		t.Fatalf("record kept after a confirmed restart: %q", state)
	}
}

// A settings file that could not be read, or that does not parse as a whole,
// falls back to the defaults; that is not the person turning app root off. A
// cold boot leaves an active grant alone then (a readable "off" still revokes
// it: TestAppRootLifecycle).
func TestAppRootUnreadableSettingsDoNotRevoke(t *testing.T) {
	for _, tc := range []struct {
		name string
		// breakIt makes the settings path unreadable, or readable but unparsable.
		breakIt func(t *testing.T, dir string)
	}{
		{"unreadable file", func(t *testing.T, dir string) {
			if err := os.Mkdir(instsettings.Path(dir), 0o755); err != nil { // a folder by that name
				t.Fatal(err)
			}
		}},
		{"misspelled key", func(t *testing.T, dir string) {
			writeTestFile(t, instsettings.Path(dir), "[guest]\nnext_app_rooot = true\n")
		}},
		{"syntax error", func(t *testing.T, dir string) {
			if err := os.WriteFile(instsettings.Path(dir), []byte("[guest\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			var warnings logx.Collector
			m := New(r, logx.New(warnings.Sink()))
			noQemuProcesses(t)
			fakeNextQemu(t)
			fastDebloatWait(t)
			in := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := in.Index
			if err := writeInitMetaFixture(m.Root, i, true, "pixel", "", false, "", nil); err != nil {
				t.Fatal(err)
			}
			m.guestTune().RecordPreinstalledVersion(i)
			if err := markAppRoot(in, appRootActive); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			tc.breakIt(t, dir)
			settings, _ := instsettings.Load(dir, nil)
			if !settings.Unreadable() && !settings.Invalid(instsettings.KeyNextAppRoot) {
				t.Fatal("the unreadable or ambiguous settings were not marked")
			}
			f := &nextBootFake{}
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				if cmd := args[len(args)-1]; cmd == managerList || cmd == managerUninstall || cmd == clearAppGrants {
					t.Errorf("the fallback to defaults revoked app root: %q", cmd)
				}
				return f.exec(ctx, args, out, stderr)
			}
			result, err := m.afterBoot(t.Context(), in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
			if err != nil || result.nextRestart {
				t.Fatalf("unreadable settings asked for a restart: %+v, %v", result, err)
			}
			if !strings.Contains(strings.Join(warnings.Messages(), "\n"), "应用 root 设置这次不动") {
				t.Fatal("automatic changes were skipped without the expected warning")
			}
			if state, _ := readAppRoot(in); state != appRootActive {
				t.Fatalf("state = %q, want the grant kept", state)
			}
		})
	}
}

func fakeAppRootAPK(t *testing.T, m *Manager) (apk, digest string) {
	t.Helper()
	profile := &kernelsu.WindowsX64API37Profile
	orig := profile.Files
	t.Cleanup(func() { profile.Files = orig })
	profile.Files = slices.Clone(orig)
	digest = guestpatch.SHA256Hex([]byte("test"))
	for j, f := range profile.Files {
		if f.IsManager {
			profile.Files[j].Size = 4
			profile.Files[j].SHA256 = digest
		}
	}
	apk = filepath.Join(profile.NextDir(m.Root.EngineEmulatorDir()), "manager.apk")
	writeTestFile(t, apk, "test")
	return apk, digest
}

func TestAppRootBootFailures(t *testing.T) {
	for _, tc := range []struct {
		name             string
		pending, present bool
		fail             string
	}{
		{"push", false, false, "push failed"},
		{"install", false, false, "INSTALL_FAILED"},
		{"hash", false, true, "hash failed"},
		{"uninstall while on", true, true, "DELETE_FAILED"},
		{"clear while on", true, false, "clear failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			var warnings, diagnostics []string
			m := New(r, logx.New(func(level logx.Level, msg string) {
				if level == logx.Info {
					diagnostics = append(diagnostics, msg)
				}
				if level == logx.Warn && strings.Contains(msg, "应用 root 设置尚未生效") {
					warnings = append(warnings, msg)
				}
			}))
			noQemuProcesses(t)
			fakeNextQemu(t)
			fastDebloatWait(t)
			in := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			_, digest := fakeAppRootAPK(t, m)
			if tc.pending {
				if err := markAppRoot(in, appRootPending); err != nil {
					t.Fatal(err)
				}
			}
			boot := &nextBootFake{}
			attempts := 0
			retry := false
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				cmd := args[len(args)-1]
				switch {
				case cmd == managerList:
					if tc.present {
						fmt.Fprintln(out, "package:"+managerPackage)
					}
				case cmd == managerHash:
					attempts++
					if retry {
						fmt.Fprintln(out, digest, "/data/app/base.apk")
						return 0
					}
					fmt.Fprintln(out, "hash failed")
					return 1
				case cmd == managerUninstall:
					attempts++
					fmt.Fprintln(out, "Failure [DELETE_FAILED]")
					return 1
				case cmd == clearAppGrants:
					if tc.present {
						t.Fatal("cleared grants after failed uninstall")
					}
					attempts++
					fmt.Fprintln(out, "clear failed")
					return 1
				case slices.Contains(args, "push") && strings.HasSuffix(cmd, ".apk"):
					if tc.present {
						t.Fatal("unexpected reinstall")
					}
					if !retry && tc.name == "push" {
						attempts++
						fmt.Fprintln(out, "push failed")
						return 1
					}
				case strings.HasPrefix(cmd, "pm install -r "):
					attempts++
					if retry {
						fmt.Fprintln(out, "Success")
					} else {
						fmt.Fprintln(out, "Failure [INSTALL_FAILED]")
					}
				case strings.HasPrefix(cmd, "rm -f "):
				default:
					return boot.exec(ctx, args, out, stderr)
				}
				return 0
			}
			settings := instsettings.Defaults()
			settings.NextAppRoot = true
			afterBoot := func() (afterBootResult, error) {
				return m.afterBoot(t.Context(), in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
			}
			result, err := afterBoot()
			if attempts != 1 || len(warnings) != 1 || strings.Contains(warnings[0], tc.fail) || !strings.Contains(strings.Join(diagnostics, "\n"), tc.fail) {
				t.Fatal(attempts, warnings)
			}
			state, readErr := readAppRoot(in)
			if readErr != nil || result.nextRestart {
				t.Fatal(result, readErr)
			}
			if tc.pending {
				if err == nil || strings.Contains(err.Error(), tc.fail) || !strings.Contains(errs.OutputOf(err), tc.fail) || state != appRootPending || m.initialized(in.Index) {
					t.Fatal(state, err)
				}
				return
			}
			if err != nil || state != appRootActive || !result.FirstBoot || !m.initialized(in.Index) {
				t.Fatal(result, state, err)
			}

			// Completing first boot must not suppress the next install attempt.
			retry = true
			result, err = afterBoot()
			if err != nil || result.FirstBoot || result.nextRestart || attempts != 2 || len(warnings) != 1 {
				t.Fatal(result, err, attempts, warnings)
			}
		})
	}
}

// ==================== appproxy_fake_test.go ====================
// The fake adb client (portplan_test.go) plays a guest for the per-app proxy when MODAVD_EMU_FAKE_ADB_PROXY names a
// directory, which holds that guest's state as files:
//
//	sum      the SHA-256 of the guest's modavd-proxyd ("" or missing: not there)
//	pending  the SHA-256 of the modavd-proxyd.new pushed and not yet put in place
//	config   the config.json last put in place
//	tamper   when present, putting the pushed daemon in place leaves another file there instead
//	mute     when present, root commands fail the way a guest that does not answer does
//	rules    the rules a start reports (default ok)
//	root     one line per root command: "<cmd>" when it ran, "refused <cmd>" when its hash check stopped it,
//	         "unchecked <cmd>" when it came without one, "replace" for the swap
//	pushes   one line per push: the remote path
const fakeProxyEnv = "MODAVD_EMU_FAKE_ADB_PROXY"

var (
	fakeCheckRE = regexp.MustCompile(`\[ "\$1" = "([0-9a-f]{64})" \] \|\| exit 126; exec (\S+) (\w+)$`)
	fakeRunRE   = regexp.MustCompile(`(\S*modavd-proxyd) (start|stop|status)$`)
)

// fakeProxyGuest answers the per-app proxy's adb calls; handled is false for the others.
func fakeProxyGuest(args []string, out io.Writer) (handled bool, code int) {
	dir := os.Getenv(fakeProxyEnv)
	if dir == "" {
		return false, 0
	}
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		return strings.TrimSpace(string(b))
	}
	write := func(name, s string) { os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644) }
	appendLine := func(name, s string) {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
		if err == nil {
			f.WriteString(s + "\n")
			f.Close()
		}
	}
	k := slices.IndexFunc(args, func(a string) bool { return a == "shell" || a == "push" })
	if k < 0 || k+1 >= len(args) {
		return false, 0
	}
	if args[k] == "push" && k+2 < len(args) {
		local, remote := args[k+1], args[k+2]
		b, err := os.ReadFile(local)
		if err != nil {
			return true, 1
		}
		appendLine("pushes", remote)
		switch {
		case strings.HasSuffix(remote, "/"+appproxy.DaemonName+".new"):
			s := sha256.Sum256(b)
			write("pending", hex.EncodeToString(s[:]))
		case strings.HasSuffix(remote, "/"+appproxy.DaemonName):
			s := sha256.Sum256(b)
			write("sum", hex.EncodeToString(s[:]))
		case strings.HasSuffix(remote, "/"+appproxy.ConfigName+".new"):
			write("config.new", string(b))
		case strings.HasSuffix(remote, "/"+appproxy.ConfigName):
			write("config", string(b))
		}
		return true, 0
	}
	cmd := strings.Join(args[k+1:], " ")
	switch {
	case strings.HasPrefix(cmd, "mkdir -p "+appproxy.GuestDir):
		return true, 0
	case strings.HasPrefix(cmd, "sha256sum "+proxyExe):
		if s := read("sum"); s != "" {
			fmt.Fprintf(out, "%s  %s\n", s, proxyExe)
			return true, 0
		}
		fmt.Fprintf(out, "sha256sum: %s: No such file or directory\n", proxyExe)
		return true, 1
	case strings.HasPrefix(cmd, "test -x "+proxyExe):
		if read("sum") != "" {
			return true, 0
		}
		return true, 1
	case strings.HasPrefix(cmd, "mv -f "+appproxy.GuestDir+"/"+appproxy.ConfigName+".new"):
		write("config", read("config.new"))
		return true, 0
	case !strings.HasPrefix(cmd, "su 0 sh -c '") || !strings.HasSuffix(cmd, "'"):
		return false, 0
	}
	script := strings.TrimSuffix(strings.TrimPrefix(cmd, "su 0 sh -c '"), "'")
	if _, err := os.Stat(filepath.Join(dir, "mute")); err == nil {
		fmt.Fprintln(out, "error: closed")
		return true, 1
	}
	if strings.Contains(script, "mv -f "+proxyExe+".new "+proxyExe) {
		appendLine("root", "replace")
		if _, err := os.Stat(filepath.Join(dir, "tamper")); err == nil {
			write("sum", strings.Repeat("ab", 32))
		} else {
			write("sum", read("pending"))
		}
		return true, 0
	}
	var verb string
	if m := fakeCheckRE.FindStringSubmatch(script); m != nil {
		verb = m[3]
		if read("sum") == "" {
			return true, 127
		}
		if m[1] != read("sum") {
			appendLine("root", "refused "+verb)
			return true, 126
		}
		appendLine("root", verb)
	} else if m := fakeRunRE.FindStringSubmatch(script); m != nil {
		verb = m[2]
		appendLine("root", "unchecked "+verb)
	} else {
		return false, 0
	}
	st := appproxy.Status{Version: "test", Running: verb != "stop", PID: 4242, Rules: appproxy.RulesOK,
		Apps: []appproxy.AppStatus{}}
	switch {
	case verb == "stop":
		st.Rules = appproxy.RulesOff
	case read("rules") != "":
		st.Rules = read("rules")
	}
	b, _ := json.Marshal(st)
	fmt.Fprintln(out, string(b))
	if st.Rules != appproxy.RulesOK && verb == "start" {
		return true, 1
	}
	return true, 0
}

// proxyGuest is a fake guest for instance 6 of a port plan root (portPlanRoot), with daemon as the daemon this
// modavd carries.
type proxyGuest struct {
	dir    string
	daemon carried
}

func newProxyGuest(t *testing.T, content string) *proxyGuest {
	t.Helper()
	g := &proxyGuest{dir: testutil.TempDir(t)}
	local := filepath.Join(testutil.TempDir(t), appproxy.DaemonName)
	if err := os.WriteFile(local, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256([]byte(content))
	g.daemon = carried{Local: local, Sum: hex.EncodeToString(s[:])}
	saved := daemonFile
	daemonFile = func(string) (carried, error) { return g.daemon, nil }
	t.Cleanup(func() { daemonFile = saved })
	t.Setenv(fakeProxyEnv, g.dir)
	return g
}

func (g *proxyGuest) get(name string) string {
	b, _ := os.ReadFile(filepath.Join(g.dir, name))
	return strings.TrimSpace(string(b))
}

func (g *proxyGuest) set(name, s string) {
	os.WriteFile(filepath.Join(g.dir, name), []byte(s), 0o644)
}

func (g *proxyGuest) lines(name string) []string {
	if s := g.get(name); s != "" {
		return strings.Split(s, "\n")
	}
	return nil
}

// reset forgets what was done so far (the guest's files stay).
func (g *proxyGuest) reset() {
	os.Remove(filepath.Join(g.dir, "root"))
	os.Remove(filepath.Join(g.dir, "pushes"))
}

func setProxyMeta(t *testing.T, m *Manager, i int, s appproxy.Setting) {
	t.Helper()
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(appproxy.MetaKey, settingValue(meta.Get(appproxy.MetaKey), s))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestPutAppProxyGuest goes through putting the per-app proxy into a (fake) guest: the daemon only by way of .new,
// never run as root unless the hash check in the same command passes, its config by way of .new, rules that are not in
// place reported as unsupported, an old version replaced before it is stopped, a boot with the setting off stopping a
// daemon that is there.
func TestPutAppProxyGuest(t *testing.T) {
	r, _ := portPlanRoot(t)
	ctx := context.Background()
	col := &logx.Collector{}
	m := New(r, logx.Nop()).withLog(col.Sink())
	six := 6
	if _, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	g := newProxyGuest(t, "the daemon of this modavd")
	on := appproxy.Setting{Enabled: true, Server: "socks5://10.0.2.2:7890", Apps: []string{"com.example.game"}}

	// a fresh guest: pushed as .new, put in place, the config by way of .new, then a checked start
	setProxyMeta(t, m, six, on)
	s, st, err := m.applyAppProxy(ctx, six)
	if err != nil || !s.Active() || st == nil || st.Rules != appproxy.RulesOK {
		t.Fatalf("fresh: %+v %+v %v", s, st, err)
	}
	if got, want := g.lines("pushes"), []string{proxyExe + ".new", appproxy.GuestDir + "/" + appproxy.ConfigName + ".new"}; !slices.Equal(got, want) {
		t.Errorf("pushes %q, want %q", got, want)
	}
	if got := g.lines("root"); !slices.Equal(got, []string{"replace", "start"}) {
		t.Errorf("root commands %q", got)
	}
	var cfg appproxy.Config
	if err := json.Unmarshal([]byte(g.get("config")), &cfg); err != nil || !slices.Equal(cfg.Apps, on.Apps) || cfg.Server != on.Server {
		t.Errorf("config %q %v", g.get("config"), err)
	}

	// the same daemon there: not pushed again
	g.reset()
	if _, _, err := m.applyAppProxy(ctx, six); err != nil {
		t.Fatal(err)
	}
	if got := g.lines("pushes"); len(got) != 1 || !strings.HasSuffix(got[0], appproxy.ConfigName+".new") {
		t.Errorf("pushes %q, want only the config", got)
	}

	// another file there, and the swap leaves another one again (it was changed under modavd): not run as root
	g.reset()
	g.set("sum", strings.Repeat("cd", 32))
	g.set("tamper", "1")
	_, _, err = m.applyAppProxy(ctx, six)
	if !errors.Is(err, errOtherDaemon) || errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("tampered: %v", err)
	}
	if got := g.lines("root"); !slices.Equal(got, []string{"replace", "refused start"}) {
		t.Errorf("tampered: root commands %q", got)
	}
	os.Remove(filepath.Join(g.dir, "tamper"))

	// rules that did not go in place: unsupported, not success
	g.reset()
	g.set("sum", g.daemon.Sum)
	g.set("rules", appproxy.RulesFailed)
	if _, _, err := m.applyAppProxy(ctx, six); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "没有生效") {
		t.Errorf("rules failed: %v", err)
	}
	os.Remove(filepath.Join(g.dir, "rules"))

	// the boot's step with the setting off: an old daemon there is replaced by this one, then stopped
	g.reset()
	g.set("sum", strings.Repeat("ef", 32))
	setProxyMeta(t, m, six, appproxy.Setting{Server: on.Server, Apps: on.Apps})
	var lines []string
	m.withLog(func(_ logx.Level, msg string) { lines = append(lines, msg) }).setupAppProxy(ctx, six)
	if got := g.lines("root"); !slices.Equal(got, []string{"replace", "stop"}) {
		t.Errorf("off at boot: root commands %q", got)
	}
	// the stop does not say whether a daemon ran before, so the line does not claim one was stopped
	if !slices.Contains(lines, "实例 6 按应用走代理：已关，客体里没有在跑的客体程序，也没有它的规则") ||
		slices.ContainsFunc(lines, func(s string) bool { return strings.Contains(s, "已停") }) {
		t.Errorf("off at boot: messages %q", lines)
	}
	// no daemon there: nothing to stop, nothing run
	g.reset()
	g.set("sum", "")
	m.setupAppProxy(ctx, six)
	if got := g.lines("root"); len(got) != 0 {
		t.Errorf("off at boot, no daemon: root commands %q", got)
	}

	// a failed apply at boot: a warning (start's warnings)
	g.reset()
	g.set("tamper", "1")
	setProxyMeta(t, m, six, on)
	m.setupAppProxy(ctx, six)
	if msgs := col.Messages(); !slices.ContainsFunc(msgs, func(s string) bool { return strings.Contains(s, "这次开机直连") }) {
		t.Errorf("no warning: %q", msgs)
	}
	os.Remove(filepath.Join(g.dir, "tamper"))

	// a query: another daemon there is not run, and the notes say why
	g.reset()
	g.set("sum", strings.Repeat("12", 32))
	var notes []string
	if st, why := m.guestStatus(ctx, six, &notes); st != nil || why != "" || len(notes) != 1 || !strings.Contains(notes[0], "不匹配") {
		t.Errorf("query of another daemon: %+v %q %q", st, why, notes)
	}
	// a guest that does not answer: no status, and why (which a guest without the daemon has none of)
	g.set("sum", g.daemon.Sum)
	g.set("mute", "1")
	notes = nil
	if st, why := m.guestStatus(ctx, six, &notes); st != nil || !strings.Contains(why, "代理服务未正常响应") || strings.Contains(why, "exit ") || len(notes) != 0 {
		t.Errorf("a guest that does not answer: %+v %q %q", st, why, notes)
	}
	os.Remove(filepath.Join(g.dir, "mute"))
	g.set("sum", "")
	if st, why := m.guestStatus(ctx, six, &notes); st != nil || why != "" || len(notes) != 0 {
		t.Errorf("no daemon there: %+v %q %q", st, why, notes)
	}
	if got := g.lines("root"); !slices.Equal(got, []string{"refused status"}) {
		t.Errorf("query: root commands %q", got)
	}
}

// TestSetupAppProxyUnset: a boot of an instance that never had the setting does not touch the guest at all.
func TestSetupAppProxyUnset(t *testing.T) {
	r, log := portPlanRoot(t)
	ctx := context.Background()
	m := New(r, logx.Nop())
	six := 6
	if _, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	newProxyGuest(t, "the daemon")
	before, _ := os.ReadFile(log)
	m.setupAppProxy(ctx, six)
	after, _ := os.ReadFile(log)
	if len(after) != len(before) {
		t.Errorf("adb called: %s", after[len(before):])
	}
}

// ==================== appproxy_test.go ====================
func startTestProxy(t *testing.T, mode testproxy.Mode) *testproxy.Proxy {
	t.Helper()
	p, err := testproxy.Start(testproxy.Options{Mode: mode})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

// deadPort is a loopback port nobody listens on.
func deadPort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}

// noHostProxy clears the proxy variables, so auto finds what the test sets (and the Windows settings, which a test
// cannot fake from here, are only read when none is set).
func noHostProxy(t *testing.T) {
	for _, k := range []string{"ALL_PROXY", "all_proxy", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy",
		"NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}
}

func TestAppProxyClearServer(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := t.Context()
	i := 3
	if _, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &i}); err != nil {
		t.Fatal(err)
	}
	old, err := jsonord.Parse([]byte(`{"enabled":true,"server":"http://10.0.2.2:7890","apps":["a.b"],"dns":"1.1.1.1:53","extra":"keep"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{appproxy.MetaKey: old}); err != nil {
		t.Fatal(err)
	}
	empty, off := "", false
	if _, err := m.SetAppProxy(ctx, i, appproxy.Change{Server: &empty}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("clear while enabled: %v", err)
	}
	if r, err := m.AppProxy(ctx, i); err != nil || !r.Enabled || r.Server != "http://10.0.2.2:7890" {
		t.Fatalf("rejected change: %+v %v", r, err)
	}
	for range 2 {
		r, err := m.SetAppProxy(ctx, i, appproxy.Change{Enabled: &off, Server: &empty})
		if err != nil || r.Enabled || r.Server != "" || r.Applied != "off" {
			t.Fatalf("clear: %+v %v", r, err)
		}
		r, err = m.AppProxy(ctx, i)
		if err != nil || r.Enabled || r.Server != "" || !slices.Equal(r.Apps, []string{"a.b"}) || r.DNS != "1.1.1.1:53" {
			t.Fatalf("read back: %+v %v", r, err)
		}
		if v, _ := m.Root.InstanceMeta(i).Get(appproxy.MetaKey).Obj().Get("extra").Str(); v != "keep" {
			t.Fatal("lost unknown setting")
		}
	}
}

func TestAppProxySetting(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	i := 3
	_, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &i})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	ptr := func(b bool) *bool { return &b }
	str := func(s string) *string { return &s }

	// never set
	r, err := m.AppProxy(ctx, i)
	if err != nil || r.Enabled || r.Server != "" || r.Apps == nil || len(r.Apps) != 0 || r.Guest != nil {
		t.Fatalf("unset: %+v %v", r, err)
	}
	if in, _ := m.Info(ctx, i); in.AppProxy != nil {
		t.Fatalf("summary of an unset proxy: %+v", in.AppProxy)
	}

	// on, an address without its kind: probed (a SOCKS5 proxy), loopback stored as the guest's 10.0.2.2
	p := startTestProxy(t, testproxy.ModeSOCKS5)
	port := p.Addr().Port()
	r, err = m.SetAppProxy(ctx, i, appproxy.Change{Enabled: ptr(true), Server: str(fmt.Sprintf("localhost:%d", port)),
		Add: []string{"com.example.game"}})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("socks5://10.0.2.2:%d", port)
	if !r.Enabled || r.Server != want || !slices.Equal(r.Apps, []string{"com.example.game"}) || r.Applied != "next_boot" ||
		len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "10.0.2.2") {
		t.Fatalf("on: %+v", r)
	}
	// stored next to the other keys, in order
	meta := m.Root.InstanceMeta(i)
	if !meta.Has("memoryMb") || !slices.Equal(meta.Get(appproxy.MetaKey).Obj().Keys(), []string{"enabled", "server", "apps"}) {
		t.Fatalf("meta keys %v / %v", meta.Keys(), meta.Get(appproxy.MetaKey).Obj().Keys())
	}
	if in, _ := m.Info(ctx, i); in.AppProxy == nil || !in.AppProxy.Enabled || in.AppProxy.Apps != 1 || in.AppProxy.Server != want {
		t.Fatalf("summary %+v", in.AppProxy)
	}

	// off keeps the address and the list
	r, err = m.SetAppProxy(ctx, i, appproxy.Change{Enabled: ptr(false)})
	if err != nil || r.Enabled || r.Server != want || len(r.Apps) != 1 || r.Applied != "off" {
		t.Fatalf("off: %+v %v", r, err)
	}

	// refused changes leave it as it was
	dead := fmt.Sprintf("127.0.0.1:%d", deadPort(t))
	for name, c := range map[string]struct {
		ch   appproxy.Change
		code string
	}{
		"bad package":       {appproxy.Change{Add: []string{"not a package"}}, errs.InvalidArgument},
		"nobody there":      {appproxy.Change{Server: str(dead)}, errs.ProxyUnavailable},
		"not an address":    {appproxy.Change{Server: str("proxy.lan")}, errs.InvalidArgument},
		"name with a kind":  {appproxy.Change{Server: str("socks5://proxy.lan:1080")}, errs.InvalidArgument},
		"nothing to change": {appproxy.Change{}, errs.Usage},
	} {
		if _, err := m.SetAppProxy(ctx, i, c.ch); errs.CodeOf(err) != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}
	if r, _ := m.AppProxy(ctx, i); r.Enabled || r.Server != want || len(r.Apps) != 1 {
		t.Fatalf("after refused changes: %+v", r)
	}

	// on with an address that does not answer: stored, with a warning
	r, err = m.SetAppProxy(ctx, i, appproxy.Change{Enabled: ptr(true), Server: str("http://" + dead)})
	if err != nil || r.Server != "http://10.0.2.2:"+strings.Split(dead, ":")[1] ||
		!slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "可能无法联网") }) {
		t.Fatalf("dead proxy: %+v %v", r, err)
	}

	// auto: HTTPS_PROXY names an HTTP proxy, but the port speaks SOCKS5 too (a mixed port): SOCKS5 it is
	noHostProxy(t)
	t.Setenv("HTTPS_PROXY", fmt.Sprintf("http://127.0.0.1:%d", port))
	r, err = m.SetAppProxy(ctx, i, appproxy.Change{Server: str("auto"), Apps: &[]string{"a.b", "c.d"}})
	if err != nil || r.Server != want || !slices.Equal(r.Apps, []string{"a.b", "c.d"}) ||
		!slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "HTTPS_PROXY") }) {
		t.Fatalf("auto: %+v %v", r, err)
	}
	// auto with nothing set on the host: an error, nothing changed
	noHostProxy(t)
	t.Setenv("HTTPS_PROXY", "socks5://proxy.lan:1080") // a name: not usable in the guest, skipped
	if _, err := m.SetAppProxy(ctx, i, appproxy.Change{Server: str("auto")}); err != nil && errs.CodeOf(err) != errs.ProxyUnavailable {
		t.Fatalf("auto, nothing usable: %v", err)
	}

	// test: what speaks there, from the host
	if _, err := m.SetAppProxy(ctx, i, appproxy.Change{Server: str(fmt.Sprintf("socks5://127.0.0.1:%d", port))}); err != nil {
		t.Fatal(err)
	}
	noUDP := startTestProxy(t, testproxy.ModeSOCKS5NoUDP)
	if _, err := m.SetAppProxy(ctx, i, appproxy.Change{Server: str(fmt.Sprintf("socks5://127.0.0.1:%d", noUDP.Addr().Port()))}); err != nil {
		t.Fatal(err)
	}
	tr, err := m.TestAppProxy(ctx, i)
	if err != nil || tr.Kind != "socks5" || tr.UDP != "unsupported" || tr.HostAddr != noUDP.Addr().String() || tr.Guest != nil {
		t.Fatalf("test: %+v %v", tr, err)
	}

	// a value that is not a setting (not an object; an object with an address that is no proxy's) is not overwritten
	bad, err := jsonord.Parse([]byte(`{"enabled": true, "server": "socks5://proxy.lan:1080", "apps": ["a.b"]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []*jsonord.Value{jsonord.NewString("x"), bad} {
		if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{appproxy.MetaKey: v}); err != nil {
			t.Fatal(err)
		}
		if _, err := m.AppProxy(ctx, i); errs.CodeOf(err) != errs.MetadataUnreadable {
			t.Fatalf("bad value read: %v", err)
		}
		if _, err := m.SetAppProxy(ctx, i, appproxy.Change{Enabled: ptr(false)}); errs.CodeOf(err) != errs.MetadataUnreadable {
			t.Fatalf("bad value overwritten: %v", err)
		}
		if in, _ := m.Info(ctx, i); in.AppProxy == nil {
			t.Error("a bad value: no summary at all")
		}
	}
}

// startMixedProxy listens on a loopback port that answers both a SOCKS5 greeting and an HTTP CONNECT.
func startMixedProxy(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				if b, err := br.Peek(1); err == nil && b[0] == 5 {
					var g [3]byte
					if _, err := io.ReadFull(br, g[:]); err == nil {
						c.Write([]byte{5, 0})
					}
					return
				}
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					if line == "\r\n" {
						break
					}
				}
				c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n"))
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// TestAppProxyTestKeepsSavedScheme: a mixed port saved as http stays http when tested, with no scheme mismatch note.
func TestAppProxyTestKeepsSavedScheme(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	i := 3
	_, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &i})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	port := startMixedProxy(t)
	server := fmt.Sprintf("http://127.0.0.1:%d", port)
	r, err := m.SetAppProxy(ctx, i, appproxy.Change{Server: &server})
	if err != nil || r.Server != fmt.Sprintf("http://10.0.2.2:%d", port) {
		t.Fatalf("save: %+v %v", r, err)
	}
	tr, err := m.TestAppProxy(ctx, i)
	if err != nil || tr.Kind != "http" || tr.UDPError != "" {
		t.Fatalf("test: %+v %v", tr, err)
	}
	if strings.Contains(tr.UDPError, "那个端口说的是") {
		t.Fatalf("scheme mismatch note: %q", tr.UDPError)
	}
}

// TestSetAppProxyRefusesUnreadableEngine: the list shows an unreadable
// mas-avd.json as classic, but writing the proxy setting reads the engine
// strictly: it is refused before anything is written.
func TestSetAppProxyRefusesUnreadableEngine(t *testing.T) {
	m, _ := opsTestManager(t)
	i := 3
	if _, err := m.Create(t.Context(), CreateRequest{filesOnly: true, Index: &i}); err != nil {
		t.Fatal(err)
	}
	breakMetadata(t, m)
	on, server := true, "socks5://127.0.0.1:9"
	_, err := m.SetAppProxy(t.Context(), i, appproxy.Change{Enabled: &on, Server: &server})
	if errs.CodeOf(err) != errs.MetadataUnreadable ||
		!strings.Contains(err.Error(), "读不到实例 "+strconv.Itoa(i)+" 的引擎类型") {
		t.Fatalf("set proxy with unreadable metadata: %v", err)
	}
	if got, _ := os.ReadFile(m.Root.MetadataPath()); string(got) != `{"broken": ` {
		t.Errorf("metadata rewritten: %q", got)
	}
}

// TestSetAppProxyRechecksEngineAtWrite: the entry is made to read the instance
// as classic (as the list would after a failed read); the write re-reads the
// engine under the metadata lock, sees a next instance and refuses before
// changing the setting.
func TestSetAppProxyRechecksEngineAtWrite(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	before, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	saved := readInstanceEngine
	readInstanceEngine = func(*Manager, int, string) (engine.Kind, error) { return engine.Classic, nil }
	t.Cleanup(func() { readInstanceEngine = saved })
	on, server := true, "socks5://127.0.0.1:9"
	_, err = m.SetAppProxy(t.Context(), i, appproxy.Change{Enabled: &on, Server: &server})
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "实例引擎已变更") {
		t.Fatalf("proxy written despite the engine: %v", err)
	}
	if after, _ := os.ReadFile(m.Root.MetadataPath()); string(after) != string(before) {
		t.Errorf("metadata changed:\n got %s\nwant %s", after, before)
	}
}

// ==================== apps_windows_test.go ====================
// Installing on an instance whose qemu does not run is Unsupported, decided by the Manager's own process scan before
// any adb command (not even getprop).
func TestInstallAPKNotRunning(t *testing.T) {
	m, i := opsTestInstance(t)
	apk := filepath.Join(opsTestTempDir(t), "game.apk")
	if err := os.WriteFile(apk, []byte("PK"), 0o644); err != nil {
		t.Fatal(err)
	}
	asked := qemuScanRecorder(t)
	_, err := m.InstallAPK(context.Background(), i, apk)
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "尚未开机完成，不能安装应用") {
		t.Fatalf("install: %v", err)
	}
	if len(*asked) != 1 || !slices.Equal((*asked)[0], []int{i}) {
		t.Fatalf("scans = %v", *asked)
	}
	// The path is checked first: a bad one never gets to the scan.
	if _, err := m.InstallAPK(context.Background(), i, filepath.Join(filepath.Dir(apk), "missing.apk")); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("missing apk: %v", err)
	}
	if len(*asked) != 1 {
		t.Fatalf("a bad path scanned: %v", *asked)
	}
}

// installTestAPK is an instance and an .apk file to install on it (never really installed: no qemu runs).
func installTestAPK(t *testing.T) (*Manager, int, string) {
	t.Helper()
	m, i := opsTestInstance(t)
	apk := filepath.Join(opsTestTempDir(t), "game.apk")
	if err := os.WriteFile(apk, []byte("PK"), 0o644); err != nil {
		t.Fatal(err)
	}
	savedWait, savedPoll := installGuestLockWait, installGuestLockPoll
	t.Cleanup(func() { installGuestLockWait, installGuestLockPoll = savedWait, savedPoll })
	installGuestLockPoll = 10 * time.Millisecond
	return m, i, apk
}

// While a start holds the guest lock (mounting the Vulkan fix restarts zygote) an install waits up to
// installGuestLockWait for it, then is Busy without having looked at the instance at all.
func TestInstallAPKGuestLockBusy(t *testing.T) {
	m, i, apk := installTestAPK(t)
	installGuestLockWait = 150 * time.Millisecond
	l, ok, err := win.TryLock(m.guestLockPath(i))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	defer l.Unlock()
	asked := qemuScanRecorder(t)
	started := time.Now()
	_, err = m.InstallAPK(context.Background(), i, apk)
	if errs.CodeOf(err) != errs.Busy || !strings.HasPrefix(err.Error(), fmt.Sprintf("实例 %d 正在更新系统组件，暂不能安装应用", i)) {
		t.Fatalf("install: %v (%s)", err, errs.CodeOf(err))
	}
	wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: "guest"})
	if d := time.Since(started); d < installGuestLockWait {
		t.Fatalf("gave up after %v", d)
	}
	if len(*asked) != 0 {
		t.Fatalf("looked at the instance without the guest lock: %v", *asked)
	}

	// A cancel ends the wait.
	installGuestLockWait = 5 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	if _, err := m.InstallAPK(ctx, i, apk); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("canceled: %v", err)
	}
}

// Once the start lets go of the guest lock the install goes on, holding the lock itself through the online check (and
// the adb install after it), and lets go when it returns.
func TestInstallAPKHoldsGuestLock(t *testing.T) {
	m, i, apk := installTestAPK(t)
	installGuestLockWait = 5 * time.Second
	l, ok, err := win.TryLock(m.guestLockPath(i))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	go func() { time.Sleep(100 * time.Millisecond); l.Unlock() }()
	var scans atomic.Int32
	var heldDuringScan atomic.Bool
	saved := qemuScan
	t.Cleanup(func() { qemuScan = saved })
	qemuScan = func([]int) map[int]win.Process {
		scans.Add(1)
		heldDuringScan.Store(m.lockHeld(i, "guest"))
		return map[int]win.Process{} // not running: Unsupported, no adb
	}
	started := time.Now()
	_, err = m.InstallAPK(context.Background(), i, apk)
	if errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("install: %v", err)
	}
	if d := time.Since(started); d < 100*time.Millisecond {
		t.Fatalf("did not wait for the start's guest lock (%v)", d)
	}
	if scans.Load() != 1 || !heldDuringScan.Load() {
		t.Fatalf("scans %d, guest lock held during the check: %v", scans.Load(), heldDuringScan.Load())
	}
	if m.guestLockPath(i) != m.lockPath(i, "guest") {
		t.Fatalf("guest lock path %s", m.guestLockPath(i))
	}
	if m.lockHeld(i, "guest") {
		t.Fatal("guest lock still held after the install returned")
	}
}

// launchTestManager is an instance whose qemu "runs" (the process scan finds one), with a fake guest for the app and
// a start step that must never be reached: LaunchApp opens apps, it does not boot anything.
func launchTestManager(t *testing.T, running bool, f *fakeApp) (m *Manager, i int, scans, guests, boots *atomic.Int32) {
	t.Helper()
	m, i = opsTestInstance(t)
	scans, guests, boots = new(atomic.Int32), new(atomic.Int32), new(atomic.Int32)
	savedScan, savedGuest, savedBoot := qemuScan, appGuestOf, startBootedStep
	t.Cleanup(func() { qemuScan, appGuestOf, startBootedStep = savedScan, savedGuest, savedBoot })
	qemuScan = func([]int) map[int]win.Process {
		scans.Add(1)
		if running {
			return map[int]win.Process{i: {PID: 4242, Created: 1_000_500}}
		}
		return map[int]win.Process{}
	}
	appGuestOf = func(*Manager, int) appGuest {
		guests.Add(1)
		return f.guest()
	}
	startBootedStep = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		boots.Add(1)
		t.Error("launch went into a start")
		return nil, errs.New(errs.Internal, "no boot here")
	}
	return m, i, scans, guests, boots
}

func TestLaunchAppNotRunningNeverBoots(t *testing.T) {
	f := &fakeApp{t: t, pmPath: adb.Result{Out: installed}}
	m, i, scans, guests, boots := launchTestManager(t, false, f)
	res, err := m.LaunchApp(context.Background(), i, AppTarget{Package: "com.example.app"})
	if res != nil || errs.CodeOf(err) != errs.Unsupported || errs.ExitCode(err) != 4 ||
		!strings.Contains(err.Error(), "没有在运行") {
		t.Fatalf("%+v, %v", res, err)
	}
	if scans.Load() != 1 || guests.Load() != 0 || boots.Load() != 0 || len(f.commands) != 0 {
		t.Errorf("scans %d, guests %d, boots %d, commands %q", scans.Load(), guests.Load(), boots.Load(), f.commands)
	}
}

// A bad name is invalid_argument before the instance is looked at (no process scan, no guest).
func TestLaunchAppChecksTheTargetFirst(t *testing.T) {
	f := &fakeApp{t: t}
	m, i, scans, guests, _ := launchTestManager(t, true, f)
	for _, bad := range []AppTarget{
		{Package: ""}, {Package: "app"}, {Package: "com.x;reboot"}, {Package: "com.x", Activity: ".A$B"}, {Package: "com.x", Activity: "a b"},
	} {
		if _, err := m.LaunchApp(context.Background(), i, bad); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if _, err := m.LaunchApp(context.Background(), 5, AppTarget{Package: "com.example.app"}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Errorf("index 5: %v", err)
	}
	if scans.Load() != 0 || guests.Load() != 0 {
		t.Errorf("looked at the instance: scans %d, guests %d", scans.Load(), guests.Load())
	}
}

func TestLaunchAppOnRunningInstance(t *testing.T) {
	const pkg = "com.example.app"
	front := topOf(pkg + "/.Main")
	home := topOf("com.android.launcher3/.Launcher")
	for _, c := range []struct {
		name   string
		target AppTarget
		pre    string
		want   string
		starts int
	}{
		{"cold", AppTarget{Package: pkg}, "pid: \r\n" + home, AppLaunched, 1},
		{"resumed", AppTarget{Package: pkg}, "pid: 77\r\n" + home, AppResumed, 1},
		{"already running", AppTarget{Package: pkg}, "pid: 77\r\n" + front, AppAlreadyRunning, 0},
		{"activity, in front", AppTarget{Package: pkg, Activity: ".Main"}, "pid: 77\r\n" + front, AppResumed, 1},
	} {
		f := &fakeApp{t: t, pmPath: adb.Result{Out: installed}, resolve: adb.Result{Out: pkg + "/.Main\r\n"},
			pre: &adb.Result{Out: c.pre}, tops: []string{front}}
		m, i, _, guests, boots := launchTestManager(t, true, f)
		res, err := m.LaunchApp(context.Background(), i, c.target)
		if err != nil || res == nil || res.Instance != i || res.App == nil || !res.App.OK || res.App.State != c.want {
			t.Fatalf("%s: %+v, %v", c.name, res, err)
		}
		if amStarts(f) != c.starts || guests.Load() != 1 || boots.Load() != 0 {
			t.Errorf("%s: am start %d, guests %d, boots %d: %q", c.name, amStarts(f), guests.Load(), boots.Load(), f.commands)
		}
		b, _ := json.Marshal(res)
		var got struct {
			Instance int
			App      struct {
				Package, State string
				OK             bool
			}
		}
		if err := json.Unmarshal(b, &got); err != nil || got.Instance != i || got.App.Package != pkg || !got.App.OK || got.App.State != c.want {
			t.Errorf("%s: JSON %s (%v)", c.name, b, err)
		}
	}
}

// An app that cannot be opened is the result's failure (the exit code comes from it), not an error of the call.
func TestLaunchAppFailureIsTheResults(t *testing.T) {
	f := &fakeApp{t: t, pmPath: adb.Result{Code: 1}}
	m, i, _, _, _ := launchTestManager(t, true, f)
	res, err := m.LaunchApp(context.Background(), i, AppTarget{Package: "com.example.missing"})
	if err != nil || res == nil || res.App == nil || res.App.OK || res.App.State != "" ||
		res.App.Code != errs.AppNotInstalled || errs.ExitCode(res.App.Err()) != 3 {
		t.Fatalf("%+v, %v", res, err)
	}
}

// While a start (boot, after-boot setup, the bridge's install and restarts) or a stop holds the instance, launch is busy
// and touches nothing: a start still booting has no qemu to find yet, so that is busy too and not "not running".
func TestLaunchAppBusyWhileStartOrStop(t *testing.T) {
	for _, c := range []struct {
		lock    string
		running bool
		text    string
	}{
		{"stop", true, "正在关机"},
		{"start", true, "正在开机"},
		{"start", false, "正在开机"},
		{"stop", false, "正在关机"},
		// The execution bridge's install after the first boot: qemu runs, no start lock and no stop lock is held (the
		// start let go of its own), but the task is not through and restarts the instance once or twice more.
		{"bridge-task", true, "开机流程还没走完"},
		{"bridge-task", false, "开机流程还没走完"}, // the gap between two restarts has no qemu
		{"bridge", true, "正在装卸执行桥"},
	} {
		f := &fakeApp{t: t, pmPath: adb.Result{Out: installed}}
		m, i, _, guests, boots := launchTestManager(t, c.running, f)
		l, ok, err := win.TryLock(m.lockPath(i, c.lock))
		if err != nil || !ok {
			t.Fatalf("TryLock %s: %v %v", c.lock, ok, err)
		}
		res, err := m.LaunchApp(context.Background(), i, AppTarget{Package: "com.example.app"})
		l.Unlock()
		if res != nil || errs.CodeOf(err) != errs.Busy || errs.ExitCode(err) != 5 || !strings.Contains(err.Error(), c.text) {
			t.Fatalf("%s running=%v: %+v, %v", c.lock, c.running, res, err)
		}
		wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: c.lock})
		if guests.Load() != 0 || boots.Load() != 0 || len(f.commands) != 0 {
			t.Errorf("%s: guests %d, boots %d, commands %q", c.lock, guests.Load(), boots.Load(), f.commands)
		}
		// with the lock let go it goes ahead
		if c.running {
			if res, err := m.LaunchApp(context.Background(), i, AppTarget{Package: "com.example.app"}); err != nil || res == nil {
				t.Errorf("%s after unlock: %+v, %v", c.lock, res, err)
			}
		}
	}
}

// A new instance whose setup is still running (creation state "creating" with its lock held) boots on its own account:
// launch is busy then, a setup that failed is not ready (not_ready), and neither reaches the guest.
func TestLaunchAppWaitsForCreation(t *testing.T) {
	for _, c := range []struct {
		state string
		lock  bool
		code  string
	}{
		{creationCreating, true, errs.Busy},
		{creationFailed, false, errs.NotReady},
	} {
		f := &fakeApp{t: t, pmPath: adb.Result{Out: installed}}
		m, i, _, guests, boots := launchTestManager(t, true, f)
		if err := m.creationAttempt().Set(i, c.state, "x", ""); err != nil {
			t.Fatal(err)
		}
		if c.lock {
			l, ok, err := win.TryLock(m.lockPath(i, "create"))
			if err != nil || !ok {
				t.Fatalf("TryLock: %v %v", ok, err)
			}
			defer l.Unlock()
		}
		res, err := m.LaunchApp(context.Background(), i, AppTarget{Package: "com.example.app"})
		if res != nil || errs.CodeOf(err) != c.code {
			t.Fatalf("%s: %+v, %v", c.state, res, err)
		}
		if guests.Load() != 0 || boots.Load() != 0 || len(f.commands) != 0 {
			t.Errorf("%s: guests %d, boots %d, commands %q", c.state, guests.Load(), boots.Load(), f.commands)
		}
	}
}

// ==================== captive_portal_windows_test.go ====================
func TestAfterBootCaptivePortalHTTPSURLBothEngines(t *testing.T) {
	const oldURL = "https://existing.example.com/204"
	const url = "https://probe.example.com/generate_204"
	fakeNextQemu(t)
	noQemuProcesses(t)
	fastDebloatWait(t)
	withVar(t, &afterBootParallel, false)

	for _, kind := range []engine.Kind{engine.Classic, engine.Next} {
		t.Run(string(kind), func(t *testing.T) {
			r, _ := portPlanRoot(t)
			var messages []string
			m := New(r, logx.New(func(_ logx.Level, message string) { messages = append(messages, message) }))
			req := CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")}
			var inst *avd.Instance
			if kind == engine.Next {
				inst = nextBootInstance(t, m, req)
				m.guestTune().RecordPreinstalledVersion(inst.Index)
			} else {
				i := 6
				req.Index, req.filesOnly = &i, true
				if _, err := m.Create(t.Context(), req); err != nil {
					t.Fatal(err)
				}
				var err error
				inst, err = m.instance(i)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := writeInitMetaFixture(m.Root, inst.Index, true, "pixel", "", false, "", nil); err != nil {
				t.Fatal(err)
			}
			f := &nextBootFake{}
			var calls []string
			guestURL, denied := oldURL, false
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				if slices.Contains(args, "push") && args[len(args)-1] == guest.Remote(guest.NetProbe) {
					calls = append(calls, "push")
					return 0
				}
				if len(args) > 1 && args[len(args)-2] == "shell" {
					cmd := args[len(args)-1]
					switch cmd {
					case guesttune.ReadCaptivePortalHTTPS:
						calls = append(calls, "get")
						fmt.Fprintln(out, guestURL)
						return 0
					case "sh " + guest.Remote(guest.NetProbe) + " daemon " + nextPlayFallbackHTTPSURL:
						calls = append(calls, "check")
						return 0
					case guesttune.CaptivePortalHTTPSCommand(url):
						calls = append(calls, "put")
						if denied {
							fmt.Fprintln(stderr, url)
							return 1
						}
						guestURL = url
						return 0
					}
				}
				return f.exec(ctx, args, out, stderr)
			}
			settings := instsettings.Defaults()
			// The independent tuning paths need no live scripts or caches in
			// this test. In particular, the Next Play image can set the probe
			// as ordinary ADB shell even when KernelSU is turned off.
			settings.DownloadDisk, settings.ResourceWatch = false, false
			settings.LaunchPrefetch, settings.BakeLibPatches = false, false
			if kind == engine.Next {
				settings.NextKernelSU = "off"
			}
			run := func(wantCalls ...string) {
				t.Helper()
				calls = nil
				ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
				defer cancel()
				got, err := m.afterBoot(ctx, inst, settings, setupAdopted, "", time.Time{}, "", "", &progressor{})
				if err != nil || got.nextRestart || !slices.Equal(calls, wantCalls) {
					t.Fatalf("boot = %+v, err = %v, probe calls = %v, want %v", got, err, calls, wantCalls)
				}
			}
			if inst.NextPlay() {
				// The guest's script decides; the manager neither reads nor writes the setting itself.
				run("push", "check")
				if guestURL != oldURL {
					t.Fatal("the fallback check changed the guest setting from the host")
				}
			} else {
				run()
				if guestURL != oldURL {
					t.Fatal("non-Play instance changed its existing probe")
				}
			}
			settings.CaptivePortalHTTPSURL = url
			run("get", "put", "get")
			if guestURL != url {
				t.Fatal("the override was not applied")
			}
			run("get")
			guestURL, denied = oldURL, true
			run("get", "put")
			logs := strings.Join(messages, "\n")
			if !strings.Contains(logs, "未能保存 HTTPS 联网探测地址") || strings.Contains(logs, url) {
				t.Fatalf("logs do not contain a privacy-safe warning: %s", logs)
			}
		})
	}
}

// ==================== capture_runtime_windows_test.go ====================
func TestCaptureRuntimeRejectsInvalidTransport(t *testing.T) {
	m, _, _ := reviewCaptureFixture(t)
	for _, raw := range []string{`{}`, `{"port_base":21000,"adb_server_port":20050,"script_adb_server_port":21049}`, `{"port_base":"21000"}`, `{"port_base":21000,"adb_server_port":21050,"script_adb_server_port":21049,"extra":true}`, `{"port_base":21000,"adb_server_port":21050,"script_adb_server_port":21049} {}`} {
		if _, err := captureRuntimeFromToken(m.Root, base64.RawURLEncoding.EncodeToString([]byte(raw))); err == nil {
			t.Fatalf("accepted transport %s", raw)
		}
	}
}

func TestUnreadableMetadataRetainsTrustedCaptureTarget(t *testing.T) {
	for _, failure := range []string{"bad-json", "read-denied"} {
		t.Run(failure, func(t *testing.T) {
			m, old, adbLog := reviewCaptureFixture(t)
			old.Kill()
			old.Wait(time.Second)
			sdk := filepath.Join(m.Root.Dir, "alternate-sdk")
			copyTestExe(t, filepath.Join(sdk, "platform-tools", "adb.exe"))
			if err := m.Root.EditMetadata(func(o *jsonord.Obj) (bool, error) { o.Set("sdkRoot", jsonord.NewString(sdk)); return true, nil }); err != nil {
				t.Fatal(err)
			}
			q := fakeQemu(t, filepath.Join(sdk, "emulator", "qemu", "windows-x86_64"), 6, 21060, false, filepath.Join(m.Root.AvdHome(), "mas_6.avd"))
			qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{6: q} }
			pinned, err := m.Root.SnapshotRuntime()
			if err != nil {
				t.Fatal(err)
			}
			token, err := captureRuntimeToken(pinned)
			if err != nil {
				t.Fatal(err)
			}
			observed := filepath.Join(m.Root.Dir, "capture-env.json")
			t.Setenv("MODAVD_TEST_CAPTURE_ENV", observed)
			if failure == "bad-json" {
				if err := os.WriteFile(m.Root.MetadataPath(), []byte(`{"instances":`), 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				name, _ := syscall.UTF16PtrFromString(m.Root.MetadataPath())
				h, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { syscall.CloseHandle(h) })
			}
			var stderr bytes.Buffer
			done := make(chan int, 1)
			go func() {
				done <- runLogcatCapture([]string{m.Root.Dir, "6", strconv.FormatUint(uint64(q.PID), 10), strconv.FormatUint(q.Created, 10), token}, &stderr, logcatSegmentBytes)
			}()
			t.Cleanup(func() {
				q.Kill()
				q.Wait(time.Second)
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Error("capture did not exit")
				}
			})
			waitLogcatTest(t, func() bool { _, err := os.Stat(observed); return err == nil })
			q.Kill()
			q.Wait(time.Second)
			code := <-done
			done <- code
			if code != 0 {
				t.Fatalf("capture=%d: %s", code, stderr.String())
			}
			var got struct {
				Exe                    string
				Args                   []string
				SDK, Home, AVD, Server string
			}
			b, err := os.ReadFile(observed)
			if err != nil || json.Unmarshal(b, &got) != nil {
				t.Fatal(err, string(b))
			}
			if !strings.EqualFold(got.Exe, filepath.Join(sdk, "platform-tools", "adb.exe")) || got.SDK != sdk || got.Home != sdk || got.AVD != m.Root.AvdHome() || got.Server != strconv.Itoa(pinned.AdbServerPort()) || !logcatCmdlineMatches(got.Args, strconv.Itoa(pinned.AdbServerPort()), "emulator-21060") {
				t.Fatalf("metadata retargeted capture: %s", b)
			}
			if strings.Contains(strings.Join(got.Args, " "), "kernel") {
				t.Fatal("unreadable diagnostic policy did not fall back off")
			}
			guest, err := os.ReadFile(adbLog)
			if err != nil || !bytes.Contains(guest, []byte("logcat -b all -G 16M")) {
				t.Fatalf("ordinary guest buffers were not applied: %s/%v", guest, err)
			}
			for _, line := range strings.Split(strings.TrimSpace(string(guest)), "\n") {
				var args []string
				if json.Unmarshal([]byte(line), &args) != nil {
					continue
				}
				for k, a := range args {
					if a == "-P" && (k+1 >= len(args) || args[k+1] != strconv.Itoa(pinned.AdbServerPort())) {
						t.Fatalf("guest buffer operation retargeted: %q", args)
					}
					if a == "-s" && (k+1 >= len(args) || args[k+1] != "emulator-21060") {
						t.Fatalf("guest serial retargeted: %q", args)
					}
				}
			}
			if strings.Count(stderr.String(), "诊断策略读不了") != 1 {
				t.Fatalf("warning episode=%s", stderr.String())
			}
		})
	}
}

func TestCaptureWithoutInitialTargetNeverGuessesDefaults(t *testing.T) {
	m, q, _ := reviewCaptureFixture(t)
	if err := os.WriteFile(m.Root.MetadataPath(), []byte(`{"instances":`), 0o644); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if code := runLogcatCapture([]string{m.Root.Dir, "6", strconv.FormatUint(uint64(q.PID), 10), strconv.FormatUint(q.Created, 10)}, &output, logcatSegmentBytes); code != 1 || !strings.Contains(output.String(), "不猜默认") {
		t.Fatalf("initial unknown target=%d/%s", code, output.String())
	}
	if files, _ := os.ReadDir(m.Root.LogsDir()); len(files) != 0 {
		t.Fatal("unknown target started writing capture", files)
	}
}

func TestCaptureRejectsForgedDefaultTargetForCustomQemu(t *testing.T) {
	m, q, _ := reviewCaptureFixture(t)
	forged, err := m.Root.WithRuntime(root.RuntimeConfig{PortBase: 20000, AdbServerPort: 20050, ScriptAdbServerPort: 20049})
	if err != nil {
		t.Fatal(err)
	}
	token, _ := captureRuntimeToken(forged)
	var stderr bytes.Buffer
	if code := runLogcatCapture([]string{m.Root.Dir, "6", strconv.FormatUint(uint64(q.PID), 10), strconv.FormatUint(q.Created, 10), token}, &stderr, logcatSegmentBytes); code != 1 || !strings.Contains(stderr.String(), "归属不匹配") {
		t.Fatalf("forged target accepted=%d/%s", code, stderr.String())
	}
}

// ==================== gles32_test.go ====================
// glHooks is playStoreHooks (the qemu scan, starts and stops) plus the GLES 3.2 script's scripted runs: results per
// action, in order, the last repeating; a status entry is "<word>/<prop>"; "?" ran with no RESULT.
type glHooks struct {
	playStoreHooks
	results map[string][]string
}

func (h *glHooks) install(t *testing.T) {
	t.Helper()
	h.playStoreHooks.install(t)
	old := gles32Script
	t.Cleanup(func() { gles32Script = old })
	used := map[string]int{}
	gles32Script = func(_ *Manager, _ context.Context, _ int, action string) (playStoreRun, error) {
		h.calls = append(h.calls, "gles "+action)
		rs := h.results[action]
		if len(rs) == 0 {
			return playStoreRun{}, errs.New(errs.LaunchFailed, "no result scripted for "+action)
		}
		k := min(used[action], len(rs)-1)
		used[action]++
		word, prop, _ := strings.Cut(rs[k], "/")
		if word == "?" {
			return playStoreRun{Ran: true}, errs.New(errs.LaunchFailed, "the script stopped without RESULT")
		}
		run := playStoreRun{Result: word, Ran: true, Lines: []string{}}
		if action == "status" {
			run.Lines = []string{"prop " + prop, "line yes"}
		}
		return run, nil
	}
}

func glInfo(t *testing.T, m *Manager, i int) bool {
	t.Helper()
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	return m.instanceInfo(context.Background(), in, nil, nil).GLES32
}

// TestGLES32OnOff: on an instance that is off, on boots it, runs the script, boots cold, checks and stops it; a
// running one comes back as it ran (window) and stays running; off does the same the other way. The record and
// InstanceInfo.GLES32 follow, and bridge uninstall refuses while it is on.
func TestGLES32OnOff(t *testing.T) {
	m, i := opsTestInstance(t)
	writeBridgeMarker(m.Root, i)
	ctx := context.Background()
	var h glHooks
	h.results = map[string][]string{"on": {gles32ResultReboot}, "off": {gles32ResultReboot},
		"status": {"on/196610"}}
	h.install(t)

	if err := m.GLES32Check(i, "on"); err != nil {
		t.Fatalf("check: %v", err)
	}
	res, err := m.GLES32(ctx, i, "on")
	if err != nil || !res.Enabled || res.State != "on" || res.Prop != "196610" || !res.Restarted || !res.Stopped {
		t.Fatalf("on: %+v %v", res, err)
	}
	if want := []string{"start", "gles on", "stop", "start", "gles status", "stop"}; !slices.Equal(h.calls, want) {
		t.Errorf("on calls %v, want %v", h.calls, want)
	}
	if !m.gles32Wanted(i) || !glInfo(t, m, i) || len(res.Notes) != 0 {
		t.Errorf("wanted %v, info %v, notes %q", m.gles32Wanted(i), glInfo(t, m, i), res.Notes)
	}
	if _, err := m.Bridge(ctx, i, "uninstall"); errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "GLES") {
		t.Errorf("bridge uninstall with the switch on: %v", err)
	}

	// running, with a window: restarted the same way, left running
	h.calls, h.running, h.starts = nil, true, nil
	h.results["status"] = []string{"off/196609"}
	res, err = m.GLES32(ctx, i, "off")
	if err != nil || res.Enabled || res.State != "off" || !res.Restarted || res.Stopped {
		t.Fatalf("off: %+v %v", res, err)
	}
	if want := []string{"gles off", "stop", "start", "gles status"}; !slices.Equal(h.calls, want) {
		t.Errorf("off calls %v, want %v", h.calls, want)
	}
	if m.gles32Wanted(i) || glInfo(t, m, i) {
		t.Error("still recorded after off")
	}
	for k, opt := range h.starts {
		if opt.NoBridge || opt.Headless || !opt.bridgeLocked {
			t.Errorf("start %d: %+v", k, opt)
		}
	}

	// status of a running instance only asks
	h.calls = nil
	h.results["status"] = []string{"pending-on/196609"}
	res, err = m.GLES32(ctx, i, "status")
	if err != nil || res.State != "pending-on" || res.Enabled || res.Prop != "196609" {
		t.Fatalf("status: %+v %v", res, err)
	}
	if want := []string{"gles status"}; !slices.Equal(h.calls, want) {
		t.Errorf("status calls %v", h.calls)
	}
}

func TestInstallerXRecoveryPreservesGuestInComponentOperations(t *testing.T) {
	ctx := context.Background()
	for _, running := range []bool{false, true} {
		m, i := opsTestInstance(t)
		if err := writeBridgeMarker(m.Root, i); err != nil {
			t.Fatal(err)
		}
		if running {
			if err := m.beginInstallerX(i, "e12bdc26-6dd3-4cb5-a597-0e40adce7814"); err != nil {
				t.Fatal(err)
			}
		}
		blocked := installerXRecoveryError(i, "true", errInstallerXUnsafe)
		gl := glHooks{playStoreHooks: playStoreHooks{running: running, startErr: blocked},
			results: map[string][]string{"on": {gles32ResultReboot}}}
		gl.install(t)
		if _, err := m.GLES32(ctx, i, "on"); !installerXNeedsRecovery(err) {
			t.Fatalf("GLES32 returned %v", err)
		}
		store := playStoreHooks{
			ready: yes(), running: running, startErr: blocked,
			results: map[string][]string{"install": {playStoreInstalled}},
		}
		store.install(t)
		if _, err := m.PlayStore(ctx, i, "install"); !installerXNeedsRecovery(err) {
			t.Fatalf("PlayStore returned %v", err)
		}
		var want []string
		if !running {
			want = []string{"start"}
		}
		if !slices.Equal(gl.guestCalls(), want) || !slices.Equal(store.guestCalls(), want) {
			t.Fatalf("running=%v GLES32 calls %v, PlayStore calls %v, want %v", running, gl.guestCalls(), store.guestCalls(), want)
		}
	}
}

// TestGLES32AlreadyAndPending: a file that already is as asked needs no boot when the guest agrees, one when it does
// not (an earlier run stopped before its cold boot).
func TestGLES32AlreadyAndPending(t *testing.T) {
	m, i := opsTestInstance(t)
	writeBridgeMarker(m.Root, i)
	var h glHooks
	h.running = true
	h.results = map[string][]string{"on": {gles32ResultAlready}, "status": {"on/196610"}}
	h.install(t)
	res, err := m.GLES32(context.Background(), i, "on")
	if err != nil || !res.Enabled || res.Restarted {
		t.Fatalf("already: %+v %v", res, err)
	}
	if want := []string{"gles on", "gles status", "gles status"}; !slices.Equal(h.calls, want) {
		t.Errorf("calls %v, want %v", h.calls, want)
	}

	var p glHooks
	p.running = true
	p.results = map[string][]string{"on": {gles32ResultAlready}, "status": {"pending-on/196609", "on/196610"}}
	p.install(t)
	res, err = m.GLES32(context.Background(), i, "on")
	if err != nil || !res.Enabled || !res.Restarted {
		t.Fatalf("pending: %+v %v", res, err)
	}
	if want := []string{"gles on", "gles status", "stop", "start", "gles status"}; !slices.Equal(p.calls, want) {
		t.Errorf("calls %v, want %v", p.calls, want)
	}
}

// TestGLES32PlayStoreNote: an instance with the Play Store gets the note about the store's old device info.
func TestGLES32PlayStoreNote(t *testing.T) {
	m, i := opsTestInstance(t)
	writeBridgeMarker(m.Root, i)
	if err := m.setPlayStoreWanted(i, true); err != nil {
		t.Fatal(err)
	}
	var h glHooks
	h.running = true
	h.results = map[string][]string{"on": {gles32ResultReboot}, "status": {"on/196610"}}
	h.install(t)
	res, err := m.GLES32(context.Background(), i, "on")
	if err != nil || len(res.Notes) != 1 || res.Notes[0] != GLES32PlayStoreNote || !strings.Contains(res.Notes[0], "清除数据") {
		t.Fatalf("notes: %+v %v", res, err)
	}
}

// TestGLES32Refused: on and off need the bridge (refused before anything is touched, with the reason the manager
// offers a way out by), status a running instance, the action a known word; a script that cannot write is not ready.
func TestGLES32Refused(t *testing.T) {
	m, i := opsTestInstance(t)
	ctx := context.Background()
	var h glHooks
	h.install(t)
	os.Remove(bridgeMarker(m.Root, i)) // a files-only create placed it
	reason := func(err error) string { return errs.DetailsOf(err)[errs.Reason] }
	for _, action := range []string{"on", "off"} {
		for _, call := range []func() error{
			func() error { _, err := m.GLES32(ctx, i, action); return err },
			func() error { return m.GLES32Check(i, action) },
		} {
			if err := call(); errs.CodeOf(err) != errs.NotReady || reason(err) != GLES32ReasonNoBridge || !strings.Contains(err.Error(), "执行桥") {
				t.Errorf("%s without the bridge: %v %v", action, err, errs.DetailsOf(err))
			}
		}
	}
	if len(h.guestCalls()) != 0 || m.gles32Wanted(i) {
		t.Errorf("touched: %v", h.calls)
	}
	if _, err := m.GLES32(ctx, i, "status"); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("status of an instance that is off: %v", err)
	}
	if _, err := m.GLES32(ctx, i, "toggle"); errs.CodeOf(err) != errs.Usage {
		t.Errorf("unknown action: %v", err)
	}
	if err := m.GLES32Check(7, "on"); errs.CodeOf(err) != errs.NotFound {
		t.Errorf("an instance that is not there: %v", err)
	}
	if len(h.guestCalls()) != 0 {
		t.Errorf("calls %v", h.calls)
	}

	writeBridgeMarker(m.Root, i)
	h.results = map[string][]string{"on": {gles32ResultNotWriting}}
	if _, err := m.GLES32(ctx, i, "on"); errs.CodeOf(err) != errs.NotReady || reason(err) != GLES32ReasonNoBridge {
		t.Errorf("not writable: %v", err)
	}
	if m.gles32Wanted(i) {
		t.Error("recorded after a script that wrote nothing")
	}
}

// TestGLES32FailureStopsAgain: an instance that was off is shut down again when the script fails, when it stops
// without RESULT, when the cold boot fails and when the check after it disagrees; the last is an error that names the
// version the guest reports. A running one is left running.
func TestGLES32FailureStopsAgain(t *testing.T) {
	m, i := opsTestInstance(t)
	writeBridgeMarker(m.Root, i)
	ctx := context.Background()
	cases := []struct {
		name    string
		results map[string][]string
		start   int // the n-th start fails (1-based; 0: none)
		want    []string
	}{
		{"script fails", map[string][]string{"on": {"failed"}}, 0, []string{"start", "gles on", "stop"}},
		{"no RESULT", map[string][]string{"on": {"?"}}, 0, []string{"start", "gles on", "stop"}},
		{"check disagrees", map[string][]string{"on": {gles32ResultReboot}, "status": {"pending-on/196609"}}, 0,
			[]string{"start", "gles on", "stop", "start", "gles status", "stop"}},
		{"cold boot fails", map[string][]string{"on": {gles32ResultReboot}, "status": {"on/196610"}}, 2,
			[]string{"start", "gles on", "stop", "start", "stop"}},
	}
	for _, c := range cases {
		var h glHooks
		h.results = c.results
		h.install(t)
		if c.start > 0 {
			n := 0
			inner := playStoreStart
			playStoreStart = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
				n++
				if n == c.start {
					h.calls = append(h.calls, "start")
					return nil, errs.New(errs.LaunchFailed, "boom")
				}
				return inner(m, ctx, i, opt)
			}
		}
		res, err := m.GLES32(ctx, i, "on")
		if err == nil || res == nil || !res.Stopped || !slices.Equal(h.calls, c.want) {
			t.Errorf("%s: %+v %v, calls %v want %v", c.name, res, err, h.calls, c.want)
		}
		if c.name == "check disagrees" && (err == nil || !strings.Contains(errs.OutputOf(err), "196609")) {
			t.Errorf("%s: the error does not name the version: %v", c.name, err)
		}
	}

	var h glHooks
	h.running = true
	h.results = map[string][]string{"on": {"failed"}}
	h.install(t)
	if res, err := m.GLES32(ctx, i, "on"); err == nil || res.Stopped || slices.Contains(h.calls, "stop") {
		t.Errorf("a running instance: %+v %v %v", res, err, h.calls)
	}
}

// TestGLES32TakesBridgeLock: one held elsewhere makes the switch busy.
func TestGLES32TakesBridgeLock(t *testing.T) {
	m, i := opsTestInstance(t)
	writeBridgeMarker(m.Root, i)
	var h glHooks
	h.install(t)
	l, err := m.lockBridgeOperation(i)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Unlock()
	for _, action := range []string{"on", "off", "status"} {
		if _, err := m.GLES32(context.Background(), i, action); errs.CodeOf(err) != errs.Busy {
			t.Errorf("%s while the bridge lock is held: %v", action, err)
		}
	}
	if len(h.guestCalls()) != 0 {
		t.Errorf("calls %v", h.calls)
	}
}

// ==================== guestbake_windows_test.go ====================
func TestUnbakeStaleReportsEachTarget(t *testing.T) {
	old := gfLine(gfVK, "BAKED_OLD a") + gfLine(gfNDK, "BAKED_OLD b")
	failed := map[string]bool{gfVK.GuestPath: true, gfNDK.GuestPath: true}
	for _, tc := range []struct{ status, warning string }{
		{"FAILED delete", "没能从覆盖层删掉"},
		{"", "未收到"},
		{"NOT_BAKED", ""},
	} {
		m, lines := recordingManager()
		fx := guestFixIO{remote: fakeLibFixRemote}
		fx.shell = func(string, time.Duration) adb.Result {
			out := gfLine(gfVK, "UNBAKED")
			if tc.status != "" {
				out += gfLine(gfNDK, tc.status)
			}
			return adb.Result{Out: out + "DONE\r\n"}
		}
		m.unbakeStale(3, fx, gfAll, old, failed)
		got := *lines
		if len(got) == 0 || got[0].level != logx.Info || !strings.Contains(got[0].msg, gfVK.GuestPath+"）换不了新版，已删掉") {
			t.Fatalf("%q: missing success for Vulkan: %v", tc.status, got)
		}
		if tc.warning == "" {
			if len(got) != 1 {
				t.Errorf("%q: unexpected log: %v", tc.status, got)
			}
		} else if len(got) != 2 || got[1].level != logx.Warn || !strings.Contains(got[1].msg, tc.warning) ||
			!strings.Contains(got[1].msg, gfNDK.GuestPath) || !strings.Contains(got[1].msg, "下次开机再试") {
			t.Errorf("%q: missing retry warning for NDK: %v", tc.status, got)
		}
	}
}

// TestBakeWith: the one guest command a boot runs (unbake, then bake with the image id; with direct chaining's init
// script, its cache written first), and when there is none: no image record (unbake still runs when switched off), another modavd holding the bridge lock, libfix.sh not pushed.
func TestBakeWith(t *testing.T) {
	sys, ven := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	all := guestpatch.ForImage(guestpatch.ImageAPI34, "x86_64", guestpatch.Options{GfxWatchdog: true, NDKTable: true})
	on, off := instsettings.Defaults(), instsettings.Defaults()
	off.BakeLibPatches = false
	noChain := instsettings.Defaults()
	noChain.NDKDirectChain = nil
	withRC := append(append([]guestpatch.Profile(nil), all...), guestfix.ChainSwitchProfile)
	cases := []struct {
		name     string
		record   bool
		settings instsettings.Settings
		locked   bool
		pushFail bool
		out      string
		want     string // the command; "" none
		has      string // in an info line
	}{
		{name: "bake", record: true, settings: on, out: gfLine(gfNDK, "BAKED "+ndkfix.TableFixSHA256) + "DONE\r\n",
			want: guestfix.ChainSwitchWrite() + "; " + guestfix.BakeCommand("/r", sys[:16]+"-"+ven[:16], withRC, nil), has: "已写进实例自己的覆盖层"},
		{name: "empty direct chaining list", record: true, settings: noChain, out: "DONE\r\n",
			want: guestfix.BakeCommand("/r", sys[:16]+"-"+ven[:16], all, []string{guestfix.ChainSwitchProfile.GuestPath})},
		{name: "no image record", settings: on, has: "没有系统镜像的核对记录"},
		{name: "switched off", settings: off, out: hmfix.GuestPath + " UNBAKED\r\nDONE\r\n",
			want: guestfix.BakeCommand("/r", "", nil, []string{vkfix.GuestPath, ndkfix.GuestPath, hmfix.GuestPath, guestfix.ChainSwitchProfile.GuestPath}), has: "已从覆盖层删掉"},
		{name: "bridge lock held", record: true, settings: on, locked: true, has: "执行桥正由另一次 modavd 在动"},
		{name: "push failed", record: true, settings: on, pushFail: true},
	}
	for _, c := range cases {
		m := markerTestManager(t)
		var lines []logLine
		m.Log = logx.New(func(level logx.Level, msg string) { lines = append(lines, logLine{level, msg}) })
		dir := t.TempDir()
		if c.record {
			data := `{"system.img": {"sha256": "` + sys + `"}, "vendor.img": {"sha256": "` + ven + `"}}`
			if err := os.WriteFile(filepath.Join(dir, bridgeBackingFile), []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if c.locked {
			l, ok, err := win.TryLock(m.lockPath(3, "bridge"))
			if err != nil || !ok {
				t.Fatal(err)
			}
			defer l.Unlock()
		}
		var got []string
		m.bakeWith(3, dir, guestpatch.ImageAPI34, "x86_64", all, c.settings, func() (string, bool) { return "/r", !c.pushFail },
			func(command string, _ time.Duration) adb.Result {
				got = append(got, command)
				return adb.Result{Out: c.out}
			})
		var want []string
		if c.want != "" {
			want = []string{c.want}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: commands %q, want %q", c.name, got, want)
		}
		found := c.has == ""
		for _, l := range lines {
			found = found || (l.level == logx.Info && strings.Contains(l.msg, c.has))
			if l.level == logx.Warn {
				t.Errorf("%s: warning %q", c.name, l.msg)
			}
		}
		if !found {
			t.Errorf("%s: no line with %q in %v", c.name, c.has, lines)
		}
	}
}

// ==================== guestfix_test.go ====================
var (
	gfVK  = guestpatch.Vulkan()
	gfNDK = guestpatch.NDK()
	gfAll = []guestpatch.Profile{gfVK, gfNDK}
)

// gfLine is p's status line of libfix.sh (or of the check script).
func gfLine(p guestpatch.Profile, s string) string { return p.GuestPath + " " + s + "\r\n" }

// fakeGuest is a guest for mountGuestFixes: canned answers per command, every command recorded by a short name, the
// libraries of every libfix.sh run, and for each run whether the guest lock was held meanwhile.
type fakeGuest struct {
	t        *testing.T
	lock     string          // guestLockPath of the instance
	probes   []string        // successive guestfix.ForegroundProbeScript outputs
	fixes    []string        // successive libfix.sh outputs
	check    string          // guestFixCheckScript output
	pushFail map[string]bool // upload paths whose push fails
	onPush   func()          // runs during each push of a patched library
	noCopy   map[string]bool // targets whose patched library this host cannot have (library gives "")
	unbaked  []string        // the targets of libfix.sh unbake runs
	commands []string
	runs     [][]string // the targets of each libfix.sh run
	pushes   []string   // the upload paths pushed to
	locked   []bool
}

const fakeLibFixRemote = "/data/local/tmp/libfix.sh"

func (f *fakeGuest) io() guestFixIO {
	return guestFixIO{
		guestIO: guestIO{shell: f.shell, adb: f.adb},
		remote:  fakeLibFixRemote,
		library: func(p guestpatch.Profile) string {
			if f.noCopy[p.GuestPath] {
				return ""
			}
			return `D:\r\guest-patches\` + p.CacheName
		},
		waitBack: func(string) bool {
			f.commands = append(f.commands, "wait")
			return true
		},
	}
}

func (f *fakeGuest) shell(command string, _ time.Duration) adb.Result {
	switch {
	case command == "pidof com.android.systemui":
		f.commands = append(f.commands, "pidof")
		return adb.Result{Out: "1234\r\n"}
	case command == guestfix.ForegroundProbeScript:
		f.commands = append(f.commands, "probe")
		if len(f.probes) == 0 {
			f.t.Error("probe asked for more often than expected")
			return adb.Result{Out: ""}
		}
		out := f.probes[0]
		f.probes = f.probes[1:]
		return adb.Result{Out: out}
	case command == guestfix.CheckScript(gfAll):
		f.commands = append(f.commands, "check")
		return adb.Result{Out: f.check}
	case strings.HasPrefix(command, "su 0 sh "+fakeLibFixRemote+" unbake "):
		f.commands = append(f.commands, "unbake")
		targets := strings.Fields(strings.TrimPrefix(command, "su 0 sh "+fakeLibFixRemote+" unbake "))
		f.unbaked = append(f.unbaked, targets...)
		return adb.Result{Out: strings.Join(targets, " UNBAKED\r\n") + " UNBAKED\r\nDONE"}
	case strings.HasPrefix(command, "su 0 sh "+fakeLibFixRemote+" mount "):
		f.commands = append(f.commands, "fix")
		args := strings.Fields(strings.TrimPrefix(command, "su 0 sh "+fakeLibFixRemote+" mount "))
		var targets []string
		for len(args) >= 5 {
			var p guestpatch.Profile
			for _, q := range gfAll {
				if q.GuestPath == args[0] {
					p = q
				}
			}
			if want := []string{p.GuestPath, p.CachePath, p.UploadPath, p.OrigSHA256, p.FixSHA256}; !reflect.DeepEqual(args[:5], want) {
				f.t.Errorf("libfix.sh arguments %q, want %q", args[:5], want)
			}
			targets = append(targets, args[0])
			args = args[5:]
		}
		if len(args) != 0 {
			f.t.Errorf("libfix.sh arguments left over: %q", args)
		}
		f.runs = append(f.runs, targets)
		// a second handle conflicts like another process does (win.TryLock): busy = somebody holds it
		l, free, err := win.TryLock(f.lock)
		if err != nil {
			f.t.Fatal(err)
		}
		l.Unlock()
		f.locked = append(f.locked, !free)
		if len(f.fixes) == 0 {
			f.t.Error("libfix.sh ran more often than expected")
			return adb.Result{Out: "UNCHANGED"}
		}
		out := f.fixes[0]
		f.fixes = f.fixes[1:]
		return adb.Result{Out: out}
	}
	f.t.Errorf("unexpected command %q", command)
	return adb.Result{Code: 1, Out: "unexpected command"}
}

func (f *fakeGuest) adb(_ time.Duration, args ...string) adb.Result {
	if len(args) == 3 && args[0] == "push" {
		for _, p := range gfAll {
			if args[1] == `D:\r\guest-patches\`+p.CacheName && args[2] == p.UploadPath {
				f.commands = append(f.commands, "push")
				f.pushes = append(f.pushes, args[2])
				if f.onPush != nil {
					f.onPush()
				}
				if f.pushFail[args[2]] {
					return adb.Result{Code: 1, Out: "adb: error: failed to copy: No space left on device"}
				}
				return adb.Result{Out: "1 file pushed"}
			}
		}
	}
	f.t.Errorf("unexpected adb %q", args)
	return adb.Result{Code: 1, Out: "unexpected adb"}
}

// TestMountGuestFixes walks the mount against a fake guest. Both libraries go through one libfix.sh run and one
// zygote restart; a library that needs an upload holds back the mount of all of them until the upload is there (one
// push per library, one second run, still one restart). A launched boot mounts without a foreground question but
// still under the guest lock (an install of another process defers it); an owed one passes owedMountGate before every
// libfix.sh run that may mount (the guest lock, held over that run and freed right after it, then the foreground
// probe), so a game launched or an install started while a patched library was being uploaded still defers the
// zygote restart.
func TestMountGuestFixes(t *testing.T) {
	const (
		gameFront = "top:     mResumedActivity: ActivityRecord{9f1 u0 com.miHoYo.hkrpg/.Game t12}\r\n" +
			"home: de.jrpie.android.launcher/de.jrpie.android.launcher.ui.HomeActivity\r\n"
		homeFront = "top:   topResumedActivity=ActivityRecord{1 u0 de.jrpie.android.launcher/.ui.HomeActivity t5}\r\n" +
			"home: de.jrpie.android.launcher/de.jrpie.android.launcher.ui.HomeActivity\r\n"
		both = "客体 Vulkan 驱动补丁、ARM 转译层补丁"
	)
	var (
		vk, ndk     = gfVK.GuestPath, gfNDK.GuestPath
		mountedVK   = gfLine(gfVK, "MOUNTED "+gfVK.FixSHA256)
		mountedNDK  = gfLine(gfNDK, "MOUNTED "+gfNDK.FixSHA256)
		mountedBoth = mountedVK + mountedNDK + "RESTARTED\r\n"
		uploadNDK   = gfLine(gfVK, "READY") + gfLine(gfNDK, "NEED_UPLOAD") + "UNCHANGED\r\n"
		uploadBoth  = gfLine(gfVK, "NEED_UPLOAD") + gfLine(gfNDK, "NEED_UPLOAD") + "UNCHANGED\r\n"
		origBoth    = gfLine(gfVK, "image "+gfVK.OrigSHA256) + gfLine(gfNDK, "image "+gfNDK.OrigSHA256)
		mountedOld  = gfLine(gfVK, "mounted") + gfLine(gfNDK, "mounted")
		bothRuns    = []string{vk, ndk}
	)
	until := time.Now().Add(20 * time.Minute)
	retry := "在 " + emuboot.ClockText(until, time.Now()) + " 前再 start 一次，过了这个时间就等下次开机自动挂"
	bothShort := []string{"Vulkan 驱动", "ARM 转译层"}
	vkShort := []string{"Vulkan 驱动"}
	cases := []struct {
		name               string
		owed               bool
		early              bool // during the boot (earlyGuestFixes)
		installing         bool // an install holds the guest lock from the start
		installDuringPush  bool // an install takes it while a library is uploaded
		pushFail           []string
		noCopy             []string // targets without a patched library on this host
		unbaked            []string // targets libfix.sh unbake was run for
		probes, fixes      []string
		check              string
		commands           []string
		runs               [][]string
		pushes             []string
		locked             []bool
		restarted, pending bool
		mounted            []string // the short names mountGuestFixes returns
		level              logx.Level
		has                []string
	}{
		{name: "launched, cached in the guest", fixes: []string{mountedBoth},
			commands: []string{"pidof", "fix", "wait"}, runs: [][]string{bothRuns}, locked: []bool{true}, restarted: true,
			mounted: bothShort,
			level:   logx.Info, has: []string{"客体库补丁已挂上（" + both + "），zygote 重启后系统界面已回来"}},
		{name: "launched early, cached in the guest", early: true, fixes: []string{mountedBoth},
			commands: []string{"pidof", "fix", "wait"}, runs: [][]string{bothRuns}, locked: []bool{true}, restarted: true,
			mounted: bothShort,
			level:   logx.Info, has: []string{"客体库补丁已在开机过程中挂上（" + both + "），zygote 已重启，接着等安卓开机完成"}},
		{name: "launched early, nothing to mount", early: true, fixes: []string{gfLine(gfVK, "IMAGE_PATCHED") +
			gfLine(gfNDK, "ABSENT") + "UNCHANGED\r\n"}, commands: []string{"pidof", "fix"}, runs: [][]string{bothRuns},
			locked: []bool{true}, level: logx.Info, has: []string{"已是补丁版，不用挂"}},
		{name: "launched, both uploaded", fixes: []string{uploadBoth, mountedBoth},
			commands: []string{"pidof", "fix", "push", "push", "fix", "wait"}, runs: [][]string{bothRuns, bothRuns},
			pushes: []string{gfVK.UploadPath, gfNDK.UploadPath}, locked: []bool{true, true}, restarted: true,
			mounted: bothShort,
			level:   logx.Info, has: []string{"第 3 步（挂载）"}},
		{name: "launched, translator uploaded", fixes: []string{uploadNDK, mountedBoth},
			commands: []string{"pidof", "fix", "push", "fix", "wait"}, runs: [][]string{bothRuns, bothRuns},
			pushes: []string{gfNDK.UploadPath}, locked: []bool{true, true}, restarted: true, mounted: bothShort,
			level: logx.Info, has: []string{"ARM 转译层补丁已挂上（sha256 " + gfNDK.FixSHA256 + "）"}},
		// the translator's push fails: the second run mounts the Vulkan driver alone
		{name: "launched, translator push failed", pushFail: []string{gfNDK.UploadPath},
			fixes: []string{uploadNDK, mountedVK + "RESTARTED\r\n"}, commands: []string{"pidof", "fix", "push", "fix", "wait"},
			runs: [][]string{bothRuns, {vk}}, pushes: []string{gfNDK.UploadPath}, locked: []bool{true, true}, restarted: true,
			mounted: vkShort,
			level:   logx.Warn, has: []string{"ARM 转译层补丁没挂: 推送补丁库失败: adb: error: failed to copy"}},
		{name: "launched, every push failed", pushFail: []string{gfVK.UploadPath, gfNDK.UploadPath}, fixes: []string{uploadBoth},
			commands: []string{"pidof", "fix", "push", "push"}, runs: [][]string{bothRuns},
			pushes: []string{gfVK.UploadPath, gfNDK.UploadPath}, locked: []bool{true},
			level: logx.Warn, has: []string{"客体 Vulkan 驱动补丁没挂: 推送补丁库失败"}},
		// another image release: the translator is left alone, the Vulkan driver still mounted
		{name: "launched, translator of another image",
			fixes:    []string{mountedVK + gfLine(gfNDK, "SKIPPED image "+strings.Repeat("ab", 32)) + "RESTARTED\r\n"},
			commands: []string{"pidof", "fix", "wait"}, runs: [][]string{bothRuns}, locked: []bool{true}, restarted: true,
			mounted: vkShort,
			level:   logx.Warn, has: []string{"ARM 转译层补丁没挂: SKIPPED image abab"}},
		{name: "launched, no translator in the image", fixes: []string{mountedVK + gfLine(gfNDK, "ABSENT") + "RESTARTED\r\n"},
			commands: []string{"pidof", "fix", "wait"}, runs: [][]string{bothRuns}, locked: []bool{true}, restarted: true,
			mounted: vkShort,
			level:   logx.Info, has: []string{"镜像里没有ARM 转译层库（/system/lib64/libndk_translation.so），不用挂"}},
		{name: "launched, something else mounted", fixes: []string{gfLine(gfVK, "ALREADY "+gfVK.FixSHA256) +
			gfLine(gfNDK, "ALREADY 1234") + "UNCHANGED\r\n"}, commands: []string{"pidof", "fix"}, runs: [][]string{bothRuns},
			locked: []bool{true}, level: logx.Warn, has: []string{"ARM 转译层库上已经挂着别的文件（sha256 1234）"}},
		{name: "launched, script printed nothing for the translator", fixes: []string{mountedVK + "RESTARTED\r\n"},
			commands: []string{"pidof", "fix", "wait"}, runs: [][]string{bothRuns}, locked: []bool{true}, restarted: true,
			mounted: vkShort,
			level:   logx.Warn, has: []string{"ARM 转译层补丁没挂: 客体脚本没有报这个库的结果"}},
		// a launched boot asks no foreground question, but an install of another process defers the mount the same way
		{name: "launched, install running", installing: true, check: origBoth,
			commands: []string{"pidof", "check"}, pending: true,
			level: logx.Warn, has: []string{"的" + both + "还没挂：现在有安装正在进行，挂上要重启 zygote；等安装完" + retry}},
		{name: "owed, home in front, cached", owed: true, probes: []string{homeFront}, fixes: []string{mountedBoth},
			commands: []string{"pidof", "probe", "fix", "wait"}, runs: [][]string{bothRuns}, locked: []bool{true}, restarted: true,
			mounted: bothShort,
			level:   logx.Info, has: []string{"没有应用在用，也没有安装在进行，接着挂"}},
		{name: "owed, game in front", owed: true, probes: []string{gameFront}, check: origBoth,
			commands: []string{"pidof", "probe", "check"}, pending: true,
			level: logx.Warn, has: []string{both + "还没挂：现在有应用在前台，挂上要重启 zygote；关掉应用后" + retry, "（前台: com.miHoYo.hkrpg）"}},
		// the Vulkan driver of an older modavd's start is mounted, the translator is not: still owed
		{name: "owed, game in front, translator missing", owed: true, probes: []string{gameFront},
			check: gfLine(gfVK, "mounted") + gfLine(gfNDK, "image "+gfNDK.OrigSHA256), commands: []string{"pidof", "probe", "check"},
			pending: true, level: logx.Warn, has: []string{"实例 3 的ARM 转译层补丁还没挂：现在有应用在前台"}},
		{name: "owed, game in front, fixes mounted already", owed: true, probes: []string{gameFront}, check: mountedOld,
			commands: []string{"pidof", "probe", "check"}, level: logx.Info, has: []string{"ARM 转译层补丁: 本次开机已挂上"}},
		{name: "owed, install running", owed: true, installing: true, check: origBoth,
			commands: []string{"pidof", "check"}, pending: true,
			level: logx.Warn, has: []string{"现在有安装正在进行，挂上要重启 zygote；等安装完" + retry}},
		{name: "owed, install running, fixes mounted already", owed: true, installing: true, check: mountedOld,
			commands: []string{"pidof", "check"}, level: logx.Info, has: []string{"本次开机已挂上"}},
		{name: "owed, upload, game launched meanwhile", owed: true, probes: []string{homeFront, gameFront},
			fixes: []string{uploadNDK}, commands: []string{"pidof", "probe", "fix", "push", "probe"}, runs: [][]string{bothRuns},
			pushes: []string{gfNDK.UploadPath}, locked: []bool{true}, pending: true,
			level: logx.Warn, has: []string{both + "还没挂：现在有应用在前台，挂上要重启 zygote；关掉应用后" + retry, "（前台: com.miHoYo.hkrpg）"}},
		{name: "owed, upload, still home", owed: true, probes: []string{homeFront, homeFront},
			fixes: []string{uploadNDK, mountedBoth}, commands: []string{"pidof", "probe", "fix", "push", "probe", "fix", "wait"},
			runs: [][]string{bothRuns, bothRuns}, locked: []bool{true, true}, restarted: true, mounted: bothShort,
			level: logx.Info, has: []string{"第 3 步（挂载）"}},
		{name: "owed, upload, install started meanwhile", owed: true, installDuringPush: true, probes: []string{homeFront},
			fixes: []string{uploadNDK}, commands: []string{"pidof", "probe", "fix", "push"}, runs: [][]string{bothRuns},
			locked: []bool{true}, pending: true,
			level: logx.Warn, has: []string{"现在有安装正在进行，挂上要重启 zygote；等安装完" + retry}},
		{name: "owed, upload, mount failed", owed: true, probes: []string{homeFront, homeFront},
			fixes:    []string{uploadBoth, gfLine(gfVK, "FAILED mount 0000") + gfLine(gfNDK, "FAILED mount 0000") + "UNCHANGED\r\n"},
			commands: []string{"pidof", "probe", "fix", "push", "push", "probe", "fix"}, runs: [][]string{bothRuns, bothRuns},
			locked: []bool{true, true}, level: logx.Warn, has: []string{"客体 Vulkan 驱动补丁没挂: FAILED mount 0000"}},
		// the overlay has an older fix of the translator (BAKED_OLD) and this host has no copy of the new one (the
		// guest's library is the old fix, nothing to make it from): it is unbaked, the Vulkan driver mounted alone
		{name: "launched, baked old fix without a new copy", noCopy: []string{ndk},
			fixes:    []string{gfLine(gfNDK, "BAKED_OLD 1234") + uploadNDK, mountedVK + "RESTARTED\r\n"},
			commands: []string{"pidof", "fix", "unbake", "fix", "wait"}, runs: [][]string{bothRuns, {vk}}, unbaked: []string{ndk},
			locked: []bool{true, true}, restarted: true, mounted: vkShort,
			level: logx.Info, has: []string{"覆盖层里的旧版客体库补丁（" + ndk + "）换不了新版，已删掉"}},
		// with a copy, the old fix is mounted over like the original and nothing is unbaked
		{name: "launched, baked old fix, new copy here", fixes: []string{gfLine(gfNDK, "BAKED_OLD 1234") + uploadNDK, mountedBoth},
			commands: []string{"pidof", "fix", "push", "fix", "wait"}, runs: [][]string{bothRuns, bothRuns},
			pushes: []string{gfNDK.UploadPath}, locked: []bool{true, true}, restarted: true, mounted: bothShort,
			level: logx.Info, has: []string{"ARM 转译层补丁已挂上（sha256 " + gfNDK.FixSHA256 + "）"}},
	}
	for _, c := range cases {
		m := markerTestManager(t)
		var lines []logLine
		m.Log = logx.New(func(level logx.Level, msg string) { lines = append(lines, logLine{level, msg}) })
		f := &fakeGuest{t: t, lock: m.guestLockPath(3), probes: c.probes, fixes: c.fixes, check: c.check,
			pushFail: map[string]bool{}}
		for _, p := range c.pushFail {
			f.pushFail[p] = true
		}
		f.noCopy = map[string]bool{}
		for _, p := range c.noCopy {
			f.noCopy[p] = true
		}
		var install *win.FileLock
		takeInstall := func() {
			if install != nil {
				return
			}
			l, ok, err := win.TryLock(m.guestLockPath(3))
			if err != nil || !ok {
				t.Fatalf("%s: install lock: %v %v", c.name, ok, err)
			}
			install = l
		}
		if c.installing {
			takeInstall()
		}
		if c.installDuringPush {
			f.onPush = takeInstall
		}

		fx := f.io()
		fx.early = c.early
		restarted, pending, mounted := m.mountGuestFixes(context.Background(), 3, fx, gfAll, c.owed, until)
		install.Unlock()

		if restarted != c.restarted || pending != c.pending {
			t.Errorf("%s: restarted %v pending %v", c.name, restarted, pending)
		}
		if !reflect.DeepEqual(mounted, c.mounted) {
			t.Errorf("%s: mounted %q, want %q", c.name, mounted, c.mounted)
		}
		if !reflect.DeepEqual(f.commands, c.commands) {
			t.Errorf("%s: commands %q, want %q", c.name, f.commands, c.commands)
		}
		if !reflect.DeepEqual(f.runs, c.runs) {
			t.Errorf("%s: libfix.sh runs %q, want %q", c.name, f.runs, c.runs)
		}
		if c.pushes != nil && !reflect.DeepEqual(f.pushes, c.pushes) {
			t.Errorf("%s: pushes %q, want %q", c.name, f.pushes, c.pushes)
		}
		if !reflect.DeepEqual(f.unbaked, c.unbaked) {
			t.Errorf("%s: unbaked %q, want %q", c.name, f.unbaked, c.unbaked)
		}
		if !reflect.DeepEqual(f.locked, c.locked) {
			t.Errorf("%s: guest lock held during the runs %v, want %v", c.name, f.locked, c.locked)
		}
		if len(f.probes) != 0 || len(f.fixes) != 0 {
			t.Errorf("%s: answers left over: probes %d, fixes %d", c.name, len(f.probes), len(f.fixes))
		}
		// whatever happened, the guest lock is free again
		if l, ok, err := win.TryLock(m.guestLockPath(3)); err != nil || !ok {
			t.Errorf("%s: guest lock still held after the mount: %v %v", c.name, ok, err)
		} else {
			l.Unlock()
		}
		var found bool
		for _, l := range lines {
			if l.level == c.level && strings.HasPrefix(l.msg, "实例 3 ") {
				all := true
				for _, s := range c.has {
					all = all && strings.Contains(l.msg, s)
				}
				found = found || all
			}
			if l.level == logx.Warn && c.level != logx.Warn {
				t.Errorf("%s: unexpected warning %q", c.name, l.msg)
			}
		}
		if !found {
			t.Errorf("%s: no %v line with %q in %v", c.name, c.level, c.has, lines)
		}
	}
}

// TestGuestLibFixes: the patches follow the instance's configured guest ABI and its modavd.toml; ARM64 and unknown or
// unreadable ABIs get none (and say why).
func TestGuestLibFixes(t *testing.T) {
	def := instsettings.Defaults()
	m := markerTestManager(t)
	write := func(i int, body string) {
		p := avd.ConfigPath(m.Root, i)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(1, "abi.type=x86_64\nhw.cpu.arch=x86_64\n")
	write(2, "abi.type=arm64-v8a\nhw.cpu.arch=arm64\n")
	write(3, "hw.cpu.arch=mips\nabi.type=mips\n")
	x86 := &avd.Instance{Index: 1, Config: mustIni("abi.type=x86_64\nhw.cpu.arch=x86_64\n")}
	ps, err := m.guestLibFixes(x86, def)
	if err != nil || len(ps) != 3 || ps[0].GuestPath != vkfix.GuestPath || ps[1].GuestPath != ndkfix.GuestPath ||
		ps[2].GuestPath != hmfix.GuestPath {
		t.Errorf("x86_64: %v %v", ps, err)
	}
	// guest.gfx_watchdog_patch = false: the graphics library is left out, the other two stay
	off := def
	off.GfxWatchdogPatch = false
	if ps, err := m.guestLibFixes(x86, off); err != nil || len(ps) != 2 || ps[0].GuestPath != vkfix.GuestPath ||
		ps[1].GuestPath != ndkfix.GuestPath {
		t.Errorf("x86_64, watchdog patch off: %v %v", ps, err)
	}
	// at the defaults (guest.ndk_table_patch = true) the translation layer's profile is the table variant
	if ps[1].FixSHA256 != ndkfix.TableFixSHA256 || ps[1].CacheName != ndkfix.TableCacheName {
		t.Errorf("x86_64 at the defaults: translation layer %+v", ps[1])
	}
	// guest.ndk_table_patch = false: the HINT-only profile, same place in the list
	hint := def
	hint.NDKTablePatch = false
	if ps, err := m.guestLibFixes(x86, hint); err != nil || len(ps) != 3 || ps[1].GuestPath != ndkfix.GuestPath ||
		ps[1].FixSHA256 != ndkfix.FixSHA256 || ps[1].CacheName != ndkfix.CacheName {
		t.Errorf("x86_64, table patch off: %v %v", ps, err)
	}
	table := def
	// ARM64 has no translation layer, with the switch or without
	if ps, err := m.guestLibFixes(&avd.Instance{Index: 2, Config: mustIni("abi.type=arm64-v8a\n")}, table); ps != nil || err == nil {
		t.Errorf("arm64 with the table patch: %v %v", ps, err)
	}
	if ps, err := m.guestLibFixes(&avd.Instance{Index: 2, Config: mustIni("abi.type=arm64-v8a\nhw.cpu.arch=arm64\n")}, def); ps != nil || err == nil || !strings.Contains(err.Error(), "没有 ARM 转译层") {
		t.Errorf("arm64: %v %v", ps, err)
	}
	if ps, err := m.guestLibFixes(&avd.Instance{Index: 3, Config: mustIni("hw.cpu.arch=mips\nabi.type=mips\n")}, def); ps != nil || err == nil || !strings.Contains(err.Error(), `"mips"`) {
		t.Errorf("mips: %v %v", ps, err)
	}
	if ps, err := m.guestLibFixes(&avd.Instance{Index: 4, Config: mustIni("hw.cpu.arch=x86_64\n")}, def); err != nil || len(ps) != 3 {
		t.Errorf("missing abi.type defaults to x86_64: %v %v", ps, err)
	}
	// API 37 is x86_64 too, but has no libfix.sh patch (its guest patch is the linker64 alias): no profiles, no error
	next := &avd.Instance{Index: 5, Config: mustIni("target=android-37.0\nabi.type=x86_64\n")}
	if ps, err := m.guestLibFixes(next, def); ps != nil || err != nil {
		t.Errorf("API 37: %v %v", ps, err)
	}
}

// TestLogGuestPatchSwitches: a patch switched off in modavd.toml is one info line naming where that came from; at the
// defaults nothing is said.
func TestLogGuestPatchSwitches(t *testing.T) {
	c := &allLines{}
	m := &Manager{Log: logx.New(c.sink)}
	m.logGuestPatchSwitches(3, instsettings.Defaults())
	if len(c.lines) != 0 {
		t.Errorf("defaults: %q", c.lines)
	}
	dir := t.TempDir()
	writeSettingsFile(t, dir, "[guest]\ngfx_watchdog_patch = false\n")
	s, _ := instsettings.Load(dir, func(string) string { return "" })
	m.logGuestPatchSwitches(3, s)
	if want := "实例 3 客体图形库看门狗补丁: 已按 modavd.toml 第 2 行 gfx_watchdog_patch = false 关闭，这次开机不挂"; len(c.lines) != 1 || c.lines[0] != want {
		t.Errorf("off: %q, want %q", c.lines, want)
	}
	c.lines = nil
	writeSettingsFile(t, dir, "[guest]\nndk_table_patch = false\n")
	s, _ = instsettings.Load(dir, func(string) string { return "" })
	m.logGuestPatchSwitches(3, s)
	if want := "实例 3 ARM 转译层二级翻译表补丁: 已按 modavd.toml 第 2 行 ndk_table_patch = false 关闭，这次开机挂不含它的转译层补丁"; len(c.lines) != 1 || c.lines[0] != want {
		t.Errorf("table off: %q, want %q", c.lines, want)
	}
	// written as at the default: nothing said
	c.lines = nil
	writeSettingsFile(t, dir, "[guest]\nndk_table_patch = true\n")
	s, _ = instsettings.Load(dir, func(string) string { return "" })
	m.logGuestPatchSwitches(3, s)
	if len(c.lines) != 0 {
		t.Errorf("table on in the file: %q", c.lines)
	}
}

func mustIni(body string) *avd.Ini {
	cfg := avd.NewIni()
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			cfg.Set(k, v)
		}
	}
	return cfg
}

func TestGuestFixConstants(t *testing.T) {
	// the upload name is AUTO-MAS vulkanfix.sh's (u= there); the cache name is vkfix's (it has the template fix)
	if gfVK.CachePath != "/data/local/tmp/libvulkan_enc.khrfix-bindlock2-dstpl1.so" ||
		gfVK.UploadPath != "/data/local/tmp/vulkanfix-upload.so" || gfVK.GuestPath != "/vendor/lib64/libvulkan_enc.so" ||
		gfVK.CacheName != "libvulkan_enc.khrfix-bindlock2-dstpl1.so" {
		t.Errorf("vulkan profile changed: %+v", gfVK)
	}
	if gfNDK.CachePath != "/data/local/tmp/"+ndkfix.CacheName || gfNDK.GuestPath != "/system/lib64/libndk_translation.so" {
		t.Errorf("translator profile: %+v", gfNDK)
	}
}

func TestWriteFileReplace(t *testing.T) {
	shortReplaceRetry(t)
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, ndkfix.CacheName)
	if err := writeFileReplace(path, []byte("first"), "1-0"); err != nil {
		t.Fatal(err)
	}
	if err := writeFileReplace(path, []byte("second"), "2-0"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "second" {
		t.Errorf("content = %q", b)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}

	// the target held open without delete sharing (Go's own open): the rename keeps failing, the temp file goes
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	err = writeFileReplace(path, []byte("third"), "3-0")
	f.Close()
	if err == nil {
		t.Log("rename over an open file succeeded on this system")
	}
	entries, _ = os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left after a failed rename: %s", e.Name())
		}
	}
}

// ==================== ime_test.go ====================
const (
	gboard   = "com.google.android.inputmethod.latin/com.android.inputmethod.latin.LatinIME"
	aospIME  = "com.android.inputmethod.latin/.LatinIME"
	sogouIME = "com.sohu.inputmethod.sogou/.SogouIME"
)

// TestSetupHostImeSkips: the quiet and the warned skips before the guest is touched (no adb here at all).
func TestSetupHostImeSkips(t *testing.T) {
	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	props := filepath.Join(dir, "sdk", "emulator", "source.properties")
	writeBuild := func(id string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(props), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(props, []byte("Pkg.Revision=37.2.10\nPkg.BuildId="+id+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var lines []logLine
	m := &Manager{Root: r, Log: logx.New(func(level logx.Level, msg string) { lines = append(lines, logLine{level, msg}) })}

	// no APK in the package: nothing, not even a debug line
	writeBuild("mas-35")
	if m.setupHostIme(t.Context(), 0, true, "", nil) || len(lines) != 0 {
		t.Errorf("no APK: %v", lines)
	}

	if err := os.MkdirAll(filepath.Dir(r.ImeAPK()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.ImeAPK(), []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	// an emulator without the channel: debug only
	writeBuild("mas-34")
	lines = nil
	if m.setupHostIme(t.Context(), 0, false, "", nil) || len(lines) != 1 || lines[0].level != logx.Debug ||
		lines[0].msg != "实例 0 宿主输入法跳过: 模拟器版本 0.34.0 低于 0.35.0" {
		t.Errorf("old emulator: %v", lines)
	}
	// channel known (build): an unreadable APK is a warning
	writeBuild("mas-35")
	lines = nil
	if m.setupHostIme(t.Context(), 0, false, "", nil) || len(lines) != 1 || lines[0].level != logx.Warn ||
		lines[0].msg != "实例 0 宿主输入法没装: 读不出 "+r.ImeAPK()+" 的包名和版本号" {
		t.Errorf("bad APK: %v", lines)
	}
}

func TestClassicHostImeAcceptsPreSocketAPK(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	writeMinimalAPK(t, r.ImeAPK(), hostImePackage, 4900)
	logPath := filepath.Join(r.Dir, "classic.log")
	writeTestFile(t, logPath, hostImeChannelLine)
	f := &nextBootFake{ime: hostImeProbe{Default: gboard}}
	m.ADB.Exec = f.exec
	if !m.setupHostIme(t.Context(), 6, true, logPath, nil) || f.countExact("install -r "+r.ImeAPK()) != 1 {
		t.Fatalf("classic IME setup: %q", f.cmds)
	}
}

func TestHostImeChannel(t *testing.T) {
	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Root: r, Log: logx.Nop()}
	logWith := filepath.Join(dir, "with.log")
	logWithout := filepath.Join(dir, "without.log")
	os.WriteFile(logWith, []byte("INFO    | "+hostImeChannelLine+"\n"), 0o644)
	os.WriteFile(logWithout, []byte("INFO    | boot completed\n"), 0o644)
	props := filepath.Join(dir, "sdk", "emulator", "source.properties")
	os.MkdirAll(filepath.Dir(props), 0o755)

	cases := []struct {
		build    string // "" = no source.properties
		launched bool
		log      string
		ok       bool
	}{
		{"mas-35", false, "", true},
		{"mas-36", true, logWithout, true},
		{"mas-34", false, logWith, false}, // adopted: the log is not ours to judge
		{"mas-34", true, logWith, true},   // a dev SDK whose build id lags behind
		{"mas-34", true, logWithout, false},
		{"0.42.0", false, "", true}, // the version form, from 0.42 on
		{"0.35.0", false, "", true},
		{"0.34.9", false, "", false},
		{"", true, logWith, true},
		{"", false, "", false},
	}
	for _, c := range cases {
		os.Remove(props)
		if c.build != "" {
			os.WriteFile(props, []byte("Pkg.BuildId="+c.build+"\n"), 0o644)
		}
		ok, why := m.hostImeChannel(c.launched, c.log)
		if ok != c.ok || (ok && why != "") || (!ok && why == "") {
			t.Errorf("build %q launched %v log %s: %v %q", c.build, c.launched, filepath.Base(c.log), ok, why)
		}
	}
}

type hostImeProbe = guestime.Probe

const (
	hostImePackage        = guestime.Package
	hostImeID             = guestime.ID
	hostImeMarker         = guestime.Marker
	hostImeProbeScript    = guestime.ProbeCommand
	hostImeReadDefault    = guestime.ReadDefaultCommand
	hostImeWaitScript     = guestime.WaitCommand
	nextHostImeMinVersion = guestime.NextMinVersion
)

type logLine struct {
	level logx.Level
	msg   string
}

func recordingManager() (*Manager, *[]logLine) {
	var lines []logLine
	m := &Manager{Log: logx.New(func(level logx.Level, msg string) { lines = append(lines, logLine{level, msg}) })}
	return m, &lines
}

func TestFileSHA256(t *testing.T) {
	f := filepath.Join(testutil.TempDir(t), "x.apk")
	if err := os.WriteFile(f, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := fileSHA256(f), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"; got != want {
		t.Errorf("fileSHA256 = %s, want %s", got, want)
	}
	if got := fileSHA256(f + ".missing"); got != "" {
		t.Errorf("missing file: %q", got)
	}
}

func TestAllowInstallSourcesLogsInfoWithPriorStates(t *testing.T) {
	r, _ := portPlanRoot(t)
	var entries []struct {
		level logx.Level
		msg   string
	}
	m := New(r, logx.New(func(level logx.Level, msg string) {
		entries = append(entries, struct {
			level logx.Level
			msg   string
		}{level, msg})
	}))
	m.ADB.Exec = func(_ context.Context, args []string, out, _ io.Writer) int {
		_, _ = io.WriteString(out, "com.android.chrome(unset)\ncom.example.store(default)\n")
		return 0
	}

	m.allowInstallSources(context.Background(), 2)
	if len(entries) != 1 {
		t.Fatalf("got %d log entries, want 1: %+v", len(entries), entries)
	}
	if entries[0].level != logx.Info {
		t.Fatalf("log level = %v, want Info (%q)", entries[0].level, entries[0].msg)
	}
	if want := "实例 2 本次允许安装未知应用: com.android.chrome(unset) com.example.store(default)"; entries[0].msg != want {
		t.Fatalf("log msg = %q, want %q", entries[0].msg, want)
	}
}

func TestAllowInstallSourcesNoChangesIsQuiet(t *testing.T) {
	r, _ := portPlanRoot(t)
	var count int
	m := New(r, logx.New(func(logx.Level, string) { count++ }))
	m.ADB.Exec = func(context.Context, []string, io.Writer, io.Writer) int { return 0 }
	m.allowInstallSources(context.Background(), 1)
	if count != 0 {
		t.Fatalf("expected no log lines when nothing changed, got %d", count)
	}
}

// ==================== installerx_windows_test.go ====================
func TestSetupGuestInstallerRunsThroughSu(t *testing.T) {
	m, i := opsTestInstance(t)
	startFakePrivateServer(t, m)
	logPath := filepath.Join(testutil.TempDir(t), "adb.log")
	t.Setenv(fakeAdbEnv, "client")
	t.Setenv(fakeAdbLogEnv, logPath)

	ctx := context.Background()

	// Without bridge marker, setupGuestInstaller is a no-op and does not invoke adb.
	_ = os.Remove(bridgeMarker(m.Root, i))
	m.setupGuestInstaller(ctx, i)
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("non-bridged instance should not run postboot adb commands, err=%v", err)
	}

	// With bridge marker, setupGuestInstaller pushes installerx.sh and executes `sh <remote> postboot` through m.su.
	if err := writeBridgeMarker(m.Root, i); err != nil {
		t.Fatal(err)
	}
	m.setupGuestInstaller(ctx, i)
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("expected adb invocations after bridge marker: %v", err)
	}
	got := string(raw)
	wantRemote := guest.Remote(guest.InstallerX)
	if !strings.Contains(got, `"push"`) || !strings.Contains(got, wantRemote) {
		t.Fatalf("adb log missing guest script push (%s):\n%s", wantRemote, got)
	}
	wantSu := "su 0 sh -c 'sh " + wantRemote + " postboot'"
	if !strings.Contains(got, wantSu) {
		t.Fatalf("adb log missing m.su postboot execution (%s):\n%s", wantSu, got)
	}
}

func TestInstallerXStockInstallerCreationKeepsTheBridge(t *testing.T) {
	m, existing := opsTestInstance(t)
	i := existing + 1
	if i == 5 {
		i++
	}
	ctx := context.Background()
	if _, err := m.Create(ctx, CreateRequest{Index: &i, StockInstaller: true, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	if !m.keepsStockInstaller(i) || !regularFile(bridgeMarker(m.Root, i)) {
		t.Fatal("the stock installer option must persist independently of the execution bridge")
	}
	if m.installerXOutdated(ctx, i) {
		t.Fatal("a stock instance must not request an InstallerX update")
	}
	if changed, err := m.installGuestInstaller(ctx, i); changed || err != nil {
		t.Fatalf("a stock instance must not attempt InstallerX installation: changed=%v, err=%v", changed, err)
	}
	if _, err := m.recoverGuestInstaller(ctx, i, &BridgeResult{Action: keepStockInstallerAction}, true); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("using the stock installer is an offline operation: %v", err)
	}
}

func TestUpdateBridgeWithInstallerX(t *testing.T) {
	m, i := opsTestInstance(t)
	startFakePrivateServer(t, m)
	t.Setenv(fakeAdbEnv, "client")
	t.Setenv(fakeAdbLogEnv, filepath.Join(testutil.TempDir(t), "adb.log"))
	t.Setenv(fakeAdbForegroundEnv, "top: topResumedActivity=null\nhome: de.jrpie.android.launcher/de.jrpie.android.launcher.ui.HomeActivity")
	if err := writeBridgeMarker(m.Root, i); err != nil {
		t.Fatal(err)
	}

	origStart, origGuest, origScript, origBridgeOutdated := bridgeStart, bridgeGuest, bridgeScript, bridgeGuestIDHook
	origOutdated, origInstall := installerXOutdatedHook, installerXInstallHook
	t.Cleanup(func() {
		bridgeStart, bridgeGuest, bridgeScript, bridgeGuestIDHook = origStart, origGuest, origScript, origBridgeOutdated
		installerXOutdatedHook, installerXInstallHook = origOutdated, origInstall
	})

	ctx := context.Background()
	bridgeGuest = func(*Manager, context.Context, int) string { return bridgeProp }

	// 1) Only InstallerX is outdated (bridge up to date): installs InstallerX and reboots once.
	restarts, bridgeRuns, ixInstalls := 0, 0, 0
	bridgeGuestIDHook = func(*Manager, context.Context, int, bool) string { return m.bridgePayloadID() }
	bridgeStart = func(_ *Manager, _ context.Context, _ int, _ StartOptions) (*StartResult, error) {
		restarts++
		return &StartResult{Launched: true}, nil
	}
	bridgeScript = func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
		bridgeRuns++
		return bridgeRun{Code: 0, Last: "updated"}, nil
	}
	installerXOutdatedHook = func(*Manager, context.Context, int) bool { return true }
	installerXInstallHook = func(*Manager, context.Context, int) (bool, error) {
		ixInstalls++
		return true, nil
	}
	res, err := m.updateBridgeLocked(ctx, i, StartOptions{}, &StartResult{Launched: true})
	if err != nil {
		t.Fatalf("installer-only update: %v", err)
	}
	if bridgeRuns != 0 || ixInstalls != 1 || restarts != 1 {
		t.Fatalf("installer-only update: bridgeRuns=%d ixInstalls=%d restarts=%d, want 0/1/1", bridgeRuns, ixInstalls, restarts)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("clean installer-only update should have no warnings, got: %v", res.Warnings)
	}

	// 2) InstallerX install failure warns without rebooting or failing Start.
	restarts, bridgeRuns, ixInstalls = 0, 0, 0
	installerXInstallHook = func(*Manager, context.Context, int) (bool, error) {
		ixInstalls++
		return false, errors.New("boom")
	}
	res, err = m.updateBridgeLocked(ctx, i, StartOptions{}, &StartResult{Launched: true})
	if err != nil {
		t.Fatalf("installer failure should not fail start: %v", err)
	}
	if bridgeRuns != 0 || ixInstalls != 1 || restarts != 0 {
		t.Fatalf("installer failure: bridgeRuns=%d ixInstalls=%d restarts=%d, want 0/1/0", bridgeRuns, ixInstalls, restarts)
	}
	if w := strings.Join(res.Warnings, "\n"); !strings.Contains(w, "未能安装 InstallerX-Revived") || strings.Contains(w, "boom") {
		t.Fatalf("expected failure warning, got: %v", res.Warnings)
	}

	// 3) Both bridge and InstallerX outdated: runs both and performs a single combined cold reboot.
	restarts, bridgeRuns, ixInstalls = 0, 0, 0
	bridgeGuestIDHook = func(*Manager, context.Context, int, bool) string {
		if restarts == 0 {
			return oldBridgeID
		}
		return m.bridgePayloadID()
	}
	installerXInstallHook = func(*Manager, context.Context, int) (bool, error) {
		ixInstalls++
		return true, nil
	}
	if _, err := m.updateBridgeLocked(ctx, i, StartOptions{}, bridgeUpdateFixture(t, m, i)); err != nil {
		t.Fatalf("combined update: %v", err)
	}
	if bridgeRuns != 1 || ixInstalls != 1 || restarts != 1 {
		t.Fatalf("combined update: bridgeRuns=%d ixInstalls=%d restarts=%d, want 1/1/1", bridgeRuns, ixInstalls, restarts)
	}
}

func TestInstallAndUpdateBridgeSkipRestartOnInstallerXUnsafe(t *testing.T) {
	m, i := opsTestInstance(t)
	startFakePrivateServer(t, m)
	t.Setenv(fakeAdbEnv, "client")
	t.Setenv(fakeAdbLogEnv, filepath.Join(testutil.TempDir(t), "adb.log"))
	t.Setenv(fakeAdbForegroundEnv, "top: topResumedActivity=null\nhome: de.jrpie.android.launcher/de.jrpie.android.launcher.ui.HomeActivity")
	if err := writeBridgeMarker(m.Root, i); err != nil {
		t.Fatal(err)
	}

	origStart, origGuest, origScript, origBridgeOutdated := bridgeStart, bridgeGuest, bridgeScript, bridgeGuestIDHook
	origOutdated, origInstall := installerXOutdatedHook, installerXInstallHook
	t.Cleanup(func() {
		bridgeStart, bridgeGuest, bridgeScript, bridgeGuestIDHook = origStart, origGuest, origScript, origBridgeOutdated
		installerXOutdatedHook, installerXInstallHook = origOutdated, origInstall
	})

	ctx := context.Background()
	restarts := 0
	bridgeStart = func(_ *Manager, _ context.Context, _ int, _ StartOptions) (*StartResult, error) {
		restarts++
		return &StartResult{Launched: true}, nil
	}
	bridgeScript = func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
		return bridgeRun{Code: 0, Last: "installed"}, nil
	}
	installerXInstallHook = func(*Manager, context.Context, int) (bool, error) {
		return false, errors.Join(errInstallerXUnsafe, errors.New("unsafe installer apk count after rollback: 2"))
	}

	// A windowed start enters the headless preparation path; neither it nor a headless start may reboot.
	bridgeGuest = func(*Manager, context.Context, int) string { return "libndk_translation.so" }
	for _, window := range []bool{false, true} {
		_, err := m.afterStartBridge(ctx, i, StartOptions{Window: window}, true, &StartResult{Launched: true})
		if errs.DetailsOf(err)[errs.Reason] != installerXUnsafeReason || !strings.Contains(err.Error(), "recover-installer") {
			t.Fatalf("start (window=%t) recovery error: %v", window, err)
		}
		if restarts != 0 {
			t.Fatalf("start (window=%t) rebooted the unsafe instance", window)
		}
	}

	// An upgrade must not reboot even when both the bridge and installer changed.
	bridgeGuest = func(*Manager, context.Context, int) string { return bridgeProp }
	bridgeGuestIDHook = func(*Manager, context.Context, int, bool) string { return oldBridgeID }
	installerXOutdatedHook = func(*Manager, context.Context, int) bool { return true }
	if _, err := m.updateBridgeLocked(ctx, i, StartOptions{}, bridgeUpdateFixture(t, m, i)); errs.DetailsOf(err)[errs.Reason] != installerXUnsafeReason {
		t.Fatalf("upgrade recovery error: %v", err)
	}
	if restarts != 0 {
		t.Fatal("upgrade rebooted the unsafe instance")
	}
}

func TestInstallerXPendingPreventsStartAndBridgeRestart(t *testing.T) {
	m, i := opsTestInstance(t)
	ctx := context.Background()
	if err := m.beginInstallerX(i, ""); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"start": func() error {
			_, err := m.Start(ctx, i, StartOptions{Window: true, NoBridge: true})
			return err
		},
		"restart": func() error {
			_, err := m.bridgeRestart(ctx, i, StartOptions{})
			return err
		},
		"bridge install": func() error {
			_, err := m.Bridge(ctx, i, "install")
			return err
		},
	} {
		if err := call(); errs.DetailsOf(err)[errs.Reason] != installerXUnsafeReason {
			t.Errorf("%s recovery error: %v", name, err)
		}
	}
	if err := writeBridgeMarker(m.Root, i); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Bridge(ctx, i, "recover-installer"); errs.DetailsOf(err)[errs.Reason] != installerXUnsafeReason {
		t.Fatalf("offline recovery without archive: %v", err)
	}
}

func TestInstallerXOnlineRecoveryRefusesDifferentBoot(t *testing.T) {
	m, i := opsTestInstance(t)
	if err := writeBridgeMarker(m.Root, i); err != nil {
		t.Fatal(err)
	}
	if err := m.beginInstallerX(i, "e12bdc26-6dd3-4cb5-a597-0e40adce7814"); err != nil {
		t.Fatal(err)
	}
	saved := guestBootRead
	t.Cleanup(func() { guestBootRead = saved })
	for bootID, message := range map[string]string{
		"148cae1f-a856-4ddc-b5ff-f5bb5f456276": "与部署时的开机不同",
		"":                                     "读不到客体开机编号",
	} {
		guestBootRead = func(int, bool) (bool, string, bool) { return bootID != "", bootID, false }
		_, err := m.recoverGuestInstaller(context.Background(), i, &BridgeResult{Index: i}, true)
		if !installerXNeedsRecovery(err) || !strings.Contains(err.Error(), message) ||
			!strings.Contains(err.Error(), fmt.Sprintf("modavd stop %d", i)) || !strings.Contains(err.Error(), "recover-installer") {
			t.Fatalf("online recovery with boot ID %q: %v", bootID, err)
		}
		if regularFile(bridgeMarker(m.Root, i)) || !m.installerXPending(i) {
			t.Fatal("unsafe writable-system marker was restored without the original boot")
		}
	}
}

func TestInstallerXOfflineRecoveryArchivesOnlyPendingOfflineOverlays(t *testing.T) {
	m, i := opsTestInstance(t)
	dir := filepath.Dir(m.installerXPendingPath(i))
	overlays := []string{bridgeMarkerName, "system.img.qcow2", "vendor.img.qcow2"}
	for _, name := range append(overlays, "userdata-qemu.img") {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(dir, name string) {
		t.Helper()
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != name {
			t.Fatalf("%s in %s: got %q, %v", name, dir, got, err)
		}
	}
	ctx := context.Background()
	savedFind, savedStart := bridgeFindQemu, bridgeStart
	t.Cleanup(func() { bridgeFindQemu, bridgeStart = savedFind, savedStart })
	running := false
	scans := 0
	bridgeFindQemu = func(*Manager, int) (host.Process, bool, error) {
		scans++
		return host.Process{}, running && scans == 2, nil
	}
	starts := 0
	bridgeStart = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		starts++
		if !opt.NoBridge || !opt.installerXStockRecovery || !m.installerXStockRecoveryReady(i) || !m.installerXPending(i) {
			t.Fatalf("unsafe stock boot: %+v", opt)
		}
		return nil, errs.New(errs.Timeout, "boot timed out")
	}
	if _, err := m.Bridge(ctx, i, "recover-installer"); !installerXNeedsRecovery(err) || starts != 0 {
		t.Fatalf("non-pending recovery started: starts=%d err=%v", starts, err)
	}
	if err := m.beginInstallerX(i, ""); err != nil {
		t.Fatal(err)
	}
	running, scans = true, 0 // QEMU appears between the bridge's first probe and the check under lifecycle locks.
	_, err := m.Bridge(ctx, i, "recover-installer")
	if !installerXNeedsRecovery(err) || errs.DetailsOf(err)[errs.QemuRunning] != "true" || starts != 0 {
		t.Fatalf("running recovery started: starts=%d err=%v", starts, err)
	}
	for _, name := range overlays {
		check(dir, name)
	}
	running = false
	for _, kind := range []string{bridgeTaskLock, "start"} {
		lock, ok, err := m.tryOperationLock(i, kind)
		if err != nil || !ok {
			t.Fatalf("lock %s: %t, %v", kind, ok, err)
		}
		_, err = m.Bridge(ctx, i, "recover-installer")
		lock.Unlock()
		if errs.CodeOf(err) != errs.Busy || errs.DetailsOf(err)[errs.Lock] != kind || starts != 0 {
			t.Fatalf("archive during %s: starts=%d err=%v", kind, starts, err)
		}
	}
	for _, name := range overlays {
		check(dir, name)
	}
	holdOverlay := func(name string) error {
		t.Helper()
		path, err := syscall.UTF16PtrFromString(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		handle, err := syscall.CreateFile(path, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
			nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer syscall.CloseHandle(handle)
		_, err = m.Bridge(ctx, i, "recover-installer")
		return err
	}
	if err := holdOverlay(bridgeMarkerName); err == nil || errs.DetailsOf(err)[errs.InstallerOverlayBackupDir] != "" || starts != 0 {
		t.Fatalf("first move failure: starts=%d err=%v", starts, err)
	}
	ref := m.installerXBackupRefPath(i)
	id, err := os.ReadFile(ref)
	if err != nil {
		t.Fatal(err)
	}
	wantBackup := filepath.Join(dir, installerXBackupDir, string(id))
	if _, err := os.Lstat(wantBackup); !os.IsNotExist(err) {
		t.Fatalf("empty backup after first move failure: %v", err)
	}
	if err := holdOverlay("vendor.img.qcow2"); errs.DetailsOf(err)[errs.InstallerOverlayBackupDir] != wantBackup || starts != 0 {
		t.Fatalf("partial move failure: starts=%d err=%v", starts, err)
	}
	check(wantBackup, "system.img.qcow2")
	check(dir, "vendor.img.qcow2")
	_, err = m.Bridge(ctx, i, "recover-installer")
	backup := errs.DetailsOf(err)[errs.InstallerOverlayBackupDir]
	if !installerXNeedsRecovery(err) || backup != wantBackup || starts != 1 {
		t.Fatalf("offline recovery: starts=%d backup=%q err=%v", starts, backup, err)
	}
	for _, name := range overlays {
		check(backup, name)
	}
	check(dir, "userdata-qemu.img")
	_, err = m.Bridge(ctx, i, "recover-installer")
	if !installerXNeedsRecovery(err) || starts != 2 || errs.DetailsOf(err)[errs.InstallerOverlayBackupDir] != backup {
		t.Fatalf("retry after archive: starts=%d err=%v", starts, err)
	}
	if _, err := m.Delete(ctx, i); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(backup); !os.IsNotExist(err) {
		t.Fatalf("delete left instance backup behind: %v", err)
	}
}

func TestInstallerXParksWritableMarkerUntilCompletion(t *testing.T) {
	m, i := opsTestInstance(t)
	active := bridgeMarker(m.Root, i)
	const bootID = "e12bdc26-6dd3-4cb5-a597-0e40adce7814"
	for _, online := range []bool{true, false} {
		if err := os.WriteFile(active, []byte("bridge"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.beginInstallerX(i, bootID); err != nil {
			t.Fatal(err)
		}
		if regularFile(active) || !regularFile(m.installerXParkedPath(i)) || !m.installerXPending(i) {
			t.Fatal("a direct launch can still see the writable-system marker")
		}
		if got, err := os.ReadFile(m.installerXPendingPath(i)); err != nil || string(got) != bootID {
			t.Fatalf("pending boot=%q err=%v", got, err)
		}
		if err := m.finishInstallerX(i, online); err != nil {
			t.Fatal(err)
		}
		if regularFile(active) != online || m.installerXPending(i) {
			t.Fatalf("unexpected marker layout after completion (online=%t)", online)
		}
	}
}

func TestInstallerXRecoveryParksMarkerAfterInterruptedSetup(t *testing.T) {
	m, i := opsTestInstance(t)
	if err := writeBridgeMarker(m.Root, i); err != nil {
		t.Fatal(err)
	}
	const bootID = "e12bdc26-6dd3-4cb5-a597-0e40adce7814"
	if err := os.WriteFile(m.installerXPendingPath(i), []byte(bootID), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := guestBootRead
	t.Cleanup(func() { guestBootRead = saved })
	guestBootRead = func(int, bool) (bool, string, bool) { return true, bootID, false }
	// This fixture has no adb executable, so guest recovery fails after the host preparation.
	_, err := m.recoverGuestInstaller(context.Background(), i, &BridgeResult{Index: i}, true)
	if !installerXNeedsRecovery(err) || regularFile(bridgeMarker(m.Root, i)) || !regularFile(m.installerXParkedPath(i)) {
		t.Fatalf("recovery after interruption: err=%v, active=%t", err, regularFile(bridgeMarker(m.Root, i)))
	}
}

func TestInstallerXOfflineBootFailurePointsToRecoveryRetry(t *testing.T) {
	m, i := opsTestInstance(t)
	if err := os.Remove(bridgeMarker(m.Root, i)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	saved := bridgeStart
	t.Cleanup(func() { bridgeStart = saved })
	bridgeStart = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		if !opt.NoBridge || !opt.installerXStockRecovery {
			t.Fatalf("unexpected stock recovery options: %+v", opt)
		}
		return nil, errs.New(errs.Timeout, "boot timed out").WithAdvice("try ordinary start")
	}
	_, err := m.Bridge(context.Background(), i, "recover-installer")
	if !installerXNeedsRecovery(err) || errs.CodeOf(err) != errs.Timeout ||
		!strings.Contains(errs.As(err).Advice, "recover-installer") || !m.installerXPending(i) {
		t.Fatalf("stock boot failure: err=%v pending=%t", err, m.installerXPending(i))
	}
}

// ==================== instsettings_windows_test.go ====================
// The launch goes by the instance's modavd.toml (ModAVD/ModAVD#491): the default puts
// ANDROID_EMU_WHPX_KERNEL_IRQCHIP=2 into the emulator's environment, whpx_kernel_irqchip = "off" puts
// ANDROID_EMU_WHPX_KERNEL_IRQCHIP=0 into the emulator's environment and sync_io = false leaves out the two disk
// arguments; the variable set in modavd's own environment is inherited as it is and wins. Test root only.
func TestInstanceSettingsLaunchPlan(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, logx.Nop())
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	m.hostTimeZone = func() (string, error) { return "Asia/Shanghai", nil }
	t.Setenv(hostlaunch.SyncIOEnv, "")
	t.Setenv(instsettings.IRQChipEnv, "")
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	inst, err := m.instance(6)
	if err != nil {
		t.Fatal(err)
	}
	plan := func() (*launchPlan, []string) {
		t.Helper()
		s, _ := instsettings.Load(inst.Dir, os.Getenv)
		p, err := m.launchPlanFor(context.Background(), inst, s, 3072, false)
		if errs.CodeOf(err) == errs.Busy {
			t.Skipf("ports of instance 6 in use on this machine: %v", err)
		}
		if err != nil {
			t.Fatal(err)
		}
		return p, mustEmulatorEnv(t, m, engine.Classic, 6, r.ShaderCacheDir(), p.env...)
	}
	// the template: everything at its default
	p, env := plan()
	if !slices.Contains(p.args, "virtio-blk-pci.ioeventfd=off") {
		t.Errorf("default: no disk arguments: %v", p.args)
	}
	// auto: the local APIC goes to the hypervisor on Windows 10 too (ModAVD/ModAVD#487)
	if v, ok := lastEnv(env, instsettings.IRQChipEnv); !ok || v != "2" {
		t.Errorf("default: %q %v", v, ok)
	}

	writeTestFile(t, instsettings.Path(inst.Dir), "[emulator]\nwhpx_kernel_irqchip = \"off\"\nsync_io = false\n")
	p, env = plan()
	if slices.Contains(p.args, "virtio-blk-pci.ioeventfd=off") || strings.Contains(strings.Join(p.args, " "), "-acpitable") {
		t.Errorf("sync_io = false: %v", p.args)
	}
	if v, ok := lastEnv(env, instsettings.IRQChipEnv); !ok || v != "0" {
		t.Errorf("whpx_kernel_irqchip = off: %q %v", v, ok)
	}

	// the variable in modavd's environment: inherited, the file's value not added
	t.Setenv(instsettings.IRQChipEnv, "2")
	t.Setenv(hostlaunch.SyncIOEnv, "on")
	p, env = plan()
	if slices.Contains(p.env, instsettings.IRQChipEnv+"=0") {
		t.Errorf("file value added over the variable: %v", p.env)
	}
	if v, ok := lastEnv(env, instsettings.IRQChipEnv); !ok || v != "2" {
		t.Errorf("inherited: %q %v", v, ok)
	}
	if !slices.Contains(p.args, "virtio-blk-pci.ioeventfd=off") {
		t.Errorf("%s=on over sync_io = false: %v", hostlaunch.SyncIOEnv, p.args)
	}
}

// A settings file that cannot be replaced (read-only on Windows) is one warning: the start goes on with the file as
// it is and the switches it set (ModAVD/ModAVD#572).
func TestBootSettingsWriteFailure(t *testing.T) {
	for _, env := range []string{"MODAVD_DL_DISK", "MODAVD_RES_WATCH"} {
		t.Setenv(env, "")
	}
	dir := t.TempDir()
	c := &allLines{}
	m := &Manager{Log: logx.New(c.sink)}
	inst := &avd.Instance{Index: 5, Name: "mas_5", Dir: dir}
	text := "[guest]\nresource_watch = false\n"
	writeSettingsFile(t, dir, text)
	path := instsettings.Path(dir)
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o644) })
	s := m.bootSettings(inst)
	if !s.DownloadDisk || s.ResourceWatch {
		t.Fatalf("the file's switches not read: %+v", s)
	}
	logged := strings.Join(c.lines, "\n")
	if !strings.Contains(logged, "未能为实例 5") || !strings.Contains(logged, "的设置补充说明，本次照常开机") {
		t.Errorf("log:\n%s", logged)
	}
	if b, _ := os.ReadFile(path); string(b) != text {
		t.Fatalf("file changed: %q", b)
	}
}

// The instance's modavd.toml (ModAVD/ModAVD#491) goes with the instance: create writes the template, a clone gets
// the source's file as it is, a delete takes it along. All on a test root (opsTestManager), never the real one.
func TestInstanceSettingsFileFollowsInstance(t *testing.T) {
	m, _, src := cloneTestSetup(t)
	b, err := os.ReadFile(instsettings.Path(src.Dir))
	if err != nil || string(b) != string(instsettings.Template(engine.Next)) {
		t.Fatalf("create's template: %q, %v", b, err)
	}
	edited := "[guest]\ndownload_disk = false\n"
	writeTestFile(t, instsettings.Path(src.Dir), edited)
	spec, _ := engine.For(engine.Next)
	imageDir := filepath.Join(m.Root.RuntimeSDK(), src.Config.Value("image.sysdir.1"))
	files, _, err := m.cloneFiles().Plan(context.Background(), src.Dir, spec, imageDir)
	if err != nil {
		t.Fatal(err)
	}
	planned := false
	for _, f := range files {
		planned = planned || strings.EqualFold(f.RelativePath(), instsettings.FileName)
	}
	if !planned {
		t.Fatalf("%s not in the clone plan: %+v", instsettings.FileName, files)
	}
	// the clone takes the first index whose ports are free on this computer, not always 1
	res, err := m.Clone(context.Background(), 0, CloneRequest{Title: "副本"})
	if err != nil {
		t.Fatal(err)
	}
	dst := res.Instance.Index
	if b, err := os.ReadFile(instsettings.Path(avd.Dir(m.Root, dst))); err != nil || string(b) != edited {
		t.Fatalf("clone's file: %q, %v", b, err)
	}
	if _, err := m.Delete(context.Background(), dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(instsettings.Path(avd.Dir(m.Root, dst))); !os.IsNotExist(err) {
		t.Fatalf("left after delete: %v", err)
	}
	if b, _ := os.ReadFile(instsettings.Path(src.Dir)); string(b) != edited {
		t.Fatalf("source changed: %q", b)
	}
}

// ==================== nosigsegv_windows_test.go ====================
// The tests of setupNoSigsegv as a whole. Windows only: the root with its fake adb server (portPlanRoot) is. What it
// decides is in the functions nosigsegv_test.go tests on every host.

// setupNoSigsegv against a guest answered in this process: the getprops in turn (out, exit code), every su script
// recorded. It returns the scripts and its lines of the log, any level.
func runSetupNoSigsegv(t *testing.T, settings instsettings.Settings, getprops [][2]string) (scripts, msgs []string) {
	t.Helper()
	r, _ := portPlanRoot(t)
	logs := &allLines{}
	m := New(r, logx.New(logs.sink))
	n := 0
	m.ADB.Exec = func(_ context.Context, args []string, stdout, _ io.Writer) int {
		cmd := args[len(args)-1]
		switch {
		case cmd == "getprop":
			if n >= len(getprops) {
				t.Errorf("getprop #%d: not expected", n+1)
				return 1
			}
			g := getprops[n]
			n++
			fmt.Fprint(stdout, g[0])
			if g[1] != "" {
				return 1
			}
		case strings.HasPrefix(cmd, "su 0 "):
			scripts = append(scripts, cmd)
		}
		return 0
	}
	inst := &avd.Instance{Index: 2, Name: "mas_2", Config: avd.NewIni()}
	m.setupNoSigsegv(context.Background(), inst, settings)
	if n != len(getprops) {
		t.Errorf("%d getprops, want %d", n, len(getprops))
	}
	for _, l := range logs.lines {
		if strings.Contains(l, "accurate-sigsegv") {
			msgs = append(msgs, l)
		}
	}
	return scripts, msgs
}

// noSigsegvOff is the settings of MODAVD_NDK_FAST_SIGSEGV=0: the list set empty.
func noSigsegvOff(t *testing.T) instsettings.Settings {
	t.Helper()
	settings, warns := instsettings.Load(t.TempDir(), func(k string) string {
		if k == instsettings.NDKFastSigsegvEnv {
			return "0"
		}
		return ""
	})
	if len(warns) != 0 || settings.NDKFastSigsegv != nil {
		t.Fatalf("settings %q %q", settings.NDKFastSigsegv, warns)
	}
	return settings
}

// The default list (Arknights, both servers) is written, and the log says written, not taken effect.
func TestSetupNoSigsegvDefault(t *testing.T) {
	const bridge = "[ro.dalvik.vm.native.bridge]: [libmodavd_bridge.so]\n"
	scripts, msgs := runSetupNoSigsegv(t, instsettings.Defaults(), [][2]string{
		{bridge, ""},
		{bridge + "[modavd.ndk.nosigsegv.com.hypergryph.arknights]: [1]\n" +
			"[modavd.ndk.nosigsegv.com.hypergryph.arknights.bilibili]: [1]\n", ""},
	})
	want := "su 0 sh -c 'setprop modavd.ndk.nosigsegv.com.hypergryph.arknights 1; " +
		"setprop modavd.ndk.nosigsegv.com.hypergryph.arknights.bilibili 1'"
	if !reflect.DeepEqual(scripts, []string{want}) {
		t.Errorf("scripts %q", scripts)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], "名单已写进客体属性: com.hypergryph.arknights、com.hypergryph.arknights.bilibili") {
		t.Errorf("log %q", msgs)
	}
}

// A read-back that fails is not confirmed, least of all as "cleared": its empty output holds no property.
func TestSetupNoSigsegvReadBackFails(t *testing.T) {
	scripts, msgs := runSetupNoSigsegv(t, noSigsegvOff(t), [][2]string{
		{"[ro.dalvik.vm.native.bridge]: [libmodavd_bridge.so]\n[modavd.ndk.nosigsegv.com.hypergryph.arknights]: [1]\n", ""},
		{"", "fails"},
	})
	if !reflect.DeepEqual(scripts, []string{"su 0 sh -c 'setprop modavd.ndk.nosigsegv.com.hypergryph.arknights 0'"}) {
		t.Errorf("scripts %q", scripts)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], "读不回客体属性，没确认") || strings.Contains(msgs[0], "清空") {
		t.Errorf("log %q", msgs)
	}
}

// The first read fails: nothing is written, and that is a warning for the list set empty too (a property an earlier
// start of this boot set may still be 1), as for a list with games in it.
func TestSetupNoSigsegvFirstReadFails(t *testing.T) {
	for name, c := range map[string]struct {
		settings instsettings.Settings
		want     string
	}{
		"empty":   {noSigsegvOff(t), "名单设成了空，但读不了客体属性，没确认"},
		"default": {instsettings.Defaults(), "名单没设上（读不了客体属性）"},
	} {
		scripts, msgs := runSetupNoSigsegv(t, c.settings, [][2]string{{"", "fails"}})
		if len(scripts) != 0 {
			t.Errorf("%s: scripts %q", name, scripts)
		}
		if len(msgs) != 1 || !strings.Contains(msgs[0], c.want) {
			t.Errorf("%s: log %q", name, msgs)
		}
	}
}

// ==================== playstore_next_windows_test.go ====================
func setLegacyImage(t *testing.T, m *Manager, i int) {
	t.Helper()
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	in.Config.Set("image.sysdir.1", `system-images\android-37.0\google_apis\x86_64\`)
	in.Config.Set("PlayStore.enabled", "no")
	in.Config.Set("tag.display", "Google APIs")
	in.Config.Set("tag.id", "google_apis")
	if err := avd.WriteIni(avd.ConfigPath(m.Root, i), in.Config); err != nil {
		t.Fatal(err)
	}
}

func legacyNextInstance(t *testing.T, m *Manager) int {
	t.Helper()
	i := nextInstance(t, m)
	setLegacyImage(t, m, i)
	return i
}

func TestNextPlayStoreBuiltIn(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	info := m.instanceInfo(t.Context(), in, nil, nil)
	if !info.PlayStore || info.PlayStorePartial || info.EngineCaps.PlayStore || info.LegacyNextImage {
		t.Fatal("native store capability")
	}
	res, err := m.PlayStore(t.Context(), i, "status")
	if err != nil || res.State != "built-in" || !res.Installed {
		t.Fatal(res, err)
	}
	for _, action := range []string{"install", "uninstall"} {
		if _, err := m.PlayStore(t.Context(), i, action); errs.CodeOf(err) != errs.Unsupported || errs.DetailsOf(err)[errs.Reason] != PlayStoreReasonUnsupported {
			t.Fatal(action, err)
		}
	}
	setLegacyImage(t, m, i)
	in, err = m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	info = m.instanceInfo(t.Context(), in, nil, nil)
	if info.PlayStore || info.EngineCaps.PlayStore || info.EngineCaps.Boot || info.EngineCaps.Resume || !info.LegacyNextImage {
		t.Fatal("legacy store capability")
	}
	for _, action := range []string{"install", "uninstall"} {
		if _, err := m.PlayStore(t.Context(), i, action); errs.CodeOf(err) != errs.Unsupported {
			t.Fatal(action, err)
		}
	}
}

// ==================== playstore_test.go ====================
// playStoreHooks replaces what the store's code does to a guest for one test: the guest script (scripted results per
// action, in order), the qemu scan, starts and stops, and with ready set the component check (without it the real
// check reads the test root's sdk\playstore).
type playStoreHooks struct {
	ready   *bool
	running bool
	results map[string][]string // action -> RESULT words, in order (the last one repeats); "?": ran, no RESULT
	lines   map[string][]string // action -> the run's other lines (default: some of a status's)
	calls   []string            // "script <action>", "start", "stop", "ready"
	starts  []StartOptions
	// what the starts and stops return
	startErr, stopErr error
}

func (h *playStoreHooks) install(t *testing.T) {
	t.Helper()
	ready, script, find, start, stop := playStoreFilesReady, playStoreScript, playStoreFindQemu, playStoreStart, playStoreStop
	t.Cleanup(func() {
		playStoreFilesReady, playStoreScript, playStoreFindQemu, playStoreStart, playStoreStop = ready, script, find, start, stop
	})
	real := playStoreFilesReady
	playStoreFilesReady = func(dir string) bool {
		h.calls = append(h.calls, "ready")
		if h.ready == nil {
			return real(dir)
		}
		return *h.ready
	}
	used := map[string]int{}
	playStoreScript = func(_ *Manager, _ context.Context, _ int, action string) (playStoreRun, error) {
		h.calls = append(h.calls, "script "+action)
		rs := h.results[action]
		if len(rs) == 0 {
			return playStoreRun{}, errs.New(errs.LaunchFailed, "no result scripted for "+action)
		}
		k := min(used[action], len(rs)-1)
		used[action]++
		lines := h.lines[action]
		if lines == nil {
			lines = []string{"play /product/priv-app/Phonesky/Phonesky.apk", "stub hidden", "other"}
		}
		if rs[k] == "?" {
			return playStoreRun{Lines: lines, Ran: true}, errs.New(errs.LaunchFailed, "the script stopped without RESULT")
		}
		return playStoreRun{Result: rs[k], Lines: lines, Ran: true}, nil
	}
	playStoreFindQemu = func(*Manager, int) (host.Process, bool, error) {
		if h.running {
			return host.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe"}, true, nil
		}
		return host.Process{}, false, nil
	}
	playStoreStart = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		h.calls = append(h.calls, "start")
		h.starts = append(h.starts, opt)
		if h.startErr != nil {
			return nil, h.startErr
		}
		return &StartResult{}, nil
	}
	playStoreStop = func(_ *Manager, ctx context.Context, _ int) ([]string, error) {
		h.calls = append(h.calls, "stop")
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, h.stopErr
	}
}

func yes() *bool { b := true; return &b }

// guestCalls are the calls that touch the instance (boots, stops, guest script runs).
func (h *playStoreHooks) guestCalls() []string {
	var out []string
	for _, c := range h.calls {
		if c != "ready" {
			out = append(out, c)
		}
	}
	return out
}

// playStoreInfo is instance i's InstanceInfo.PlayStore, read the way list reads it.
func playStoreInfo(t *testing.T, m *Manager, i int) bool {
	t.Helper()
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	return m.instanceInfo(context.Background(), in, nil, nil).PlayStore
}

// TestCreateLeavesPlayStoreAlone: create never puts the store in: no component check, no guest script, no step in
// the plan, no key in mas-avd.json.
func TestCreateLeavesPlayStoreAlone(t *testing.T) {
	m, _ := opsTestManager(t)
	var h createHooks
	h.install(t)
	var ps playStoreHooks
	ps.ready = yes()
	ps.install(t)
	var steps []string
	i := 6
	_, err := m.Create(context.Background(), CreateRequest{Index: &i, Progress: func(p Progress) { steps = append(steps, p.Step) }})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps.calls) != 0 {
		t.Errorf("store calls %v, want none", ps.calls)
	}
	if slices.ContainsFunc(steps, func(s string) bool { return strings.Contains(s, "play") }) {
		t.Errorf("progress steps %v", steps)
	}
	if meta := m.Root.InstanceMeta(6); meta == nil || meta.Get(playStoreMetaKey) != nil {
		t.Errorf("mas-avd.json has %s", playStoreMetaKey)
	}
	if m.playStoreWanted(6) || playStoreInfo(t, m, 6) {
		t.Error("the store is recorded without asking")
	}
}

// TestPlayStoreInstallUninstall: install on an instance that is off boots it, runs the script, boots cold and checks,
// then stops it; uninstall runs the script, boots cold when it asks for a reboot, runs it again, and records that
// the store is gone. A running instance comes back as it ran and is left running. InstanceInfo.PlayStore follows.
func TestPlayStoreInstallUninstall(t *testing.T) {
	m, i := opsTestInstance(t)
	writeBridgeMarker(m.Root, i)
	ctx := context.Background()
	var ps playStoreHooks
	ps.ready = yes()
	ps.results = map[string][]string{"install": {playStoreInstalled}, "status": {playStoreInstalled},
		"uninstall": {playStoreReboot, playStoreGone}}
	ps.install(t)

	if err := m.PlayStoreCheck(i, "install"); err != nil {
		t.Fatalf("check before install: %v", err)
	}
	ps.calls = nil
	res, err := m.PlayStore(ctx, i, "install")
	if err != nil || !res.Installed || res.State != playStoreInstalled || !res.Restarted || !res.Stopped {
		t.Fatalf("install: %+v %v", res, err)
	}
	if want := []string{"ready", "start", "script install", "stop", "start", "script status", "stop"}; !slices.Equal(ps.calls, want) {
		t.Errorf("install calls %v, want %v", ps.calls, want)
	}
	if !m.playStoreWanted(i) || !playStoreInfo(t, m, i) || len(res.Files) != 2 {
		t.Errorf("wanted %v, info %v, files %q", m.playStoreWanted(i), playStoreInfo(t, m, i), res.Files)
	}
	if _, err := m.Bridge(ctx, i, "uninstall"); errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "Google Play") {
		t.Errorf("bridge uninstall with the store: %v", err)
	}

	ps.calls, ps.running = nil, true
	ps.results["status"] = []string{playStoreAbsent}
	res, err = m.PlayStore(ctx, i, "uninstall")
	if err != nil || res.Installed || res.State != playStoreAbsent || !res.Restarted || res.Stopped {
		t.Fatalf("uninstall: %+v %v", res, err)
	}
	if want := []string{"script uninstall", "stop", "start", "script uninstall", "script status"}; !slices.Equal(ps.calls, want) {
		t.Errorf("uninstall calls %v, want %v", ps.calls, want)
	}
	if m.playStoreWanted(i) || playStoreInfo(t, m, i) {
		t.Error("still recorded after uninstall")
	}
	for k, opt := range ps.starts {
		if opt.NoBridge || opt.Headless || !opt.bridgeLocked {
			t.Errorf("start %d: %+v", k, opt)
		}
	}
}

// TestPlayStoreTakesBridgeLock: the store's actions hold the bridge lock (status says bridging meanwhile, delete and
// bridge wait), so one held elsewhere makes them busy.
func TestPlayStoreTakesBridgeLock(t *testing.T) {
	m, i := opsTestInstance(t)
	writeBridgeMarker(m.Root, i)
	var ps playStoreHooks
	ps.ready = yes()
	ps.install(t)
	l, ok, err := host.TryLock(m.lockPath(i, "bridge"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	defer l.Unlock()
	for _, action := range []string{"install", "uninstall", "status"} {
		if _, err := m.PlayStore(context.Background(), i, action); errs.CodeOf(err) != errs.Busy {
			t.Errorf("%s while the bridge lock is held: %v", action, err)
		}
	}
	if calls := ps.guestCalls(); len(calls) != 0 {
		t.Errorf("calls %v", calls)
	}
}

// TestPlayStoreRefused: install needs the bridge and the root's five files (the real check: their pinned SHA-256),
// status a running instance, the action a known word. Those refusals come before the instance is touched (no boot,
// no script, nothing recorded), carry the reason the manager offers a way out by, and PlayStoreCheck gives the same.
// A script that cannot write is not ready, one that stops early a failure; nothing is recorded then either.
func TestPlayStoreRefused(t *testing.T) {
	m, i := opsTestInstance(t)
	ctx := context.Background()
	var ps playStoreHooks
	ps.install(t)
	os.Remove(bridgeMarker(m.Root, i)) // a files-only create placed it
	untouched := func(what string) {
		t.Helper()
		if calls := ps.guestCalls(); len(calls) != 0 {
			t.Errorf("%s: calls %v", what, calls)
		}
		if meta := m.Root.InstanceMeta(i); meta == nil || meta.Get(playStoreMetaKey) != nil {
			t.Errorf("%s: mas-avd.json has %s", what, playStoreMetaKey)
		}
	}
	reason := func(err error) string { return errs.DetailsOf(err)[errs.Reason] }
	both := []func() error{
		func() error { _, err := m.PlayStore(ctx, i, "install"); return err },
		func() error { return m.PlayStoreCheck(i, "install") },
	}

	for _, call := range both {
		if err := call(); errs.CodeOf(err) != errs.NotReady || reason(err) != PlayStoreReasonNoBridge || !strings.Contains(err.Error(), "执行桥") {
			t.Errorf("without the bridge marker: %v %v", err, errs.DetailsOf(err))
		}
	}
	untouched("without the bridge")

	writeBridgeMarker(m.Root, i)
	for _, call := range both {
		err := call()
		if errs.CodeOf(err) != errs.NotReady || reason(err) != PlayStoreReasonFiles ||
			!strings.Contains(errs.As(err).Advice, "导入 Google Play 商店组件") {
			t.Errorf("without the files: %v %v", err, errs.DetailsOf(err))
		}
	}
	untouched("without the files")
	// files of the right names that are not the store's: still refused
	dir := filepath.Join(m.Root.RuntimeSDK(), root.PlayStoreDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range root.PlayStoreComponent().KeyFiles {
		os.WriteFile(filepath.Join(dir, name), []byte("not the store"), 0o644)
	}
	os.WriteFile(filepath.Join(dir, "source.properties"), []byte("Pkg.Revision=14\n"), 0o644)
	if _, err := m.PlayStore(ctx, i, "install"); reason(err) != PlayStoreReasonFiles {
		t.Errorf("with damaged files: %v", err)
	}
	untouched("with damaged files")

	if _, err := m.PlayStore(ctx, i, "status"); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("status of an instance that is off: %v", err)
	}
	if _, err := m.PlayStore(ctx, i, "remove"); errs.CodeOf(err) != errs.Usage {
		t.Errorf("unknown action: %v", err)
	}
	if err := m.PlayStoreCheck(i, "uninstall"); err != nil {
		t.Errorf("uninstall needs neither the files nor the bridge check: %v", err)
	}
	if err := m.PlayStoreCheck(7, "install"); errs.CodeOf(err) != errs.NotFound {
		t.Errorf("an instance that is not there: %v", err)
	}
	untouched("status, unknown action and checks")

	ps.ready = yes()
	ps.results = map[string][]string{"install": {playStoreNotWritable}}
	if _, err := m.PlayStore(ctx, i, "install"); errs.CodeOf(err) != errs.NotReady || reason(err) != PlayStoreReasonNoBridge ||
		!strings.Contains(errs.As(err).Advice, "安装执行桥") {
		t.Errorf("not writable: %v", err)
	}
	ps.results = map[string][]string{"install": {"bad-file"}}
	if _, err := m.PlayStore(ctx, i, "install"); errs.CodeOf(err) != errs.LaunchFailed {
		t.Errorf("bad file: %v", err)
	}
	ps.results = map[string][]string{"uninstall": {playStoreReboot}}
	if _, err := m.PlayStore(ctx, i, "uninstall"); err == nil {
		t.Error("an uninstall that never finishes passed")
	}
	if m.playStoreWanted(i) {
		t.Error("recorded after the failures")
	}
}

// TestPlayStoreArm64Guest: an arm64 guest has no store, refused as unsupported.
func TestPlayStoreArm64Guest(t *testing.T) {
	m, i := opsTestInstance(t)
	var ps playStoreHooks
	ps.ready = yes()
	ps.install(t)
	cfg := avd.ConfigPath(m.Root, i)
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, append(b, "\r\nabi.type=arm64-v8a\r\nhw.cpu.arch=arm64\r\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	err = m.PlayStoreCheck(i, "install")
	if errs.CodeOf(err) != errs.Unsupported || errs.DetailsOf(err)[errs.Reason] != PlayStoreReasonUnsupported {
		t.Errorf("arm64: %v %v", err, errs.DetailsOf(err))
	}
}

// playStoreRecorded is instance i's InstanceInfo.PlayStore and PlayStorePartial, read the way list reads them.
func playStoreRecorded(t *testing.T, m *Manager, i int) (bool, bool) {
	t.Helper()
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	info := m.instanceInfo(context.Background(), in, nil, nil)
	return info.PlayStore, info.PlayStorePartial
}

// TestPlayStoreInstallFailed: an install the script took back leaves the record alone and shuts an instance that was
// off down again (also after a cancel); one it could not take back all of, or that stopped without saying, is
// recorded partial: InstanceInfo says so, bridge uninstall refuses, an uninstall clears it. A stop that fails after a
// failure is a warning, the error stays the install's; a boot that found another start under way stops nothing. A
// running instance is left running, with a warning when some of the undo waits for its next boot.
func TestPlayStoreInstallFailed(t *testing.T) {
	m, i := opsTestInstance(t)
	writeBridgeMarker(m.Root, i)
	ctx := context.Background()
	var ps playStoreHooks
	ps.ready = yes()
	ps.install(t)

	ps.results = map[string][]string{"install": {playStoreFailure}}
	res, err := m.PlayStore(ctx, i, "install")
	if errs.CodeOf(err) != errs.LaunchFailed || !strings.Contains(err.Error(), "已撤回") || res == nil || !res.Stopped || res.State != "" {
		t.Fatalf("taken back: %+v %v", res, err)
	}
	if want := []string{"ready", "start", "script install", "stop"}; !slices.Equal(ps.calls, want) {
		t.Errorf("calls %v, want %v", ps.calls, want)
	}
	if meta := m.Root.InstanceMeta(i); meta == nil || meta.Get(playStoreMetaKey) != nil {
		t.Errorf("recorded after an install that was taken back: %v", meta)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if res, err := m.PlayStore(canceled, i, "install"); err == nil || !res.Stopped {
		t.Errorf("canceled: %+v %v", res, err)
	}

	for _, word := range []string{playStorePartial, "?"} {
		ps.results = map[string][]string{"install": {word}}
		res, err := m.PlayStore(ctx, i, "install")
		if err == nil || res.State != playStorePartial || !res.Stopped {
			t.Fatalf("%s: %+v %v", word, res, err)
		}
		if word == playStorePartial && !strings.Contains(errs.As(err).Advice, "卸载实例中的 Google Play 商店组件") {
			t.Errorf("partial's advice: %v", err)
		}
		if on, partial := playStoreRecorded(t, m, i); on || !partial || !m.playStoreWanted(i) {
			t.Errorf("%s: recorded %v %v", word, on, partial)
		}
		if _, err := m.Bridge(ctx, i, "uninstall"); errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "Google Play") {
			t.Errorf("%s: bridge uninstall: %v", word, err)
		}
	}
	ps.results = map[string][]string{"uninstall": {playStoreGone}, "status": {playStoreAbsent}}
	if _, err := m.PlayStore(ctx, i, "uninstall"); err != nil {
		t.Fatalf("uninstall after a partial install: %v", err)
	}
	if on, partial := playStoreRecorded(t, m, i); on || partial {
		t.Errorf("after uninstall: %v %v", on, partial)
	}

	ps.results = map[string][]string{"install": {playStoreFailure}}
	ps.stopErr = errs.New(errs.Internal, "关不掉")
	res, err = m.PlayStore(ctx, i, "install")
	if errs.CodeOf(err) != errs.LaunchFailed || res.Stopped || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "关不掉") {
		t.Errorf("stop failed after the failure: %+v %v", res, err)
	}
	ps.stopErr = nil

	for _, c := range []struct {
		err  error
		want []string
	}{{errs.New(errs.Busy, "另一次开机"), []string{"start"}}, {errs.New(errs.Timeout, "开机超时"), []string{"start", "stop"}}} {
		ps.startErr, ps.calls = c.err, nil
		if _, err := m.PlayStore(ctx, i, "install"); errs.CodeOf(err) != errs.CodeOf(c.err) || !slices.Equal(ps.guestCalls(), c.want) {
			t.Errorf("start %v: %v, calls %v", c.err, err, ps.guestCalls())
		}
	}
	ps.startErr = nil

	ps.running, ps.calls = true, nil
	ps.lines = map[string][]string{"install": {"took back /product/a", playStoreUndoneAtBoot, "install failed: the store is partial after copying"}}
	res, err = m.PlayStore(ctx, i, "install")
	if err == nil || !strings.Contains(errs.OutputOf(err), "install failed: the store is partial after copying") || res.Stopped ||
		len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "关机再开机") {
		t.Errorf("running: %+v %v", res, err)
	}
	if want := []string{"script install"}; !slices.Equal(ps.guestCalls(), want) {
		t.Errorf("running: calls %v", ps.guestCalls())
	}
}

// TestPlayStoreUninstallFailedStops: an uninstall that fails on an instance that was off shuts it down again and keeps
// the record (移除 is offered again).
func TestPlayStoreUninstallFailedStops(t *testing.T) {
	m, i := opsTestInstance(t)
	writeBridgeMarker(m.Root, i)
	if err := m.setPlayStoreWanted(i, true); err != nil {
		t.Fatal(err)
	}
	var ps playStoreHooks
	ps.install(t)
	ps.results = map[string][]string{"uninstall": {"failed"}}
	res, err := m.PlayStore(context.Background(), i, "uninstall")
	if errs.CodeOf(err) != errs.LaunchFailed || !res.Stopped {
		t.Fatalf("%+v %v", res, err)
	}
	if want := []string{"start", "script uninstall", "stop"}; !slices.Equal(ps.guestCalls(), want) {
		t.Errorf("calls %v", ps.guestCalls())
	}
	if on, _ := playStoreRecorded(t, m, i); !on {
		t.Error("the record went with a failed uninstall")
	}
}

// TestPlayStoreGSFID: gsfid reads the running instance's GSF ID (decimal as the guest says, hex worked out here, two's
// complement for a negative one) without a boot or a stop; no ID yet (the script's no-id, no decimal line, 0) is
// not_ready with its reason and advice; an instance that is off, a held bridge lock and a script that fails are
// refused. PlayStore itself does not take gsfid.
func TestPlayStoreGSFID(t *testing.T) {
	m, i := opsTestInstance(t)
	ctx := context.Background()
	var ps playStoreHooks
	ps.install(t)
	if _, err := m.PlayStoreGSFID(ctx, i); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("off: %v", err)
	}
	ps.running = true
	ps.results = map[string][]string{"gsfid": {playStoreOK}}
	for _, c := range [][2]string{{"3881793548573364239", "35dee6aa721e500f"}, {"-1", "ffffffffffffffff"}, {"0042", "2a"}} {
		ps.lines = map[string][]string{"gsfid": {"decimal " + c[0], "hex whatever the guest's printf said"}}
		res, err := m.PlayStoreGSFID(ctx, i)
		want, _ := strconv.ParseInt(c[0], 10, 64)
		if err != nil || res.Index != i || res.Decimal != strconv.FormatInt(want, 10) || res.Hex != c[1] {
			t.Errorf("%s: %+v %v", c[0], res, err)
		}
	}
	for _, c := range []struct {
		word  string
		lines []string
	}{{playStoreNoID, []string{"no GSF ID yet"}}, {playStoreNoID, []string{"decimal 5"}}, {playStoreOK, []string{"hex 1"}}, {playStoreOK, []string{"decimal 0"}}} {
		ps.results = map[string][]string{"gsfid": {c.word}}
		ps.lines = map[string][]string{"gsfid": c.lines}
		_, err := m.PlayStoreGSFID(ctx, i)
		if errs.CodeOf(err) != errs.NotReady || errs.DetailsOf(err)[errs.Reason] != PlayStoreReasonNoGSFID || !strings.Contains(errs.As(err).Advice, "等一两分钟") {
			t.Errorf("%s %q: %v", c.word, c.lines, err)
		}
	}
	for _, c := range []struct {
		word, line, says string
	}{{playStoreOK, "decimal 12a", "12a"}, {"failed", "sqlite3: not found", "sqlite3: not found"}} {
		ps.results = map[string][]string{"gsfid": {c.word}}
		ps.lines = map[string][]string{"gsfid": {c.line}}
		if _, err := m.PlayStoreGSFID(ctx, i); errs.CodeOf(err) != errs.LaunchFailed || strings.Contains(err.Error(), c.says) || !strings.Contains(errs.OutputOf(err), c.says) {
			t.Errorf("%s %q: %v", c.word, c.line, err)
		}
	}
	for _, c := range ps.guestCalls() {
		if c != "script gsfid" {
			t.Errorf("calls %v", ps.guestCalls())
			break
		}
	}
	if err := m.PlayStoreCheck(i, "gsfid"); err != nil {
		t.Errorf("check: %v", err)
	}
	if _, err := m.PlayStore(ctx, i, "gsfid"); errs.CodeOf(err) != errs.Usage {
		t.Errorf("PlayStore gsfid: %v", err)
	}
	l, ok, err := host.TryLock(m.lockPath(i, "bridge"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	defer l.Unlock()
	if _, err := m.PlayStoreGSFID(ctx, i); errs.CodeOf(err) != errs.Busy {
		t.Errorf("bridge lock held: %v", err)
	}
}

// ==================== qemu_img_lifetime_windows_test.go ====================
const lifetimeEnv = "MODAVD_TEST_QEMU_IMG_LIFETIME"

type lifetimeRequest struct {
	Hold           bool
	EchoArgs       bool
	Code           int
	Stdout, Stderr string
}

// A copy of this test executable accepts real qemu-img argument lists, without
// changing the package's shared TestMain or the disk integration test.
func init() {
	if os.Getenv(lifetimeEnv) == "1" && strings.EqualFold(filepath.Base(os.Args[0]), "qemu-img.exe") {
		os.Exit(lifetimeChild())
	}
}

func lifetimeChild() int {
	path := os.Args[len(os.Args)-1]
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 90
	}
	var req lifetimeRequest
	if err := json.Unmarshal(b, &req); err != nil {
		return 91
	}
	if req.Hold {
		p, err := syscall.UTF16PtrFromString(path + ".held")
		if err != nil {
			return 92
		}
		h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.CREATE_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 93
		}
		defer syscall.CloseHandle(h)
		ready := path + ".ready"
		if err := os.WriteFile(ready+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			return 94
		}
		if err := os.Rename(ready+".tmp", ready); err != nil {
			return 94
		}
		deadline := time.Now().Add(time.Minute)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(path + ".release"); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if req.EchoArgs {
		b, _ := json.Marshal(os.Args[1:])
		fmt.Fprint(os.Stdout, string(b))
	} else {
		fmt.Fprint(os.Stdout, req.Stdout)
	}
	fmt.Fprint(os.Stderr, req.Stderr)
	return req.Code
}

func lifetimeManager(t *testing.T) *Manager {
	t.Helper()
	m := New(managerTestRoot(t, 1), nil)
	copyTestExe(t, filepath.Join(m.Root.RuntimeSDK(), "emulator", "qemu-img.exe"))
	t.Setenv(lifetimeEnv, "1")
	return m
}

func lifetimeWriteRequest(t *testing.T, dir string, req lifetimeRequest) string {
	t.Helper()
	f, err := os.CreateTemp(dir, "image with 空格-")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(req)
	if err == nil {
		_, err = f.Write(b)
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("request: %v / %v", err, closeErr)
	}
	return f.Name()
}

func lifetimeAwaitChild(t *testing.T, path string) syscall.Handle {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(path + ".ready")
		if err == nil {
			pid, err := strconv.Atoi(string(b))
			if err != nil {
				t.Fatal(err)
			}
			h, err := syscall.OpenProcess(syscall.SYNCHRONIZE|syscall.PROCESS_TERMINATE|syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { syscall.TerminateProcess(h, 99); syscall.WaitForSingleObject(h, 5000); syscall.CloseHandle(h) })
			lifetimeAssertExclusive(t, path, false)
			t.Logf("child %d holds test file exclusively", pid)
			return h
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("child did not acquire its test file and report ready")
	return 0
}

func lifetimeAssertExclusive(t *testing.T, path string, want bool) {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(path + ".held")
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err == nil {
		syscall.CloseHandle(h)
	}
	if (err == nil) != want {
		t.Fatalf("exclusive open=%v, want %v: %v", err == nil, want, err)
	}
	if !want && err != syscall.Errno(32) {
		t.Fatalf("expected sharing violation: %v", err)
	}
}

func lifetimeAssertExited(t *testing.T, h syscall.Handle, path string) {
	t.Helper()
	if event, err := syscall.WaitForSingleObject(h, 5000); err != nil || event != syscall.WAIT_OBJECT_0 {
		t.Fatalf("child survived parent/cancellation: event=%d err=%v", event, err)
	}
	lifetimeAssertExclusive(t, path, true)
}

func TestQemuImgLifetimeResults(t *testing.T) {
	m := lifetimeManager(t)
	t.Run("arguments", func(t *testing.T) {
		path := lifetimeWriteRequest(t, m.Root.Dir, lifetimeRequest{EchoArgs: true})
		args := []string{"convert", "a\"b", `trailing\`, "", "with 空格", path}
		so, _, code, err := m.runQemuImg(context.Background(), 15*time.Second, args...)
		var got []string
		if err != nil || code != 0 || json.Unmarshal(so, &got) != nil || !slices.Equal(got, args) {
			t.Fatalf("args=%q, want %q, code=%d error=%v", got, args, code, err)
		}
	})
	t.Run("already canceled", func(t *testing.T) {
		path := lifetimeWriteRequest(t, m.Root.Dir, lifetimeRequest{Hold: true})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, _, _, err := m.runQemuImg(ctx, time.Minute, "convert", path); errs.CodeOf(err) != errs.Canceled {
			t.Fatalf("run error=%v", err)
		}
		if _, _, err := m.runQemuImgCheck(ctx, path); errs.CodeOf(err) != errs.Canceled {
			t.Fatalf("check error=%v", err)
		}
		if _, err := os.Stat(path + ".ready"); !os.IsNotExist(err) {
			t.Fatalf("canceled command started a child: %v", err)
		}
	})
	for _, code := range []int{0, 1, 2, 3, 7} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			out := strings.Repeat("stdout-空格\n", 10000)
			se := strings.Repeat("stderr\n", 10000)
			path := lifetimeWriteRequest(t, m.Root.Dir, lifetimeRequest{Code: code, Stdout: out, Stderr: se})
			so, stderr, got, err := m.runQemuImg(context.Background(), 15*time.Second, "convert", "a\"b", `trailing\`, "", path)
			if err != nil || got != code || string(so) != out || string(stderr) != se {
				t.Fatalf("run: code=%d err=%v output lengths=%d/%d", got, err, len(so), len(stderr))
			}
			so, failure, err := m.runQemuImgCheck(context.Background(), path)
			if err != nil {
				t.Fatal(err)
			}
			if code == 0 || code == 2 || code == 3 {
				if failure != "" || string(so) != out {
					t.Fatalf("check: failure=%q stdout length=%d", failure, len(so))
				}
			} else if so != nil || !strings.Contains(failure, fmt.Sprintf("退出码 %d", code)) || !strings.Contains(failure, "stderr") {
				t.Fatalf("check failure=%q", failure)
			}
		})
	}
	t.Run("launch failure", func(t *testing.T) {
		// Use a fresh, valid image. Holding it without sharing makes launch fail
		// without executing a bad image or overwriting a recently used image.
		m := lifetimeManager(t)
		exe, err := m.Root.QemuImgExe()
		if err != nil {
			t.Fatal(err)
		}
		path, err := syscall.UTF16PtrFromString(exe)
		if err != nil {
			t.Fatal(err)
		}
		h, err := syscall.CreateFile(path, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer syscall.CloseHandle(h)
		if _, _, _, err := m.runQemuImg(context.Background(), time.Second, "info"); errs.CodeOf(err) != errs.Internal {
			t.Fatalf("launch error=%v", err)
		}
		if _, _, err := m.runQemuImgCheck(context.Background(), "unused"); errs.CodeOf(err) != errs.Internal {
			t.Fatalf("check launch error=%v", err)
		}
	})
}

func TestQemuImgLifetimeCancelAndTimeout(t *testing.T) {
	m := lifetimeManager(t)
	for _, mode := range []string{"cancel convert", "cancel check", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			path := lifetimeWriteRequest(t, m.Root.Dir, lifetimeRequest{Hold: true})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				if mode == "cancel check" {
					_, _, err := m.runQemuImgCheck(ctx, path)
					done <- err
					return
				}
				timeout := time.Minute
				if mode == "timeout" {
					timeout = 3 * time.Second
				}
				_, _, _, err := m.runQemuImg(ctx, timeout, "convert", path)
				done <- err
			}()
			h := lifetimeAwaitChild(t, path)
			want := errs.Timeout
			if mode != "timeout" {
				want = errs.Canceled
				cancel()
			}
			select {
			case err := <-done:
				if errs.CodeOf(err) != want {
					t.Fatalf("error=%v, want %v", err, want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("run did not finish")
			}
			lifetimeAssertExited(t, h, path)
		})
	}
}

// Invoked only by the external controller below. It calls the production launch
// entry points, while the controller terminates this parent without tree-kill.
func TestQemuImgLifetimeParent(t *testing.T) {
	dir := os.Getenv("MODAVD_TEST_LIFETIME_ROOT")
	if dir == "" {
		t.Skip("subprocess helper requires MODAVD_TEST_LIFETIME_ROOT")
	}
	if gate := os.Getenv("MODAVD_TEST_LIFETIME_GATE"); gate != "" {
		deadline := time.Now().Add(15 * time.Second)
		for {
			if _, err := os.Stat(gate); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("parent was not admitted to outer job")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := New(r, nil)
	path := os.Getenv("MODAVD_TEST_LIFETIME_REQUEST")
	mode := os.Getenv("MODAVD_TEST_LIFETIME_MODE")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if strings.HasPrefix(mode, "cancel ") {
		go func() {
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if _, err := os.Stat(path + ".cancel"); err == nil {
						cancel()
						return
					}
				}
			}
		}()
	}
	timeout := time.Minute
	if mode == "timeout" {
		timeout = 3 * time.Second
	}
	if mode == "check" || mode == "cancel check" {
		_, _, err = m.runQemuImgCheck(ctx, path)
	} else {
		_, _, _, err = m.runQemuImg(ctx, timeout, "convert", path)
	}
	if strings.HasPrefix(mode, "cancel ") {
		if errs.CodeOf(err) != errs.Canceled {
			t.Fatalf("cancel error=%v", err)
		}
	} else if mode == "timeout" {
		if errs.CodeOf(err) != errs.Timeout {
			t.Fatalf("timeout error=%v", err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
}

func TestQemuImgLifetimeParentExit(t *testing.T) {
	m := lifetimeManager(t)
	start := func(t *testing.T, path, mode string, outerJob syscall.Handle) (*exec.Cmd, <-chan error) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestQemuImgLifetimeParent$", "-test.count=1")
		cmd.Env = append(os.Environ(), "MODAVD_TEST_LIFETIME_ROOT="+m.Root.Dir, "MODAVD_TEST_LIFETIME_REQUEST="+path, "MODAVD_TEST_LIFETIME_MODE="+mode)
		gate := ""
		if outerJob != 0 {
			gate = path + ".parent-gate"
		}
		cmd.Env = append(cmd.Env, "MODAVD_TEST_LIFETIME_GATE="+gate)
		var output bytes.Buffer
		cmd.Stdout, cmd.Stderr = &output, &output
		win.HideConsoleCmd(cmd)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		finished := make(chan struct{})
		go func() {
			err := cmd.Wait()
			if err != nil {
				err = fmt.Errorf("parent: %w\n%s", err, output.String())
			}
			done <- err
			close(finished)
		}()
		t.Cleanup(func() {
			cmd.Process.Kill()
			select {
			case <-finished:
			case <-time.After(5 * time.Second):
			}
		})
		if outerJob != 0 {
			lifetimeAssignOuterJob(t, outerJob, uint32(cmd.Process.Pid))
			if err := os.WriteFile(gate, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return cmd, done
	}
	for _, mode := range []string{"convert", "check", "normal", "nested convert", "nested check", "nested normal", "nested cancel convert", "nested cancel check", "nested timeout"} {
		t.Run(mode, func(t *testing.T) {
			var outerJob syscall.Handle
			if strings.HasPrefix(mode, "nested ") {
				outerJob = lifetimeOuterJob(t)
				mode = strings.TrimPrefix(mode, "nested ")
			}
			path := lifetimeWriteRequest(t, m.Root.Dir, lifetimeRequest{Hold: true})
			other := lifetimeWriteRequest(t, m.Root.Dir, lifetimeRequest{Hold: true})
			parent, done := start(t, path, mode, outerJob)
			h := lifetimeAwaitChild(t, path)
			_, _ = start(t, other, "convert", outerJob)
			otherHandle := lifetimeAwaitChild(t, other)
			if outerJob != 0 {
				lifetimeAssertInJob(t, h, outerJob)
				lifetimeAssertInJob(t, otherHandle, outerJob)
			}
			if mode == "normal" {
				if err := os.WriteFile(path+".release", nil, 0o600); err != nil {
					t.Fatal(err)
				}
			} else if strings.HasPrefix(mode, "cancel ") {
				if err := os.WriteFile(path+".cancel", nil, 0o600); err != nil {
					t.Fatal(err)
				}
			} else if mode != "timeout" {
				if err := parent.Process.Kill(); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				terminated := mode == "convert" || mode == "check"
				if !terminated && err != nil {
					t.Fatal(err)
				}
				if terminated && err == nil {
					t.Fatal("terminated parent reported success")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("parent did not exit")
			}
			lifetimeAssertExited(t, h, path)
			if event, err := syscall.WaitForSingleObject(otherHandle, 0); err != nil || event != syscall.WAIT_TIMEOUT {
				t.Fatalf("unrelated same-name child exited: event=%d err=%v", event, err)
			}
			lifetimeAssertExclusive(t, other, false)
			t.Log("target child exited, file reopened exclusively, same-name child in other tree remains alive")
		})
	}
}

// ==================== regional_guest_windows_test.go ====================
// Run through scripts/test_regional_guest.py on a disposable copied SDK. The test owns the acceptance handle
// until every emulator, private ADB server and background helper has finished.
func TestRegionalGuest(t *testing.T) {
	dir := os.Getenv("MODAVD_REGIONAL_ROOT")
	if dir == "" {
		t.Skip("requires a disposable SDK root and the regional acceptance runner")
	}
	lockPath := os.Getenv("MODAVD_REGIONAL_LOCK")
	if lockPath == "" {
		t.Fatal("missing exclusive acceptance lock path")
	}
	ptr, err := syscall.UTF16PtrFromString(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(ptr, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("exclusive acceptance handle: %v", err)
	}
	t.Cleanup(func() { syscall.CloseHandle(h) })
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := r.ReadMetadata()
	if err != nil {
		t.Fatal(err)
	}
	share, ok := meta.Obj().Get("shareDefaultAdbServer").BoolVal()
	if !ok || share || r.Ports().Base != 34100 || r.AdbServerPort() != 34198 || r.ScriptAdbServerPort() != 34199 || r.LocalSDKRoot() != "" {
		t.Fatal("test root must own its SDK and explicitly use the assigned private port plan without 5037 sharing")
	}
	if instances, err := avd.List(r); err != nil || len(instances) != 0 {
		t.Fatalf("use a fresh test root: %v %v", instances, err)
	}
	var logMu sync.Mutex
	var messages []string
	logMessages := func() []string { logMu.Lock(); defer logMu.Unlock(); return append([]string{}, messages...) }
	m := New(r, logx.New(func(level logx.Level, message string) {
		logMu.Lock()
		messages = append(messages, message)
		logMu.Unlock()
	}))
	cli := filepath.Join(dir, "tools", "modavd.exe")
	oldHelper, oldWatch := win.OrphanHelper, bootWatchArgv
	host.SetOrphanHelper(cli)
	bootWatchArgv = func(rootDir string, i int, q host.Process) ([]string, error) {
		return []string{cli, BootWatchArg, rootDir, fmt.Sprint(i), fmt.Sprint(q.PID), fmt.Sprint(q.Created)}, nil
	}
	t.Cleanup(func() { host.SetOrphanHelper(oldHelper); bootWatchArgv = oldWatch })
	ctx := context.Background()
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		indexes, err := m.StopTargets(stopCtx)
		if err != nil {
			t.Errorf("cleanup targets: %v", err)
		}
		for _, i := range indexes {
			if _, err := m.Stop(stopCtx, i, StopOptions{CancelCreate: true}); err != nil {
				t.Errorf("cleanup stop %d: %v", i, err)
			}
		}
		m.Wait(15 * time.Second)
		deadline := time.Now().Add(20 * time.Second)
		for {
			busy := false
			for _, i := range []int{0, 1, 2, 3, 4, 6, 7, 8, 9} {
				busy = busy || m.lockHeld(i, "watch") || m.lockHeld(i, "logcat")
			}
			if !busy {
				break
			}
			if time.Now().After(deadline) {
				t.Error("background helpers still hold instance locks during cleanup")
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		for _, port := range []int{34198, 34199} {
			cmd := exec.Command(r.AdbExe(), "-P", fmt.Sprint(port), "kill-server")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("private server cleanup %d: %v %s", port, err, out)
			}
		}
		procs, err := m.scanQemu([]int{0, 1, 2, 3, 4, 6, 7, 8, 9})
		if err != nil || len(procs) != 0 {
			t.Errorf("emulators remain after cleanup: %v %v", procs, err)
		}
		b, _ := json.MarshalIndent(logMessages(), "", "  ")
		if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "guest-manager-log.json"), b, 0o644); err != nil {
			t.Error(err)
		}
	})
	legacy := os.Getenv("MODAVD_REGIONAL_LEGACY_CLI")
	cmd := exec.Command(legacy, "--root", dir, "--json", "create", "--index", "0", "--memory", "3G", "--cpu", "2", "--data-gb", "16", "--no-bridge")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("legacy creation: %v %s", err, out)
	}
	legacyMeta := r.InstanceMeta(0).Clone()
	if legacyMeta.Has(regional.Key) {
		t.Fatal("legacy binary already writes regional settings")
	}
	start := func(i int) {
		t.Helper()
		if _, err := m.Start(ctx, i, StartOptions{Headless: true, NoBridge: true}); err != nil {
			t.Fatal(err)
		}
	}
	stop := func(i int) {
		t.Helper()
		if _, err := m.Stop(ctx, i, StopOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	observe := func(i int, language, zone string) {
		t.Helper()
		v, err := m.regionalCommand(ctx, i, nil)
		if err != nil {
			t.Fatal(err)
		}
		if v["language"] != language || v["time_zone"] != zone {
			t.Fatalf("guest %d: %v, want %s / %s", i, v, language, zone)
		}
		if m.creationAttempt().Recorded(i) != creationCreating {
			live, err := m.Regional(ctx, i)
			if err != nil {
				t.Fatal(err)
			}
			if live.Guest == nil || live.Guest.Language != language || live.Guest.TimeZone != zone || live.GuestError != "" {
				t.Fatalf("property read differs from Android framework: %+v", live)
			}
		}
		res := m.shell(ctx, i, "getprop ro.build.version.release; getprop persist.sys.locale; getprop persist.sys.timezone; am get-config", 0)
		if res.Code != 0 || !strings.Contains(res.Out, "14") {
			t.Fatalf("Android evidence: %+v", res)
		}
		t.Logf("guest %d %s / %s; Android evidence: %s", i, language, zone, strings.Join(outputLines(res.Out), " | "))
	}
	update := func(i int, req UpdateRequest) {
		t.Helper()
		if _, err := m.Update(ctx, i, req); err != nil {
			t.Fatal(err)
		}
	}
	t.Log("legacy configuration, including language selected in Android")
	start(0)
	v, err := m.regionalCommand(ctx, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	legacyLanguage, legacyZone := v["language"], v["time_zone"]
	stop(0)
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	m.hostTimeZone = func() (string, error) { return "Asia/Tokyo", nil }
	start(0)
	observe(0, legacyLanguage, legacyZone)
	stop(0)
	if r.InstanceMeta(0).Has(regional.Key) {
		t.Fatal("ordinary legacy boot wrote regional choices")
	}
	update(0, UpdateRequest{TimeZone: textPtr("host")})
	start(0)
	observe(0, legacyLanguage, "Asia/Tokyo")
	stop(0)
	update(0, UpdateRequest{TimeZone: textPtr("UTC")})
	start(0)
	observe(0, legacyLanguage, "Etc/UTC")
	stop(0)

	t.Log("new instance with actual Windows UI language and time zone")
	m.hostLanguage, m.hostTimeZone = regional.HostLanguage, regional.HostTimeZone
	actualLanguage, err := regional.HostLanguage()
	if err != nil {
		t.Fatal(err)
	}
	actualZone, err := regional.HostTimeZone()
	if err != nil {
		t.Fatal(err)
	}
	i := 1
	before := len(logMessages())
	if _, err := m.Create(ctx, CreateRequest{Index: &i, MemoryMB: regionalInt(3072), CPU: regionalInt(2), DataPartitionGB: regionalInt(16), NoBridge: true}); err != nil {
		t.Fatal(err)
	}
	launches := 0
	for _, message := range logMessages()[before:] {
		if strings.Contains(message, "启动 ModAVD 实例 1（") {
			launches++
		}
	}
	if launches != 1 {
		t.Fatalf("creation added cold launches: %d", launches)
	}
	start(1)
	observe(1, actualLanguage, actualZone)
	// Model an Android settings change through the same framework API, outside the manager's saved request.
	guestChange, _ := regional.NewLocaleRequest("ja-JP")
	identityBefore := m.shell(ctx, 1, "cat /proc/sys/kernel/random/boot_id; pidof system_server", 0).Out
	if _, err := m.regionalCommand(ctx, 1, guestChange); err != nil {
		t.Fatal(err)
	}
	identityAfter := m.shell(ctx, 1, "cat /proc/sys/kernel/random/boot_id; pidof system_server", 0).Out
	if identityBefore != identityAfter {
		t.Fatal("language change restarted Android or system_server")
	}
	observe(1, "ja-JP", actualZone)
	start(1)
	observe(1, "ja-JP", actualZone)
	stop(1)
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	m.hostTimeZone = func() (string, error) { return "America/New_York", nil }
	// The time zone was set once, at creation: a later host change does not reach Android (ModAVD/ModAVD#372). This
	// needs an emulator that knows KeepGuestTimeZoneEnv; an older one sets -timezone (the host's zone) at every boot.
	start(1)
	observe(1, "ja-JP", actualZone)
	// An edit while running must not be consumed by an ordinary adoption of this process.
	update(1, UpdateRequest{Language: textPtr("host"), TimeZone: textPtr("Asia/Shanghai")})
	start(1)
	observe(1, "ja-JP", actualZone)
	stop(1)
	start(1)
	observe(1, "en-US", "Asia/Shanghai")
	requestBefore, _ := r.InstanceMeta(1).Get(regional.Key).Obj().Get("languageApplied").Str()
	if requestBefore != "en-US" {
		t.Fatal("explicit request not acknowledged")
	}
	// A later first-boot retry must not repeat language initialization.
	if err := r.EditInstanceMeta(1, func(meta *jsonord.Obj) error { meta.Set("initialized", jsonord.NewBool(false)); return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := m.regionalCommand(ctx, 1, guestChange); err != nil {
		t.Fatal(err)
	}
	stop(1)
	start(1)
	observe(1, "ja-JP", "Asia/Shanghai")
	stop(1)

	t.Log("injected English host, then a recoverable failure after the language was applied")
	i = 2
	check := createCheck
	t.Cleanup(func() { createCheck = check })
	var originalRequest *regional.LocaleRequest
	createCheck = func(m *Manager, ctx context.Context, i int, bridge bool, sr *StartResult) error {
		if err := check(m, ctx, i, bridge, sr); err != nil {
			return err
		}
		observe(i, "en-US", "America/New_York")
		return errs.New(errs.Canceled, "injected cancellation after language initialization")
	}
	m.hostTimeZone = func() (string, error) { return "America/New_York", nil }
	// Capture the concrete request before the first boot clears the host record.
	progress := func(p Progress) {
		if p.Step == "launch" {
			s, _ := m.readRegional(2)
			if s != nil && s.LocaleRequest != nil {
				copy := *s.LocaleRequest
				originalRequest = &copy
			}
		}
	}
	if _, err := m.Create(ctx, CreateRequest{Index: &i, MemoryMB: regionalInt(3072), CPU: regionalInt(2), DataPartitionGB: regionalInt(16), NoBridge: true, Progress: progress}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("injected failure: %v", err)
	}
	createCheck = check
	m.hostLanguage = func() (string, error) { return "zh-CN", nil }
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true}); err != nil {
		t.Fatal(err)
	}
	start(2)
	observe(2, "en-US", "America/New_York")
	// Restore a stale host request to model losing only the acknowledgement write after guest success.
	if originalRequest == nil {
		t.Fatal("initial request not captured")
	}
	change, _ := regional.NewLocaleRequest("zh-CN")
	if _, err := m.regionalCommand(ctx, 2, change); err != nil {
		t.Fatal(err)
	}
	// Android Settings changes Configuration without changing our receipt. Restore that receipt after using
	// the helper to model a user language edit, then restore the host's unacknowledged original request.
	res := m.su(ctx, 2, "printf "+originalRequest.ID+" > /data/local/tmp/modavd-language-applied; sync", 0)
	if res.Code != 0 {
		t.Fatal(res.Out)
	}
	if err := r.EditInstanceMeta(2, func(meta *jsonord.Obj) error {
		s, err := regional.Read(meta)
		if err != nil {
			return err
		}
		s.LocaleRequest = originalRequest
		s.Set(meta)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stop(2)
	start(2)
	observe(2, "zh-CN", "America/New_York")
	stop(2)
	t.Logf("actual host acceptance: %s / %s. English and host time-zone changes above use injected inputs.", actualLanguage, actualZone)
}

func regionalInt(value int) *int { return &value }

// ==================== regional_windows_test.go ====================
func textPtr(s string) *string { return &s }

func TestRegionalNewAndLegacy(t *testing.T) {
	m, _ := opsTestManager(t)
	m.hostLanguage = func() (string, error) { return "zh-CN", nil }
	m.hostTimeZone = func() (string, error) { return "Asia/Shanghai", nil }
	ctx := context.Background()
	in, err := m.Create(ctx, CreateRequest{filesOnly: true, NoBridge: true})
	if err != nil {
		t.Fatal(err)
	}
	i := in.Index
	s, err := m.readRegional(i)
	if err != nil || s.Language != regional.Host || s.TimeZone != regional.Host || s.LocaleRequest.Locale != "zh-CN" {
		t.Fatalf("new settings: %+v, %v", s, err)
	}
	id := s.LocaleRequest.ID
	if s.TimeZoneRequest == "" {
		t.Fatalf("a new instance has no time zone to set once: %+v", s)
	}
	// the first boot sets the time zone: no keep variable
	if got, env, err := m.regionalLaunch(i); err != nil || !reflect.DeepEqual(got, []string{"-timezone", "Asia/Shanghai"}) || env != nil {
		t.Fatalf("launch: %v %v %v", got, env, err)
	}
	if got, _ := os.ReadFile(m.localeBootPath(i)); string(got) != id {
		t.Fatalf("boot request %q", got)
	}
	if got, _ := os.ReadFile(m.zoneBootPath(i)); string(got) != s.TimeZoneRequest {
		t.Fatalf("time zone receipt %q", got)
	}
	m.hostTimeZone = func() (string, error) { return "America/New_York", nil }
	// still pending (the first boot did not finish): the next launch sets it again, from the host as it is then
	if got, env, err := m.regionalLaunch(i); err != nil || got[1] != "America/New_York" || env != nil {
		t.Fatalf("changed host: %v %v %v", got, env, err)
	}
	// an adopted boot does not settle it, the boot that carried it does
	if err := m.applyZoneOnce(i, setupAdopted); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.readRegional(i); s.TimeZoneRequest == "" {
		t.Fatal("an adopted boot cleared the time zone request")
	}
	if err := m.applyZoneOnce(i, setupLaunched); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.readRegional(i); s.TimeZoneRequest != "" || s.TimeZone != regional.Host {
		t.Fatalf("not cleared after its boot: %+v", s)
	}
	if info, _ := m.Info(ctx, i); info.Regional.PendingTimeZone {
		t.Fatal("info still shows a pending time zone")
	}
	// every later boot keeps Android's zone; -timezone still goes along for an emulator without the patch
	if got, env, err := m.regionalLaunch(i); err != nil || got[1] != "America/New_York" || !reflect.DeepEqual(env, []string{KeepGuestTimeZoneEnv + "=1"}) {
		t.Fatalf("after the first boot: %v %v %v", got, env, err)
	}
	if _, err := os.Stat(m.zoneBootPath(i)); !os.IsNotExist(err) {
		t.Fatalf("receipt left for a boot without a request: %v", err)
	}
	// set --timezone: once more, at the next cold launch
	if _, err := m.Update(ctx, i, UpdateRequest{TimeZone: textPtr("Etc/UTC")}); err != nil {
		t.Fatal(err)
	}
	if info, _ := m.Info(ctx, i); !info.Regional.PendingTimeZone {
		t.Fatal("info does not show the pending time zone")
	}
	if got, env, err := m.regionalLaunch(i); err != nil || got[1] != "Etc/UTC" || env != nil {
		t.Fatalf("fixed: %v %v %v", got, env, err)
	}
	// a choice saved while that boot runs is for the next cold launch, not settled by it
	if _, err := m.Update(ctx, i, UpdateRequest{TimeZone: textPtr("Asia/Tokyo")}); err != nil {
		t.Fatal(err)
	}
	if err := m.applyZoneOnce(i, setupLaunched); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.readRegional(i); s.TimeZoneRequest == "" || s.TimeZone != "Asia/Tokyo" {
		t.Fatalf("a later choice was settled by an earlier boot: %+v", s)
	}
	if got, env, err := m.regionalLaunch(i); err != nil || got[1] != "Asia/Tokyo" || env != nil {
		t.Fatalf("later choice: %v %v %v", got, env, err)
	}
	if err := m.applyZoneOnce(i, setupOwed); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.readRegional(i); s.TimeZoneRequest != "" {
		t.Fatalf("owed setup did not settle its boot's request: %+v", s)
	}
	// an instance from before: no request in its section, so set already; its zone stays Android's
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(regional.Key, mustJSON(t, `{"language":"host","timeZone":"host"}`))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, env, err := m.regionalLaunch(i); err != nil || got[1] != "America/New_York" || !reflect.DeepEqual(env, []string{KeepGuestTimeZoneEnv + "=1"}) {
		t.Fatalf("upgraded instance: %v %v %v", got, env, err)
	}
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Delete(regional.Key)
		meta.Set("initialized", jsonord.NewBool(false))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, env, err := m.regionalLaunch(i); err != nil || len(got) != 0 || !reflect.DeepEqual(env, []string{KeepGuestTimeZoneEnv + "=1"}) {
		t.Fatalf("legacy uninitialized: %v %v %v", got, env, err)
	}
	if got, err := m.readRegional(i); err != nil || got != nil {
		t.Fatalf("legacy was migrated: %+v %v", got, err)
	}
	if _, err := m.Update(ctx, i, UpdateRequest{TimeZone: textPtr("host")}); err != nil {
		t.Fatal(err)
	}
	s, _ = m.readRegional(i)
	if s.Language != regional.Preserve || s.LocaleRequest != nil || s.TimeZone != regional.Host || s.TimeZoneRequest == "" {
		t.Fatalf("explicit legacy choice: %+v", s)
	}
}

func mustJSON(t *testing.T, raw string) *jsonord.Value {
	t.Helper()
	v, err := jsonord.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestRegionalLaunchPlanEnv: the emulator process gets KeepGuestTimeZoneEnv=1 on every launch but the one that sets
// the time zone, and never inherits it from modavd's own environment (ModAVD/ModAVD#372).
func TestRegionalLaunchPlanEnv(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, logx.Nop())
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	m.hostTimeZone = func() (string, error) { return "Asia/Shanghai", nil }
	t.Setenv(KeepGuestTimeZoneEnv, "1") // inherited: must not reach the boot that sets the zone
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	plan := func() *launchPlan {
		t.Helper()
		inst, err := m.instance(6)
		if err != nil {
			t.Fatal(err)
		}
		p, err := m.launchPlanFor(context.Background(), inst, instsettings.Defaults(), 3072, false)
		if errs.CodeOf(err) == errs.Busy {
			t.Skipf("ports of instance 6 in use on this machine: %v", err)
		}
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	keep := func(p *launchPlan) (string, bool) {
		return lastEnv(mustEmulatorEnv(t, m, engine.Classic, 6, r.ShaderCacheDir(), p.env...), KeepGuestTimeZoneEnv)
	}
	first := plan()
	if !strings.Contains(" "+strings.Join(first.args, " ")+" ", " -timezone Asia/Shanghai ") {
		t.Fatalf("first boot arguments: %v", first.args)
	}
	if v, ok := keep(first); ok {
		t.Fatalf("the first boot keeps the guest's time zone: %q", v)
	}
	if err := m.applyZoneOnce(6, setupLaunched); err != nil {
		t.Fatal(err)
	}
	second := plan()
	if !strings.Contains(" "+strings.Join(second.args, " ")+" ", " -timezone Asia/Shanghai ") {
		t.Fatalf("later boot arguments: %v", second.args)
	}
	if v, ok := keep(second); !ok || v != "1" {
		t.Fatalf("a later boot does not keep the guest's time zone: %q %v", v, ok)
	}
}

func TestRegionalAPIFailuresAndInvalidRequests(t *testing.T) {
	m, logs := opsTestManager(t)
	m.hostLanguage = func() (string, error) { return "", errors.New("language API failed") }
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("language failure: %v", err)
	}
	if list, _ := avd.List(m.Root); len(list) != 0 {
		t.Fatal("language API failure left files")
	}
	m.hostLanguage = func() (string, error) { return "preserve", nil }
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("invalid host value: %v", err)
	}
	in, err := m.Create(context.Background(), CreateRequest{filesOnly: true, NoBridge: true, Language: textPtr("preserve")})
	if err != nil {
		t.Fatal(err)
	}
	m.hostTimeZone = func() (string, error) { return "", errors.New("unknown Windows time zone") }
	if args, _, err := m.regionalLaunch(in.Index); err != nil || len(args) != 0 {
		t.Fatalf("timezone failure: %v %v", args, err)
	}
	if len(logs.Messages()) == 0 {
		t.Fatal("fallback was not reported")
	}
	before, _ := os.ReadFile(m.Root.MetadataPath())
	if _, err := m.Update(context.Background(), in.Index, UpdateRequest{Title: textPtr("changed"), TimeZone: textPtr("Unknown/Unknown")}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("bad timezone: %v", err)
	}
	after, _ := os.ReadFile(m.Root.MetadataPath())
	if string(before) != string(after) {
		t.Fatal("invalid regional request partially changed metadata")
	}
	current, _ := m.instance(in.Index)
	if current.Title == "changed" {
		t.Fatal("invalid request changed config.ini")
	}
}

func TestRegionalRequestSurvivesCreateRetryAndEdits(t *testing.T) {
	m, _ := opsTestManager(t)
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	h := &createHooks{check: errs.New(errs.NotReady, "later setup failed")}
	h.install(t)
	i := 1
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, NoBridge: true}); err == nil {
		t.Fatal("expected create failure")
	}
	s, _ := m.readRegional(i)
	id := s.LocaleRequest.ID
	m.hostLanguage = func() (string, error) { return "zh-CN", nil }
	h.check = nil
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, Resume: true}); err != nil {
		t.Fatal(err)
	}
	s, _ = m.readRegional(i)
	if s.LocaleRequest.ID != id || s.LocaleRequest.Locale != "en-US" {
		t.Fatalf("resume resampled language: %+v", s)
	}
	if _, err := m.Update(context.Background(), i, UpdateRequest{Language: textPtr("host")}); err != nil {
		t.Fatal(err)
	}
	s, _ = m.readRegional(i)
	if s.LocaleRequest.ID == id || s.LocaleRequest.Locale != "zh-CN" {
		t.Fatalf("explicit host edit: %+v", s)
	}
	if _, err := m.Update(context.Background(), i, UpdateRequest{Language: textPtr("preserve")}); err != nil {
		t.Fatal(err)
	}
	s, _ = m.readRegional(i)
	if s.LocaleRequest != nil {
		t.Fatal("preserve did not cancel pending request")
	}
}

func TestRegionalCancelledAndDeferredApplication(t *testing.T) {
	m, _ := opsTestManager(t)
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	in, err := m.Create(context.Background(), CreateRequest{filesOnly: true, NoBridge: true})
	if err != nil {
		t.Fatal(err)
	}
	i := in.Index
	initial, _ := m.readRegional(i)
	// A missing boot receipt cannot turn an ordinary adoption into a language edit.
	if err := m.applyRegional(context.Background(), i, setupAdopted); err != nil {
		t.Fatal(err)
	}
	if err := m.applyRegional(context.Background(), i, setupOwed); err == nil {
		t.Fatal("missing receipt was accepted")
	}
	if _, _, err := m.regionalLaunch(i); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.applyRegional(ctx, i, setupLaunched); err == nil {
		t.Fatal("canceled guest operation was acknowledged")
	}
	still, _ := m.readRegional(i)
	if still.LocaleRequest == nil || still.LocaleRequest.ID != initial.LocaleRequest.ID {
		t.Fatal("cancellation lost pending language")
	}
	// Save another language after the boot's receipt was frozen. Even owed setup leaves it for the next launch.
	if _, err := m.Update(context.Background(), i, UpdateRequest{Language: textPtr("ja-JP")}); err != nil {
		t.Fatal(err)
	}
	if err := m.applyRegional(context.Background(), i, setupOwed); err != nil {
		t.Fatal(err)
	}
	still, _ = m.readRegional(i)
	if still.LocaleRequest == nil || still.LocaleRequest.Locale != "ja-JP" {
		t.Fatal("deferred language was consumed")
	}
}

func TestRegionalFailedLanguageDoesNotBlockCreation(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, logx.Nop())
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	oldScan := qemuScan
	qemuScan = func([]int) map[int]win.Process { return nil }
	t.Cleanup(func() { qemuScan = oldScan })
	t.Setenv(fakeAdbRegionalExitEnv, "1")
	t.Setenv(fakeAdbRegionalAppliedEnv, "app_process unavailable")
	var request *regional.LocaleRequest
	h := &createHooks{start: func(m *Manager, ctx context.Context, i int, _ StartOptions) (*StartResult, error) {
		s, err := m.readRegional(i)
		if err != nil {
			t.Fatal(err)
		}
		request = s.LocaleRequest
		if _, _, err := m.regionalLaunch(i); err != nil {
			t.Fatal(err)
		}
		if err := m.applyRegional(ctx, i, setupLaunched); err == nil {
			t.Fatal("expected guest language failure")
		} else if strings.Contains(err.Error(), "app_process") || !strings.Contains(errs.OutputOf(err), "app_process unavailable") {
			t.Fatalf("language failure: %v, output %q", err, errs.OutputOf(err))
		}
		if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
			meta.Set("initialized", jsonord.NewBool(true))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return &StartResult{HostIME: true, LanguagePending: true}, nil
	}}
	h.install(t)
	// Keep the real check; restore the package hook explicitly rather than relying on the order of install's cleanup.
	oldCheck := createCheck
	t.Cleanup(func() { createCheck = oldCheck })
	createCheck = (*Manager).checkCreated
	in, err := m.Create(context.Background(), CreateRequest{NoBridge: true})
	if err != nil {
		t.Fatalf("language failure blocked creation: %v", err)
	}
	if in.Status != StatusOffline || in.Creation != "" || h.stopped != 1 || in.Regional.PendingLanguage != "en-US" {
		t.Fatalf("creation did not finish normally: %+v, stops %d", in, h.stopped)
	}
	s, err := m.readRegional(in.Index)
	if err != nil || !reflect.DeepEqual(s.LocaleRequest, request) {
		t.Fatalf("lost pending request: %+v, %v", s, err)
	}
	// The next cold boot retries the same request even if the host language changed.
	m.hostLanguage = func() (string, error) { return "zh-CN", nil }
	if _, _, err := m.regionalLaunch(in.Index); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeAdbRegionalExitEnv, "0")
	t.Setenv(fakeAdbRegionalAppliedEnv, "applied="+request.ID+"\nlanguage=en-US\ntime_zone=Etc/UTC\n")
	if err := m.applyRegional(context.Background(), in.Index, setupLaunched); err != nil {
		t.Fatal(err)
	}
	s, err = m.readRegional(in.Index)
	if err != nil || s.LocaleRequest != nil || s.LanguageApplied != "en-US" {
		t.Fatalf("retry not acknowledged: %+v, %v", s, err)
	}
}

func TestRegionalReadUsesUnprivilegedProperties(t *testing.T) {
	r, log := portPlanRoot(t)
	m := New(r, logx.Nop())
	in, err := m.Create(context.Background(), CreateRequest{filesOnly: true, NoBridge: true, Language: textPtr("en-US")})
	if err != nil {
		t.Fatal(err)
	}
	q := fakeQemu(t, filepath.Join(r.RuntimeSDK(), "emulator", "qemu", "windows-x86_64"), in.Index,
		r.Ports().Console(in.Index), false, avd.Dir(r, in.Index))
	oldScan := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{in.Index: q} }
	t.Cleanup(func() { qemuScan = oldScan })
	before, _ := os.ReadFile(r.MetadataPath())
	for _, tc := range []struct {
		name, output, exit string
		want               *RegionalGuest // nil: the read fails
	}{
		{"current guest differs from saved language", "language=ja-JP\r\ntime_zone=Asia/Tokyo\r\n", "0", &RegionalGuest{Language: "ja-JP", TimeZone: "Asia/Tokyo"}},
		{"locale list shows its first language", "language=zh-CN,en-US\ntime_zone=Asia/Shanghai\n", "0", &RegionalGuest{Language: "zh-CN", TimeZone: "Asia/Shanghai"}},
		{"unset time zone keeps the language", "language=ja-JP\ntime_zone=\n", "0", &RegionalGuest{Language: "ja-JP", TimeZone: ""}},
		{"missing language", "language=\ntime_zone=Asia/Tokyo\n", "0", nil},
		{"empty first locale", "language=,en-US\ntime_zone=Asia/Tokyo\n", "0", nil},
		{"incomplete output", "language=ja-JP\n", "0", nil},
		{"adb failure", "device unavailable", "1", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(fakeAdbRegionalPropertiesEnv, tc.output)
			t.Setenv(fakeAdbRegionalExitEnv, tc.exit)
			result, err := m.Regional(context.Background(), in.Index)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == nil {
				if result.Guest != nil || result.GuestError == "" {
					t.Fatalf("failed read was accepted: %+v", result)
				}
			} else if result.Guest == nil || *result.Guest != *tc.want || result.GuestError != "" {
				t.Fatalf("wrong guest values: %+v", result)
			}
		})
	}
	after, _ := os.ReadFile(r.MetadataPath())
	if string(before) != string(after) {
		t.Fatal("reading regional settings changed metadata")
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"push", "su 0", "app_process", "modavd-regional.dex"} {
		if strings.Contains(string(b), forbidden) {
			t.Fatalf("regional read ran %q: %s", forbidden, b)
		}
	}
	if strings.Count(string(b), "getprop persist.sys.locale") != 7 || !strings.Contains(string(b), "persist.sys.timezone") {
		t.Fatalf("missing property queries: %s", b)
	}
	// The API 37 image has persist.sys.locale empty too: the same command must fall back to ro.product.locale.
	if !strings.Contains(string(b), "getprop ro.product.locale") {
		t.Fatalf("language query lost its ro.product.locale fallback: %s", b)
	}
	// Offline and busy instances do not query their regional properties.
	if err := os.WriteFile(log, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	lock, ok, err := win.TryLock(m.lockPath(in.Index, "start"))
	if err != nil || !ok {
		t.Fatalf("start lock: %v %v", ok, err)
	}
	result, err := m.Regional(context.Background(), in.Index)
	lock.Unlock()
	if err != nil || result.Guest != nil {
		t.Fatalf("busy guest was queried: %+v %v", result, err)
	}
	qemuScan = func([]int) map[int]win.Process { return nil }
	result, err = m.Regional(context.Background(), in.Index)
	if err != nil || result.Guest != nil {
		t.Fatalf("offline guest was queried: %+v %v", result, err)
	}
	b, _ = os.ReadFile(log)
	if strings.Contains(string(b), "persist.sys.locale") {
		t.Fatalf("offline or busy guest received a regional query: %s", b)
	}
}
