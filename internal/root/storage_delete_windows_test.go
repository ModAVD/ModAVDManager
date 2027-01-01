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

func TestLocalStorageChangesDuringRetry(t *testing.T) {
	for _, change := range []string{"replaced data", "new file", "replaced config", "new owner", "changed registration"} {
		t.Run(change, func(t *testing.T) {
			r := newRoot(t)
			dir := r.DefaultInstanceDir(1)
			ini := filepath.Join(r.AvdHome(), "mas_1.ini")
			config, data := filepath.Join(dir, "config.ini"), filepath.Join(dir, "userdata.img")
			writeFile(t, ini, []byte("path="+dir+"\npath.rel=avd/mas_1.avd\n"))
			writeFile(t, config, []byte("config"))
			writeFile(t, data, []byte("disk"))
			if err := r.UpdateInstanceMeta(1, nil); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(data)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			keep := data
			synctest.Test(t, func(t *testing.T) {
				time.AfterFunc(10*time.Millisecond, func() {
					if err := f.Close(); err != nil {
						t.Error(err)
					}
					switch change {
					case "replaced data":
						if err := os.Rename(data, data+".old"); err != nil {
							t.Error(err)
						}
						if err := os.WriteFile(data, []byte("new"), 0600); err != nil {
							t.Error(err)
						}
					case "new file":
						keep = filepath.Join(dir, "new")
						if err := os.WriteFile(keep, []byte("new"), 0600); err != nil {
							t.Error(err)
						}
					case "replaced config":
						keep = config
						if err := os.Rename(config, dir+".old-config"); err != nil {
							t.Error(err)
						}
						if err := os.WriteFile(config, []byte("new"), 0600); err != nil {
							t.Error(err)
						}
					case "new owner":
						if err := os.WriteFile(filepath.Join(dir, StorageOwner), []byte("owner"), 0600); err != nil {
							t.Error(err)
						}
					case "changed registration":
						if err := os.WriteFile(ini, []byte("path="+dir+"\npath.rel=avd/mas_1.avd\nextra=1\n"), 0600); err != nil {
							t.Error(err)
						}
					}
				})
				if handled, err := r.RemoveRegisteredLocal(1); !handled || err == nil {
					t.Fatalf("accepted a changed instance: handled=%t err=%v", handled, err)
				}
			})
			for _, p := range []string{config, keep, ini} {
				if _, err := os.Stat(p); err != nil {
					t.Fatalf("lost %s: %v", p, err)
				}
			}
			if !r.HasInstanceMeta(1) || r.LocalRemovalID(1) != "" {
				t.Fatal("unexpected registration or recovery state")
			}
		})
	}
}

func TestStorageDeleteNewFilesDuringRetry(t *testing.T) {
	for _, mode := range []string{"nested", "last config"} {
		t.Run(mode, func(t *testing.T) {
			r := newRoot(t)
			dir := r.DefaultInstanceDir(1)
			ini := filepath.Join(r.AvdHome(), "mas_1.ini")
			config := filepath.Join(dir, "config.ini")
			writeFile(t, ini, []byte("path="+dir+"\npath.rel=avd/mas_1.avd\n"))
			writeFile(t, config, []byte("config"))
			if err := r.UpdateInstanceMeta(1, nil); err != nil {
				t.Fatal(err)
			}
			busy := config
			if mode == "nested" {
				busy = filepath.Join(dir, "logs", "open")
				writeFile(t, busy, []byte("log"))
			}
			f, err := os.Open(busy)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			fresh := filepath.Join(filepath.Dir(busy), "new")
			synctest.Test(t, func(t *testing.T) {
				time.AfterFunc(10*time.Millisecond, func() {
					if err := os.WriteFile(fresh, []byte("new data"), 0600); err != nil {
						t.Error(err)
					}
					if err := f.Close(); err != nil {
						t.Error(err)
					}
				})
				if handled, err := r.RemoveRegisteredLocal(1); !handled || err == nil {
					t.Fatalf("accepted new file: handled=%t err=%v", handled, err)
				}
			})
			id, err := r.DeletePendingID(1, dir)
			if string(readFile(t, fresh)) != "new data" || string(readFile(t, config)) != "config" ||
				!r.HasInstanceMeta(1) || err != nil || id == "" || r.LocalRemovalID(1) != "" {
				t.Fatal("lost the new file, config or the interrupted-delete state")
			}
			// A lost registration cannot downgrade a pending delete to a
			// legacy recursive removal of everything in the directory.
			if err := os.Remove(ini); err != nil {
				t.Fatal(err)
			}
			if handled, err := r.RemoveRegisteredLocal(1); !handled || err == nil || string(readFile(t, fresh)) != "new data" {
				t.Fatalf("lost registration: handled=%t err=%v", handled, err)
			}
		})
	}
}

func TestStorageRollbackKeepsEarlierSettings(t *testing.T) {
	r, dir, _ := interruptedStorage(t, false)
	if err := r.UpdateInstanceMeta(1, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.RollbackStorage(1, dir); err != nil {
		t.Fatal(err)
	}
	if !r.HasInstanceMeta(1) {
		t.Fatal("rollback removed existing settings")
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
