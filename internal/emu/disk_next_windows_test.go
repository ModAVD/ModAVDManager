//go:build windows

package emu

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/win"
)

const nextDiskFakeEnv = "MODAVD_TEST_NEXT_DISK"

type nextDiskFakeRequest struct {
	Allocated   int64
	Log         string
	CompactCase string
}

// The copy of this test binary at <sdk>\emulator\qemu-img.exe answers check
// like the shared SDK qemu-img the new engine uses (the engine directory has
// none of its own).
func init() {
	if req := os.Getenv(nextDiskFakeEnv); req != "" && strings.EqualFold(filepath.Base(os.Args[0]), "qemu-img.exe") {
		os.Exit(nextDiskFakeChild(req))
	}
}

func nextDiskFakeChild(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 90
	}
	var req nextDiskFakeRequest
	if json.Unmarshal(b, &req) != nil || len(os.Args) < 2 {
		return 91
	}
	if req.Log != "" {
		f, err := os.OpenFile(req.Log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return 92
		}
		fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
		f.Close()
	}
	if req.CompactCase != "" {
		return nextCompactChild(req.CompactCase, os.Args[1:])
	}
	switch os.Args[1] {
	case "check":
		json.NewEncoder(os.Stdout).Encode(map[string]any{
			"format": "qcow2", "check-errors": 0, "corruptions": 0,
			"total-clusters": 1024, "allocated-clusters": req.Allocated,
		})
	default:
		return 93
	}
	return 0
}

// writeQcow2TestImage writes the first cluster of a qcow2 image with the given
// virtual size and cluster bits (the header fields DiskInfo reads).
func writeQcow2TestImage(t *testing.T, path string, virtual int64, clusterBits uint32) {
	t.Helper()
	b := make([]byte, 1<<16)
	binary.BigEndian.PutUint32(b[0:], 0x514649fb)
	binary.BigEndian.PutUint32(b[4:], 3)
	binary.BigEndian.PutUint32(b[20:], clusterBits)
	binary.BigEndian.PutUint64(b[24:], uint64(virtual))
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// noQemuProcesses keeps the real process scan (another root's running
// emulator) out of these tests.
func noQemuProcesses(t *testing.T) {
	t.Helper()
	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{} }
	t.Cleanup(func() { qemuScan = saved })
}

