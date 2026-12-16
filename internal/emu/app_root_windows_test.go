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

	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/kernelsu"
	"modavd/internal/logx"
)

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

			profile := &kernelsu.WindowsX64API37Profile
			orig := profile.Files
			t.Cleanup(func() { profile.Files = orig })
			profile.Files = slices.Clone(orig)
			digest := guestpatch.SHA256Hex([]byte("test"))
			for j, f := range profile.Files {
				if f.IsManager {
					profile.Files[j].Size = 4
					profile.Files[j].SHA256 = digest
				}
			}
			apk := filepath.Join(profile.NextDir(r.EngineEmulatorDir()), "manager.apk")
			writeTestFile(t, apk, "test")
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
				if again, err := m.syncAppRoot(ctx, in, p, false); err != nil || again {
					t.Fatal(again, err)
				}
			}
			appRootRestart = func(_ *Manager, _ context.Context, index int, opt StartOptions, expected *host.Process) (*StartResult, error) {
				if offline || index != i || expected == nil || expected.PID != p.PID || m.lockHeld(i, "start") {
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
			if restart, err := m.syncAppRoot(ctx, in, p, true); err != nil || restart {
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
	restart, err := m.ensureNextKernelSU(t.Context(), in, setupLaunched, &progressor{})
	if err != nil || restart || len(warnings) != 1 || !slices.Equal(commands, []string{"su 0 /data/adb/ksud module undo-uninstall modavd", "su 0 /data/adb/ksud module enable modavd"}) {
		t.Fatal(restart, err, commands, warnings)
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
	if reboot, err := m.syncAppRoot(ctx, in, p, s.NextAppRoot); err == nil || reboot {
		t.Fatal(reboot, err)
	}
	if a := m.appRootStatus(ctx, in, nil, false); !a.CleanupPending {
		t.Fatal(a)
	}
	if reboot, err := m.syncAppRoot(ctx, in, p, false); err != nil || !reboot || calls != 2 {
		t.Fatal(reboot, err, calls)
	}
	if a := m.appRootStatus(ctx, in, nil, false); !a.CleanupPending {
		t.Fatal("reported success before restart")
	}
	p.Created++
	if reboot, err := m.syncAppRoot(ctx, in, p, false); err != nil || reboot || calls != 2 {
		t.Fatal(reboot, err, calls)
	}
	if a := m.appRootStatus(ctx, in, nil, false); a.CleanupPending {
		t.Fatal(a)
	}
}
