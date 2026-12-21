package clonetree

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/engine"
)

func TestPlanAndCopyExcludeVolatileFiles(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, name := range []string{"disk.img", "instance.lock", "hardware-qemu.ini"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte("disk"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c := Copier{SparseCopy: func(context.Context, string, string, int64, []byte, func(int64)) (bool, error) { return false, nil }}
	files, need, err := c.Plan(t.Context(), src, engine.Spec{}, "")
	if err != nil || len(files) != 1 || need != 4 {
		t.Fatalf("files=%v size=%d err=%v", files, need, err)
	}
	wrote, err := c.Copy(t.Context(), 3, src, dst, files, need, nil)
	if err != nil || wrote != 4 {
		t.Fatalf("wrote=%d err=%v", wrote, err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "disk.img"))
	if err != nil || string(got) != "disk" {
		t.Fatalf("%s %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "instance.lock")); !os.IsNotExist(err) {
		t.Fatal("source lock should not be copied")
	}
}
