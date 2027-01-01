//go:build windows && amd64

package root

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"modavd/internal/errs"
	"modavd/internal/testutil"
)

func TestStorageForgetOfflineErrors(t *testing.T) {
	for err, want := range map[error]bool{
		windows.ERROR_PATH_NOT_FOUND:    true,
		windows.ERROR_INVALID_DRIVE:     true,
		windows.ERROR_NOT_READY:         true,
		windows.ERROR_ACCESS_DENIED:     false,
		windows.ERROR_SHARING_VIOLATION: false,
	} {
		if storageVolumeOffline(&os.PathError{Op: "lstat", Err: err}) != want {
			t.Errorf("offline for %v: want %v", err, want)
		}
	}
}

func interruptedStorage(t *testing.T, removing bool) (*Root, string, string) {
	t.Helper()
	r := newRoot(t)
	dir := filepath.Join(testutil.TempDir(t), "external", AvdName(1)+".avd")
	ini := filepath.Join(r.AvdHome(), AvdName(1)+".ini")
	for _, path := range []string{dir, r.AvdHome()} {
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.RegisterStorage(1, dir); err != nil {
		t.Fatal(err)
	}
	if !removing {
		// RegisterStorage precedes both the copy and publication of the INI.
		writeFile(t, filepath.Join(dir, "payload"), []byte("partial"))
		writeFile(t, r.MetadataPath(), []byte(`{"instances":{"2":{}}}`))
		return r, dir, ini
	}
	writeFile(t, ini, []byte("path="+dir+"\n"+ExternalStorageKey+"=true\n"))
	writeFile(t, r.MetadataPath(), []byte(`{"instances":{"1":{"engine":"next"},"2":{}}}`))
	rec := readForgetRecord(t, r)
	rec.Removing = true
	writeForgetRecord(t, r, rec)
	if err := os.Remove(filepath.Join(dir, StorageOwner)); err != nil {
		t.Fatal(err)
	}
	return r, dir, ini
}

func readForgetRecord(t *testing.T, r *Root) storageForget {
	t.Helper()
	var rec storageForget
	data, err := os.ReadFile(r.StorageRecord(1))
	if err != nil || json.Unmarshal(data, &rec) != nil {
		t.Fatalf("bad storage record %q: %v", data, err)
	}
	return rec
}

func writeForgetRecord(t *testing.T, r *Root, rec storageForget) {
	t.Helper()
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, r.StorageRecord(1), data)
}

func TestStorageForgetRetainsDeleteRetry(t *testing.T) {
	r, dir, _ := interruptedStorage(t, true)
	if _, err := r.PrepareStorageForget(t.Context(), 1); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("accepted existing unmarked directory: %v", err)
	}
	if err := r.RemoveStorage(1, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("delete retry: %v", err)
	}
}

