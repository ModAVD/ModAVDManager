//go:build linux && amd64

package main

// The launcher through an update of the Linux package, with real processes: this test binary is the manager in both
// packages (TestMain). No display, no network and no emulator are needed.

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/ui"
	"modavd/internal/update"
)

const (
	testManagerEnv = "MODAVD_TEST_RUN_MANAGER"
	testLegacyEnv  = "MODAVD_TEST_LEGACY_LAUNCHER"
	testFlutterEnv = "MODAVD_TEST_RUN_FLUTTER"
)

func TestMain(m *testing.M) {
	if dir := os.Getenv(testLegacyEnv); dir != "" {
		os.Unsetenv(testLegacyEnv)
		fmt.Fprintln(os.Stderr, legacySwap(dir))
		os.Exit(1)
	}
	if os.Getenv(testFlutterEnv) != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if os.Getenv(testManagerEnv) != "" {
		os.Exit(run(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// The manager finds a FlutterUI that the user has started among the real processes, and leaves one of another root alone.
func TestFlutterOfUserIsFound(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(r.Dir, "ui", "flutter", "modavd_fluent")
	if err := errors.Join(os.MkdirAll(filepath.Dir(exe), 0o755), os.WriteFile(exe, self, 0o755)); err != nil {
		t.Fatal(err)
	}
	d := openDesktop(r, &instance{path: filepath.Join(t.TempDir(), "ui.json")}, true, update.NewLinuxUpdate(r, nil), logx.Nop())
	if d == nil {
		t.Fatal("no FlutterUI")
	}
	starts := 0
	d.start = func() (<-chan error, error) { starts++; return nil, errors.New("not in this test") }
	d.fallback = func() {}
	open := func(want int) {
		t.Helper()
		d.broken = false
		if _, err := d.Open(""); err != nil || starts != want {
			t.Errorf("%d starts, want %d: %v", starts, want, err)
		}
	}
	for i, rootDir := range []string{t.TempDir(), r.Dir} {
		cmd := exec.Command(exe, "--root", rootDir)
		cmd.Env = append(os.Environ(), testFlutterEnv+"=1")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		open(1)
		if ours := rootDir == r.Dir; (d.Window() != nil) != ours {
			t.Errorf("%d: counts as a window: %v", i, !ours)
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	open(2) // closed a moment ago
}

// The units of the updater in 0.61.0 and 0.61.2, which it exchanged in this order.
var legacyUnits = []string{"LICENSE", "NOTICE", "README.md", "README.en.md", "LICENSES", "install-desktop.sh", "ui/flutter", "ui/fishtank",
	"modavd", "modavd-manifest.json", "modavd-gui"}

// legacySwap is what that updater did last: the exchange, then exec of the new modavd-gui in its own place.
func legacySwap(dir string) error {
	work := filepath.Join(dir, ".modavd-updating")
	if err := os.Rename(filepath.Join(dir, ".update", "pkg"), work); err != nil {
		return err
	}
	units := map[string][2]uint64{}
	var digests [2]string
	for side, base := range []string{dir, work} {
		for _, name := range legacyUnits {
			var st unix.Stat_t
			if err := unix.Lstat(filepath.Join(base, name), &st); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			pair := units[name]
			pair[side] = st.Ino
			units[name] = pair
		}
		raw, err := os.ReadFile(filepath.Join(base, root.ManifestFile))
		if err != nil {
			return err
		}
		digests[side] = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	raw, err := json.Marshal(map[string]any{"PID": os.Getpid(), "Units": units, "Manifests": digests})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(work, "exchange.json"), raw, 0o600); err != nil {
		return err
	}
	for _, name := range legacyUnits {
		if err := unix.Renameat2(unix.AT_FDCWD, filepath.Join(dir, name), unix.AT_FDCWD, filepath.Join(work, name), unix.RENAME_EXCHANGE); err != nil {
			return err
		}
	}
	exe := filepath.Join(dir, "modavd-gui")
	return syscall.Exec(exe, []string{exe, "--root", dir, "--no-window"}, os.Environ())
}

// writePackage writes a package of version into dir; manager is the content of modavd-gui, "" for this test binary.
func writePackage(t *testing.T, dir, version, manager string) {
	t.Helper()
	files := map[string]any{}
	add := func(name, content string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
		if err != nil {
			t.Fatal(err)
		}
		var from io.Reader = strings.NewReader(content)
		if content == "" {
			self, err := os.Open("/proc/self/exe")
			if err != nil {
				t.Fatal(err)
			}
			defer self.Close()
			from = self
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(f, h), from)
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
		files[name] = map[string]any{"size": n, "sha256": fmt.Sprintf("%x", h.Sum(nil))}
	}
	for _, name := range []string{"LICENSE", "NOTICE", "README.md", "README.en.md", "LICENSES/x.txt", "install-desktop.sh", "ui/flutter/data/x",
		"ui/fishtank/fishtank", "modavd"} {
		add(name, name+" "+version)
	}
	add("modavd-gui", manager)
	raw, err := json.Marshal(map[string]any{"version": version, "platform": "linux-x64", "files": files})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, root.ManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// packageRoot is a root with 0.61.2 installed and 0.70.0 unpacked and waiting.
func packageRoot(t *testing.T, oldManager, newManager string) *root.Root {
	t.Helper()
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	r, err := root.New(filepath.Join(t.TempDir(), "root"))
	if err != nil {
		t.Fatal(err)
	}
	writePackage(t, r.Dir, "0.61.2", oldManager)
	writePackage(t, filepath.Join(r.Dir, ".update", "pkg"), "0.70.0", newManager)
	if err := os.MkdirAll(filepath.Join(r.Dir, "sdk", "emulator"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "sdk", "emulator", "emulator"), []byte("engine"), 0o755); err != nil {
		t.Fatal(err)
	}
	return r
}

// checkManager waits for the manager of the root to answer, checks the version it belongs to and ends it.
func checkManager(t *testing.T, r *root.Root, version string) update.Status {
	t.Helper()
	st, err := readStateWait(r, 30*time.Second)
	if err != nil {
		out, _ := os.ReadFile(filepath.Join(r.LogsDir(), update.ManagerUpdateLog))
		own, _ := os.ReadFile(filepath.Join(r.LogsDir(), logFileName))
		t.Fatalf("no manager: %v\n%s\n%s", err, out, own)
	}
	defer func() {
		_ = syscall.Kill(st.PID, syscall.SIGTERM)
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if _, err := os.Stat(statePath(r)); os.IsNotExist(err) {
				return
			}
		}
		t.Error("the manager does not end")
	}()
	for end := time.Now().Add(10 * time.Second); update.LinuxUpdating(r) && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	if update.LinuxUpdating(r) {
		t.Error("the update is still open")
	}
	if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", st.PID)); err != nil || exe != rootManager(r) {
		t.Errorf("the manager runs from %s: %v", exe, err)
	}
	if v, ok := update.LocalVersion(r); !ok || v.Display() != version {
		t.Errorf("version %v, want %s", v, version)
	}
	for _, name := range []string{"modavd", "LICENSES/x.txt", "ui/flutter/data/x"} {
		if b, err := os.ReadFile(filepath.Join(r.Dir, name)); err != nil || string(b) != name+" "+version {
			t.Errorf("%s: %q %v", name, b, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(r.Dir, "sdk", "emulator", "emulator")); err != nil || string(b) != "engine" {
		t.Errorf("the SDK changed: %q %v", b, err)
	}
	status, body, err := postManager(st, "api/update/handoff/take", map[string]string{"id": strings.Repeat("0", 32)})
	if err != nil || status != 200 {
		t.Errorf("the manager does not answer: %d %s %v", status, body, err)
	}
	return *update.New(r, nil, update.Options{}).Status()
}

func TestLauncherFinishesUpdateOf061(t *testing.T) {
	r := packageRoot(t, "never run", "")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), testLegacyEnv+"="+r.Dir, testManagerEnv+"=1")
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	checkManager(t, r, "0.70.0")
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
	if left, _ := filepath.Glob(filepath.Join(r.Dir, ".modavd-*")); len(left) != 0 {
		t.Errorf("left over: %q", left)
	}
}

func TestLauncherUpdatesPackage(t *testing.T) {
	for _, tc := range []struct{ name, oldManager, newManager, want string }{
		{"new manager answers", "never run", "", "0.70.0"},
		{"new manager cannot be run", "", "not a program", "0.61.2"},
		{"new manager ends at once", "", "#!/bin/sh\necho 'libmissing.so.1: cannot open shared object file' >&2\nexit 127\n", "0.61.2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := packageRoot(t, tc.oldManager, tc.newManager)
			t.Setenv(testManagerEnv, "1") // for the managers that are started
			inst, err := lockInstance(r)
			if err != nil || inst == nil {
				t.Fatal(inst, err)
			}
			defer inst.release()
			pkg := update.NewLinuxUpdate(r, nil)
			if code := finishPackage(r, pkg, inst, &ui.Reopen{Args: []string{"--root", r.Dir, "--no-window"}}, logx.Nop()); code != 0 {
				t.Fatalf("exit code %d", code)
			}
			checkManager(t, r, tc.want)
			out, _ := os.ReadFile(filepath.Join(r.LogsDir(), update.ManagerUpdateLog))
			if strings.Contains(tc.newManager, "libmissing") && !strings.Contains(string(out), "libmissing") {
				t.Errorf("the reason is not in the log: %s", out)
			}
			u := update.New(r, nil, update.Options{})
			if f := u.LastManagerFailure(u.Status()); (f != nil) != (tc.want == "0.61.2") {
				t.Errorf("last failure %+v", f)
			}
		})
	}
}

// A launch of a root whose update was cut off runs the old manager, which is back.
func TestLauncherRestoresCutOffUpdate(t *testing.T) {
	r := packageRoot(t, "", "")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), testLegacyEnv+"="+r.Dir, testManagerEnv+"=1", "XDG_CACHE_HOME=relative") // no manager can start with this
	_ = cmd.Run()
	if !update.LinuxUpdating(r) {
		t.Fatal("the update is not open")
	}
	exe := rootManager(r)
	cmd = exec.Command(exe, "--root", r.Dir, "--no-window")
	cmd.Env = append(slices.Clone(os.Environ()), testManagerEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	checkManager(t, r, "0.61.2")
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
}
