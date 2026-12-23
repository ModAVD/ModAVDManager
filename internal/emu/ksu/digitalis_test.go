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
)

func TestDigitalisArchive(t *testing.T) {
	dir := t.TempDir()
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
	if _, err := loadDigitalis(dir, DigitalisDigest); err == nil {
		t.Fatal("accepted an unknown manifest")
	}
	bundle, err := loadDigitalis(dir, digest)
	if err != nil {
		t.Fatal(err)
	}
	write(digitalisLibrary, "modified")
	if _, err := loadDigitalis(dir, digest); err == nil {
		t.Fatal("accepted a changed file")
	}
	data, err := bundle.archive()
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"module.prop": digitalisProperties, "post-fs-data.sh": digitalisPostFS,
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
	if !strings.Contains(digitalisPostFS, contract.NextDigitalisBootArg+DigitalisDigest) {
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
		restart, err := ensureStockModule(guest, kernelsu.Profile{}, "", nil, probe, digitalisVersion, func() ([]byte, error) {
			t.Fatal("unexpected module replacement")
			return nil, nil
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
