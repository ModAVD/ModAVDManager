package sharedisk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
)

func restoreFixture(t *testing.T, kind string) (Volume, object, string) {
	t.Helper()
	format := "raw"
	if kind == "qcow2" {
		format = kind
	}
	v := testVolume(t, filepath.Join(t.TempDir(), "mas_8.avd"), format)
	expected := seed(t, v, format, false)
	if kind != "flat" {
		v.CopyBase = copyTestSeed
	}
	r := perform(t, v, "clone")
	if kind != "unindexed" && r.Content == "" {
		r = perform(t, v, "verify-shared")
	}
	obj, err := inspect(v.parent(), r.Object)
	mustSwap(t, err)
	if (obj.Seed == "") != (kind == "flat") || (obj.checksum() == "") != (kind == "unindexed") {
		t.Fatalf("wrong fixture: %+v", obj)
	}
	return v, obj, expected
}

func TestVerifyRestored(t *testing.T) {
	for _, kind := range []string{"flat", "raw", "qcow2"} {
		t.Run(kind, func(t *testing.T) {
			v, obj, expected := restoreFixture(t, kind)
			idx, err := regular(obj.path(objectIndex))
			mustSwap(t, err)
			// Cover time loss alone, permission loss alone and both at once.
			for _, name := range []string{objectImage, obj.Seed} {
				if name == "" {
					continue
				}
				path := obj.path(name)
				mustSwap(t, os.Chmod(path, 0600))
				if kind != "raw" {
					mt := time.Unix(1700000000, 0)
					mustSwap(t, os.Chtimes(path, mt, mt))
				}
				if kind == "flat" {
					mustSwap(t, os.Chmod(path, 0400))
				}
			}
			if _, err := Current(v.Overlay); !errors.Is(err, errAttributes) {
				t.Fatal("launch accepted changed attributes", err)
			}
			for _, action := range []string{"shared", "share", "clone", "detach"} {
				if _, err := v.Prepare(t.Context(), action); !errors.Is(err, errAttributes) {
					t.Fatalf("%s accepted changed attributes: %v", action, err)
				}
			}
			r := perform(t, v, "verify-shared")
			if !r.Verified || r.IndexCreated || r.Object != obj.ID || r.Content != obj.checksum() {
				t.Fatalf("index not verified: %+v", r)
			}
			mustSwap(t, unchanged(obj.path(objectIndex), idx))
			if id, err := Current(v.Overlay); err != nil || id != obj.ID {
				t.Fatalf("restored reference: %q %v", id, err)
			}
			perform(t, v, "detach")
			run(t, v, "compare", "-q", "-f", "raw", "-F", "qcow2", expected, v.Overlay)
		})
	}
}

func TestVerifyRestoredEmptyIndexStage(t *testing.T) {
	v, obj, expected := restoreFixture(t, "raw")
	// Simulate a backup after ensureIndex published both files but before
	// it removed its empty directory. Extraction lost time and permissions.
	stage, err := os.MkdirTemp(obj.dir, ".index-")
	mustSwap(t, err)
	image := obj.path(objectImage)
	mustSwap(t, os.Chmod(image, 0600))
	mt := time.Unix(1700000000, 0)
	mustSwap(t, os.Chtimes(image, mt, mt))
	meta, err := regular(obj.path(objectMeta))
	mustSwap(t, err)

	// Even a normal staging filename must block repair if it appears
	// during the scan. Verification must never clean it up.
	path := filepath.Join(stage, objectIndex)
	change := errors.New("hash callback not reached")
	v.Progress = func(step string, n, total int) {
		if step == "hash" && n == total {
			change = os.WriteFile(path, []byte("keep"), 0600)
		}
	}
	if p, err := v.Prepare(t.Context(), "verify-shared"); err == nil {
		p.Close()
		t.Fatal("nonempty stage accepted after hashing")
	}
	mustSwap(t, change)
	mustSwap(t, unchanged(obj.path(objectMeta), meta))
	if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
		t.Fatal("verification changed stage contents", err)
	}
	if st, err := regular(image); err != nil || st.Mode().Perm()&0222 == 0 {
		t.Fatal("failed verification sealed the image", err)
	}

	v.Progress = nil
	mustSwap(t, os.Remove(path))
	r := perform(t, v, "verify-shared")
	if !r.Verified || r.IndexCreated || r.Content != obj.checksum() {
		t.Fatalf("wrong baseline: %+v", r)
	}
	mustSwap(t, directory(stage))
	run(t, v, "compare", "-q", "-f", "raw", "-F", "qcow2", expected, v.Overlay)
	perform(t, v, "share")
	if _, err = os.Lstat(stage); !os.IsNotExist(err) {
		t.Fatal("later sweep did not remove the empty stage", err)
	}
}

