//go:build darwin && cgo

package macos

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDisplayInstallation(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(base, "ModAVD", "NextDisplay")
	key := sha256.Sum256([]byte(root))
	record := filepath.Join(private, hex.EncodeToString(key[:])+".pair")
	mkdir := func(p string) {
		t.Helper()
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, data string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(p, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	mkdir(private)
	bundle := filepath.Join(root, "NextDisplay.app")
	mkdir(bundle)
	hash := []string{strings.Repeat("1", 40), strings.Repeat("2", 40), strings.Repeat("3", 40), strings.Repeat("4", 40)}
	pins := strings.Join(hash, "\n") + "\n"
	for _, entry := range []struct {
		name  string
		index int
	}{{"tools/modavd", 0}, {"tools/modavd-manager", 2}, {"ModAVD.app/Contents/MacOS/ModAVD", 3}} {
		exe := filepath.Join(root, entry.name)
		mkdir(filepath.Dir(exe))
		write(exe, "test", 0700)
		d, pin, err := installedDisplay(exe)
		if err != nil || d.bundle != bundle || d.approved != "" || pin != "" || d.pin != "" {
			t.Errorf("Developer ID layout for %s: %v", entry.name, err)
		}
		write(record, pins, 0600)
		d, pin, err = installedDisplay(exe)
		if err != nil || d.approved != pins || pin != hash[entry.index] || d.pin != hash[1] || d.manifest != "" {
			t.Errorf("local layout for %s: %v", entry.name, err)
		}
		library := strings.Repeat("f", 40)
		write(record, pins+library+"\n", 0600)
		d, pin, err = installedDisplay(exe)
		if err != nil || d.approved != pins || pin != hash[entry.index] || d.extrasPin != library {
			t.Errorf("optional extras pin leaked into display manifest for %s: %v", entry.name, err)
		}
		if err := os.Remove(record); err != nil {
			t.Fatal(err)
		}
	}
	reject := func(p string) {
		t.Helper()
		if _, _, err := installedDisplay(p); err == nil {
			t.Fatal("accepted unsafe display binding")
		}
	}
	exe := filepath.Join(root, "tools", "modavd")
	for _, bad := range []string{"tools/modavd", root + "/ModAVD", root + "/tools/../tools/modavd", root + "/tools/renamed"} {
		reject(bad)
	}
	for _, bad := range []string{pins[:82], pins + "\n", pins[:163], strings.Replace(pins, hash[2], hash[1], 1), "A" + pins[1:]} {
		write(record, bad, 0600)
		reject(exe)
	}
	write(record, pins, 0600)
	if err := os.Chmod(record, 0644); err != nil {
		t.Fatal(err)
	}
	reject(exe)
	if err := os.Rename(record, record+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(record+".old", record); err != nil {
		t.Fatal(err)
	}
	reject(exe)
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(bundle, bundle+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bundle+".real", bundle); err != nil {
		t.Fatal(err)
	}
	reject(exe)
}

func TestStageDisplayManifest(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := strings.Repeat("1", 40) + "\n" + strings.Repeat("2", 40) + "\n" + strings.Repeat("3", 40) + "\n" + strings.Repeat("4", 40) + "\n"
	for _, replace := range []bool{false, true} {
		label, remove, err := stageDisplayManifest(dir, data)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(dir, "mv.peer."+label)
		buf, err := os.ReadFile(name)
		if err != nil || len(label) != 16 || string(buf) != data {
			t.Fatal("staging")
		}
		if replace {
			if err := os.Rename(name, name+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, []byte("other"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		remove()
		if replace {
			if buf, err := os.ReadFile(name); err != nil || string(buf) != "other" {
				t.Fatal("removed replacement")
			}
		} else if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Fatal("leaked approval")
		}
	}
}
