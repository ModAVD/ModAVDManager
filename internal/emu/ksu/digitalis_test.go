package ksu

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/kernelsu"
	"modavd/internal/root"
)

func TestDigitalisArchive(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	dir := PlayDigitalisDir(r.EngineEmulatorDir())
	write := func(name, value string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	manifest := ""
	for _, name := range []string{digitalisLibrary, digitalisRunner} {
		write(name, name)
		manifest += fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(name)), name)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(manifest)))
	write("SHA256SUMS", manifest)
	write("system/bin/extra", "not listed")
	write("post-fs-data.sh", "untrusted")
	stock := StockModules{Digitalis: true}
	got, err := stock.CheckDigitalis(r)
	if err != nil || got != digest {
		t.Fatalf("digest %q, err %v", got, err)
	}
	write("SHA256SUMS", manifest+"broken line\n")
	if _, err := loadDigitalis(r, dir, true); err == nil {
		t.Fatal("accepted malformed manifest")
	}
	write("SHA256SUMS", manifest)
	write(digitalisLibrary, "modified")
	if _, err := loadDigitalis(r, dir, true); err == nil {
		t.Fatal("accepted a changed file")
	}
	data, err := stock.bundle.archive()
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"module.prop": digitalisProperties("custom"), "post-fs-data.sh": digitalisPostFS(digest),
		"boot-completed.sh": digitalisCompleted, "payload/SHA256SUMS": manifest,
		"payload/" + digitalisLibrary: digitalisLibrary, "payload/" + digitalisRunner: digitalisRunner,
	}
	if len(archive.File) != len(want) {
		t.Fatalf("unexpected archive contents: %v", archive.File)
	}
	for path, expected := range want {
		value, err := fs.ReadFile(archive, path)
		if err != nil || string(value) != expected {
			t.Errorf("unexpected content of %s: %v", path, err)
		}
	}
	if !strings.Contains(digitalisPostFS(digest), contract.NextDigitalisBootArg+got) || !strings.Contains(digitalisPostFS(digest), got+"  SHA256SUMS") {
		t.Fatal("missing boot selection")
	}
}

func TestDigitalisProbe(t *testing.T) {
	probe := stockModuleProbe(digitalisSuffix)
	for _, tc := range []struct {
		output          string
		code            int
		restart, failed bool
	}{
		{"installed\nversionCode=1", 0, false, false},
		{"installed\n" + NextPendingMarker + "\nversionCode=1", 0, true, false},
		{"installed\nversionCode=2", 0, false, true},
		{"installed\nversionCode=1\ndisabled", 0, false, true},
		{"installed\nversionCode=1\nremoved", 0, false, true},
		{"installed\nversionCode=1", 1, false, true},
	} {
		guest := GuestIO{Shell: func(command string, _ time.Duration) adb.Result {
			if command != probe || !strings.Contains(command, NextModuleDir+digitalisSuffix) || strings.Contains(command, profileModuleID) {
				t.Fatalf("unexpected probe: %q", command)
			}
			return adb.Result{Code: tc.code, Out: tc.output}
		}}
		restart, err := ensureStockModule(guest, kernelsu.Profile{}, "", nil, stockModuleSpec{
			suffix: digitalisSuffix, version: digitalisVersion,
			archive: func() ([]byte, error) {
				t.Fatal("unexpected module replacement")
				return nil, nil
			},
		})
		if restart != tc.restart || (err != nil) != tc.failed {
			t.Fatalf("probe %q returned restart=%t err=%v", tc.output, restart, err)
		}
	}
}

func TestDigitalisVerifiesBothPaths(t *testing.T) {
	bundle := digitalisBundle{library: "expected", runner: "runner"}
	for _, tc := range []struct {
		output string
		code   int
		valid  bool
	}{
		{"expected  lib\nrunner  bin", 0, true},
		{"expected  lib\nrunner  bin", 1, false},
		{"other  lib\nrunner  bin", 0, false},
		{"expected  lib\nother  bin", 0, false},
		{"", 0, false},
	} {
		guest := GuestIO{Shell: func(command string, _ time.Duration) adb.Result {
			if !strings.Contains(command, "pidof zygote64") || !strings.Contains(command, stockRunner) {
				t.Fatal(command)
			}
			return adb.Result{Code: tc.code, Out: tc.output}
		}}
		if err := bundle.verify(guest); (err == nil) != tc.valid {
			t.Fatalf("verification of %q returned %v", tc.output, err)
		}
	}
}

