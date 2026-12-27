//go:build windows

package emu

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/testutil"
)

func TestMTPackageOwnedInstall(t *testing.T) {
	for _, name := range []string{"success", "install-refused", "package-absent", "query-error", "changed-file", "canceled", "not-booted"} {
		t.Run(name, func(t *testing.T) {
			r, _ := portPlanRoot(t) // an owned fake adb server on its own ephemeral port
			m := New(r, logx.Nop())
			const i = 6
			path := testutil.ManifestAPK(t, "本地工具.APK", "bin.mt.plus")
			svc := m.apkInstallService()
			// Only the guest effects are substituted; use the actual install service,
			// private adb server detection, root serial plan, guest lock and APK parser.
			svc.CheckInstance = func(j int) error {
				if j != i {
					t.Fatalf("wrong instance %d", j)
				}
				return nil
			}
			svc.GuestLockPath = func(j int) string {
				if j != i {
					t.Fatalf("wrong lock %d", j)
				}
				return filepath.Join(r.Dir, "guest.lock")
			}
			svc.QemuRunning = func(j int) (bool, error) {
				if j != i {
					t.Fatalf("wrong qemu probe %d", j)
				}
				return true, nil
			}
			svc.BootCompleted = func(ctx context.Context, j int, _ time.Duration, _ bool) bool {
				if j != i {
					t.Fatalf("wrong boot probe %d", j)
				}
				if name == "changed-file" {
					testutil.WriteManifestAPK(t, path, "example.not.mt")
				}
				return name != "not-booted"
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := [][]string{}
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				wantPrefix := []string{"-P", strconv.Itoa(r.AdbServerPort()), "-s", r.Ports().Serial(i)}
				if len(args) < len(wantPrefix) || !slices.Equal(args[:len(wantPrefix)], wantPrefix) {
					t.Fatalf("not owned adb target: %q, expected %q", args, wantPrefix)
				}
				rest := slices.Clone(args[len(wantPrefix):])
				calls = append(calls, rest)
				if slices.Equal(rest, []string{"install", "-r", path}) {
					held, err := host.ExclusiveLockHeld(svc.GuestLockPath(i))
					if err != nil || !held {
						t.Fatalf("install did not hold guest lock: %v %v", held, err)
					}
					switch name {
					case "install-refused":
						fmt.Fprintln(out, "Failure [INSTALL_FAILED_INVALID_APK]")
						return 1
					case "canceled":
						cancel()
						fmt.Fprintln(out, "Success")
						return 0
					default:
						fmt.Fprintln(out, "Success")
						return 0
					}
				}
				if !slices.Equal(rest, []string{"shell", "pm path bin.mt.plus"}) {
					t.Fatalf("unexpected adb command %q", rest)
				}
				switch name {
				case "package-absent":
					return 0
				case "query-error":
					fmt.Fprintln(out, "Error")
					return 1
				default:
					fmt.Fprintln(out, "package:/data/app/bin.mt.plus/base.apk")
					return 0
				}
			}
			err := svc.InstallMT(ctx, i, path)
			wantCode := ""
			n := 2
			switch name {
			case "install-refused":
				wantCode = errs.Internal
				n = 1
			case "package-absent", "query-error":
				wantCode = errs.NotReady
			case "changed-file":
				wantCode = errs.InvalidArgument
				n = 0
			case "canceled":
				wantCode = errs.Canceled
				n = 1
			case "not-booted":
				wantCode = errs.Unsupported
				n = 0
			}
			if wantCode == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if errs.CodeOf(err) != wantCode {
				t.Fatalf("failure %v, expected %s", err, wantCode)
			}
			if len(calls) != n {
				t.Fatalf("adb calls=%q want %d", calls, n)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("lost selected original file", err)
			}
		})
	}
}

func TestMTPackageValidation(t *testing.T) {
	mt := testutil.ManifestAPK(t, "任意名称.apk", "bin.mt.plus")
	wrong := testutil.ManifestAPK(t, "MT管理器.apk", "example.not.mt")
	if got, err := ValidateMTManagerAPK(mt); err != nil || got != mt {
		t.Fatalf("got %q %v", got, err)
	}
	if _, err := ValidateMTManagerAPK(wrong); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("wrong identity: %v", err)
	}
}

