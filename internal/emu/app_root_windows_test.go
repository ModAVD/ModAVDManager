package emu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/kernelsu"
	"modavd/internal/logx"
)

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
			if _, err := m.AppRoot(ctx, i, "on"); errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "next_kernelsu") {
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
	got, err := m.ensureNextKernelSU(t.Context(), in, setupLaunched, &progressor{}, guestPatchOptions(instsettings.Defaults()), true)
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
	if err := m.writeInitMeta(i, true, "pixel", "", false, "", nil); err != nil {
		t.Fatal(err)
	}
	m.recordNextDebloatVersion(i)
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
			if err := m.writeInitMeta(i, true, "pixel", "", false, "", nil); err != nil {
				t.Fatal(err)
			}
			m.recordNextDebloatVersion(i)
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

func TestAppRootKeepsNewerManager(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	fakeAppRootAPK(t, m)
	profile := kernelsu.WindowsX64API37Profile
	const code = kernelsu.NextManagerVersionCode
	for _, f := range profile.Files {
		if f.IsManager && !strings.HasSuffix(f.DownloadURL, fmt.Sprintf("_%d-release.apk", code)) {
			t.Fatalf("check bundled versionCode for %s", f.DownloadURL)
		}
	}
	version := func(n int) string { return fmt.Sprintf("package:%s versionCode:%d", managerPackage, n) }
	for _, tc := range []struct {
		name  string
		reply adb.Result
		keep  bool
	}{
		{"newer", adb.Result{Out: version(code + 1)}, true},
		{"equal but different APK", adb.Result{Out: version(code)}, false},
		{"older", adb.Result{Out: version(code - 1)}, false},
		{"other package", adb.Result{Out: "package:" + managerPackage + ".other versionCode:99999"}, false},
		{"bad reply", adb.Result{Out: version(code+1) + "?"}, false},
		{"failed probe", adb.Result{Code: 1, Out: version(code + 1)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pushes := 0
			g := guestIO{
				shell: func(cmd string, _ time.Duration) adb.Result {
					switch cmd {
					case managerList:
						return adb.Result{Out: "package:" + managerPackage}
					case managerHash:
						return adb.Result{Out: strings.Repeat("1", 64) + " base.apk"}
					case managerVersion:
						return tc.reply
					}
					if !strings.HasPrefix(cmd, "rm -f ") {
						t.Fatalf("unexpected command: %s", cmd)
					}
					return adb.Result{}
				},
				adb: func(_ time.Duration, args ...string) adb.Result {
					if args[0] != "push" {
						t.Fatalf("unexpected adb: %v", args)
					}
					pushes++
					return adb.Result{Code: 1, Out: "mock push refused"}
				},
			}
			if err := m.installAppRoot(1, g); (err == nil) != tc.keep || (pushes == 0) != tc.keep {
				t.Fatalf("pushes=%d, err=%v", pushes, err)
			}
		})
	}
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
			var warnings []string
			m := New(r, logx.New(func(level logx.Level, msg string) {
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
			if attempts != 1 || len(warnings) != 1 || !strings.Contains(warnings[0], tc.fail) {
				t.Fatal(attempts, warnings)
			}
			state, readErr := readAppRoot(in)
			if readErr != nil || result.nextRestart {
				t.Fatal(result, readErr)
			}
			if tc.pending {
				if err == nil || !strings.Contains(err.Error(), tc.fail) || state != appRootPending || m.initialized(in.Index) {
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
