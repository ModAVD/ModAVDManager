//go:build linux

package guestctl

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"modavd/internal/preinit"
)

func TestAddKeyTo(t *testing.T) {
	dir := t.TempDir()
	path, a, b := filepath.Join(dir, "adb_keys"), testKey(1), testKey(2)
	mode := func(fd int) error { return unix.Fchmod(fd, 0o640) }
	check := func(want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%v, %d bytes, want %d", err, len(got), len(want))
		}
		if names, _ := os.ReadDir(dir); len(names) != 1 {
			t.Errorf("left behind: %v", names)
		}
	}
	os.WriteFile(path+".modavd", []byte("cut off"), 0o600)
	for i, want := range []bool{true, false} {
		if added, err := addKeyTo(path, a, mode); err != nil || added != want {
			t.Fatalf("round %d: %v %v", i, added, err)
		}
		check(a + "\n")
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode())
	}
	// Without its owner and label the file would lock everyone out.
	if _, err := addKeyTo(path, b, func(int) error { return errors.New("no label") }); err == nil {
		t.Error("no error")
	}
	check(a + "\n")
}

func TestEnv(t *testing.T) {
	root, key := t.TempDir(), testKey(1)
	if env := Env(root); env != nil {
		t.Errorf("no file: %q", env)
	}
	os.WriteFile(filepath.Join(root, preinit.ADBKeyFile), []byte("x\nLD_PRELOAD=y"), 0o600)
	if env := Env(root); env != nil {
		t.Errorf("no key: %q", env)
	}
	os.WriteFile(filepath.Join(root, preinit.ADBKeyFile), []byte(key), 0o600)
	if env := Env(root); len(env) != 1 || env[0] != adbKeyEnv+"="+key {
		t.Errorf("%q", env)
	}
}
