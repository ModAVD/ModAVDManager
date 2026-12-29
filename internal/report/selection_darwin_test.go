//go:build darwin && arm64 && cgo

package report

import (
	"archive/zip"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/buildinfo"
	"modavd/internal/root"
)

func TestDarwinReportPackageAndRunningManager(t *testing.T) {
	old := buildinfo.Version
	buildinfo.Version = "1.0.0"
	t.Cleanup(func() { buildinfo.Version = old })
	r := &root.Root{Dir: t.TempDir()}
	writeConfigFile(t, r.Dir, "sdk/engine-next/source.properties", "Pkg.Revision=37.1.11\nPkg.BuildId=0.55.0\n")
	writeConfigFile(t, r.Dir, root.ManifestFile, `{"version":"0.56.1","build":"0.55.0","components":{"manager":{"version":"0.99.0"}}}`)
	h := configHost(t)
	cfg := macReport().config(t.Context(), r, h, nil, CollectOptions{})
	result, err := macReport().collect(t.Context(), r, h, CollectOptions{OutDir: t.TempDir(), StageDir: t.TempDir(), NoExplorer: true})
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(result.ZipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	content, err := fs.ReadFile(&z.Reader, "summary.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, txt := range []string{cfg.Text, string(content)} {
		if strings.Count(txt, "ModAVD 整包：0.56.1") != 1 || strings.Count(txt, "管理器：1.0.0") != 1 || !strings.Contains(txt, "Build=0.55.0") {
			t.Fatalf("incorrect diagnostic identity: %s", txt)
		}
	}
	if err := os.Rename(r.ManifestPath(), filepath.Join(r.Dir, "moved.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("moved.json", r.ManifestPath()); err != nil {
		t.Fatal(err)
	}
	cfg = macReport().config(t.Context(), r, h, nil, CollectOptions{})
	if cfg.PackageVersion != "" || !strings.Contains(cfg.Text, "ModAVD 整包：未知") {
		t.Fatalf("unverified manifest: %+v", cfg)
	}
}

func TestDarwinReportUsesBoundCore(t *testing.T) {
	r, err := root.OpenWorkspaceDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.SDK(), 0700); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	core := filepath.Join(parent, "payload")
	writeConfigFile(t, filepath.Join(core, "engine-next"), "source.properties", "Pkg.Revision=37.1.11\nPkg.Path=emulators;17204250\n")
	bound, err := r.WithProgram("test", strings.Repeat("a", 64), core)
	if err != nil {
		t.Fatal(err)
	}
	h := configHost(t)
	build := func() string { return macReport().config(t.Context(), bound, h, nil, CollectOptions{}).EmulatorBuild }
	if got := build(); got != "17204250" {
		t.Fatalf("wrong core: %q", got)
	}
	moved := filepath.Join(parent, "moved")
	if err := os.Rename(core, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, core); err != nil {
		t.Fatal(err)
	}
	if build() == "17204250" {
		t.Fatal("followed a replaced core directory")
	}
}

func TestDarwinCollectInstanceSelection(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(relative, contents string) {
		t.Helper()
		path := filepath.Join(r.Dir, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, index := range []int{1, 2} {
		name := root.AvdName(index)
		dir := filepath.Join("avd", name+".avd")
		write(filepath.Join(dir, "config.ini"), "avd.id="+name+"\n")
		write(filepath.Join(dir, "launch.log"), "launch-marker-"+name)
		write(filepath.Join("logs", name+"-run.log"), "root-log-marker-"+name)
	}
	host := &fakeHost{sc: &scenario{OSErr: "test-host-marker"}}
	for _, tc := range []struct {
		name          string
		indices       []int
		first, second bool
	}{
		{"legacy", nil, true, true}, {"first", []int{1}, true, false}, {"host-only", []int{}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := macReport().collect(context.Background(), r, host, CollectOptions{Instances: tc.indices, OutDir: t.TempDir(), StageDir: t.TempDir(), NoExplorer: true})
			if err != nil {
				t.Fatal(err)
			}
			archive, err := zip.OpenReader(result.ZipPath)
			if err != nil {
				t.Fatal(err)
			}
			defer archive.Close()
			var contents strings.Builder
			for _, f := range archive.File {
				data, err := fs.ReadFile(&archive.Reader, f.Name)
				if err != nil {
					t.Fatal(err)
				}
				fmt.Fprintln(&contents, f.Name, string(data))
			}
			all := contents.String()
			if !strings.Contains(all, "test-host-marker") {
				t.Fatal("missing host summary")
			}
			for index, wanted := range map[int]bool{1: tc.first, 2: tc.second} {
				name := root.AvdName(index)
				for _, marker := range []string{"avd/" + name + ".avd/config.ini.txt", fmt.Sprintf("实例 %d（", index), "launch-marker-" + name, "root-log-marker-" + name} {
					if strings.Contains(all, marker) != wanted {
						t.Errorf("presence of %q, want %t", marker, wanted)
					}
				}
			}
		})
	}
}

func TestDarwinScopedLogCounts(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{1, 2, 3} {
		name := root.AvdName(i)
		dir := filepath.Join(r.Dir, "avd", name+".avd")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.ini"), []byte("avd.id="+name+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(r.Dir, "logs")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 9; n++ {
		index := 1
		if n == 0 {
			index = 2
		}
		path := filepath.Join(dir, fmt.Sprintf("%s-%02d.log", root.AvdName(index), n))
		if err := os.WriteFile(path, []byte(root.AvdName(index)), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(1700000000+int64(n), 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	result, err := macReport().collect(context.Background(), r, &fakeHost{sc: &scenario{OSErr: "fixture"}}, CollectOptions{Instances: []int{1, 2, 3}, OutDir: t.TempDir(), StageDir: t.TempDir(), NoExplorer: true})
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(result.ZipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	summary, err := fs.ReadFile(&archive.Reader, "summary.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"mas_1：找到模拟器日志 8 份，已打包 8 份", "mas_2：找到模拟器日志 1 份，已打包 0 份", "mas_3：找到模拟器日志 0 份，已打包 0 份"} {
		if !strings.Contains(string(summary), line) {
			t.Errorf("missing %q", line)
		}
	}
	copied := 0
	for _, entry := range archive.File {
		if !strings.HasPrefix(entry.Name, "logs/") {
			continue
		}
		data, err := fs.ReadFile(&archive.Reader, entry.Name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(entry.Name, "logs/mas_1/") || string(data) != "mas_1" {
			t.Fatalf("unexpected log %q: %s", entry.Name, data)
		}
		copied++
	}
	if copied != 8 {
		t.Fatalf("packed %d logs", copied)
	}
}

func TestDarwinAccelUsesSnapshotAndDisposableHome(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	sdk, core := t.TempDir(), t.TempDir()
	frozen, err := r.WithRuntime(root.RuntimeConfig{SDKRoot: sdk, PortBase: 20100, AdbServerPort: 20149, ScriptAdbServerPort: 20148})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADB_SERVER_SOCKET", "unexpected")
	const probe = `#!/bin/sh
set -eu
test "$1" = accel
test -z "${ADB_SERVER_SOCKET:-}"
test "$ANDROID_SDK_ROOT" = "$ANDROID_HOME"
test "$HOME" = "$ANDROID_AVD_HOME"
touch "$HOME/probe"
printf '%s\n%s\n%s' "$ANDROID_HOME" "$ANDROID_ADB_SERVER_PORT" "$HOME"
`
	if err := os.WriteFile(filepath.Join(core, "emulator-check"), []byte(probe), 0700); err != nil {
		t.Fatal(err)
	}
	res, err := nativeAccel(t.Context(), &macHost{}, frozen, core)
	parts := strings.Split(string(res.Stdout), "\n")
	if err != nil || res.ExitCode != 0 || len(parts) != 3 || parts[0] != sdk || parts[1] != "20149" {
		t.Fatalf("probe: %+v %v", res, err)
	}
	if _, err := os.Stat(parts[2]); !os.IsNotExist(err) {
		t.Fatalf("left diagnostic home: %v", err)
	}
	if entries, err := os.ReadDir(r.Dir); err != nil || len(entries) > 0 {
		t.Fatalf("changed workspace: %v %v", entries, err)
	}
}
