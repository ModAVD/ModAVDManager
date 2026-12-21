package ksu

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/kernelsu"
)

func TestStockProfileZip(t *testing.T) {
	data, err := profileZip()
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(z.File) != 2 {
		t.Fatalf("profile must contain just metadata and the early hook, got %d files", len(z.File))
	}
	props, err := fs.ReadFile(z, "module.prop")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"id=modavd_profile", "versionCode=" + profileVersion} {
		if !strings.Contains("\n"+string(props)+"\n", "\n"+line+"\n") {
			t.Fatalf("missing %q in %s", line, props)
		}
	}
	script, err := fs.ReadFile(z, "post-fs-data.sh")
	if err != nil {
		t.Fatal(err)
	}
	if string(script) != "#!/system/bin/sh\n"+nextDeviceProfileScript() {
		t.Fatal("profile hook differs from the built-in preset hook")
	}
}

func TestStockProfileProbePreservesExistingState(t *testing.T) {
	const current = "versionCode=" + profileVersion + "\n"
	const pending = NextPendingMarker + "\n"
	for _, tc := range []struct {
		name, out string
		code      int
		restart   bool
		wantErr   bool
	}{
		{"current", "installed\n" + current, 0, false, false},
		{"pending", "installed\n" + pending + current, 0, true, false},
		{"disabled", "installed\n" + current + "disabled\n", 0, false, true},
		{"removed", "installed\n" + current + "removed\n", 0, false, true},
		{"disabled with update", "installed\ndisabled\n" + pending + current, 0, false, true},
		{"unknown version", "installed\nversionCode=999\n", 0, false, true},
		{"other update", "installed\n" + current + pending + "versionCode=999\n", 0, false, true},
		{"incomplete update", "installed\n" + current + pending, 0, false, true},
		{"failed probe", "installed\n" + current, 1, false, true},
		{"incomplete live module", "installed\n", 1, false, true},
		{"unexpected output", "unrecognized", 0, false, true},
		{"missing local daemon", "missing", 0, false, true},
		{"missing shell command", "", 127, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probes := 0
			g := GuestIO{
				Shell: func(cmd string, _ time.Duration) adb.Result {
					probes++
					if probes != 1 || !strings.Contains(cmd, "/modules/modavd_profile") ||
						!strings.Contains(cmd, "/modules_update/modavd_profile") {
						t.Fatalf("expected only an isolated profile probe, got %q", cmd)
					}
					return adb.Result{Code: tc.code, Out: tc.out}
				},
				ADB: func(_ time.Duration, args ...string) adb.Result {
					t.Fatalf("unexpected write to guest: %v", args)
					return adb.Result{}
				},
			}
			restart, err := EnsureStockProfile(g, kernelsu.WindowsX64API37Profile, t.TempDir(), nil)
			if probes != 1 || restart != tc.restart || (err != nil) != tc.wantErr {
				t.Fatalf("probes=%d restart=%v err=%v", probes, restart, err)
			}
		})
	}
}

func TestStockProfileStageWaitsForSuccessfulInstall(t *testing.T) {
	want, err := profileZip()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, output string
		code         int
		success      bool
	}{
		{"installed", "MODAVD_MODULE_INSTALLED\n", 0, true},
		{"install failed", "MODAVD_MODULE_INSTALLED\n", 1, false},
		{"no confirmation", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pushes, installs := 0, 0
			g := GuestIO{
				Shell: func(cmd string, _ time.Duration) adb.Result {
					switch {
					case strings.Contains(cmd, "/modules/modavd_profile"):
						return adb.Result{Out: "installed\n"} // Daemon only.
					case strings.HasPrefix(cmd, "mkdir "), strings.HasPrefix(cmd, "rm "):
						return adb.Result{}
					case strings.Contains(cmd, "module install "):
						installs++
						return adb.Result{Code: tc.code, Out: tc.output}
					default:
						t.Fatalf("unexpected command: %q", cmd)
						return adb.Result{}
					}
				},
				ADB: func(_ time.Duration, args ...string) adb.Result {
					pushes++
					if len(args) != 3 || args[0] != "push" || !strings.HasSuffix(args[2], "/modavd.zip") {
						t.Fatalf("unexpected ADB transfer: %v", args)
					}
					if got, err := os.ReadFile(args[1]); err != nil || !bytes.Equal(got, want) {
						t.Fatalf("unexpected profile archive: %v", err)
					}
					return adb.Result{}
				},
			}
			restart, err := EnsureStockProfile(g, kernelsu.Profile{}, t.TempDir(), nil)
			if pushes != 1 || installs != 1 || restart != tc.success || (err == nil) != tc.success {
				t.Fatalf("pushes=%d installs=%d restart=%v err=%v", pushes, installs, restart, err)
			}
		})
	}
}
