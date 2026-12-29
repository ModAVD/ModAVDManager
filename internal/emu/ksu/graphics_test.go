package ksu

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestOpenGLModuleActsOnlyOnItsBoot(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	data, err := openGLZip()
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	prop, err := fs.ReadFile(z, "module.prop")
	if err != nil || len(z.File) != 2 || !strings.HasPrefix(string(prop), "id=modavd_gles\n") {
		t.Fatalf("invalid archive: %s, %v", prop, err)
	}
	script, err := fs.ReadFile(z, "post-fs-data.sh")
	if err != nil {
		t.Fatal(err)
	}
	// Never read /proc/cmdline or write properties on the host.
	body := "record() { printf '%s\\n' \"$*\"; }\n" +
		strings.NewReplacer("$(cat /proc/cmdline)", "$1", "/data/adb/ksu/bin/resetprop", "record").Replace(string(script))
	for args, want := range map[string]string{
		avd.OpenGLBootArg:                       "-n ro.hardware.egl emulation\n",
		"quiet " + avd.OpenGLBootArg + " other": "-n ro.hardware.egl emulation\n",
		"":                                      "",
		"modavd.graphics=vulkan":                "",
		"x" + avd.OpenGLBootArg:                 "",
		avd.OpenGLBootArg + "x":                 "",
	} {
		cmd := exec.Command(sh, "-c", body, "test", args)
		cmd.Dir = t.TempDir()
		if got, err := cmd.CombinedOutput(); err != nil || string(got) != want {
			t.Errorf("%q: %q, want %q: %v", args, got, want, err)
		}
	}
}

// guestModules is a guest with some of the optional modules, by suffix; the rest get installed.
func guestModules(t *testing.T, installed ...string) (s Service, staged *int) {
	t.Helper()
	r := &root.Root{Dir: t.TempDir()}
	kernel := filepath.Join(r.RuntimeSDK(), root.NextSystemImageTarget(), "kernel-ranchu")
	if err := os.MkdirAll(filepath.Dir(kernel), 0o700); err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 0x300)
	copy(header[0x202:], "HdrS")
	binary.LittleEndian.PutUint16(header[0x20e:], 0x40)
	copy(header[0x240:], "6.12.1-android16-test")
	if err := os.WriteFile(kernel, header, 0o600); err != nil {
		t.Fatal(err)
	}
	versions := map[string]string{profileSuffix: profileVersion, namesSuffix: namesVersion, openGLSuffix: openGLVersion}
	staged = new(int)
	guest := GuestIO{
		Shell: func(cmd string, _ time.Duration) adb.Result {
			for suffix, version := range versions {
				if cmd != stockModuleProbe(suffix) {
					continue
				}
				if slices.Contains(installed, suffix) {
					return adb.Result{Out: "installed\nversionCode=" + version + "\n"}
				}
				return adb.Result{Out: "installed\n"}
			}
			return adb.Result{Out: "MODAVD_MODULE_INSTALLED\n"}
		},
		ADB: func(time.Duration, ...string) adb.Result { *staged++; return adb.Result{} },
	}
	pixel8, _ := avd.LookupDeviceProfile("pixel-8")
	return Service{Root: r, Log: logx.New(),
		LinkerIO: func(context.Context, *avd.Instance) *LinkerIO { return &LinkerIO{GuestIO: guest} },
		Shell: func(_ context.Context, _ int, cmd string, _ time.Duration) adb.Result {
			switch cmd {
			case "getprop ro.soc.model":
				return adb.Result{Out: "SM8850\n"}
			case "getprop ro.product.manufacturer; getprop ro.product.brand; getprop ro.product.model":
				return adb.Result{Out: pixel8.Manufacturer + "\n" + pixel8.Brand + "\n" + pixel8.Model + "\n"}
			}
			return adb.Result{Code: 1}
		}}, staged
}

// TestOpenGLSharesTheRestart: however many modules are new, one cold restart brings them all in.
func TestOpenGLSharesTheRestart(t *testing.T) {
	in := &avd.Instance{Dir: t.TempDir(), Engine: engine.Next, Config: avd.NewIni()}
	in.Config.Set("modavd.deviceProfile", "pixel-8")
	in.Config.Set("modavd.soc_model", "SM8850")
	all := StockModules{Profile: true, OpenGL: true}
	for _, tc := range []struct {
		name      string
		modules   StockModules
		installed []string
		staged    int
		reason    string
	}{
		{"all new", all, nil, 3, profileRestartReason},
		{"only OpenGL new", all, []string{profileSuffix, namesSuffix}, 1, profileRestartReason},
		{"all there", all, []string{profileSuffix, namesSuffix, openGLSuffix}, 0, ""},
		// Automatic KernelSU loads OpenGL, not the model and the names, which need next_kernelsu written out.
		{"OpenGL alone", StockModules{OpenGL: true}, nil, 1, profileRestartReason},
		{"OpenGL alone, there", StockModules{OpenGL: true}, []string{openGLSuffix}, 0, ""},
	} {
		s, staged := guestModules(t, tc.installed...)
		reason, err := s.PrepareStockModules(t.Context(), in, instsettings.Defaults(), tc.modules)
		if err != nil || reason != tc.reason || *staged != tc.staged {
			t.Errorf("%s: reason %q, %d staged, %v", tc.name, reason, *staged, err)
		}
	}
}

func TestCheckGraphicsBackend(t *testing.T) {
	for _, tc := range []struct {
		backend, out string
		code         int
		asked, warns bool
	}{
		{"", "angle\n", 0, false, false},
		{"vulkan", "angle\n\n", 0, true, false},
		{"opengl", "emulation\n\n", 0, true, false},
		{"opengl", "angle\n\n", 0, true, true},
		{"opengl", "emulation\nangle\n", 0, true, true}, // the persistent property wins
		{"vulkan", "", 0, true, true},
		{"vulkan", "angle\n", 1, true, true},
	} {
		asked, warned := false, false
		s := Service{Log: logx.New(func(logx.Level, string) { warned = true }),
			Shell: func(context.Context, int, string, time.Duration) adb.Result {
				asked = true
				return adb.Result{Code: tc.code, Out: tc.out}
			}}
		s.CheckGraphicsBackend(t.Context(), &avd.Instance{}, tc.backend)
		if asked != tc.asked || warned != tc.warns {
			t.Errorf("%+v: asked %t, warned %t", tc, asked, warned)
		}
	}
}