func TestStorageForgetCopyBeforeFirstInstance(t *testing.T) {
	r, dir, _ := interruptedStorage(t, false)
	writeFile(t, r.MetadataPath(), []byte(`{}`))
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	commit, err := r.PrepareStorageForget(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := commit(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(r.StorageRecord(1)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("storage record: %v", err)
	}
}

func TestStorageForgetInterrupted(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		removing, parent, lostINI bool
	}{
		{"removed directory", true, false, false},
		{"removed parent", true, true, false},
		{"removed INI", true, false, true},
		{"unfinished copy", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, dir, ini := interruptedStorage(t, tc.removing)
			if tc.lostINI {
				if err := os.Remove(ini); err != nil {
					t.Fatal(err)
				}
			}
			missing := dir
			if tc.parent {
				missing = filepath.Dir(dir)
			}
			if err := os.Rename(missing, missing+".away"); err != nil {
				t.Fatal(err)
			}
			commit, err := r.PrepareStorageForget(t.Context(), 1)
			if err != nil {
				t.Fatal(err)
			}
			busy := errors.New("cleanup interrupted")
			if err := commit(func() error { return busy }); !errors.Is(err, busy) {
				t.Fatalf("cleanup: %v", err)
			}
			if rec := readForgetRecord(t, r); rec.Removing || !rec.Forgetting || r.HasInstanceMeta(1) {
				t.Fatalf("wrong pending state: %+v", rec)
			}
			if err := os.Rename(missing+".away", missing); err != nil {
				t.Fatal(err)
			}
			if _, err := r.ResolveDeleteDir(1); err == nil {
				t.Fatal("pending forget allowed external deletion")
			}
			retry, err := r.PrepareStorageForget(t.Context(), 1)
			if err != nil {
				t.Fatal(err)
			}
			if err := retry(func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{ini, r.StorageRecord(1)} {
				if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("registration remains at %s: %v", path, err)
				}
			}
			if !r.HasInstanceMeta(2) {
				t.Fatal("lost other instance")
			}
			if _, err := os.Stat(dir); err != nil {
				t.Fatal(err)
			}
			if !tc.removing {
				if b, err := os.ReadFile(filepath.Join(dir, "payload")); err != nil || string(b) != "partial" {
					t.Fatalf("copy changed: %q %v", b, err)
				}
				if _, err := os.Stat(filepath.Join(dir, StorageOwner)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestStorageForgetInterruptedGuards(t *testing.T) {
	for _, tc := range []struct {
		name     string
		removing bool
	}{
		{"wrong root", false},
		{"damaged record", false},
		{"local conflict", false},
		{"redirected parent", false},
		{"metadata alone", false},
		{"published copy", false},
		{"wrong engine", true},
		{"changed INI", true},
		{"directory returned", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, dir, ini := interruptedStorage(t, tc.removing)
			if err := os.Rename(dir, dir+".away"); err != nil {
				t.Fatal(err)
			}
			commit, err := r.PrepareStorageForget(t.Context(), 1)
			if err != nil {
				t.Fatal(err)
			}
			rec := readForgetRecord(t, r)
			switch tc.name {
			case "wrong root":
				rec.Root = testutil.TempDir(t)
				writeForgetRecord(t, r, rec)
			case "damaged record":
				rec.Identity = "invalid"
				writeForgetRecord(t, r, rec)
			case "local conflict":
				if err := os.Mkdir(r.DefaultInstanceDir(1), 0755); err != nil {
					t.Fatal(err)
				}
			case "redirected parent":
				parent := filepath.Dir(dir)
				if err := os.Rename(parent, parent+".away"); err != nil {
					t.Fatal(err)
				}
				target := testutil.TempDir(t)
				if err := os.Symlink(target, parent); err != nil {
					if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
						t.Skip(err)
					}
					t.Fatal(err)
				}
				// Remove the symlink before TempDir cleanup deletes its target.
				t.Cleanup(func() {
					if got, err := os.Readlink(parent); err != nil || got != target {
						t.Errorf("parent symlink changed: got %q, want %q: %v", got, target, err)
						return
					}
					if err := os.Remove(parent); err != nil {
						t.Errorf("remove parent symlink: %v", err)
					}
				})
			case "metadata alone", "published copy":
				writeFile(t, r.MetadataPath(), []byte(`{"instances":{"1":{"engine":"next"}}}`))
				if tc.name == "published copy" {
					writeFile(t, ini, []byte("path="+dir+"\n"+ExternalStorageKey+"=true\n"))
				}
			case "wrong engine":
				writeFile(t, r.MetadataPath(), []byte(`{"instances":{"1":{"engine":"classic"}}}`))
			case "changed INI":
				writeFile(t, ini, []byte("path="+dir+".away\n"+ExternalStorageKey+"=true\n"))
			case "directory returned":
				if err := os.Rename(dir+".away", dir); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name != "published copy" {
				if _, err := r.PrepareStorageForget(t.Context(), 1); errs.CodeOf(err) != errs.NotReady {
					t.Fatalf("accepted unsafe state: %v", err)
				}
			}
			if err := commit(func() error { return errors.New("unexpected cleanup") }); errs.CodeOf(err) != errs.NotReady {
				t.Fatalf("accepted change after confirmation: %v", err)
			}
			if got := readForgetRecord(t, r); got != rec {
				t.Fatalf("changed registration: %+v", got)
			}
		})
	}
}
