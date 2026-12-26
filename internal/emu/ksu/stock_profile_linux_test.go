//go:build linux

package ksu

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise only the read-only probe body against a fake module directory.
// No Android tools or elevated permissions are needed.
func TestProfileProbeOnDisk(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ksud"), []byte{}, 0700); err != nil {
		t.Fatal(err)
	}
	body := strings.TrimSuffix(strings.TrimPrefix(stockModuleProbe(profileSuffix), "su 0 sh -c '"), "'")
	body = strings.ReplaceAll(body, "/data/adb/", "./")
	run := func(want string, ok bool) {
		t.Helper()
		cmd := exec.Command("sh", "-c", body)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if (err == nil) != ok || (ok && string(out) != want) {
			t.Fatalf("probe output %q, err %v, want %q, success %v", out, err, want, ok)
		}
	}
	run("installed\n", true)
	live := filepath.Join(dir, "modules", profileModuleID)
	if err := os.MkdirAll(live, 0700); err != nil {
		t.Fatal(err)
	}
	run("", false)
	props := filepath.Join(live, "module.prop")
	if err := os.WriteFile(props, []byte("name=broken\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("", false)
	if err := os.WriteFile(props, []byte(profileProperties), 0600); err != nil {
		t.Fatal(err)
	}
	run("installed\nversionCode="+profileVersion+"\n", true)
	if err := os.WriteFile(filepath.Join(live, "disable"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	run("", false)
}
