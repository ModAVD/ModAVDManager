//go:build !windows

package update

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestWriteOperationsUnsupportedWithoutWrites(t *testing.T) {
	if nativeDarwinSettings && root.CurrentPlatform().Supported() {
		t.Skip("native macOS supports update transactions")
	}
	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	u := New(r, nil, Options{})
	ctx := context.Background()
	before := updateTree(t, dir)
	for name, call := range map[string]func() error{
		"prepare": func() error { _, err := u.Prepare(ctx); return err },
		"install": func() error { _, err := u.Install(ctx); return err },
		"recover": func() error { _, err := u.Recover(ctx); return err },
	} {
		if got := errs.CodeOf(call()); got != errs.Unsupported {
			t.Errorf("%s: got %s", name, got)
		}
	}
	if after := updateTree(t, dir); !reflect.DeepEqual(after, before) {
		t.Fatalf("root changed: before %v, after %v", before, after)
	}
}

func TestLinuxSDKNeverChecksForDistributionUpdates(t *testing.T) {
	if !root.CurrentPlatform().Linux() {
		t.Skip("Linux x64 only")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := &root.Root{Dir: t.TempDir()}
	dir := filepath.Join(r.SDK(), "emulator")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"emulator": "fixture", "source.properties": "Pkg.Revision=37.3.10\nPkg.BuildId=0.55.0\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { t.Error("contacted update source") }))
	t.Cleanup(source.Close)
	u := New(r, nil, Options{})
	u.githubAPI, u.mirrorAPI = source.URL, source.URL
	for _, call := range []func(context.Context) (*Status, error){u.Check, u.Prepare, u.Install} {
		st, err := call(t.Context())
		if errs.CodeOf(err) != errs.Unsupported || st.CurrentVersion != "" || st.Updatable || st.Checked {
			t.Fatalf("unexpected update status: %+v %v", st, err)
		}
	}
}

func updateTree(t *testing.T, dir string) []string {
	t.Helper()
	var paths []string
	if err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err == nil {
			paths = append(paths, path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	return paths
}

// --cdk-dpapi is Windows DPAPI: unsupported elsewhere, "" included, before looking at the value.
func TestCallerCDKUnsupported(t *testing.T) {
	for _, in := range []string{"", "AQID", "%%%"} {
		if got, err := CallerCDK(in); errs.CodeOf(err) != errs.Unsupported || got != "" {
			t.Errorf("CallerCDK(%q) = %q %v", in, got, err)
		}
	}
}

func TestSaveSettingsUnsupported(t *testing.T) {
	if nativeDarwinSettings && root.CurrentPlatform().Supported() {
		t.Skip("native macOS supports per-user settings")
	}
	if _, err := SaveSettings(SourceGitHub, nil); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("SaveSettings: %v", err)
	}
}

// TestNotUpdatableWithWindowsNextLauncherOnly: the new engine is Windows-only, so a root whose only launcher is
// engine-next\emulator.exe is not updatable on this host; its programs would be replaced by this host's build.
func TestNotUpdatableWithWindowsNextLauncherOnly(t *testing.T) {
	if root.CurrentPlatform().Windows() {
		t.Skip("the new engine runs on Windows")
	}
	dir := testutil.TempDir(t)
	u := &Updater{Root: &root.Root{Dir: dir}, l: layout{root: dir}}
	launcher := filepath.Join(u.l.emulator(), root.NextEngineDir, root.NextEngineLauncher)
	if err := os.MkdirAll(filepath.Dir(launcher), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, []byte("fake launcher"), 0o644); err != nil {
		t.Fatal(err)
	}
	if why := u.notUpdatable(); why == "" {
		t.Fatal("a Windows-only next launcher counted as sdk\\emulator")
	}
}
