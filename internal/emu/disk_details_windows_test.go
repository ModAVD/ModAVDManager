//go:build windows

package emu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/win"
)

const detailsSlowEnv = "MODAVD_TEST_DISK_DETAILS_SLOW"

// A copy of this test executable at <sdk>\emulator\qemu-img.exe that must never be called by the web details read:
// it leaves a marker and then blocks like a slow `qemu-img check`.
func init() {
	if marker := os.Getenv(detailsSlowEnv); marker != "" && strings.EqualFold(filepath.Base(os.Args[0]), "qemu-img.exe") {
		if err := os.WriteFile(marker, []byte("qemu-img ran"), 0o600); err != nil {
			os.Exit(90)
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
}

// detailsPrompt asserts the read returned well before the slow fake check could have: a full check with a 30 s
// qemu-img would take far longer.
func detailsPrompt(t *testing.T, begin time.Time) {
	t.Helper()
	if elapsed := time.Since(begin); elapsed >= 5*time.Second {
		t.Fatalf("details took %v: it waited for a disk check", elapsed)
	}
}

// TestDiskDetailsDoesNotRunQemuImg: with a qemu-img that would block for 30 seconds, the details read returns the
// header and host sizes at once and never starts it.
func TestDiskDetailsDoesNotRunQemuImg(t *testing.T) {
	noQemuProcesses(t)
	m := New(managerTestRoot(t, 3), nil)
	in, err := m.instance(3)
	if err != nil {
		t.Fatal(err)
	}
	writeQcow2TestImage(t, filepath.Join(in.Dir, userdataOverlay), 8<<30, 16)
	copyTestExe(t, filepath.Join(m.Root.RuntimeSDK(), "emulator", "qemu-img.exe"))
	marker := filepath.Join(m.Root.Dir, "qemu-img-ran")
	t.Setenv(detailsSlowEnv, marker)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	begin := time.Now()
	res, err := m.DiskDetails(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	detailsPrompt(t, begin)
	if res.LogicalBytes != 8<<30 || res.OnDiskBytes == nil || res.Sparse == nil || *res.Sparse {
		t.Fatalf("details = %+v", res)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("qemu-img ran: %v", err)
	}
}

// TestDiskDetailsWithoutQemuImg: a root without qemu-img still gets the details; only the CLI's full check needs it.
func TestDiskDetailsWithoutQemuImg(t *testing.T) {
	noQemuProcesses(t)
	m := New(managerTestRoot(t, 3), nil)
	in, err := m.instance(3)
	if err != nil {
		t.Fatal(err)
	}
	writeQcow2TestImage(t, filepath.Join(in.Dir, userdataOverlay), 8<<30, 16)

	begin := time.Now()
	res, err := m.DiskDetails(context.Background(), 3)
	if err != nil {
		t.Fatal(err)
	}
	detailsPrompt(t, begin)
	if res.LogicalBytes != 8<<30 || res.OnDiskBytes == nil || len(res.Warnings) != 0 {
		t.Fatalf("details without qemu-img = %+v", res)
	}
}

// TestDiskDetailsNoStartLock: a held start lock (a boot in progress) neither delays nor changes the details read.
// The CLI's DiskInfo is the one that reports it and skips the check (TestDiskInfoLockFallback,
// TestDiskInfoClassicUnchanged).
func TestDiskDetailsNoStartLock(t *testing.T) {
	noQemuProcesses(t)
	m := New(managerTestRoot(t, 3), nil)
	in, err := m.instance(3)
	if err != nil {
		t.Fatal(err)
	}
	writeQcow2TestImage(t, filepath.Join(in.Dir, userdataOverlay), 8<<30, 16)
	l, _, err := win.TryLock(m.lockPath(3, "start"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	begin := time.Now()
	res, err := m.DiskDetails(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	detailsPrompt(t, begin)
	if res.LogicalBytes != 8<<30 || res.OnDiskBytes == nil || len(res.Warnings) != 0 {
		t.Fatalf("details with the start lock held = %+v", res)
	}
}

// TestDiskDetailsNextEngine: the new engine's layer and its raw backing are reported like DiskInfo does, without
// running the check.
func TestDiskDetailsNextEngine(t *testing.T) {
	m, i, _ := nextDiskManager(t)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	writeQcow2TestImage(t, filepath.Join(in.Dir, "userdata.img.qcow2"), 64<<30, 16)
	backing := filepath.Join(in.Dir, "userdata.img")
	sparseTestFile(t, backing, 8<<20, map[int64][]byte{0: []byte("ext4 superblock")})

	begin := time.Now()
	res, err := m.DiskDetails(context.Background(), i)
	if err != nil {
		t.Fatal(err)
	}
	detailsPrompt(t, begin)
	if res.LogicalBytes != 64<<30 || res.Backing == nil || res.Backing.Path != backing ||
		res.Backing.Sparse == nil || !*res.Backing.Sparse || res.Backing.OnDiskBytes == nil {
		t.Fatalf("details = %+v (backing %+v)", res, res.Backing)
	}
}