func TestDigitalisManifestFormat(t *testing.T) {
	hash := strings.Repeat("a", 64)
	line := func(name string) string { return hash + "  " + name + "\n" }
	valid := line("system/A_b-1@+.so")
	if !validDigitalisManifest(valid + line("system/lib/file")) {
		t.Fatal("valid manifest rejected")
	}
	for _, tc := range []struct{ name, data string }{
		{"empty", ""}, {"missing LF", strings.TrimSuffix(valid, "\n")}, {"CRLF", strings.TrimSuffix(valid, "\n") + "\r\n"}, {"blank line", valid + "\n"},
		{"short hash", valid[1:]}, {"long hash", "a" + valid}, {"uppercase", "A" + valid[1:]}, {"nonhex", "g" + valid[1:]},
		{"one space", hash + " system/a\n"}, {"three spaces", hash + "   system/a\n"}, {"tab", hash + "\t system/a\n"},
		{"prefix", line("vendor/a")}, {"absolute", line("/system/a")}, {"backslash", line("system/a\\b")}, {"space", line("system/a b")}, {"symbol", line("system/a$")}, {"unicode", line("system/é")},
		{"empty segment", line("system/a//b")}, {"trailing slash", line("system/a/")}, {"dot", line("system/./a")}, {"parent", line("system/a/../b")},
		{"duplicate", valid + valid}, {"folded", valid + strings.ToLower(valid)}, {"file first", line("system/A") + line("system/a/b/c")}, {"directory first", line("system/A/b/c") + line("system/a")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if validDigitalisManifest(tc.data) {
				t.Fatal("accepted invalid manifest")
			}
		})
	}
}

func TestDigitalisStockReplacement(t *testing.T) {
	_, _, d := playTestComponent(t)
	module := func(sum string) string { return "versionCode=1\n" + sum + "  payload/SHA256SUMS\n" }
	current, old := module(d.Digest), module(strings.Repeat("0", 64))
	pending := NextPendingMarker + "\n"
	for _, tc := range []struct {
		name, output    string
		installs        int
		restart, failed bool
	}{
		{"same", current, 0, false, false},
		{"changed", old, 1, true, false},
		{"pending old", current + pending + old, 1, true, false},
		{"pending current", old + pending + current, 0, true, false},
		{"disabled", old + "disabled", 0, false, true},
		{"removed", old + "removed", 0, false, true},
		{"partial", "versionCode=1", 0, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installs := 0
			guest := GuestIO{
				ADB: func(_ time.Duration, args ...string) adb.Result {
					if args[0] != "push" {
						t.Fatal(args)
					}
					return adb.Result{}
				},
				Shell: func(cmd string, _ time.Duration) adb.Result {
					switch {
					case cmd == stockModuleProbe(digitalisSuffix):
						if !strings.Contains(cmd, "sha256sum payload/SHA256SUMS") {
							t.Fatal(cmd)
						}
						return adb.Result{Out: "installed\n" + tc.output}
					case cmd == digitalisCheck:
						return adb.Result{Out: d.library + "  lib\n" + d.runner + "  bin"}
					case strings.Contains(cmd, "ksud module install"):
						installs++
						return adb.Result{Out: "MODAVD_MODULE_INSTALLED"}
					}
					return adb.Result{}
				}}
			restart, err := d.ensureDigitalis(guest, kernelsu.Profile{}, "", nil)
			if restart != tc.restart || (err != nil) != tc.failed || installs != tc.installs {
				t.Fatalf("restart=%t installs=%d err=%v", restart, installs, err)
			}
		})
	}
}
