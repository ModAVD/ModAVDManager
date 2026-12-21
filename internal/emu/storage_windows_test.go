package emu

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/root"
)

func TestExternalStorageClone(t *testing.T) {
	m, fake, i, src, imageDir := nextCloneSetup(t)
	parent := t.TempDir()
	base := filepath.Join(imageDir, "encryptionkey.img")
	writeTestFile(t, base, "raw")
	rel, err := filepath.Rel(src, base)
	if err != nil {
		t.Fatal(err)
	}
	const key = "encryptionkey.img.qcow2"
	fake.backing[key] = rel
	writeTestFile(t, filepath.Join(src, key), "key overlay")
	writeTestFile(t, filepath.Join(src, root.StorageOwner), "do not copy")
	res, err := m.Clone(context.Background(), i, CloneRequest{StorageDir: parent})
	if err != nil {
		t.Fatal(err)
	}
	dst := res.Instance
	if filepath.Dir(dst.Path) != parent || dst.Path != avd.Dir(m.Root, dst.Index) {
		t.Fatalf("wrong destination: %s", dst.Path)
	}
	if calls := fake.ran("rebase"); len(calls) != 1 {
		t.Fatalf("relative key backing was not updated for the new parent: %v", calls)
	}
	reg, err := avd.ReadIni(avd.IniPath(m.Root, dst.Index))
	if err != nil || reg.Value("path") != dst.Path || reg.Value("path.rel") != "" {
		t.Fatalf("bad registration: %v %v", reg, err)
	}
	if _, err := m.instance(i); err != nil {
		t.Fatal(err)
	}
}

func TestExternalStorageCancelClone(t *testing.T) {
	m, _, i, _, _ := nextCloneSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	parent := t.TempDir()
	dst, err := m.FreeIndex()
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Clone(ctx, i, CloneRequest{StorageDir: parent, Progress: func(p Progress) {
		if p.Done == 1000 {
			cancel()
		}
	}})
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("cancel: %v", err)
	}
	if files, err := os.ReadDir(parent); err != nil || len(files) != 0 {
		t.Fatalf("leftover files: %v %v", files, err)
	}
	for _, file := range []string{avd.IniPath(m.Root, dst), m.Root.StorageRecord(dst)} {
		if _, err := os.Lstat(file); !os.IsNotExist(err) {
			t.Fatalf("leftover registration: %s", file)
		}
	}
	if _, err := m.instance(i); err != nil {
		t.Fatal(err)
	}
}