// nextDiskManager is a fresh root with instance 3 marked as the new engine and
// a fake shared SDK qemu-img. It returns the instance index and the fake's log.
func nextDiskManager(t *testing.T) (*Manager, int, string) {
	t.Helper()
	noQemuProcesses(t)
	m := New(managerTestRoot(t, 3), nil)
	copyTestExe(t, filepath.Join(m.Root.RuntimeSDK(), "emulator", "qemu-img.exe"))
	markInstanceEngine(t, m, 3, engine.Next)
	log := filepath.Join(m.Root.Dir, "qemu-img.log")
	req := filepath.Join(m.Root.Dir, "next-disk-request.json")
	b, err := json.Marshal(nextDiskFakeRequest{Allocated: 4, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(req, b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(nextDiskFakeEnv, req)
	return m, 3, log
}

// TestDiskInfoNextEngine: info reads the new engine's own qcow2 layer, reports
// its sparse attribute and the sparse raw backing, and runs the shared
// qemu-img check on that layer.
func TestDiskInfoNextEngine(t *testing.T) {
	m, i, log := nextDiskManager(t)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(in.Dir, "userdata.img.qcow2")
	writeQcow2TestImage(t, overlay, 64<<30, 16)
	backing := filepath.Join(in.Dir, "userdata.img")
	const backingBytes = 8 << 20
	occupied := sparseTestFile(t, backing, backingBytes, map[int64][]byte{0: []byte("ext4 superblock")})
	if occupied >= uint64(backingBytes/4) {
		t.Fatalf("the backing is not sparse: %d of %d", occupied, backingBytes)
	}

	res, err := m.DiskInfo(context.Background(), i)
	if err != nil {
		t.Fatal(err)
	}
	if res.Overlay != overlay || res.LogicalBytes != 64<<30 || res.ClusterBytes != 1<<16 {
		t.Fatalf("overlay report = %+v", res)
	}
	if res.OnDiskBytes == nil || res.Sparse == nil || *res.Sparse {
		t.Fatalf("overlay host report = %+v, want an allocated, non-sparse file", res)
	}
	if res.Backing == nil || res.Backing.Path != backing || res.Backing.LogicalBytes != backingBytes {
		t.Fatalf("backing = %+v", res.Backing)
	}
	if res.Backing.Sparse == nil || !*res.Backing.Sparse || res.Backing.OnDiskBytes == nil || *res.Backing.OnDiskBytes >= backingBytes/4 {
		t.Fatalf("backing host report = %+v, want a sparse file", res.Backing)
	}
	if res.AllocatedBytes == nil || *res.AllocatedBytes != 4<<16 {
		t.Fatalf("allocated = %v, want 4 clusters of 64 KiB", res.AllocatedBytes)
	}
	if res.ReclaimableBytes == nil {
		t.Fatal("reclaimable not set although both sizes are known")
	}
	lines, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	check := "check --output=json " + overlay
	if !strings.Contains(string(lines), check) || strings.Contains(string(lines), userdataOverlay) {
		t.Fatalf("qemu-img calls = %q, want %q on the shared SDK qemu-img", lines, check)
	}
}

// TestDiskInfoNextEngineOwnFiles: info names the new engine's files, not the
// classic pair: a missing layer is reported by its own path.
func TestDiskInfoNextEngineOwnFiles(t *testing.T) {
	m, i, _ := nextDiskManager(t)
	_, err := m.DiskInfo(context.Background(), i)
	if errs.CodeOf(err) != errs.NotFound || !strings.Contains(err.Error(), "userdata.img.qcow2") ||
		strings.Contains(err.Error(), "userdata-qemu.img.qcow2") {
		t.Fatalf("err = %v, want not found for userdata.img.qcow2", err)
	}
}

// TestDiskInfoNextEngineWithoutBacking: the layer is still reported when the
// raw backing is gone; the missing sizes are omitted with a warning, not zero.
func TestDiskInfoNextEngineWithoutBacking(t *testing.T) {
	m, i, log := nextDiskManager(t)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	writeQcow2TestImage(t, filepath.Join(in.Dir, "userdata.img.qcow2"), 64<<30, 16)
	res, err := m.DiskInfo(context.Background(), i)
	if err != nil {
		t.Fatal(err)
	}
	if res.Backing == nil || res.Backing.OnDiskBytes != nil || res.Backing.Sparse != nil ||
		!strings.Contains(strings.Join(res.Warnings, " "), "读不到数据盘文件") {
		t.Fatalf("backing = %+v, warnings %q", res.Backing, res.Warnings)
	}
	if b, err := os.ReadFile(log); err != nil || len(b) == 0 {
		t.Fatalf("qemu-img did not run on the layer: %q %v", b, err)
	}
}

// TestDiskInfoClassicUnchanged: the classic engine reads its classic pair and
// gets none of E1's new fields, even when new-engine files sit next to them.
func TestDiskInfoClassicUnchanged(t *testing.T) {
	noQemuProcesses(t)
	m := New(managerTestRoot(t, 3), nil)
	in, err := m.instance(3)
	if err != nil {
		t.Fatal(err)
	}
	writeQcow2TestImage(t, filepath.Join(in.Dir, userdataOverlay), 8<<30, 16)
	sparseTestFile(t, filepath.Join(in.Dir, "userdata.img"), 4<<20, map[int64][]byte{0: []byte("x")})
	// Hold the start lock: info reports the readable sizes and stops before qemu-img.
	l, _, err := win.TryLock(m.lockPath(3, "start"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Unlock()
	res, err := m.DiskInfo(context.Background(), 3)
	if err != nil {
		t.Fatal(err)
	}
	if res.Overlay != filepath.Join(in.Dir, userdataOverlay) || res.LogicalBytes != 8<<30 ||
		res.OnDiskBytes == nil || res.Sparse != nil || res.Backing != nil {
		t.Fatalf("classic report = %+v", res)
	}
	b, err := json.Marshal(res)
	if err != nil || strings.Contains(string(b), `"sparse"`) || strings.Contains(string(b), `"backing"`) {
		t.Fatalf("classic JSON = %s, %v", b, err)
	}
}

// TestDiskInfoUnknownEngineRefused: an engine value this version does not know
// is refused before any file is read.
func TestDiskInfoUnknownEngineRefused(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	markInstanceEngine(t, m, 3, engine.Kind("bogus"))
	if _, err := m.DiskInfo(context.Background(), 3); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("err = %v, want unsupported", err)
	}
}
