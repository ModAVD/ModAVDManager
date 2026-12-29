package ksu

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/kernelsu"
	"modavd/internal/root"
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
	// The Windows module carries the same script and has no iQOO 13.
	if strings.Contains(string(script), `modavd.model=iqoo-13 "`) != (runtime.GOOS == "linux") {
		t.Fatal("wrong presets for this platform")
	}
}

func TestStockProfileProbePreservesExistingState(t *testing.T) {
	const current = "versionCode=" + profileVersion + "\n"
	const previous = "versionCode=" + previousProfileVersion + "\n"
	const pending = NextPendingMarker + "\n"
	for _, tc := range []struct {
		name, out string
		code      int
		restart   bool
		wantErr   bool
	}{
		{"current", "installed\n" + current, 0, false, false},
		{"previous", "installed\n" + previous, 0, false, false},
		{"previous pending", "installed\n" + pending + previous, 0, false, true},
		{"previous disabled", "installed\n" + previous + "disabled\n", 0, false, true},
		{"previous with update", "installed\n" + previous + pending + current, 0, true, false},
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
			restart, err := EnsureStockProfile(g, kernelsu.WindowsX64API37Profile, t.TempDir(), nil, "oneplus-15")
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
		name, live, output string
		code               int
		success            bool
	}{
		{"installed", "", "MODAVD_MODULE_INSTALLED\n", 0, true},
		{"upgraded", "versionCode=1\n", "MODAVD_MODULE_INSTALLED\n", 0, true},
		{"upgrade failed", "versionCode=1\n", "MODAVD_MODULE_INSTALLED\n", 1, false},
		{"install failed", "", "MODAVD_MODULE_INSTALLED\n", 1, false},
		{"no confirmation", "", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pushes, installs := 0, 0
			g := GuestIO{
				Shell: func(cmd string, _ time.Duration) adb.Result {
					switch {
					case strings.Contains(cmd, "/modules/modavd_profile"):
						return adb.Result{Out: "installed\n" + tc.live}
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
			restart, err := EnsureStockProfile(g, kernelsu.Profile{}, t.TempDir(), nil, "iqoo-13")
			if pushes != 1 || installs != 1 || restart != tc.success || (err == nil) != tc.success {
				t.Fatalf("pushes=%d installs=%d restart=%v err=%v", pushes, installs, restart, err)
			}
		})
	}
}

// A guest that an earlier Linux package set up: the profile module it left, and every preset with and without names.
func TestStockProfileInstalledByEarlierPackage(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	kernel := filepath.Join(r.RuntimeSDK(), root.NextSystemImageTarget(), "kernel-ranchu")
	if err := os.MkdirAll(filepath.Dir(kernel), 0700); err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 0x300)
	copy(header[0x202:], "HdrS")
	binary.LittleEndian.PutUint16(header[0x20e:], 0x40)
	copy(header[0x240:], "6.12.1-android16-test")
	if err := os.WriteFile(kernel, header, 0600); err != nil {
		t.Fatal(err)
	}
	profiles := append(avd.DeviceProfiles(), avd.DeviceProfile{ID: avd.DefaultDeviceProfile})
	for _, live := range []string{"1", "2", "999"} {
		for _, p := range profiles {
			for _, named := range []bool{false, true} {
				in := &avd.Instance{Dir: t.TempDir(), Engine: engine.Next, Config: avd.NewIni()}
				in.Config.Set("modavd.deviceProfile", p.ID)
				props := map[string]string{}
				if named {
					in.Config.Set("modavd.gl_renderer", "Adreno (TM) 830")
					props["getprop debug.angle.gl_renderer"] = "Adreno (TM) 830\n"
				}
				props["getprop ro.product.manufacturer; getprop ro.product.brand; getprop ro.product.model"] =
					p.Manufacturer + "\n" + p.Brand + "\n" + p.Model + "\n"
				pushes := 0
				guest := GuestIO{
					Shell: func(cmd string, _ time.Duration) adb.Result {
						switch {
						case cmd == stockModuleProbe(profileSuffix):
							return adb.Result{Out: "installed\nversionCode=" + live + "\n"}
						case cmd == stockModuleProbe(namesSuffix):
							return adb.Result{Out: "installed\nversionCode=" + namesVersion + "\n"}
						case strings.Contains(cmd, "module install "):
							return adb.Result{Out: "MODAVD_MODULE_INSTALLED\n"}
						}
						return adb.Result{}
					},
					ADB: func(time.Duration, ...string) adb.Result { pushes++; return adb.Result{} },
				}
				s := Service{Root: r,
					LinkerIO: func(context.Context, *avd.Instance) *LinkerIO { return &LinkerIO{GuestIO: guest} },
					Shell: func(_ context.Context, _ int, cmd string, _ time.Duration) adb.Result {
						return adb.Result{Out: props[cmd]}
					},
				}
				wantReason, wantPushes, wantCode := "", 0, ""
				switch {
				case p.ID == avd.DefaultDeviceProfile: // The profile module is not looked at.
				case live == "999":
					wantCode = errs.LaunchFailed
				case live == "1" && p.ID == "iqoo-13":
					wantReason, wantPushes = profileRestartReason, 1
				}
				reason, err := s.PrepareStockModules(t.Context(), in, instsettings.Defaults(), StockModules{Profile: true})
				if reason != wantReason || pushes != wantPushes || (err == nil) != (wantCode == "") || err != nil && errs.CodeOf(err) != wantCode {
					t.Errorf("v%s, %s, names %t: reason %q, %d pushes, %v", live, p.ID, named, reason, pushes, err)
				}
			}
		}
	}
}
