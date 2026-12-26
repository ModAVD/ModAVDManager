//go:build windows && amd64

package window

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/root"
)

func registrationFixture(t *testing.T, external bool) (*root.Root, *avd.Instance, string) {
	t.Helper()
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.AvdHome(), 0755); err != nil {
		t.Fatal(err)
	}
	in := &avd.Instance{Index: 2, Name: root.AvdName(2), Dir: r.DefaultInstanceDir(2), Engine: engine.Next, Config: avd.NewIni()}
	reg := avd.NewIni()
	reg.Set("avd.ini.encoding", "UTF-8")
	if external {
		in.Dir = filepath.Join(t.TempDir(), "other folder", in.Name+".avd")
		reg.Set(root.ExternalStorageKey, "true")
	} else {
		reg.Set("path.rel", filepath.Join(root.AvdDir, in.Name+".avd"))
	}
	if err := os.MkdirAll(in.Dir, 0755); err != nil {
		t.Fatal(err)
	}
	if external {
		if err := r.RegisterStorage(in.Index, in.Dir); err != nil {
			t.Fatal(err)
		}
	}
	reg.Set("path", in.Dir)
	reg.Set("target", "android-37.0")
	if err := avd.WriteIni(avd.IniPath(r, in.Index), reg); err != nil {
		t.Fatal(err)
	}
	return r, in, filepath.Join(filepath.Dir(in.Dir), in.Name+".ini")
}

func registrationBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWindowRegistration(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		r, in, path := registrationFixture(t, false)
		before := registrationBytes(t, path)
		cleanup, err := prepareWindowRegistration(r, in)
		if err != nil || cleanup != nil || !bytes.Equal(before, registrationBytes(t, path)) {
			t.Fatalf("changed default registration: %v", err)
		}
	})
	t.Run("external", func(t *testing.T) {
		r, in, path := registrationFixture(t, true)
		local := avd.IniPath(r, in.Index)
		before := registrationBytes(t, local)
		cleanup, err := prepareWindowRegistration(r, in)
		if err != nil || cleanup == nil {
			t.Fatalf("prepare: %v", err)
		}
		reg, readErr := avd.ReadIni(path)
		renameErr := os.Rename(path, path+".old")
		if err := cleanup(); err != nil {
			t.Fatal(err)
		}
		if renameErr == nil {
			t.Fatal("window registration could be replaced during startup")
		}
		if _, relative := reg.Get("path.rel"); readErr != nil || relative || reg.Value("path") != in.Dir || reg.Value("target") != "android-37.0" {
			t.Fatalf("window registration: %+v, %v", reg, readErr)
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("window registration left behind: %v", err)
		}
		if dir, err := r.ResolveInstanceDir(in.Index); err != nil || dir != in.Dir || !bytes.Equal(before, registrationBytes(t, local)) {
			t.Fatalf("changed original registration or ownership: %v", err)
		}
	})
}

func TestWindowRegistrationOccupied(t *testing.T) {
	for _, kind := range []string{"file", "link", "broken-link"} {
		t.Run(kind, func(t *testing.T) {
			r, in, path := registrationFixture(t, true)
			target := path
			if kind != "file" {
				target = filepath.Join(t.TempDir(), "other.ini")
				if err := os.Symlink(target, path); err != nil {
					t.Skipf("cannot create symlink: %v", err)
				}
			}
			if kind != "broken-link" {
				if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cleanup, err := prepareWindowRegistration(r, in)
			if err == nil || cleanup != nil {
				t.Fatalf("accepted occupied path: %v", err)
			}
			if kind != "file" {
				if dest, err := os.Readlink(path); err != nil || dest != target {
					t.Fatalf("changed link: %q, %v", dest, err)
				}
			}
			if kind == "broken-link" {
				if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("created link target: %v", err)
				}
			} else if string(registrationBytes(t, target)) != "keep" {
				t.Fatal("overwrote existing data")
			}
		})
	}
}

func TestWindowRegistrationMismatch(t *testing.T) {
	for _, kind := range []string{"owner", "path", "path.rel", "target", root.ExternalStorageKey} {
		t.Run(kind, func(t *testing.T) {
			r, in, path := registrationFixture(t, true)
			local := avd.IniPath(r, in.Index)
			owner := filepath.Join(in.Dir, root.StorageOwner)
			if kind == "owner" {
				if err := os.WriteFile(owner, []byte("foreign"), 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				reg, err := avd.ReadIni(local)
				if err != nil {
					t.Fatal(err)
				}
				reg.Set(kind, map[string]string{"path": t.TempDir(), "path.rel": "avd/other.avd", "target": "android-34", root.ExternalStorageKey: "false"}[kind])
				if err := avd.WriteIni(local, reg); err != nil {
					t.Fatal(err)
				}
			}
			before, marker := registrationBytes(t, local), registrationBytes(t, owner)
			cleanup, err := prepareWindowRegistration(r, in)
			if err == nil || cleanup != nil {
				t.Fatalf("accepted conflicting registration: %v", err)
			}
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) || !bytes.Equal(before, registrationBytes(t, local)) || !bytes.Equal(marker, registrationBytes(t, owner)) {
				t.Fatal("modified files after failed verification")
			}
		})
	}
}

func TestWindowRegistrationCleanupWaitsForReader(t *testing.T) {
	r, in, path := registrationFixture(t, true)
	release, err := prepareWindowRegistration(r, in)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(path)
	if err != nil {
		release()
		t.Fatal(err)
	}
	defer reader.Close()
	synctest.Test(t, func(t *testing.T) {
		time.AfterFunc(150*time.Millisecond, func() { reader.Close() })
		if err := release(); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary registration still present: %v", err)
	}
}

func TestWindowRegistrationCleanupKeepsReplacement(t *testing.T) {
	// Simulate a replacement between closing the startup handle and cleanup.
	// A file at the same path is not ours, even if byte-identical.
	path := filepath.Join(t.TempDir(), "mas_2.ini")
	data := []byte("target=android-37.0\n")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	original, err := file.Stat()
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := removeWindowRegistration(path, original, "other"); err == nil || !bytes.Equal(data, registrationBytes(t, path)) {
		t.Fatal("cleanup removed a modified file")
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeWindowRegistration(path, original, string(data)); err == nil || !bytes.Equal(data, registrationBytes(t, path)) {
		t.Fatal("cleanup changed a replacement file")
	}
}
