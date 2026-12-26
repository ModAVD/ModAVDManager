package ksu

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"io/fs"
	"os/exec"
	"strings"
	"testing"

	"modavd/internal/avd"
)

func TestDeviceNamesInWindowsModule(t *testing.T) {
	if NextModuleVersion < 15 {
		t.Fatalf("NextModuleVersion = %d, want >= 15", NextModuleVersion)
	}
	_, script := NextModuleScripts(LinkerAliasRecord{}, nil, nil)
	if strings.Count(script, nextDeviceNamesScript) != 1 {
		t.Fatal("post-fs-data.sh does not carry the device names hook once")
	}
}

func TestDeviceNamesHook(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	data, err := namesZip()
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	prop, err := fs.ReadFile(z, "module.prop")
	if err != nil || len(z.File) != 2 || !strings.HasPrefix(string(prop), "id=modavd_device_names\n") {
		t.Fatalf("invalid archive: %s, %v", prop, err)
	}
	script, err := fs.ReadFile(z, "post-fs-data.sh")
	if err != nil {
		t.Fatal(err)
	}
	// Substitute all guest operations. Never read /proc/cmdline or write properties on the host.
	body := strings.NewReplacer("$(cat /proc/cmdline)", "$1", "$(getprop ro.hardware.egl)", "$2", "/data/adb/ksu/bin/resetprop", "record", "/system/bin/base64", "base64").Replace(string(script))
	// The settings of the hook end with it: the rest of the Windows module's script goes on after it.
	body += "case $- in *f*) echo leaked ;; esac\n"
	body = "record() { test \"$#\" = 3 && test \"$1\" = -n || exit 1; printf '%s=%s\\n' \"$2\" \"$3\"; }\n" + body
	names := avd.DeviceNamePresets()["oneplus-15"]
	flags := names.BootArgs()
	const cpu = "ro.soc.manufacturer=QTI\nro.soc.model=SM8850\n"
	const gpu = "debug.angle.gl_vendor=Qualcomm\ndebug.angle.gl_renderer=Adreno (TM) 840\n"
	for _, tc := range []struct{ args, egl, want string }{
		{"quiet" + flags + " extra", "angle", cpu + gpu}, {flags, "emulation", cpu},
		{(avd.DeviceNames{GLRenderer: names.GLRenderer}).BootArgs(), "angle", "debug.angle.gl_renderer=Adreno (TM) 840\n"},
		{"modavd.model=oneplus-15", "angle", ""}, {"", "angle", ""},
		{"xmodavd.gl_vendor=VGVzdA== modavd.unknown=VGVzdA==", "angle", ""},
		{"modavd.gl_vendor=" + base64.StdEncoding.EncodeToString([]byte("name;other")), "angle", ""},
	} {
		cmd := exec.Command(sh, "-c", body, "test", tc.args, tc.egl)
		cmd.Dir = t.TempDir()
		if got, err := cmd.Output(); err != nil || string(got) != tc.want {
			t.Fatalf("args %q driver %q output %q: %v", tc.args, tc.egl, got, err)
		}
	}
}
