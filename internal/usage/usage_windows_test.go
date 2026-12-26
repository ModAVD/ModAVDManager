// Copyright 2026 jinghero

package usage

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestJunctionRoot(t *testing.T) {
	dir := testutil.TempDir(t)
	fixture(t, dir, "target/data")
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", "link", "target")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
	got, err := Scan(t.Context(), &root.Root{Dir: filepath.Join(dir, "link")})
	if got != nil || err == nil || !strings.Contains(err.Error(), "当前文件夹是链接") {
		t.Fatalf("junction root: %+v %v", got, err)
	}
}

func TestExternalStorageUsage(t *testing.T) {
	r := &root.Root{Dir: testutil.TempDir(t)}
	fixture(t, r.Dir, "avd/mas_1.ini")
	parent := testutil.TempDir(t)
	dir := filepath.Join(parent, "mas_1.avd")
	fixture(t, dir, "userdata-qemu.img")
	if err := r.RegisterStorage(1, dir); err != nil {
		t.Fatal(err)
	}
	got, err := Scan(t.Context(), r)
	if err != nil || !got.ExternalInstances || len(got.Instances) != 1 || got.Instances[0].Index != 1 || got.InstancesBytes == 0 {
		t.Fatalf("external usage: %+v %v", got, err)
	}
	fixture(t, parent, "unrelated.img")
	again, err := Scan(t.Context(), r)
	if err != nil || got.TotalBytes != again.TotalBytes {
		t.Fatalf("counted unrelated data: %+v %v", again, err)
	}
}
