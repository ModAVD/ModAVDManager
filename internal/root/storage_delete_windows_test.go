//go:build windows && amd64

package root

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestRemoveStorageBusyFile(t *testing.T) {
	for _, scenario := range []string{"held", "new owner", "replaced file", "finalizing"} {
		t.Run(scenario, func(t *testing.T) {
			r := newRoot(t)
			dir := filepath.Join(t.TempDir(), AvdName(1)+".avd")
			config := filepath.Join(dir, "config.ini")
			ini := filepath.Join(r.AvdHome(), AvdName(1)+".ini")
			marker := filepath.Join(dir, StorageOwner)
			data := filepath.Join(dir, "userdata.img")
			writeFile(t, config, []byte("config"))
			writeFile(t, ini, []byte("path="+dir))
			writeFile(t, data, []byte("disk"))
			if err := r.RegisterStorage(1, dir); err != nil {
				t.Fatal(err)
			}
			held := data
			if scenario == "finalizing" {
				held = marker
			}
			f, err := os.Open(held)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			synctest.Test(t, func(t *testing.T) {
				if scenario != "held" {
					// Change the fixture inside the first retry delay.
					time.AfterFunc(10*time.Millisecond, func() {
						if err := f.Close(); err != nil {
							t.Error(err)
						}
						switch scenario {
						case "new owner":
							for _, path := range []string{marker, r.StorageRecord(1)} {
								if err := os.Remove(path); err != nil {
									t.Error(err)
								}
							}
							if err := r.RegisterStorage(1, dir); err != nil {
								t.Error(err)
							}
						case "replaced file":
							if err := os.Rename(data, data+".old"); err != nil {
								t.Error(err)
							}
							fallthrough
						case "finalizing":
							if err := os.WriteFile(data, []byte("new"), 0600); err != nil {
								t.Error(err)
							}
						}
					})
				}
				start := time.Now()
				if err := r.RemoveStorage(1, dir); err == nil {
					t.Fatal("deleted a busy or changed instance")
				}
				if scenario == "held" && time.Since(start) != 1260*time.Millisecond {
					t.Fatalf("unexpected backoff: %s", time.Since(start))
				}
			})
			for _, path := range []string{data, ini, r.StorageRecord(1)} {
				if _, err := os.Lstat(path); err != nil {
					t.Fatalf("unexpected removal: %v", err)
				}
			}
			if scenario == "finalizing" {
				if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("finalizing marker still present: %v", err)
				}
				if _, err := r.ResolveInstanceDir(1); err == nil {
					t.Fatal("opened a finalizing instance")
				}
			} else {
				for _, path := range []string{marker, config} {
					if _, err := os.Stat(path); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

func TestPublishStorageRecord(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".mas_1.storage.json")
	if err := writeStorageRecord(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := writeStorageRecord(path, []byte("second")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("conflicting record: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "first" {
		t.Fatalf("overwrote record: %q, %v", data, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("left temporary file: %v, %v", entries, err)
	}
}
