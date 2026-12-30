//go:build linux && amd64

package main

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/ui"
	"modavd/internal/update"
)

func TestLinuxDisplayPolicy(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	if !ui.HeadlessHost() {
		t.Fatal("no display should select a headless boot")
	}
	for _, key := range []string{"DISPLAY", "WAYLAND_DISPLAY"} {
		t.Setenv(key, "display")
		if ui.HeadlessHost() {
			t.Fatalf("%s display ignored", key)
		}
		t.Setenv(key, "")
	}
}

func TestLinuxBrowserLogin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "user cache"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("HOME", dir)
	newRoot := func(name string) *root.Root {
		t.Helper()
		r, err := root.New(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, name := range []string{"avd", "AVD"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r := newRoot("avd")
	if err := os.Symlink(r.Dir, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if instanceKey(r) == instanceKey(newRoot("AVD")) {
		t.Fatal("case-sensitive roots collided")
	}
	in, err := lockInstance(r)
	if err != nil || in == nil {
		t.Fatalf("lock: %v", err)
	}
	defer in.release()
	if other, err := lockInstance(newRoot("alias")); err != nil || other != nil {
		t.Fatalf("second manager via alias: %v", err)
	}
	const base, token = "http://127.0.0.1:12345/", "login-value"
	if err := in.writeState(base, token); err != nil {
		t.Fatal(err)
	}
	page := loginPath(in.path)
	for path, want := range map[string]os.FileMode{ui.AppDataDir(): 0o700, in.path: 0o600, page: 0o600} {
		if st, err := os.Lstat(path); err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: want mode %o, error %v", path, want, err)
		}
	}
	if data, err := os.ReadFile(page); err != nil || !strings.Contains(string(data), base+"?t="+token) {
		t.Fatal("missing login redirect")
	}
	_, notices := showBoxes(t)
	showBrowserFile(page, true)
	file := (&url.URL{Scheme: "file", Path: page}).String()
	if len(*notices) != 1 || !strings.Contains((*notices)[0], file) || strings.Contains((*notices)[0], token) {
		t.Fatal("expected the file URI only, not the login token")
	}
	in.release()
	for _, path := range []string{in.path, page} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("state left at %s", path)
		}
	}
}

func TestLinuxBrowserRequiresPrivateLocalState(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := prepareBrowserDir(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ui.AppDataDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := prepareBrowserDir(); err == nil {
		t.Fatal("accepted a shared login directory")
	}
	if err := writeBrowserFile(filepath.Join(t.TempDir(), "login.html"), "http://example.invalid:1234/", "token", 1234); err == nil {
		t.Fatal("accepted a non-loopback login")
	}
}

func TestLinuxWindowModes(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "wayland-test")
	plain, withFlutter := &root.Root{Dir: t.TempDir()}, &root.Root{Dir: t.TempDir()}
	exe := filepath.Join(withFlutter.Dir, "ui", "flutter", "modavd_fluent")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if flutterUI(withFlutter) != "" {
		t.Error("a FlutterUI that cannot be run")
	}
	if err := os.Chmod(exe, 0o755); err != nil {
		t.Fatal(err)
	}
	if flutterUI(withFlutter) != exe || flutterUI(plain) != "" {
		t.Error("FlutterUI of the package not found")
	}
	inst := &instance{path: filepath.Join(t.TempDir(), "ui.json")}
	pkg := update.NewLinuxUpdate(withFlutter, nil)
	if openDesktop(plain, inst, true, pkg, logx.Nop()) != nil || openDesktop(withFlutter, inst, true, pkg, logx.Nop()) == nil {
		t.Error("the front end does not follow the package")
	}
	// FlutterUI refuses a manager that is not the root's own and would wait for another one forever
	if useDesktop(withFlutter, false, false, false) || openDesktop(withFlutter, inst, false, pkg, logx.Nop()) != nil {
		t.Error("a manager from another folder opens FlutterUI")
	}
	for _, tc := range []struct {
		r       *root.Root
		args    []string
		desktop bool
	}{
		{plain, nil, false},
		{withFlutter, nil, true},
		{withFlutter, []string{"--browser"}, false},
		{withFlutter, []string{"--no-window"}, false},
		{withFlutter, []string{"--browser", "--no-window"}, false},
	} {
		var out reported
		a, _, ok := parseArgs(tc.args, out.report)
		if !ok || useDesktop(tc.r, true, a.noWindow, a.browser) != tc.desktop {
			t.Errorf("mode %v, parsed %+v, reports %v", tc.args, a, out.msgs)
		}
		// an update opens the manager again the way it was started
		if got := reopenArgs(tc.r, a, logx.Nop()); got == nil || !slices.Equal(got.Args, append([]string{"--root", tc.r.Dir}, tc.args...)) {
			t.Errorf("reopen %+v, want %q", got, tc.args)
		}
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	if useDesktop(withFlutter, true, false, false) {
		t.Fatal("headless manager requested a desktop window")
	}
}
