//go:build linux && amd64

package window

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"modavd/internal/host"
	"modavd/internal/root"
)

func TestLinuxPlayerLayoutAndInstance(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !IsProgramName("fishtank") || IsProgramName("fishtank.exe") || IsProgramName("Fishtank") {
		t.Fatal("Linux must match the standalone window executable exactly")
	}
	if !r.WindowProgramLayout().Linux || Problem(r) == nil {
		t.Fatal("SDK-only install accepted a windowed launch")
	}
	dir := filepath.Join(r.Dir, "ui", "fishtank")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fishtank"), nil, 0755); err != nil {
		t.Fatal(err)
	}
	if !r.WindowProgramLayout().Linux || Dir(r) != dir || Problem(r) == nil {
		t.Fatal("incomplete player was not detected")
	}
	for _, file := range r.WindowProgramLayout().RequiredFiles() {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := Problem(r); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode os.FileMode
		want bool
	}{{0o644, false}, {0o755, true}} {
		if err := os.Chmod(Exe(r), tc.mode); err != nil {
			t.Fatal(err)
		}
		components := r.EngineComponents(root.NextEngineName)
		w := components[len(components)-1]
		if w.ID != "window" || !w.Optional || w.Installed != tc.want || (Problem(r) == nil) != tc.want {
			t.Fatalf("mode %o: window component %+v, error %v", tc.mode, w, Problem(r))
		}
	}
	input := []string{"ANDROID_ADB_SERVER_PORT=20050", "MODAVD_THEME=dark"}
	svc := NewProc(Dependencies{Root: r, EngineEnv: func(int) ([]string, error) { return input, nil }}, ProcessOps{}, 0, 0)
	env, session, err := svc.Environment(3)
	if err != nil {
		t.Fatal(err)
	}
	if session != "" {
		t.Fatal("Linux player should not start a Windows keymap session")
	}
	env = bindWindowEngine(env, host.Process{}, 20070)
	for _, kv := range []string{"MODAVD_FISHTANK_ROOT=" + r.Dir, "MODAVD_INSTANCE_INDEX=3",
		"MODAVD_WINDOW_CONSOLE=20070", "ANDROID_ADB_SERVER_PORT=20050", "MODAVD_THEME=dark", "QT_QPA_PLATFORM=xcb"} {
		if !slices.Contains(env, kv) {
			t.Errorf("missing %s in %v", kv, env)
		}
	}
}
