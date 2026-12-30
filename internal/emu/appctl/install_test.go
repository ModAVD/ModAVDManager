package appctl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/errs"
)

func TestCheckAPKPath(t *testing.T) {
	dir := t.TempDir()
	apk := filepath.Join(dir, "Game.APK")
	if err := os.WriteFile(apk, []byte("PK"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := checkAPKPath(`"`+apk+`"`, false); err != nil || got != apk {
		t.Fatalf("checkAPKPath(%q) = %q, %v", apk, got, err)
	}
	for _, bad := range []string{"", "   ", filepath.Join(dir, "missing.apk"), filepath.Join(dir, "a.xapk"), dir + `\sub.apk`} {
		if _, err := checkAPKPath(bad, false); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("checkAPKPath(%q) = %v", bad, err)
		}
	}
	sub := filepath.Join(dir, "d.apk")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := checkAPKPath(sub, true); errs.CodeOf(err) != errs.InvalidArgument || !strings.Contains(err.Error(), "不是普通文件") {
		t.Errorf("directory .apk accepted: %v", err)
	}
}

func TestResultLine(t *testing.T) {
	if got := resultLine("Performing Streamed Install\r\nSuccess\r\n\r\n"); got != "Success" {
		t.Errorf("got %q", got)
	}
	if got := resultLine("  \n"); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestInstallNewRejectsLinkedAPK(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "game.apk")
	if err := os.WriteFile(file, []byte("PK"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "linked.apk")
	if err := os.Symlink(file, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	reject := func() {
		t.Helper()
		if _, err := checkAPKPath(link, true); errs.CodeOf(err) != errs.InvalidArgument ||
			!strings.Contains(err.Error(), "符号链接") || errs.OutputOf(err) != link {
			t.Fatalf("unexpected first-install link diagnostic: %v", err)
		}
	}
	reject()
	if _, err := checkAPKPath(link, false); err != nil {
		t.Fatalf("legacy symlink rejected: %v", err)
	}
	if args, err := installArgs(link, ""); err != nil || len(args) != 3 || args[1] != "-r" || args[2] != link {
		t.Fatalf("legacy install: %v %v", args, err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	reject()
}

func TestRejectedPackageDistinguishesOtherInstallerFailures(t *testing.T) {
	for _, out := range []string{
		"INSTALL_FAILED_INVALID_APK: base.apk version code 2 inconsistent with 1",
		"INSTALL_FAILED_INVALID_APK: split.apk package com.test inconsistent with com.one",
		"INSTALL_FAILED_INVALID_APK: base.apk specified package com.test.beta inconsistent with com.one",
		"INSTALL_FAILED_INVALID_APK: base.apk signatures inconsistent with other.apk\n specified package com.test inconsistent with com.one",
		"INSTALL_FAILED_INTERNAL_ERROR: base.apk specified package com.test inconsistent with com.one",
	} {
		if rejectedPackage(out, "com.test") {
			t.Errorf("incorrect package_mismatch: %q", out)
		}
	}
}