// TestMTActualCreateAndResume uses the real Manager/Create metadata and lock,
// and the normal private adb client, with only boot/QEMU and guest responses
// substituted. No actual emulator or installed APK is involved.
func TestMTActualCreateAndResume(t *testing.T) {
	for _, selected := range []bool{true, false} {
		t.Run(fmt.Sprint("selected=", selected), func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, logx.Nop())
			spec, _ := engine.For(engine.Next)
			nextImage(t, m, spec)
			path := testutil.ManifestAPK(t, "本地.apk", "bin.mt.plus")
			wrong := testutil.ManifestAPK(t, "MT.apk", "com.fake")
			i := 6
			var h createHooks
			h.start = func(m *Manager, ctx context.Context, index int, opt StartOptions) (*StartResult, error) {
				if index != i || !m.lockHeld(i, "create") || avd.CreationNeedsMT(r, i) != selected {
					t.Fatalf("ownership: index=%d selected=%v", index, avd.CreationNeedsMT(r, i))
				}
				h.running = true
				return &StartResult{}, nil
			}
			h.onStop = func(m *Manager, index int) {
				if index != i || !m.lockHeld(i, "create") {
					t.Fatal("shutdown outside create lock")
				}
			}
			h.install(t)
			saved := qemuScan
			qemuScan = func([]int) map[int]host.Process {
				if h.running {
					return map[int]host.Process{i: {}}
				}
				return nil
			}
			t.Cleanup(func() { qemuScan = saved })
			installs, reads := 0, 0
			fail := true
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				prefix := []string{"-P", strconv.Itoa(r.AdbServerPort()), "-s", r.Ports().Serial(i)}
				if len(args) < 4 || !slices.Equal(args[:4], prefix) {
					t.Fatalf("unexpected adb target %q", args)
				}
				rest := args[4:]
				switch {
				case slices.Equal(rest, []string{"shell", "getprop", "sys.boot_completed"}):
					fmt.Fprintln(out, "1")
					return 0
				case slices.Equal(rest, []string{"install", "-r", path}):
					if !m.lockHeld(i, "create") || !m.lockHeld(i, "guest") {
						t.Fatal("install not under both existing locks")
					}
					if !selected {
						t.Fatal("ordinary create installed an app")
					}
					installs++
					if fail {
						fmt.Fprintln(out, "Failure [INSTALL_FAILED_INVALID_APK]")
						return 1
					}
					fmt.Fprintln(out, "Success")
					return 0
				case slices.Equal(rest, []string{"shell", "pm path bin.mt.plus"}):
					reads++
					fmt.Fprintln(out, "package:/data/app/bin.mt.plus/base.apk")
					return 0
				default:
					t.Fatalf("unexpected command: %q", rest)
					return 1
				}
			}
			req := CreateRequest{Engine: engine.Next, Index: &i}
			if selected {
				req.PreinstallMTAPK = path
			} else {
				h.check = errs.New(errs.NotReady, "fixture initial validation failure")
			}
			if _, err := m.Create(t.Context(), req); err == nil {
				t.Fatal("expected failed creation")
			}
			info, err := m.Info(t.Context(), i)
			if err != nil || info.Status != StatusCreateFailed || avd.CreationNeedsMT(r, i) != selected || h.stopped != 1 {
				t.Fatalf("failed state=%+v pending=%v stops=%d err=%v", info, avd.CreationNeedsMT(r, i), h.stopped, err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
			meta, err := os.ReadFile(filepath.Join(r.Dir, "mas-avd.json"))
			if err != nil || strings.Contains(string(meta), strings.ReplaceAll(filepath.Dir(path), `\`, `\\`)) {
				t.Fatal("selected path persisted", err)
			}
			if selected {
				for _, p := range []string{"", wrong} {
					if _, err := m.Create(t.Context(), CreateRequest{Index: &i, Resume: true, PreinstallMTAPK: p}); errs.CodeOf(err) != errs.InvalidArgument {
						t.Fatalf("resume with no/wrong MT: %v", err)
					}
				}
			} else if _, err := m.Create(t.Context(), CreateRequest{Index: &i, Resume: true, PreinstallMTAPK: path}); errs.CodeOf(err) != errs.InvalidArgument {
				t.Fatalf("ordinary failed create must not add optional install: %v", err)
			}
			if len(h.opts) != 1 || h.stopped != 1 {
				t.Fatal("invalid resume touched guest")
			}
			fail = false
			h.check = nil
			resume := CreateRequest{Index: &i, Resume: true}
			if selected {
				resume.PreinstallMTAPK = path
			}
			ready, err := m.Create(t.Context(), resume)
			if err != nil || ready.Status != StatusOffline || ready.Creation != "" || avd.CreationNeedsMT(r, i) || h.stopped != 2 || len(h.opts) != 2 {
				t.Fatalf("resumed=%+v pending=%v err=%v stops=%d boots=%d", ready, avd.CreationNeedsMT(r, i), err, h.stopped, len(h.opts))
			}
			if selected && (installs != 2 || reads != 1) || !selected && (installs != 0 || reads != 0) {
				t.Fatalf("installs=%d verification=%d", installs, reads)
			}
			if m.lockHeld(i, "create") || m.lockHeld(i, "guest") {
				t.Fatal("leaked locks")
			}
		})
	}
}
