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
