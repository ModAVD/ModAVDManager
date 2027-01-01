package sharedisk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRawBackingIsReadOnly(t *testing.T) {
	for _, tc := range []string{"matching", "different", "flat", "private-copy", "canceled", "out-of-space", "retained"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			local := filepath.Join(dir, "userdata.img")
			mustSwap(t, os.WriteFile(local, []byte("abcd"), 0600))
			obj := object{Seed: "userdata.img", SeedLength: 4, dir: filepath.Join(dir, poolName, "seed")}
			mustSwap(t, os.MkdirAll(obj.dir, 0700))
			candidate := obj.path(obj.Seed)
			data := "abcd"
			if tc != "matching" {
				data = "abcz"
			}
			mustSwap(t, os.WriteFile(candidate, []byte(data), 0600))
			mustSwap(t, sealFile(candidate))
			if tc == "flat" {
				obj.Seed = ""
			}
			v := Volume{Local: local, CopyBase: copyTestSeed, Free: func(string) (uint64, error) { return 4 << 30, nil }}
			if tc == "private-copy" || tc == "retained" {
				v.Local = filepath.Join(dir, "source", "userdata.img")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc == "canceled" {
				cancel()
			}
			if tc == "out-of-space" {
				v.Free = func(string) (uint64, error) { return 0, nil }
			}
			path, release, err := v.rawBacking(ctx, obj, local, 1<<20)
			if tc == "canceled" || tc == "out-of-space" {
				if err == nil || tc == "canceled" && !errors.Is(err, context.Canceled) {
					t.Fatalf("expected refusal: %v", err)
				}
			} else {
				mustSwap(t, err)
				if path == local {
					t.Fatal("rebase on writable target")
				}
				info, err := regular(path)
				mustSwap(t, err)
				if info.Mode().Perm()&0222 != 0 {
					t.Fatal("temporary backing is writable")
				}
				b, err := os.ReadFile(path)
				mustSwap(t, err)
				if string(b) != "abcd" {
					t.Fatal("same name and size but different raw bytes")
				}
				if path != candidate {
					if tc == "retained" {
						extra := filepath.Join(filepath.Dir(path), "unexpected")
						mustSwap(t, os.WriteFile(extra, nil, 0600))
						if release() == nil {
							t.Fatal("retained stage not reported")
						}
						mustSwap(t, os.Remove(extra))
					}
					mustSwap(t, release())
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Fatalf("left temporary copy: %v", err)
					}
				}
			}
			fi, err := regular(local)
			mustSwap(t, err)
			if fi.Mode().Perm()&0200 == 0 {
				t.Fatal("changed original attributes")
			}
			fi, err = regular(candidate)
			mustSwap(t, err)
			if fi.Mode().Perm()&0200 != 0 {
				t.Fatal("unsealed shared seed")
			}
		})
	}
}
