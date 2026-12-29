//go:build windows

package emu

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/root"
)

func TestExternalStorageIndexCollisions(t *testing.T) {
	m, _, src := cloneTestSetup(t)
	saved := hostDiskFree
	hostDiskFree = func(string) (uint64, error) { return 1 << 40, nil }
	t.Cleanup(func() { hostDiskFree = saved })
	parent := t.TempDir()
	free, err := m.FreeIndexes(4)
	if err != nil {
		t.Fatal(err)
	}
	// Both a directory and a file can occupy a name. A higher-numbered
	// leftover must not move the first choice past lower free slots.
	conflict := filepath.Join(parent, root.AvdName(free[0])+".avd", "keep")
	other := filepath.Join(parent, root.AvdName(free[2])+".avd")
	writeTestFile(t, conflict, "untouched")
	writeTestFile(t, other, "untouched")
	want := []int{free[1], free[3]}
	if got, err := m.FreeIndexesAt(2, parent); err != nil || !slices.Equal(got, want) {
		t.Fatalf("external batch: %v %v, want %v", got, err, want)
	}
	if got, err := m.FreeIndexes(4); err != nil || !slices.Equal(got, free) {
		t.Fatalf("default batch: %v %v, want %v", got, err, free)
	}
	req := CreateRequest{Engine: engine.Next, filesOnly: true, Index: &free[0], StorageDir: parent}
	if _, err := m.Create(t.Context(), req); errs.CodeOf(err) != errs.AlreadyExists {
		t.Fatalf("explicit index: %v", err)
	}
	req.Index = nil
	if in, err := m.Create(t.Context(), req); err != nil || in.Index != free[1] {
		t.Fatalf("automatic create: %+v %v", in, err)
	}
	if res, err := m.Clone(t.Context(), src.Index, CloneRequest{StorageDir: parent}); err != nil || res.Instance.Index != free[3] {
		t.Fatalf("automatic clone: %+v %v", res, err)
	}
	for _, p := range []string{conflict, other} {
		if got, err := os.ReadFile(p); err != nil || string(got) != "untouched" {
			t.Errorf("existing file changed: %s: %q %v", p, got, err)
		}
	}
}

// A concurrent explicit create must not tell the user to delete an active copy.
func TestCreateDuringCloneReportsBusy(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	dst, err := m.FreeIndex()
	if err != nil {
		t.Fatal(err)
	}
	reached := false
	var during error
	copied, err := m.Clone(t.Context(), 0, CloneRequest{Title: "copy", Progress: func(Progress) {
		if reached {
			return
		}
		reached = true
		if !m.creationAttempt().Held(dst) || !fileOrDirExists(avd.Dir(m.Root, dst)) {
			t.Error("test did not reach locked copy target")
		}
		_, during = m.Create(t.Context(), CreateRequest{Engine: engine.Next, filesOnly: true, Index: &dst})
	}})
	if err != nil || copied == nil || copied.Instance.Index != dst || !reached {
		t.Fatalf("copy: %+v %v", copied, err)
	}
	if errs.CodeOf(during) != errs.Busy || strings.Contains(errs.As(during).Advice, "delete") {
		t.Errorf("create while clone holds destination: %v", during)
	}
	_, after := m.Create(t.Context(), CreateRequest{Engine: engine.Next, filesOnly: true, Index: &dst})
	if errs.CodeOf(after) != errs.AlreadyExists || strings.Contains(errs.As(after).Advice, "delete") {
		t.Fatalf("registered copy: %v", after)
	}
}
