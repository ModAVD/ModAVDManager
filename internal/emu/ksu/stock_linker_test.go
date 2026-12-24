package ksu

import (
	"archive/zip"
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/guestpatch"
)

func TestStockLinkerZip(t *testing.T) {
	alias := []byte("linker copy")
	rec := LinkerAliasRecord{OrigSHA256: strings.Repeat("a", 64), FixSHA256: guestpatch.SHA256Hex(alias)}
	if _, err := linkerZip(rec, []byte("damaged")); err == nil {
		t.Fatal("accepted an incorrect alias")
	}
	data, err := linkerZip(rec, alias)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(z.File) != 3 {
		t.Fatalf("unexpected payload count %d", len(z.File))
	}
	read := func(name string) string {
		b, err := fs.ReadFile(z, name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if !strings.HasPrefix(read("module.prop"), "id=modavd_linker\n") || read("linker64.alias") != string(alias) {
		t.Fatal("incorrect module identity or payload")
	}
	hook := read("post-fs-data.sh")
	for _, required := range []string{" " + contract.NextLinkerBootArg + " ", "*) exit 0", rec.OrigSHA256, rec.FixSHA256, "mount -o bind"} {
		if !strings.Contains(hook, required) {
			t.Errorf("missing %q", required)
		}
	}
	for _, unwanted := range []string{"@ALIAS@", "@ORIG@", "bind_cpuinfo", "resetprop", "load_balloon"} {
		if strings.Contains(hook, unwanted) {
			t.Errorf("unexpected %q", unwanted)
		}
	}
	if strings.Index(hook, "*) exit 0") > strings.Index(hook, "mount -o bind") || strings.Contains(NextPostFS, contract.NextLinkerBootArg) {
		t.Fatal("boot guard is missing or affects the full module")
	}
}

func TestStockLinkerVerifyBeforeReady(t *testing.T) {
	copyBytes := []byte("patched")
	orig := strings.Repeat("a", 64)
	fix := guestpatch.SHA256Hex(copyBytes)
	current := "versionCode=" + linkerVersion + "\noriginal=" + orig + "\nalias=" + fix + "\n" + fix + "  linker64.alias\n"
	pending := NextPendingMarker + "\n"
	for _, tc := range []struct {
		name, probe, visible, zygote string
		code                         int
		restart, wantErr             bool
	}{
		{"mounted", current, fix, fix, 0, false, false},
		{"wrong namespace", current, fix, orig, 0, false, true},
		{"not mounted", current, orig, orig, 0, false, true},
		{"pending", pending + current, orig, "", 0, true, false},
		{"bad pending", pending + "versionCode=1\n", orig, "", 0, false, true},
		{"disabled", "disabled\n" + current, orig, "", 0, false, true},
		{"unknown version", "versionCode=99\n", orig, "", 0, false, true},
		{"failed probe", "", orig, "", 1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fx := &LinkerIO{Cache: filepath.Join(dir, "linker64.alias"), Record: filepath.Join(dir, "record.json")}
			path := PlayAliasCache(fx.Cache, orig)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, copyBytes, 0600); err != nil {
				t.Fatal(err)
			}
			if err := WriteLinkerAliasRecord(fx.Record, LinkerAliasRecord{OrigSHA256: orig, FixSHA256: fix}); err != nil {
				t.Fatal(err)
			}
			fx.Shell = func(cmd string, _ time.Duration) adb.Result {
				switch {
				case cmd == stockLinkerProbe:
					return adb.Result{Out: "installed\n" + tc.probe, Code: tc.code}
				case cmd == linkerStateScript:
					return adb.Result{Out: "orig=" + tc.visible + "\n"}
				case strings.Contains(cmd, "pidof zygote64") && tc.zygote != "":
					return adb.Result{Out: tc.zygote + "  linker64\n"}
				}
				t.Fatalf("unexpected guest command %q", cmd)
				return adb.Result{}
			}
			service := Service{LinkerIO: func(context.Context, *avd.Instance) *LinkerIO { return fx }}
			restart, err := service.EnsureStockLinker(t.Context(), &avd.Instance{})
			if restart != tc.restart || (err != nil) != tc.wantErr {
				t.Fatalf("restart=%v err=%v", restart, err)
			}
		})
	}
}