func TestRestoredIndexStageNames(t *testing.T) {
	for _, issue := range []string{"unknown", "leading-zero", "regular", "nonempty", "symlink"} {
		t.Run(issue, func(t *testing.T) {
			obj := object{dir: t.TempDir()}
			path := obj.path(".index-1")
			switch issue {
			case "unknown":
				mustSwap(t, os.Mkdir(obj.path(".index-backup"), 0700))
			case "leading-zero":
				mustSwap(t, os.Mkdir(obj.path(".index-01"), 0700))
			case "regular":
				mustSwap(t, os.WriteFile(path, nil, 0600))
			case "nonempty":
				stageFile(t, path, objectMeta)
			case "symlink":
				if err := os.Symlink(t.TempDir(), path); err != nil {
					if runtime.GOOS == "windows" {
						t.Skip(err)
					}
					t.Fatal(err)
				}
			}
			if _, err := obj.indexStages(); err == nil {
				t.Fatal("unexpected stage accepted for repair")
			}
		})
	}
}

func TestVerifyRestoredRefusesUntrustedFiles(t *testing.T) {
	for _, issue := range []string{"unindexed", "index", "data", "extra", "linked", "concurrent", "cancel"} {
		t.Run(issue, func(t *testing.T) {
			if runtime.GOOS == "windows" && issue == "concurrent" {
				t.Skip("Windows denies concurrent writes through the verification handle")
			}
			v, obj, _ := restoreFixture(t, issue)
			meta, err := regular(obj.path(objectMeta))
			mustSwap(t, err)
			seed := obj.path(obj.Seed)
			mustSwap(t, os.Chmod(seed, 0600))
			// Change a visible guest byte but keep length and mtime identical.
			write := func() error {
				f, err := os.OpenFile(seed, os.O_WRONLY, 0)
				if err != nil {
					return err
				}
				_, err = f.WriteAt([]byte{42}, 0)
				if err = errors.Join(err, f.Close()); err != nil {
					return err
				}
				mt := time.Unix(0, obj.SeedModified)
				return os.Chtimes(seed, mt, mt)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var callbackErr error
			switch issue {
			case "index":
				data, err := os.ReadFile(obj.path(objectIndex))
				mustSwap(t, err)
				data[len(data)-1] ^= 1
				mustSwap(t, os.WriteFile(obj.path(objectIndex), data, 0600))
			case "data":
				mustSwap(t, write())
			case "extra":
				mustSwap(t, os.Mkdir(obj.path("unexpected"), 0700))
			case "linked":
				mustSwap(t, os.Link(seed, filepath.Join(v.parent(), "other.img")))
			case "concurrent", "cancel":
				callbackErr = errors.New("hash callback not reached")
				v.Progress = func(step string, n, total int) {
					if step == "hash" && n == total {
						callbackErr = nil
						if issue == "cancel" {
							cancel()
						} else {
							callbackErr = write()
						}
					}
				}
			}
			_, err = v.Prepare(ctx, "verify-shared")
			mustSwap(t, callbackErr)
			if err == nil {
				t.Fatal("untrusted disk passed verification")
			}
			if issue == "unindexed" {
				if !errors.Is(err, errNoBaseline) {
					t.Fatal(err)
				}
				if _, err := os.Lstat(obj.path(objectIndex)); !os.IsNotExist(err) {
					t.Fatal("index created from unverified data", err)
				}
			}
			if (issue == "index" || issue == "data") && !strings.Contains(err.Error(), "checksum") {
				t.Fatal(err)
			}
			if issue == "cancel" && errs.CodeOf(err) != errs.Canceled {
				t.Fatal(err)
			}
			mustSwap(t, unchanged(obj.path(objectMeta), meta))
			st, err := os.Stat(seed)
			mustSwap(t, err)
			if st.Mode().Perm()&0222 == 0 {
				t.Fatal("failed verification sealed the file")
			}
		})
	}
}
