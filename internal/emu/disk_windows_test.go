//go:build windows

// 合并自：autogrow_windows_test.go、datagrow_next_windows_test.go、disk_busy_info_windows_test.go、disk_combined_windows_test.go、disk_damage_integration_windows_test.go、disk_details_windows_test.go、disk_engine_gate_windows_test.go、disk_integration_test.go、disk_links_windows_test.go、disk_next_windows_test.go、qemu_errors_windows_test.go、qemu_img_job_windows_test.go、reclaim_test.go、syncio_test.go、launch_backing_windows_test.go

package emu

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/clonetree"
	"modavd/internal/emu/contract"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/emu/hostlaunch"
	emureclaim "modavd/internal/emu/reclaim"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"modavd/internal/win"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// ==================== autogrow_windows_test.go ====================
const gb = int64(1) << 30

// diskTestManager is a Manager on a fresh root (opsTestManager: nothing runs, nothing outside the test directory is
// read) whose host free space is hostFree and whose data disk files take 3 GB each on the host.
func diskTestManager(t *testing.T, hostFree uint64) *Manager {
	t.Helper()
	m, _ := opsTestManager(t)
	savedFree, savedAlloc := hostDiskFree, hostAllocated
	inRoot := func(path string) {
		if !strings.HasPrefix(path, m.Root.Dir) {
			t.Errorf("host asked about %s, outside the test root", path)
		}
	}
	hostDiskFree = func(path string) (uint64, error) { inRoot(path); return hostFree, nil }
	hostAllocated = func(path string) (uint64, error) {
		inRoot(path)
		if filepath.Base(path) == userdataOverlay {
			return 3 << 30, nil
		}
		return 0, errors.New("not there")
	}
	t.Cleanup(func() { hostDiskFree, hostAllocated = savedFree, savedAlloc })
	return m
}

func createFiles(t *testing.T, m *Manager, dataGB *int) int {
	t.Helper()
	created, err := m.Create(context.Background(), CreateRequest{filesOnly: true, DataPartitionGB: dataGB, NoBridge: true})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	return created.Index
}

func configuredGB(t *testing.T, m *Manager, i int) int {
	t.Helper()
	in, err := avd.Get(m.Root, i)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := in.DataPartitionGB()
	return n
}

func diskMode(m *Manager, i int) string {
	s, _ := m.Root.InstanceMeta(i).Get(avd.DataDiskModeKey).Str()
	return s
}

func (m *Manager) mustInfo(t *testing.T, i int) *InstanceInfo {
	t.Helper()
	info, err := m.Info(context.Background(), i)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// TestCreateDataDiskModes: no size is 自动扩盘 at 256 GB, a size is manual; info says which and what the disk takes on
// the host.
func TestCreateDataDiskModes(t *testing.T) {
	m := diskTestManager(t, 500<<30)
	auto := createFiles(t, m, nil)
	if n := configuredGB(t, m, auto); n != avd.AutoDataPartitionGB || diskMode(m, auto) != avd.DataDiskAuto {
		t.Fatalf("default create: %d GB, mode %q", n, diskMode(m, auto))
	}
	info := m.mustInfo(t, auto)
	if info.Config.DataDiskMode != avd.DataDiskAuto || info.Config.DataPartitionGB != avd.AutoDataPartitionGB ||
		info.DataSpace.HostBytes != 3<<30 || info.DataSpace.HostFreeBytes != 500<<30 || info.DataSpace.State != "" {
		t.Fatalf("info %+v %+v", info.Config, info.DataSpace)
	}
	n := 48
	manual := createFiles(t, m, &n)
	if got := configuredGB(t, m, manual); got != 48 || diskMode(m, manual) != avd.DataDiskManual {
		t.Fatalf("manual create: %d GB, mode %q", got, diskMode(m, manual))
	}
	if info := m.mustInfo(t, manual); info.Config.DataDiskMode != avd.DataDiskManual {
		t.Fatalf("manual info %+v", info.Config)
	}
}

// TestApplyAutoDisk: an instance from before the modes (no dataDiskMode, 64 GB) is raised to 256 GB before its next
// launch and stays automatic; a manual one, and one at 256 GB, are left alone.
func TestApplyAutoDisk(t *testing.T) {
	m := diskTestManager(t, 500<<30)
	n := 64
	old := createFiles(t, m, &n)
	if err := m.Root.EditInstanceMeta(old, func(meta *jsonord.Obj) error {
		meta.Delete(avd.DataDiskModeKey) // made before the modes
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	m.applyAutoDisk(old)
	if got := configuredGB(t, m, old); got != avd.AutoDataPartitionGB || diskMode(m, old) != avd.DataDiskAuto {
		t.Fatalf("old instance: %d GB, mode %q", got, diskMode(m, old))
	}
	m.applyAutoDisk(old) // nothing more
	if got := configuredGB(t, m, old); got != avd.AutoDataPartitionGB {
		t.Fatalf("second start: %d GB", got)
	}

	manual := createFiles(t, m, &n)
	m.applyAutoDisk(manual)
	if got := configuredGB(t, m, manual); got != 64 || diskMode(m, manual) != avd.DataDiskManual {
		t.Fatalf("manual grown: %d GB, mode %q", got, diskMode(m, manual))
	}
}

func TestE12AutomaticGrowthRechecksModeAfterUnreadablePreview(t *testing.T) {
	for _, mode := range []string{avd.DataDiskManual, avd.DataDiskAuto, "unknown", "still-unreadable"} {
		t.Run(mode, func(t *testing.T) {
			m := diskTestManager(t, 500<<30)
			n := 32
			i := createFiles(t, m, &n)
			if mode != avd.DataDiskManual && mode != "still-unreadable" {
				if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
					avd.DataDiskModeKey: jsonord.NewString(mode),
				}); err != nil {
					t.Fatal(err)
				}
			}
			metaPath := m.Root.MetadataPath()
			saved, err := os.ReadFile(metaPath)
			if err != nil {
				t.Fatal(err)
			}
			previews := 0
			withVar(t, &autoDiskPreviewMeta, func(r *root.Root, index int) *jsonord.Obj {
				previews++
				if r != m.Root || index != i {
					t.Fatal("preview looked outside the test instance")
				}
				if err := os.WriteFile(metaPath, []byte("{ temporarily unreadable"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := r.ReadInstanceMeta(i); errs.CodeOf(err) != errs.MetadataUnreadable {
					t.Fatalf("preview is meant to fail: %v", err)
				}
				preview := r.InstanceMeta(i) // the real loose read falls back to empty
				if mode != "still-unreadable" {
					if err := os.WriteFile(metaPath, saved, 0600); err != nil {
						t.Fatal(err)
					}
				}
				return preview
			})
			m.applyAutoDisk(i)
			if mode == "still-unreadable" {
				if _, err := m.Root.ReadInstanceMeta(i); errs.CodeOf(err) != errs.MetadataUnreadable {
					t.Fatalf("the strict recheck rewrote unreadable metadata: %v", err)
				}
				if err := os.WriteFile(metaPath, saved, 0600); err != nil {
					t.Fatal(err)
				}
				mode = avd.DataDiskManual
			}
			if mode == avd.DataDiskAuto {
				n = avd.AutoDataPartitionGB
			}
			if previews != 1 || configuredGB(t, m, i) != n || diskMode(m, i) != mode {
				t.Fatalf("unexpected disk after recovering preview: reads=%d, size=%d, mode=%q",
					previews, configuredGB(t, m, i), diskMode(m, i))
			}
		})
	}
}

// TestUpdateDataDiskMode: set --data-gb N makes it manual (only larger), set --data-gb auto makes it automatic at
// 256 GB (or keeps a larger size); both at once are refused.
func TestUpdateDataDiskMode(t *testing.T) {
	m := diskTestManager(t, 500<<30)
	n := 32
	i := createFiles(t, m, &n)
	ctx := context.Background()
	up, err := m.Update(ctx, i, UpdateRequest{DataDiskAuto: true})
	if err != nil {
		t.Fatal(err)
	}
	if up.Applied["data_disk_mode"] != avd.DataDiskAuto || up.Applied["data_partition_gb"] != avd.AutoDataPartitionGB ||
		up.Instance.Config.DataDiskMode != avd.DataDiskAuto || configuredGB(t, m, i) != avd.AutoDataPartitionGB {
		t.Fatalf("to auto: %+v", up)
	}
	big := 300
	if up, err = m.Update(ctx, i, UpdateRequest{DataPartitionGB: &big}); err != nil {
		t.Fatal(err)
	}
	if up.Applied["data_disk_mode"] != avd.DataDiskManual || diskMode(m, i) != avd.DataDiskManual || configuredGB(t, m, i) != 300 {
		t.Fatalf("to manual 300: %+v", up)
	}
	small := 64
	if _, err := m.Update(ctx, i, UpdateRequest{DataPartitionGB: &small}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("shrink: %v", err)
	}
	// back to automatic: 300 GB stays
	if _, err := m.Update(ctx, i, UpdateRequest{DataDiskAuto: true}); err != nil || configuredGB(t, m, i) != 300 || diskMode(m, i) != avd.DataDiskAuto {
		t.Fatalf("auto above 256: %v, %d GB, %q", err, configuredGB(t, m, i), diskMode(m, i))
	}
	if _, err := m.Update(ctx, i, UpdateRequest{DataDiskAuto: true, DataPartitionGB: &big}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("both: %v", err)
	}
}

// TestDataSpaceHostLow: an automatic disk on a host volume with less than 20 GB free says so; a manual one does not.
func TestDataSpaceHostLow(t *testing.T) {
	m := diskTestManager(t, 10<<30)
	auto := createFiles(t, m, nil)
	if d := m.mustInfo(t, auto).DataSpace; d.State != dataStateHostLow || !strings.Contains(d.Message, "10.0 GB") {
		t.Fatalf("auto %+v", d)
	}
	n := 64
	manual := createFiles(t, m, &n)
	if d := m.mustInfo(t, manual).DataSpace; d.State != "" {
		t.Fatalf("manual %+v", d)
	}
}

// TestRecordDataSpace: a reading belongs to the configured size only once the device has it, a low one shows, and the
// other keys under instances.<i> stay.
func TestRecordDataSpace(t *testing.T) {
	m := diskTestManager(t, 500<<30)
	n := 48
	i := createFiles(t, m, &n)
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set("someoneElse", jsonord.NewString("x"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	m.recordDataSpace(i, dataSize{Device: 48 << 30, FSSize: 48 << 30, FreeBytes: gb, TotalBytes: 47 * gb}, false)
	meta := m.Root.InstanceMeta(i)
	if s, _ := meta.Get("someoneElse").Str(); s != "x" {
		t.Fatal("other key lost")
	}
	if rec, ok := readDataSpace(meta); !ok || rec.SizeGB != 48 || rec.FreeBytes != gb || rec.At == 0 {
		t.Fatalf("reading %+v %v", rec, ok)
	}
	if d := m.mustInfo(t, i).DataSpace; d.State != dataStateLow || !d.Low || !strings.Contains(d.Advice, "--data-gb auto") {
		t.Fatalf("info %+v", d)
	}
	// raised by hand, the device not grown yet: the reading belongs to no size
	big := 96
	if _, err := m.Update(context.Background(), i, UpdateRequest{DataPartitionGB: &big}); err != nil {
		t.Fatal(err)
	}
	m.recordDataSpace(i, dataSize{Device: 48 << 30, FSSize: 48 << 30, FreeBytes: gb, TotalBytes: 47 * gb}, false)
	if rec, _ := readDataSpace(m.Root.InstanceMeta(i)); rec.SizeGB != 0 {
		t.Fatalf("reading of the old size kept as the new: %+v", rec)
	}
	if d := m.mustInfo(t, i).DataSpace; d.State != "" {
		t.Fatalf("low shown for a size not reached yet: %+v", d)
	}
	// statfs missing: nothing recorded over the last reading
	m.recordDataSpace(i, dataSize{Device: 96 << 30, FSSize: 96 << 30}, false)
	if rec, _ := readDataSpace(m.Root.InstanceMeta(i)); rec.FreeBytes != gb {
		t.Fatalf("reading overwritten without statfs: %+v", rec)
	}
}

// ==================== datagrow_next_windows_test.go ====================
const e12Invalid = "resize2fs: Invalid argument While checking for on-line resizing support"
const e12Geometry = "Filesystem features: has_journal resize_inode extent encrypt casefold sparse_super uninit_bg\n" +
	"Blocks per group: 32768\nReserved GDT blocks: 1022\n"

func e12Fixture(t *testing.T, path, backing string) {
	t.Helper()
	back := make([]byte, 4096)
	binary.LittleEndian.PutUint16(back[0x438:], 0xef53)
	if err := os.WriteFile(backing, back, 0600); err != nil {
		t.Fatal(err)
	}
	writeQcow2TestImage(t, path, 16<<30, 16)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(backing)
	binary.BigEndian.PutUint64(b[8:], 256)
	binary.BigEndian.PutUint32(b[16:], uint32(len(name)))
	copy(b[256:], name)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestE12Modes(t *testing.T) {
	m, _ := opsTestManager(t)
	n := 16
	in := nextBootInstance(t, m, CreateRequest{DataPartitionGB: &n})
	i := in.Index
	m.applyAutoDisk(i)
	if configuredGB(t, m, i) != n || diskMode(m, i) != avd.DataDiskManual {
		t.Fatal("manual disk changed")
	}
	to := 32
	if _, err := m.Update(t.Context(), i, UpdateRequest{DataPartitionGB: &to}); err != nil || configuredGB(t, m, i) != to {
		t.Fatalf("manual grow: %v", err)
	}
	if _, err := m.Update(t.Context(), i, UpdateRequest{DataPartitionGB: &n}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("shrink: %v", err)
	}
	if err := os.WriteFile(instsettings.Path(in.Dir), []byte("[guest]\nnext_kernelsu = \"off\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Update(t.Context(), i, UpdateRequest{DataDiskAuto: true}); errs.CodeOf(err) != errs.Unsupported || configuredGB(t, m, i) != to || diskMode(m, i) != avd.DataDiskManual {
		t.Fatalf("root disabled: %v", err)
	}
	if err := os.WriteFile(instsettings.Path(in.Dir), []byte("[guest]\nnext_kernelsu = \"on\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{avd.DataDiskModeKey: jsonord.NewString(avd.DataDiskAuto)}); err != nil {
		t.Fatal(err)
	}
	m.applyAutoDisk(i)
	if configuredGB(t, m, i) != avd.AutoDataPartitionGB || diskMode(m, i) != avd.DataDiskAuto {
		t.Fatal("automatic disk did not grow")
	}
}

func TestSharedDiskRejectsModeChangeUnderStartLock(t *testing.T) {
	m, _ := opsTestManager(t)
	n := 64
	in := nextBootInstance(t, m, CreateRequest{DataPartitionGB: &n})
	spec, err := strictEngine(in)
	if err != nil {
		t.Fatal(err)
	}
	writeSharedNextDisk(t, in.Dir, spec)
	if _, err := m.updateNextGrowth(t.Context(), in.Index, spec, avd.UpdateOptions{DataDiskAuto: true}); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(errs.As(err).Advice, "detach") {
		t.Fatalf("changing a shared disk's size mode: %v", err)
	}
	if configuredGB(t, m, in.Index) != n || diskMode(m, in.Index) != avd.DataDiskManual {
		t.Fatal("shared disk configuration changed")
	}
}

// The fake SDK answers the real qemu-img argument vector with small test
// files only. In particular only the disposable copy may be resized.
func TestE12HostGrowth(t *testing.T) {
	spec, _ := engine.For(engine.Next)
	for _, fault := range []string{"grow", "resize", "unchanged", "different", "corrupt", "wrongPath", "internal", "space", "exfat", "memory", "missing", "damaged", "exit2"} {
		t.Run(fault, func(t *testing.T) {
			m, i, log := nextDiskManager(t)
			ctx := t.Context()
			in, err := avd.Get(m.Root, i)
			if err != nil {
				t.Fatal(err)
			}
			in.Config.Set("image.sysdir.1", spec.ImageSysdir)
			in.Config.Set("disk.dataPartition.size", "32G")
			if err := avd.WriteIni(avd.ConfigPath(m.Root, i), in.Config); err != nil {
				t.Fatal(err)
			}
			configure := func(name string) {
				t.Helper()
				req, err := json.Marshal(nextDiskFakeRequest{Log: log, CompactCase: name})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(os.Getenv(nextDiskFakeEnv), req, 0600); err != nil {
					t.Fatal(err)
				}
			}
			configure(fault)
			withVar(t, &volumeFileSystem, func(string) (string, error) {
				if fault == "exfat" {
					return "exFAT", nil
				}
				mid := nextGrowthStatus(in, m.Root.InstanceMeta(i), true, 16<<30)
				if mid == nil || mid.State != "growing" {
					t.Fatalf("no in-progress state: %+v", mid)
				}
				return "NTFS", nil
			})
			withVar(t, &hostDiskFree, func(string) (uint64, error) {
				if fault == "space" {
					return 1, nil
				}
				return 500 << 30, nil
			})
			path := filepath.Join(in.Dir, spec.DataDiskOverlay())
			backing := filepath.Join(in.Dir, spec.DataDiskBacking())
			scratch := filepath.Join(in.Dir, "userdata.cmp")
			read := func(p string) []byte {
				t.Helper()
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			if err := m.prepareNextDataDisk(ctx, i, spec); err != nil {
				t.Fatalf("first boot: %v", err)
			}
			if _, err := os.Stat(log); !os.IsNotExist(err) {
				t.Fatal("ran a tool at first creation")
			}
			e12Fixture(t, path, backing)
			if fault == "missing" {
				if err := os.Remove(backing); err != nil {
					t.Fatal(err)
				}
			}
			if fault == "memory" {
				snapshot := filepath.Join(in.Dir, "snapshots")
				if err := os.Mkdir(snapshot, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(snapshot, "previous"), []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			original := sha256.Sum256(read(path))
			var rawHash [32]byte
			if fault != "missing" {
				rawHash = sha256.Sum256(read(backing))
			}
			err = m.prepareNextDataDisk(ctx, i, spec)
			if fault == "grow" {
				if err != nil {
					t.Fatal(err)
				}
				h, err := readQcow2Header(path)
				if err != nil || h.VirtualSize != 32<<30 {
					t.Fatalf("after growth: %+v %v", h, err)
				}
				steps := string(read(log))
				if !strings.Contains(steps, "resize -f qcow2 "+scratch+" 34359738368") ||
					!strings.Contains(steps, "compare "+path+" "+scratch) || !strings.Contains(steps, "info --backing-chain --output=json "+scratch) {
					t.Fatalf("unchecked resize: %q", steps)
				}
				if err := m.prepareNextDataDisk(ctx, i, spec); err != nil || string(read(log)) != steps {
					t.Fatalf("not idempotent: %v", err)
				}
				configure("success")
				withVar(t, &volumeFileSystem, func(string) (string, error) { return "NTFS", nil })
				if _, err := m.DiskCompact(ctx, i); err != nil {
					t.Fatal(err)
				}
				h, err = readQcow2Header(path)
				if err != nil || h.VirtualSize != 32<<30 || !(clonetree.Copier{}).Skips("userdata.cmp", false) || (clonetree.Copier{}).Skips(spec.DataDiskOverlay(), false) {
					t.Fatalf("compact/clone after growth: %+v %v", h, err)
				}
			} else {
				if sha256.Sum256(read(path)) != original {
					t.Fatalf("failure changed original: %v", err)
				}
				if fault == "missing" || fault == "damaged" || fault == "exit2" {
					if err == nil {
						t.Fatal("broken backing should not be handed to the launcher")
					}
				} else {
					if err != nil {
						t.Fatalf("fallback should not block launch: %v", err)
					}
					after, err := m.Info(ctx, i)
					if err != nil {
						t.Fatal(err)
					}
					state := after.DataGrowth
					if state == nil || state.State != "pending" || state.TargetGB != 32 || state.ActualBytes != 16<<30 ||
						state.Advice == "" || strings.Contains(state.Advice, "整理") {
						t.Fatalf("pending grow status: %+v", state)
					}
					if fault == "internal" && !strings.Contains(state.Advice, "内部快照") ||
						fault == "space" && !strings.Contains(state.Advice, "扩容需要电脑上约") {
						t.Fatalf("wrong pending reason: %s", state.Advice)
					}
				}
			}
			if _, err := os.Lstat(scratch); !os.IsNotExist(err) {
				t.Fatalf("scratch remained: %v", err)
			}
			if fault != "missing" && sha256.Sum256(read(backing)) != rawHash {
				t.Fatal("raw disk touched")
			}
		})
	}
}

func TestE12SetPreflight(t *testing.T) {
	for _, fault := range []string{"space", "internal", "exfat", "grow"} {
		t.Run(fault, func(t *testing.T) {
			m, i, log := nextDiskManager(t)
			spec, _ := engine.For(engine.Next)
			in, err := avd.Get(m.Root, i)
			if err != nil {
				t.Fatal(err)
			}
			in.Config.Set("image.sysdir.1", spec.ImageSysdir)
			in.Config.Set("disk.dataPartition.size", "16G")
			cfgPath := avd.ConfigPath(m.Root, i)
			if err := avd.WriteIni(cfgPath, in.Config); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(in.Dir, spec.DataDiskOverlay())
			backing := filepath.Join(in.Dir, spec.DataDiskBacking())
			e12Fixture(t, path, backing)
			req, err := json.Marshal(nextDiskFakeRequest{Log: log, CompactCase: fault})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(os.Getenv(nextDiskFakeEnv), req, 0600); err != nil {
				t.Fatal(err)
			}
			withVar(t, &volumeFileSystem, func(string) (string, error) {
				if fault == "exfat" {
					return "exFAT", nil
				}
				return "NTFS", nil
			})
			withVar(t, &hostDiskFree, func(string) (uint64, error) {
				if fault == "space" {
					return 1, nil
				}
				return 500 << 30, nil
			})
			read := func(p string) []byte {
				t.Helper()
				b, e := os.ReadFile(p)
				if e != nil {
					t.Fatal(e)
				}
				return b
			}
			cfg, meta, layer, raw := read(cfgPath), read(m.Root.MetadataPath()), sha256.Sum256(read(path)), sha256.Sum256(read(backing))
			gb := 32
			for _, update := range []UpdateRequest{{DataPartitionGB: &gb}, {DataDiskAuto: true}} {
				_, err := m.Update(t.Context(), i, update)
				if fault == "grow" {
					if err != nil {
						t.Fatal(err)
					}
					continue
				}
				if err == nil || strings.Contains(err.Error(), "整理") || !bytes.Equal(cfg, read(cfgPath)) || !bytes.Equal(meta, read(m.Root.MetadataPath())) {
					t.Fatalf("bad rejection or settings written: %v", err)
				}
			}
			if sha256.Sum256(read(path)) != layer || sha256.Sum256(read(backing)) != raw {
				t.Fatal("set touched a disk")
			}
			if _, err := os.Stat(filepath.Join(in.Dir, "userdata.cmp")); !os.IsNotExist(err) {
				t.Fatal("set left a staged file")
			}
			if fault == "grow" {
				// Cancel a pending target without shrinking the actual disk.
				gb = 16
				if _, err := m.Update(t.Context(), i, UpdateRequest{DataPartitionGB: &gb}); err != nil || configuredGB(t, m, i) != gb {
					t.Fatalf("cannot clear pending target: %v", err)
				}
			}
		})
	}
}

func TestE12InterruptedCopyBudget(t *testing.T) {
	for _, mode := range []string{"owned", "unrecognized", "linked", "preserved"} {
		t.Run(mode, func(t *testing.T) {
			m, i, log := nextDiskManager(t)
			spec, _ := engine.For(engine.Next)
			in, err := avd.Get(m.Root, i)
			if err != nil {
				t.Fatal(err)
			}
			in.Config.Set("image.sysdir.1", spec.ImageSysdir)
			in.Config.Set("disk.dataPartition.size", "32G")
			if err := avd.WriteIni(avd.ConfigPath(m.Root, i), in.Config); err != nil {
				t.Fatal(err)
			}
			top := filepath.Join(in.Dir, spec.DataDiskOverlay())
			raw := filepath.Join(in.Dir, spec.DataDiskBacking())
			tmp := filepath.Join(in.Dir, "userdata.cmp")
			e12Fixture(t, top, raw)
			read := func(path string) []byte {
				t.Helper()
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			original, backing := sha256.Sum256(read(top)), sha256.Sum256(read(raw))
			switch mode {
			case "owned":
				err = os.WriteFile(tmp, read(top), 0o600)
			case "preserved":
				if err = os.WriteFile(tmp, read(top), 0o600); err == nil {
					err = os.WriteFile(tmp+".keep", nil, 0o600)
				}
			case "unrecognized":
				err = os.WriteFile(tmp, []byte("unknown; keep it"), 0o600)
			case "linked":
				other := filepath.Join(in.Dir, "synthetic-copy")
				if err = os.WriteFile(other, read(top), 0o600); err == nil {
					err = os.Link(other, tmp)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			old := sha256.Sum256(read(tmp))
			req, err := json.Marshal(nextDiskFakeRequest{Log: log, CompactCase: "grow"})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(os.Getenv(nextDiskFakeEnv), req, 0o600); err != nil {
				t.Fatal(err)
			}
			withVar(t, &volumeFileSystem, func(string) (string, error) { return "NTFS", nil })
			reads, sawPresent := 0, false
			free := uint64(1)
			withVar(t, &hostDiskFree, func(string) (uint64, error) {
				reads++
				if _, err := os.Lstat(tmp); err == nil {
					sawPresent = true
					return free, nil
				}
				return 500 << 30, nil
			})
			gb := 32
			if _, err := m.Update(t.Context(), i, UpdateRequest{DataPartitionGB: &gb}); errs.CodeOf(err) != errs.PrecheckFailed ||
				reads != 1 || !sawPresent || sha256.Sum256(read(tmp)) != old {
				t.Fatalf("check-only was not read-only: %v, reads=%d present=%v", err, reads, sawPresent)
			}
			// A single allocated cluster in the fake's report. An intact
			// interrupted copy can cover this shortfall, but not a link or
			// a file we do not recognize; set must not delete any of them.
			need, err := compactRequiredSpace(1 << 16)
			if err != nil {
				t.Fatal(err)
			}
			free = uint64(need - 1)
			_, err = m.Update(t.Context(), i, UpdateRequest{DataPartitionGB: &gb})
			if (err == nil) != (mode == "owned") || sha256.Sum256(read(tmp)) != old {
				t.Fatalf("check-only charged the wrong files or touched the copy: %v", err)
			}
			reads, sawPresent = 0, false
			if err := m.prepareNextDataDisk(t.Context(), i, spec); err != nil {
				t.Fatalf("ordinary failure must preserve startup: %v", err)
			}
			if mode == "owned" {
				h, err := readQcow2Header(top)
				if reads != 1 || sawPresent || err != nil || h.VirtualSize != 32<<30 {
					t.Fatalf("did not free the copy before the space check: reads=%d present=%v header=%+v err=%v",
						reads, sawPresent, h, err)
				}
				if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
					t.Fatal("fresh staging file remained")
				}
			} else if sha256.Sum256(read(tmp)) != old || sha256.Sum256(read(top)) != original {
				t.Fatal("unrecognized or linked temp changed the original or was removed")
			}
			if sha256.Sum256(read(raw)) != backing {
				t.Fatal("raw backing was changed")
			}
		})
	}
}

func TestE12ManagedGrowthDirectory(t *testing.T) {
	parent := testutil.TempDir(t)
	dir := filepath.Join(parent, "ordinary-long-name", "mas_3.avd")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if !trustedNextGrowthDir(dir, dir) || trustedNextGrowthDir(dir, filepath.Join(parent, "another")) ||
		trustedNextGrowthDir(filepath.Join(dir, "missing"), filepath.Join(dir, "missing")) {
		t.Fatal("ordinary directory and lexical scope are not distinguished")
	}
	t.Run("short name", func(t *testing.T) {
		p, err := syscall.UTF16PtrFromString(dir)
		if err != nil {
			t.Fatal(err)
		}
		var buf [32768]uint16
		n, err := syscall.GetShortPathName(p, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 || int(n) >= len(buf) {
			t.Fatalf("GetShortPathName: %d, %v", n, err)
		}
		alias := syscall.UTF16ToString(buf[:n])
		if strings.EqualFold(alias, dir) {
			t.Skip("test volume does not create 8.3 names")
		}
		resolved, err := filepath.EvalSymlinks(alias)
		if err != nil || strings.EqualFold(resolved, alias) || !trustedNextGrowthDir(alias, alias) {
			t.Fatalf("ordinary NTFS alias must not be confused with a link: EvalSymlinks=%v", err)
		}
	})
	t.Run("linked ancestor", func(t *testing.T) {
		alias := filepath.Join(parent, "alias")
		if err := os.Symlink(filepath.Dir(dir), alias); err != nil {
			t.Skipf("directory symlink unavailable: %v", err)
		}
		child := filepath.Join(alias, filepath.Base(dir))
		if trustedNextGrowthDir(child, child) {
			t.Fatal("linked ancestor accepted as an owned AVD directory")
		}
	})
}

// Exercise the real call site under the start lock. Keep the disk below
// the floor even after reclaim: the fake SDK must never reach launch.
func TestE12PrepareLaunchReclaimsBeforeSpaceCheck(t *testing.T) {
	spec, _ := engine.For(engine.Next)
	for _, mode := range []string{"play", "legacy", "off", "preserved"} {
		t.Run(mode, func(t *testing.T) {
			m, i, _ := nextDiskManager(t)
			in, err := avd.Get(m.Root, i)
			if err != nil {
				t.Fatal(err)
			}
			writeNextEngine(t, m.Root, spec)
			writeTestFile(t, filepath.Join(m.Root.RuntimeSDK(), "platform-tools", "adb.exe"), "MZ")
			for _, name := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
				writeTestFile(t, filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir, name), "x")
			}
			image := spec.ImageSysdir
			settings := instsettings.Settings{}
			if mode == "legacy" {
				image = strings.Replace(image, "google_apis_playstore", "google_apis", 1)
			}
			if mode == "off" {
				settings.NextKernelSU = "off"
			}
			in.Config.Set("image.sysdir.1", image)
			top := filepath.Join(in.Dir, spec.DataDiskOverlay())
			e12Fixture(t, top, filepath.Join(in.Dir, spec.DataDiskBacking()))
			tmp := compactTempPath(in, spec)
			b, err := os.ReadFile(top)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tmp, b, 0600); err != nil {
				t.Fatal(err)
			}
			probes := 0
			// A Play image reclaims the owned scratch before the space check even with KernelSU off; the
			// non-Play image keeps it.
			reclaimed := mode == "play" || mode == "off"
			withVar(t, &hostDiskFree, func(string) (uint64, error) {
				probes++
				if _, err := os.Lstat(tmp); os.IsNotExist(err) != reclaimed {
					t.Fatalf("scratch at launch-space probe: %v", err)
				}
				return 1, nil
			})
			lock, err := m.lock(t.Context(), i, "start", startLockWait, "test")
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Unlock()
			if mode == "preserved" {
				writeTestFile(t, tmp+".keep", "")
				_, err := m.prepareLaunch(t.Context(), in, settings, false)
				if errs.DetailsOf(err)[errs.Reason] != emudisk.CompactImageChanged || probes != 0 {
					t.Fatalf("launch ignored disputed copy: err=%v, disk probes=%d", err, probes)
				}
				return
			}
			if _, err := m.prepareLaunch(t.Context(), in, settings, false); err == nil || probes != 1 {
				t.Fatalf("launch must stop at host checks: err=%v, disk probes=%d", err, probes)
			}
		})
	}
}

func TestE12ColdLaunchSpaceAfterInterruptedCopy(t *testing.T) {
	spec, _ := engine.For(engine.Next)
	for _, mode := range []string{"owned", "owned-ksu-off", "unknown", "linked", "missing-original"} {
		t.Run(mode, func(t *testing.T) {
			m, i, _ := nextDiskManager(t)
			in, err := avd.Get(m.Root, i)
			if err != nil {
				t.Fatal(err)
			}
			in.Config.Set("image.sysdir.1", spec.ImageSysdir)
			if mode == "owned-ksu-off" {
				if err := os.WriteFile(instsettings.Path(in.Dir), []byte("[guest]\nnext_kernelsu = \"off\"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			top := filepath.Join(in.Dir, spec.DataDiskOverlay())
			raw := filepath.Join(in.Dir, spec.DataDiskBacking())
			tmp := filepath.Join(in.Dir, "userdata.cmp")
			e12Fixture(t, top, raw)
			sum := func(path string) [32]byte {
				t.Helper()
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return sha256.Sum256(b)
			}
			original, backing := sum(top), sum(raw)
			prior, err := os.ReadFile(top)
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "unknown":
				err = os.WriteFile(tmp, []byte("unrelated"), 0600)
			case "linked":
				err = os.Link(top, tmp)
			default:
				err = os.WriteFile(tmp, prior, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			staged := sum(tmp)
			if mode == "missing-original" {
				if err := os.Remove(top); err != nil {
					t.Fatal(err)
				}
			}
			probes := 0
			withVar(t, &hostDiskFree, func(path string) (uint64, error) {
				probes++
				if filepath.Clean(path) != m.Root.AvdHome() {
					t.Fatalf("unexpected volume probe: %q", path)
				}
				if _, err := os.Lstat(tmp); os.IsNotExist(err) {
					return uint64(minFreeDiskGBToBoot) << 30, nil
				}
				return (uint64(minFreeDiskGBToBoot) << 30) - 1, nil
			})
			if got := m.diskItemNow(); got.OK == nil || *got.OK || sum(tmp) != staged {
				t.Fatalf("standalone precheck must remain read-only and below the floor: %+v", got)
			}
			lock, err := m.lock(t.Context(), i, "start", startLockWait, "test")
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Unlock()
			got := m.launchDiskItem(in, spec)
			owned := mode == "owned" || mode == "owned-ksu-off"
			if probes != 2 || got.OK == nil || *got.OK != owned {
				t.Fatalf("wrong launch-space decision: %+v, reads=%d", got, probes)
			}
			if owned {
				if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
					t.Fatalf("verified stale copy was not removed: %v", err)
				}
			} else if sum(tmp) != staged {
				t.Fatal("unverified staged file changed")
			}
			if mode != "missing-original" && sum(top) != original || sum(raw) != backing {
				t.Fatal("launch-space check changed the original disk pair")
			}
		})
	}
}

func TestE12KnownGuestLimitBootLog(t *testing.T) {
	r, _ := portPlanRoot(t)
	noQemuProcesses(t)
	var logs bytes.Buffer
	m := New(r, logx.New(logx.TextSink(&logs, logx.Info)))
	target := 32
	in := nextBootInstance(t, m, CreateRequest{DataPartitionGB: &target})
	writeQcow2TestImage(t, filepath.Join(in.Dir, "userdata.img.qcow2"), 32<<30, 16)

	reads, resizes := 0, 0
	m.ADB.Exec = func(_ context.Context, args []string, out, _ io.Writer) int {
		cmd := args[len(args)-1]
		if !strings.Contains(cmd, nextDataMount) {
			t.Fatalf("unexpected guest command: %s", cmd)
		}
		if strings.Contains(cmd, "resize2fs ") {
			resizes++
			fmt.Fprintln(out, e12Invalid)
			return 1
		}
		reads++
		blocks, geometry := int64(4194304), ""
		if resizes > 0 {
			blocks, geometry = 7962624, e12Geometry
		}
		fmt.Fprintf(out, "dev: /dev/block/dm-6\ndevice: %d\nBlock count: %d\nBlock size: 4096\n%sstatfs: 4096 %d 3700000\n",
			int64(32)<<30, blocks, geometry, blocks)
		return 0
	}

	m.checkDataSpace(t.Context(), in.Index)
	d := nextGrowthStatus(in, m.Root.InstanceMeta(in.Index), false, 32<<30)
	if resizes != 1 || reads != 2 || d == nil || d.State != guestLimited || d.GuestLimitBytes != 32614907904 ||
		d.DeviceBytes != 32<<30 || strings.Contains(logs.String(), "跳过这次在线扩容") {
		t.Fatalf("first boot did not record the real limitation: reads=%d resizes=%d state=%+v log=%q", reads, resizes, d, logs.String())
	}
	logs.Reset()
	m.checkDataSpace(t.Context(), in.Index)
	rec, ok := readDataSpace(m.Root.InstanceMeta(in.Index))
	log := logs.String()
	if resizes != 1 || reads != 3 || !ok || !rec.FSBehind || rec.TotalBytes != 32614907904 ||
		strings.Count(log, "跳过这次在线扩容") != 1 || !strings.Contains(log, "30.375 GiB") || strings.Contains(log, "resize2fs") {
		t.Fatalf("next boot retried or did not explain the skip: reads=%d resizes=%d rec=%+v log=%q", reads, resizes, rec, log)
	}
}

func TestE12MountedData(t *testing.T) {
	for _, mode := range []string{"grow", "already", "refused", "partial", "changed", "invalid", "pending"} {
		t.Run(mode, func(t *testing.T) {
			// Client.Shell checks that the private server exists even when
			// Exec is replaced. Use the test binary's loopback stub.
			r, _ := portPlanRoot(t)
			noQemuProcesses(t)
			m := New(r, nil)
			n := 32
			in := nextBootInstance(t, m, CreateRequest{DataPartitionGB: &n})
			if mode == "pending" {
				writeQcow2TestImage(t, filepath.Join(in.Dir, "userdata.img.qcow2"), 16<<30, 16)
			}
			reads, resizes := 0, 0
			m.ADB.Exec = func(_ context.Context, args []string, out, _ io.Writer) int {
				cmd := args[len(args)-1]
				if !strings.Contains(cmd, nextDataMount) {
					t.Fatalf("unverified mount: %s", cmd)
				}
				if strings.Contains(cmd, "resize2fs ") {
					if !strings.Contains(cmd, `[ "$d" = "/dev/block/dm-51" ] && resize2fs /dev/block/dm-51 `) {
						t.Fatal(cmd)
					}
					resizes++
					if mode == "partial" {
						return 1
					}
					return 0
				}
				reads++
				dev := "/dev/block/dm-51"
				if mode == "changed" && reads > 1 {
					dev = "/dev/block/dm-52"
				}
				blocks := 16 << 18
				if mode == "already" || resizes > 0 && mode != "partial" {
					blocks = 32 << 18
				}
				if mode == "invalid" {
					blocks = 64 << 18
				}
				device := int64(32 << 30)
				if mode == "pending" {
					device = 16 << 30
					blocks = 15 << 18
				}
				fmt.Fprintf(out, "dev: %s\ndevice: %d\nBlock count: %d\nBlock size: 4096\nstatfs: 4096 %d 800000\n", dev, device, blocks, blocks)
				if mode == "refused" {
					return 1
				}
				return 0
			}
			m.checkDataSpace(t.Context(), in.Index)
			rec, ok := readDataSpace(m.Root.InstanceMeta(in.Index))
			wantResize := mode == "grow" || mode == "partial" || mode == "changed"
			wantRecord := mode == "grow" || mode == "partial" || mode == "already" || mode == "pending"
			wantSize, wantTotal := 32, int64(32<<30)
			if mode == "partial" {
				wantTotal = 16 << 30
			}
			if mode == "pending" {
				wantSize, wantTotal = 16, 15<<30
			}
			if reads != 1+resizes || resizes > 1 || (resizes == 1) != wantResize || ok != wantRecord ||
				ok && (rec.SizeGB != wantSize || rec.FSBehind != (mode == "partial") || rec.TotalBytes != wantTotal) {
				t.Fatalf("reads=%d resize=%d record=%+v ok=%v", reads, resizes, rec, ok)
			}
			// A live import may not spend the configured 32 GB when df did not confirm it.
			if _, _, err := m.gameImporter().TargetDataFreeWithShell(t.Context(), in, func(context.Context, ...string) (string, error) {
				return "", nil
			}); errs.CodeOf(err) != errs.PrecheckFailed {
				t.Fatalf("df fallback: %v", err)
			}
		})
	}
}

// ==================== disk_busy_info_windows_test.go ====================
// The same test binary acts as a real separate lock owner. Stdin gates the race
// and graceful release; killing this process tests kernel cleanup without defer.
func TestDiskBusyChild(t *testing.T) {
	dir := os.Getenv("MODAVD_DISK_BUSY_ROOT")
	if dir == "" {
		return
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(os.Stdin)
	if os.Getenv("MODAVD_DISK_BUSY_RACE") == "1" {
		fmt.Println("ready")
		reader.ReadString('\n')
	}
	unlock, err := New(r, nil).lockInstanceForCompact(3)
	if err != nil {
		if errs.CodeOf(err) != errs.Busy {
			t.Fatal(err)
		}
		fmt.Println("busy")
		return
	}
	defer unlock()
	fmt.Println("held")
	reader.ReadString('\n')
}

func diskBusyChild(t *testing.T, r *root.Root, race bool) (*exec.Cmd, io.WriteCloser, *bufio.Reader) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDiskBusyChild$", "-test.timeout=20s")
	cmd.Env = append(os.Environ(), "MODAVD_DISK_BUSY_ROOT="+r.Dir)
	if race {
		cmd.Env = append(cmd.Env, "MODAVD_DISK_BUSY_RACE=1")
	}
	win.HideConsoleCmd(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); cmd.Process.Kill(); cmd.Wait() })
	reader := bufio.NewReader(out)
	want := "held"
	if race {
		want = "ready"
	}
	if got, _ := reader.ReadString('\n'); strings.TrimSpace(got) != want {
		t.Fatalf("child: %q, want %s", got, want)
	}
	return cmd, in, reader
}

func diskBusyHeader(t *testing.T, r *root.Root, i int) string {
	t.Helper()
	b := make([]byte, 65536)
	binary.BigEndian.PutUint32(b, 0x514649fb)
	binary.BigEndian.PutUint32(b[20:], 16)
	binary.BigEndian.PutUint64(b[24:], 8<<30)
	p := filepath.Join(avd.Dir(r, i), userdataOverlay)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func assertDiskBusy(t *testing.T, f func(context.Context) error) {
	t.Helper()
	// "Promptly" means: not by waiting until the context ends. The bounds are far from what a slow CI machine takes
	// (1.8 s were seen there before the busy answer, ModAVD/ModAVD#403) and far below a wait that never ends.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	begin := time.Now()
	err := f(ctx)
	if errs.CodeOf(err) != errs.Busy || !strings.Contains(err.Error(), "正在整理磁盘") || time.Since(begin) >= 5*time.Second {
		t.Fatalf("wanted prompt compact busy, elapsed=%v err=%v", time.Since(begin), err)
	}
}

func TestDiskBusyCrossProcessOperationsAndRecovery(t *testing.T) {
	for _, killed := range []bool{false, true} {
		t.Run(fmt.Sprintf("killed=%v", killed), func(t *testing.T) {
			r := managerTestRoot(t, 3, 4)
			m := New(r, nil)
			diskBusyHeader(t, r, 3)
			cmd, in, _ := diskBusyChild(t, r, false)
			assertDiskBusy(t, func(ctx context.Context) error { _, err := m.Start(ctx, 3, StartOptions{}); return err })
			assertDiskBusy(t, func(ctx context.Context) error { _, err := m.Delete(ctx, 3); return err })
			assertDiskBusy(t, func(ctx context.Context) error { _, err := m.Bridge(ctx, 3, "install"); return err })
			info, err := m.DiskInfo(context.Background(), 3)
			if err != nil || info.LogicalBytes != 8<<30 || info.OnDiskBytes == nil || info.AllocatedBytes != nil || info.ReclaimableBytes != nil || info.NeedsShutdown || !strings.Contains(strings.Join(info.Warnings, " "), "正在整理磁盘") {
				t.Fatalf("info during compact: %+v, %v", info, err)
			}
			if _, err := m.Delete(context.Background(), 4); err != nil {
				t.Fatalf("another instance blocked: %v", err)
			}
			other := New(managerTestRoot(t, 3), nil)
			unlock, err := other.lockInstanceForCompact(3)
			if err != nil {
				t.Fatalf("another root blocked: %v", err)
			}
			unlock()
			if killed {
				if err := cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
			} else {
				fmt.Fprintln(in, "release")
			}
			err = cmd.Wait()
			if !killed && err != nil {
				t.Fatal(err)
			}
			// The persistent lock files remain; their existence must never block retry.
			unlock, err = m.lockInstanceForCompact(3)
			if err != nil {
				t.Fatalf("retry after exit: %v", err)
			}
			unlock()
			if _, err := m.Delete(context.Background(), 3); err != nil {
				t.Fatalf("delete after exit: %v", err)
			}
		})
	}
}

func TestDiskBusySimultaneousProcesses(t *testing.T) {
	// Whichever operation wins its first conflicting lock must exclude the other.
	for _, kind := range []string{"start", "stop", "bridge", "create"} {
		for round := 0; round < 4; round++ {
			t.Run(fmt.Sprintf("%s/%d", kind, round), func(t *testing.T) {
				r := managerTestRoot(t, 3)
				cmd, in, reader := diskBusyChild(t, r, true)
				fmt.Fprintln(in, "race")
				l, ok, err := New(r, nil).tryOperationLock(3, kind)
				defer l.Unlock()
				line, _ := reader.ReadString('\n')
				held := strings.TrimSpace(line) == "held"
				if held && (ok || errs.CodeOf(err) != errs.Busy) {
					t.Fatalf("both won: child=%q ok=%v err=%v", line, ok, err)
				}
				if !held && strings.TrimSpace(line) != "busy" {
					t.Fatalf("child: %q", line)
				}
				fmt.Fprintln(in, "release")
				if err := cmd.Wait(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestDiskBusyDetectedWhileWaiting(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	start, _, err := win.TryLock(m.lockPath(3, "start"))
	if err != nil {
		t.Fatal(err)
	}
	defer start.Unlock()
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() { _, err := m.Start(ctx, 3, StartOptions{}); done <- err }()
	// Introduce disk ownership after the start has entered its wait. This also
	// covers compact acquiring disk immediately before it attempts start.
	time.Sleep(150 * time.Millisecond)
	disk, _, err := win.TryLock(m.lockPath(3, "disk"))
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Unlock()
	assertDiskBusy(t, func(context.Context) error { return <-done })
}

func TestDiskBusyConcurrentProbes(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			for range 20 {
				if err := m.compactBusy(3); err != nil {
					t.Errorf("probe claimed compaction when none exists: %v", err)
					return
				}
			}
		})
	}
	group.Wait()
}

func TestDiskBusyOrdinaryStartAndPartialFailure(t *testing.T) {
	for _, kind := range []string{"start", "stop", "bridge", "create"} {
		t.Run(kind, func(t *testing.T) {
			m := New(managerTestRoot(t, 3), nil)
			l, _, err := win.TryLock(m.lockPath(3, kind))
			if err != nil {
				t.Fatal(err)
			}
			defer l.Unlock()
			if _, err := m.lockInstanceForCompact(3); errs.CodeOf(err) != errs.Busy || strings.Contains(err.Error(), "正在整理磁盘") {
				t.Fatalf("conflict: %v", err)
			}
			if err := m.compactBusy(3); err != nil {
				t.Fatalf("disk leaked: %v", err)
			}
			if kind == "start" {
				_, err := m.lock(context.Background(), 3, "start", 100*time.Millisecond, "正在启动")
				if errs.CodeOf(err) != errs.Busy || !strings.Contains(err.Error(), "正在启动") {
					t.Fatalf("ordinary start: %v", err)
				}
				if _, err := m.Delete(context.Background(), 3); errs.CodeOf(err) != errs.Busy || !strings.Contains(err.Error(), "正在启动") {
					t.Fatalf("delete during start: %v", err)
				}
			}
			l.Unlock()
			unlock, err := m.lockInstanceForCompact(3)
			if err != nil {
				t.Fatalf("retry: %v", err)
			}
			unlock()
		})
	}
	m := New(managerTestRoot(t, 3), nil)
	diskBusyHeader(t, m.Root, 3)
	// Actual compact exits after locking because this fixture has no qemu-img.
	if _, err := m.DiskCompact(context.Background(), 3); err == nil {
		t.Fatal("compact should fail")
	}
	unlock, err := m.lockInstanceForCompact(3)
	if err != nil {
		t.Fatalf("failed compact leaked locks: %v", err)
	}
	unlock()
}

func TestDiskBusyOpenFailureReleasesEarlierLocks(t *testing.T) {
	for _, kind := range []string{"start", "stop", "bridge", "create"} {
		t.Run(kind, func(t *testing.T) {
			m := New(managerTestRoot(t, 3), nil)
			path := m.lockPath(3, kind)
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
			if _, err := m.lockInstanceForCompact(3); errs.CodeOf(err) != errs.Internal {
				t.Fatalf("want open failure: %v", err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			unlock, err := m.lockInstanceForCompact(3)
			if err != nil {
				t.Fatalf("earlier locks leaked: %v", err)
			}
			unlock()
		})
	}
}

func TestDiskInfoLockFallback(t *testing.T) {
	for _, mode := range []string{"start busy", "start unreadable", "disk unreadable", "invalid header", "unreadable image"} {
		t.Run(mode, func(t *testing.T) {
			m := New(managerTestRoot(t, 3), nil)
			image := diskBusyHeader(t, m.Root, 3)
			want := "未运行 qemu-img check"
			switch mode {
			case "start unreadable", "disk unreadable":
				kind := strings.Fields(mode)[0]
				if err := os.Mkdir(m.lockPath(3, kind), 0o755); err != nil {
					t.Fatal(err)
				}
			default:
				l, _, err := win.TryLock(m.lockPath(3, "start"))
				if err != nil {
					t.Fatal(err)
				}
				defer l.Unlock()
			}
			if mode == "invalid header" {
				if err := os.WriteFile(image, []byte("broken"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "unreadable image" {
				p, _ := syscall.UTF16PtrFromString(image)
				h, err := syscall.CreateFile(p, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer syscall.CloseHandle(h)
			}
			res, err := m.DiskInfo(context.Background(), 3)
			if err != nil || res.AllocatedBytes != nil || res.ReclaimableBytes != nil || !strings.Contains(strings.Join(res.Warnings, " "), want) {
				t.Fatalf("fallback: %+v %v", res, err)
			}
			if mode != "invalid header" && mode != "unreadable image" && (res.LogicalBytes != 8<<30 || res.OnDiskBytes == nil) {
				t.Fatalf("lost safe data: %+v", res)
			}
			if mode == "unreadable image" && res.OnDiskBytes == nil {
				b, _ := json.Marshal(res)
				if strings.Contains(string(b), "on_disk_bytes") {
					t.Fatalf("unknown allocation serialized: %s", b)
				}
			}
		})
	}
}

// ==================== disk_combined_windows_test.go ====================
const combinedEnv = "MODAVD_TEST_DISK_COMBINED"

type combinedRequest struct{ Real, Overlay, Stage string }

// Forward to the existing real qemu-img, except at a controller-owned gate.
// The gate holds the original and scratch files like an active image operation.
func init() {
	if path := os.Getenv(combinedEnv); path != "" && strings.EqualFold(filepath.Base(os.Args[0]), "qemu-img.exe") {
		os.Exit(combinedChild(path))
	}
}

func combinedChild(path string) int {
	b, err := os.ReadFile(path)
	var req combinedRequest
	if err != nil || json.Unmarshal(b, &req) != nil || len(os.Args) < 2 {
		return 90
	}
	stage := os.Args[1]
	f, err := os.OpenFile(path+".calls", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return 91
	}
	fmt.Fprintln(f, stage)
	f.Close()
	if stage == req.Stage {
		p, _ := syscall.UTF16PtrFromString(req.Overlay)
		h, err := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
		if err != nil {
			return 92
		}
		defer syscall.CloseHandle(h)
		if stage == "convert" {
			if err := os.WriteFile(os.Args[len(os.Args)-1], []byte("incomplete conversion"), 0600); err != nil {
				return 93
			}
		}
		p, _ = syscall.UTF16PtrFromString(filepath.Join(filepath.Dir(req.Overlay), userdataCompactTmp))
		scratch, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
		if err != nil {
			return 94
		}
		defer syscall.CloseHandle(scratch)
		p, _ = syscall.UTF16PtrFromString(path + ".held")
		held, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.CREATE_ALWAYS, 0, 0)
		if err != nil {
			return 94
		}
		defer syscall.CloseHandle(held)
		if err := os.WriteFile(path+".ready.tmp", []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			return 95
		}
		if err := os.Rename(path+".ready.tmp", path+".ready"); err != nil {
			return 95
		}
		// The controller must interrupt this stage. Expiry is a test failure,
		// never a successful conversion after an ineffective cancellation.
		time.Sleep(time.Minute)
		return 97
	}
	cmd := exec.Command(req.Real, os.Args[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	win.HideConsoleCmd(cmd)
	if err := cmd.Run(); err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			return e.ExitCode()
		}
		return 96
	}
	return 0
}

func TestCombinedCompactParent(t *testing.T) {
	dir := os.Getenv("MODAVD_TEST_COMBINED_ROOT")
	if dir == "" {
		t.Skip("subprocess helper requires MODAVD_TEST_COMBINED_ROOT")
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if os.Getenv("MODAVD_TEST_COMBINED_MODE") == "deadline" {
		ctx, cancel = context.WithTimeout(context.Background(), 20*time.Second)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	defer cancel()
	if os.Getenv("MODAVD_TEST_COMBINED_MODE") == "cancel" {
		go func() {
			for ctx.Err() == nil {
				if _, err := os.Stat(os.Getenv(combinedEnv) + ".cancel"); err == nil {
					cancel()
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
	}
	res, err := New(r, nil).DiskCompact(ctx, 2)
	if err == nil {
		t.Fatalf("expected interrupted compact, got %+v", res)
	}
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("want canceled: %v", err)
	}
	if os.Getenv("MODAVD_TEST_COMBINED_MODE") == "deadline" && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want caller deadline: %v", err)
	}
}

func combinedFixture(t *testing.T) (*Manager, string, string, []byte) {
	t.Helper()
	sdk := os.Getenv("MODAVD_TEST_SDK_ROOT")
	if sdk == "" {
		t.Skip("requires existing qemu-img SDK")
	}
	real := filepath.Join(sdk, "emulator", "qemu-img.exe")
	m := New(managerTestRoot(t, 2), nil)
	in, err := m.instance(2)
	if err != nil {
		t.Fatal(err)
	}
	qemu := func(args ...string) {
		t.Helper()
		cmd := exec.Command(real, args...)
		cmd.Dir = in.Dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	raw := filepath.Join(m.Root.Dir, "source.raw")
	data := make([]byte, 64<<20)
	copy(data[1<<20:], bytes.Repeat([]byte{0x31}, 64<<10))
	copy(data[32<<20:], bytes.Repeat([]byte{0x72}, 64<<10))
	if err := os.WriteFile(raw, data, 0600); err != nil {
		t.Fatal(err)
	}
	qemu("convert", "-f", "raw", "-O", "qcow2", raw, userdataBacking)
	clear(data)
	copy(data[32<<20:], bytes.Repeat([]byte{0xa5}, 64<<10))
	if err := os.WriteFile(raw, data, 0600); err != nil {
		t.Fatal(err)
	}
	qemu("convert", "-f", "raw", "-O", "qcow2", raw, userdataOverlay)
	qemu("rebase", "-u", "-f", "qcow2", "-F", "qcow2", "-b", userdataBacking, userdataOverlay)
	copy(data[1<<20:], bytes.Repeat([]byte{0x31}, 64<<10))
	overlay := filepath.Join(in.Dir, userdataOverlay)
	addCompactGarbage(t, overlay)
	copyTestExe(t, filepath.Join(m.Root.RuntimeSDK(), "emulator", "qemu-img.exe"))
	return m, real, overlay, data
}

func combinedWriteRequest(t *testing.T, path string, req combinedRequest) {
	t.Helper()
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCombinedCompactInterruption(t *testing.T) {
	for _, mode := range []string{"kill", "cancel", "deadline"} {
		for _, stage := range []string{"convert", "compare"} {
			t.Run(mode+"/"+stage, func(t *testing.T) {
				m, real, overlay, expected := combinedFixture(t)
				request := filepath.Join(m.Root.Dir, "request.json")
				combinedWriteRequest(t, request, combinedRequest{real, overlay, stage})
				t.Setenv(combinedEnv, request)
				before, err := os.ReadFile(overlay)
				if err != nil {
					t.Fatal(err)
				}
				id := compactFileID(t, overlay)
				backing := filepath.Join(filepath.Dir(overlay), userdataBacking)
				backingBefore, err := os.ReadFile(backing)
				if err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(os.Args[0], "-test.run=^TestCombinedCompactParent$", "-test.timeout=45s")
				cmd.Env = append(os.Environ(), "MODAVD_TEST_COMBINED_ROOT="+m.Root.Dir, "MODAVD_TEST_COMBINED_MODE="+mode)
				var output bytes.Buffer
				cmd.Stdout, cmd.Stderr = &output, &output
				win.HideConsoleCmd(cmd)
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				finished := make(chan struct{})
				var parentErr error
				go func() { parentErr = cmd.Wait(); close(finished) }()
				t.Cleanup(func() { cmd.Process.Kill(); <-finished })
				h := lifetimeAwaitChild(t, request)
				calls, err := os.ReadFile(request + ".calls")
				if err != nil {
					t.Fatal(err)
				}
				assertDiskBusy(t, func(ctx context.Context) error { _, err := m.Start(ctx, 2, StartOptions{}); return err })
				assertDiskBusy(t, func(ctx context.Context) error { _, err := m.Delete(ctx, 2); return err })
				assertDiskBusy(t, func(ctx context.Context) error { _, err := m.Bridge(ctx, 2, "install"); return err })
				assertDiskBusy(t, func(ctx context.Context) error { _, err := m.DiskCompact(ctx, 2); return err })
				start := time.Now()
				info, err := m.DiskInfo(context.Background(), 2)
				if err != nil || info.AllocatedBytes != nil || info.ReclaimableBytes != nil || info.LogicalBytes != 64<<20 || info.OnDiskBytes == nil || !strings.Contains(strings.Join(info.Warnings, " "), "正在整理磁盘") || time.Since(start) > time.Second {
					t.Fatalf("unsafe info: %+v %v", info, err)
				}
				if after, err := os.ReadFile(request + ".calls"); err != nil || !bytes.Equal(calls, after) {
					t.Fatalf("busy/info launched qemu-img: %s %v", after, err)
				}
				if mode == "kill" {
					if err := cmd.Process.Kill(); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "cancel" {
					if err := os.WriteFile(request+".cancel", nil, 0600); err != nil {
						t.Fatal(err)
					}
				}
				select {
				case <-finished:
				case <-time.After(30 * time.Second):
					t.Fatal("parent did not finish")
				}
				if mode != "kill" && parentErr != nil {
					t.Fatalf("parent: %v\n%s", parentErr, &output)
				}
				lifetimeAssertExited(t, h, request)
				if after, err := os.ReadFile(overlay); err != nil || !bytes.Equal(before, after) || id != compactFileID(t, overlay) {
					t.Fatalf("interruption changed original: %v", err)
				}
				unlock, err := m.lockInstanceForCompact(2)
				if err != nil {
					t.Fatal(err)
				}
				unlock()
				tmp := filepath.Join(filepath.Dir(overlay), userdataCompactTmp)
				if mode != "kill" {
					if _, err := os.Stat(tmp); !os.IsNotExist(err) {
						t.Fatalf("scratch after cancel/deadline: %v", err)
					}
				}
				combinedWriteRequest(t, request, combinedRequest{real, overlay, ""})
				info, err = m.DiskInfo(context.Background(), 2)
				if err != nil || info.AllocatedBytes == nil {
					t.Fatalf("offline info did not recover: %+v %v", info, err)
				}
				res, err := m.DiskCompact(context.Background(), 2)
				if err != nil || res.Skipped || res.FreedBytes < 16<<20 || id == compactFileID(t, overlay) {
					t.Fatalf("retry: %+v %v", res, err)
				}
				if _, err := os.Stat(tmp); !os.IsNotExist(err) {
					t.Fatalf("retry left scratch: %v", err)
				}
				outRaw := filepath.Join(m.Root.Dir, "after.raw")
				if out, err := exec.Command(real, "convert", "-O", "raw", overlay, outRaw).CombinedOutput(); err != nil {
					t.Fatalf("unreadable original: %v %s", err, out)
				}
				if data, err := os.ReadFile(outRaw); err != nil || !bytes.Equal(data, expected) {
					t.Fatalf("guest content after retry: %v", err)
				}
				if b, err := os.ReadFile(backing); err != nil || !bytes.Equal(b, backingBefore) {
					t.Fatalf("backing changed: %v", err)
				}
				res, err = m.DiskCompact(context.Background(), 2)
				if err != nil || !res.Skipped {
					t.Fatalf("second retry did not skip: %+v %v", res, err)
				}
			})
		}
	}
}

func TestCombinedLinkedLowBenefit(t *testing.T) {
	for _, kind := range []string{"hardlink", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			m, real, overlay, _ := combinedFixture(t)
			request := filepath.Join(m.Root.Dir, "request.json")
			combinedWriteRequest(t, request, combinedRequest{real, overlay, ""})
			t.Setenv(combinedEnv, request)
			if res, err := m.DiskCompact(context.Background(), 2); err != nil || res.Skipped {
				t.Fatalf("initial rewrite: %+v %v", res, err)
			}
			alias := filepath.Join(filepath.Dir(overlay), "alias.qcow2")
			if kind == "hardlink" {
				if err := os.Link(overlay, alias); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Rename(overlay, alias); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(alias, overlay); err != nil {
					if errors.Is(err, syscall.ERROR_PRIVILEGE_NOT_HELD) {
						t.Skipf("account cannot create file symlinks: %v", err)
					}
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(alias)
			if err != nil {
				t.Fatal(err)
			}
			id := compactFileID(t, alias)
			tmp := filepath.Join(filepath.Dir(overlay), userdataCompactTmp)
			if err := os.WriteFile(tmp, []byte("leave this scratch"), 0600); err != nil {
				t.Fatal(err)
			}
			calls, err := os.ReadFile(request + ".calls")
			if err != nil {
				t.Fatal(err)
			}
			for _, busy := range []bool{false, true} {
				var unlock func()
				if busy {
					unlock, err = m.lockInstanceForCompact(2)
					if err != nil {
						t.Fatal(err)
					}
				}
				res, err := m.DiskCompact(context.Background(), 2)
				if busy {
					unlock()
				}
				if res != nil || errs.CodeOf(err) != errs.Unsupported {
					t.Fatalf("link bypassed by skip/lock: %+v %v", res, err)
				}
			}
			if after, err := os.ReadFile(alias); err != nil || !bytes.Equal(before, after) || id != compactFileID(t, alias) {
				t.Fatalf("linked data changed: %v", err)
			}
			if after, err := os.ReadFile(request + ".calls"); err != nil || !bytes.Equal(calls, after) {
				t.Fatalf("link invoked qemu-img: %v", err)
			}
			if b, err := os.ReadFile(tmp); err != nil || string(b) != "leave this scratch" {
				t.Fatalf("link cleaned scratch: %v", err)
			}
		})
	}
}

// ==================== disk_damage_integration_windows_test.go ====================
// Run with MODAVD_TEST_SDK_ROOT pointing to an existing SDK. Corrupt only a
// throwaway image's refcount, then exercise the real read-only diagnostic path.
func TestDiskDamagedAdviceIntegration(t *testing.T) {
	sdk := os.Getenv("MODAVD_TEST_SDK_ROOT")
	if sdk == "" {
		t.Skip("set MODAVD_TEST_SDK_ROOT to an existing SDK")
	}
	r := managerTestRoot(t, 3)
	if err := os.WriteFile(filepath.Join(r.Dir, root.MetadataFile), []byte(`{"sdkRoot":`+strconv.Quote(sdk)+`}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(sdk, "emulator", "qemu-img.exe")
	dir := avd.Dir(r, 3)
	for _, args := range [][]string{
		{"create", "-f", "qcow2", userdataBacking, "16M"},
		{"create", "-f", "qcow2", "-b", userdataBacking, "-F", "qcow2", userdataOverlay},
	} {
		cmd := exec.Command(exe, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	image := filepath.Join(dir, userdataOverlay)
	b, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	table := binary.BigEndian.Uint64(b[48:56])
	block := binary.BigEndian.Uint64(b[table : table+8])
	// Cluster zero (the header) is referenced but its refcount now claims it is free.
	b[block], b[block+1] = 0, 0
	if err := os.WriteFile(image, b, 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(r, nil)
	info, err := m.DiskInfo(context.Background(), 3)
	if err != nil || info.AllocatedBytes != nil || info.ReclaimableBytes != nil || !strings.Contains(strings.Join(info.Warnings, " "), "不会修复") {
		t.Fatalf("damage info: %+v %v", info, err)
	}
	_, err = m.DiskCompact(context.Background(), 3)
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(errs.As(err).Advice, "先备份") || !strings.Contains(errs.As(err).Advice, "modavd create") {
		t.Fatalf("damage advice: %v", err)
	}
	after, err := os.ReadFile(image)
	if err != nil || !bytes.Equal(b, after) {
		t.Fatal("diagnosis changed the damaged original")
	}
	unlock, err := m.lockInstanceForCompact(3)
	if err != nil {
		t.Fatalf("damage refusal leaked locks: %v", err)
	}
	unlock()
}

// ==================== disk_details_windows_test.go ====================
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

// ==================== disk_engine_gate_windows_test.go ====================
// logRecorder keeps every log level, unlike logx.Collector (warnings and
// errors only): the skipped disk steps are information.
type logRecorder struct {
	mu   sync.Mutex
	msgs []string
}

func (r *logRecorder) sink(_ logx.Level, msg string) {
	r.mu.Lock()
	r.msgs = append(r.msgs, msg)
	r.mu.Unlock()
}

func (r *logRecorder) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.msgs, "\n")
}

// markInstanceEngine writes instances.<i>.engine like B2's create does for a
// new instance. Tests supply the files for the paths they exercise.
func markInstanceEngine(t *testing.T, m *Manager, i int, k engine.Kind) {
	t.Helper()
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(root.InstanceEngineKey, jsonord.NewString(string(k)))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// An unknown engine still cannot reach the process scan or disk tools.
func TestDiskCommandsRefusedForUnknownEngine(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	markInstanceEngine(t, m, 3, engine.Kind("bogus"))
	asked := qemuScanRecorder(t)
	if _, err := m.DiskTrim(t.Context(), 3); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("trim: %v", err)
	}
	if _, err := m.DiskCompact(t.Context(), 3); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("compact: %v", err)
	}
	if len(*asked) != 0 {
		t.Fatalf("unexpected process scan: %v", *asked)
	}
}

// A classic disk with Next metadata is not the supported API 37 Play image.
func TestUpdateDataDiskRefusedForMismatchedImage(t *testing.T) {
	m := diskTestManager(t, 500<<30)
	ctx := context.Background()
	n := 64
	i := createFiles(t, m, &n)
	markInstanceEngine(t, m, i, engine.Next)
	cfgPath := avd.ConfigPath(m.Root, i)
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	bigger := 96
	for _, req := range []UpdateRequest{{DataPartitionGB: &bigger}, {DataDiskAuto: true}} {
		if _, err := m.Update(ctx, i, req); errs.CodeOf(err) != errs.Unsupported ||
			!strings.Contains(err.Error(), "这个系统镜像不支持") {
			t.Fatalf("%+v: err = %v", req, err)
		}
	}
	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) || configuredGB(t, m, i) != 64 {
		t.Fatalf("config changed: %d GB, %q -> %q", configuredGB(t, m, i), before, after)
	}
}

// Disk growth also refuses the mismatched image in the background. The
// download disk is a separate capability.
func TestBackgroundDiskStepsForNextEngine(t *testing.T) {
	m, _ := opsTestManager(t)
	rec := &logRecorder{}
	m.Log = logx.New(rec.sink)
	ctx := context.Background()
	n := 64
	i := createFiles(t, m, &n)
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(avd.DataDiskModeKey, jsonord.NewString(avd.DataDiskAuto))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	markInstanceEngine(t, m, i, engine.Next)
	said := rec.text

	m.applyAutoDisk(i)
	if got := configuredGB(t, m, i); got != 64 {
		t.Fatalf("auto grow: %d GB, log %q", got, said())
	}

	m.checkDataSpace(ctx, i)
	if m.Root.InstanceMeta(i).Has(dataSpaceKey) {
		t.Fatalf("data space: meta %v, log %q", m.Root.InstanceMeta(i).Has(dataSpaceKey), said())
	}

	// The download disk is one of the new engine's steps now: its gate lets it through (its guest commands
	// are covered by afterboot_next_test.go).
	in, err := avd.Get(m.Root, i)
	if err != nil {
		t.Fatal(err)
	}
	if m.skipDiskStep(in, func(d engine.DiskOps) bool { return d.DownloadDisk }, "下载盘") {
		t.Fatalf("download disk still skipped: log %q", said())
	}
}

// TestHostDataBytesUsesEngineDiskFiles: the status reads only the engine's own
// data disk names. A new instance with only classic files has no usage to report.
func TestHostDataBytesUsesEngineDiskFiles(t *testing.T) {
	m := diskTestManager(t, 500<<30)
	i := createFiles(t, m, nil)
	in, err := avd.Get(m.Root, i)
	if err != nil {
		t.Fatal(err)
	}
	if got := hostDataBytes(in.Dir, in.Engine); got != 3<<30 {
		t.Fatalf("classic host bytes = %d, want 3 GB", got)
	}
	markInstanceEngine(t, m, i, engine.Next)
	if in, err = avd.Get(m.Root, i); err != nil {
		t.Fatal(err)
	}
	if got := hostDataBytes(in.Dir, in.Engine); got != -1 {
		t.Fatalf("next host bytes = %d, want -1: classic disk names must not be read", got)
	}
}

func TestDiskTrimEngines(t *testing.T) {
	for _, name := range []string{"classic", "next", "offline", "booting", "noDiscard", "failedProbe", "failedTrim"} {
		t.Run(name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			noQemuProcesses(t)
			i := createFiles(t, m, nil)
			probe := "su 0 sh -c 'cat /sys/block/vdc/queue/discard_max_bytes'"
			if name != "classic" {
				markInstanceEngine(t, m, i, engine.Next)
				probe = "su 0 sh -c '" + nextDiscardProbe + "'"
			}
			if name != "offline" {
				qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{i: {PID: 4242}} }
			}
			rec := &logRecorder{}
			m.Log = logx.New(rec.sink)
			var probes, trims int
			m.ADB.Exec = func(_ context.Context, args []string, out, _ io.Writer) int {
				switch args[len(args)-1] {
				case "sys.boot_completed":
					if name != "booting" {
						fmt.Fprintln(out, 1)
					}
				case probe:
					probes++
					if name == "noDiscard" {
						fmt.Fprintln(out, 0)
						return 0
					}
					fmt.Fprintln(out, 4096)
					if name == "failedProbe" {
						return 1
					}
				case "su 0 sh -c 'sm idle-maint run'":
					trims++
					if name == "failedTrim" {
						return 1
					}
				default:
					t.Errorf("unexpected adb command: %q", args)
					return 1
				}
				return 0
			}
			res, err := m.DiskTrim(t.Context(), i)
			switch name {
			case "offline", "booting":
				if errs.CodeOf(err) != errs.Unsupported || probes != 0 || trims != 0 {
					t.Fatalf("early trim: %v %d %d", err, probes, trims)
				}
			case "noDiscard", "failedProbe":
				if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "数据盘支持空间回收") || probes != 1 || trims != 0 {
					t.Fatalf("discard gate: %v %d %d", err, probes, trims)
				}
				m.autoTrim(t.Context(), i, setupLaunched)
				if !strings.Contains(rec.text(), "/data") || probes != 2 || trims != 0 || r.InstanceMeta(i).Has(diskTrimAtKey) {
					t.Fatal("auto trim ignored missing discard")
				}
			case "failedTrim":
				if errs.CodeOf(err) != errs.Internal || res != nil || trims != 1 {
					t.Fatalf("trim error: %+v %v", res, err)
				}
			default:
				if err != nil || res == nil || *res != (DiskTrimResult{Index: i, DiscardMaxBytes: 4096}) || probes != 1 || trims != 1 || r.InstanceMeta(i).Has(diskTrimAtKey) {
					t.Fatalf("trim: %+v %v probes=%d trims=%d", res, err, probes, trims)
				}
			}
		})
	}
}

func TestCloneRejectsPendingDiskRecovery(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	writeTestFile(t, filepath.Join(avd.Dir(m.Root, i), "userdata.cmp.keep"), "")
	if _, err := m.Clone(t.Context(), i, CloneRequest{}); errs.DetailsOf(err)[errs.Reason] != emudisk.CompactImageChanged {
		t.Fatalf("clone with pending disk recovery: %v", err)
	}
	for _, action := range []string{"share", "shared", "verify-shared", "detach"} {
		if _, err := m.SharedDisk(t.Context(), i, action, nil); errs.DetailsOf(err)[errs.Reason] != emudisk.CompactImageChanged {
			t.Fatalf("%s with pending disk recovery: %v", action, err)
		}
	}
}

func TestCompactRejectsPendingSharedSwap(t *testing.T) {
	m, request, overlay := compactFakeManager(t, compactFakeRequest{LogArgs: true, OutputSize: 1 << 20})
	// A detach can stop after installing a private layer and removing
	// the marker, before clearing its swap record.
	pending := filepath.Join(filepath.Dir(overlay), ".modavd-share.pending")
	writeTestFile(t, pending, "interrupted")
	if _, err := m.DiskCompact(t.Context(), 2); errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(err.Error(), "上次共享数据盘操作尚未完成") {
		t.Fatalf("compact with unfinished swap: %v", err)
	}
	if _, err := os.Stat(request + ".calls"); !os.IsNotExist(err) {
		t.Fatalf("ran qemu-img before checking the swap: %v", err)
	}
	if data, err := os.ReadFile(pending); err != nil || string(data) != "interrupted" {
		t.Fatalf("swap record changed: %q %v", data, err)
	}
}

func TestCompactProtectsSourceUntilReplace(t *testing.T) {
	m, _, overlay := compactFakeManager(t, compactFakeRequest{OutputSize: 1 << 20})
	checked := 0
	_, err := m.diskCompact(t.Context(), 2, func(p Progress) {
		if p.Done != emudisk.CompactConverted && p.Done != 980 {
			return
		}
		checked++
		f, err := os.OpenFile(overlay, os.O_WRONLY, 0)
		if err == nil {
			f.Close()
			t.Errorf("original writable at %d", p.Done)
		} else if !errors.Is(err, syscall.Errno(32)) {
			t.Errorf("opening original at %d: %v", p.Done, err)
		}
	})
	if err != nil || checked != 2 {
		t.Fatalf("checked %d times, compact: %v", checked, err)
	}
}

type compactRetryContext struct {
	context.Context
	onRenameRetryWait chan func()
}

func (c compactRetryContext) Done() <-chan struct{} {
	select {
	case f := <-c.onRenameRetryWait:
		f()
	default:
	}
	return c.Context.Done()
}

func TestCompactReplaceBlocked(t *testing.T) {
	for _, mode := range []string{"transient", "exclusive", "cancel", "changed"} {
		t.Run(mode, func(t *testing.T) {
			m, _, overlay := compactFakeManager(t, compactFakeRequest{OutputSize: 1 << 20})
			tmp := filepath.Join(filepath.Dir(overlay), userdataCompactTmp)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			retry := compactRetryContext{ctx, make(chan func(), 1)}
			retried := false
			res, err := m.diskCompact(retry, 2, func(p Progress) {
				if p.Done != 980 {
					return
				}
				var hold *os.File
				var err error
				if mode == "exclusive" {
					path, _ := syscall.UTF16PtrFromString(tmp)
					var h syscall.Handle
					h, err = syscall.CreateFile(path, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
					if err == nil {
						hold = os.NewFile(uintptr(h), tmp)
					}
				} else {
					hold, err = os.Open(overlay)
				}
				if err != nil {
					t.Fatal(err)
				}
				release := sync.OnceFunc(func() { hold.Close() })
				t.Cleanup(release)
				retry.onRenameRetryWait <- func() {
					retried = true
					if mode == "cancel" {
						cancel()
						return
					}
					if mode == "changed" {
						if err := os.Truncate(overlay, 4096); err != nil {
							t.Fatal(err)
						}
					}
					release()
				}
			})
			if !retried {
				t.Fatalf("did not wait for replacement retry: %v", err)
			}
			switch mode {
			case "transient", "exclusive":
				if err != nil || res == nil || res.Skipped {
					t.Fatalf("short-lived reader prevented compact: %v", err)
				}
			case "cancel":
				if errs.CodeOf(err) != errs.Canceled {
					t.Fatalf("expected cancellation: %v", err)
				}
				if st, e := os.Stat(overlay); e != nil || st.Size() != 32<<20 {
					t.Fatalf("lost original: %v %v", st, e)
				}
			case "changed":
				if errs.DetailsOf(err)[errs.Reason] != emudisk.CompactImageChanged {
					t.Fatalf("expected changed image: %v", err)
				}
				if st, e := os.Stat(overlay); e != nil || st.Size() != 4096 {
					t.Fatalf("overwrote changed original: %v %v", st, e)
				}
				if st, e := os.Stat(tmp); e != nil || st.Size() != 1<<20 {
					t.Fatalf("lost verified copy: %v %v", st, e)
				}
				if _, e := os.Stat(tmp + ".keep"); e != nil {
					t.Fatalf("missing recovery marker: %v", e)
				}
			}
		})
	}
}

func TestCompactRejectsSwappedCopy(t *testing.T) {
	m, _, overlay := compactFakeManager(t, compactFakeRequest{OutputSize: 1 << 20})
	tmp := filepath.Join(filepath.Dir(overlay), userdataCompactTmp)
	original := compactFileID(t, overlay)
	var swapped [3]uint32
	_, err := m.diskCompact(t.Context(), 2, func(p Progress) {
		if p.Done != 980 {
			return
		}
		st, err := os.Stat(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, tmp+".aside"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tmp, make([]byte, st.Size()), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(tmp, st.ModTime(), st.ModTime()); err != nil {
			t.Fatal(err)
		}
		swapped = compactFileID(t, tmp)
	})
	if errs.DetailsOf(err)[errs.Reason] != emudisk.CompactImageChanged {
		t.Fatalf("expected changed copy: %v", err)
	}
	if compactFileID(t, overlay) != original || compactFileID(t, tmp) != swapped {
		t.Fatal("unexpected replacement or cleanup")
	}
}

// ==================== disk_integration_test.go ====================
// TestDiskCompactIntegration runs compact end to end against a real qemu-img -- the path the fake-manager unit tests
// cannot reach, and the one the `-T none` bug failed on for every real qcow2 overlay (ModAVD/ModAVD#2 P1-1). It is
// skipped unless MODAVD_TEST_SDK_ROOT points at an SDK whose emulator\qemu-img.exe exists, so CI without an SDK just
// skips it. Run it with MODAVD_TEST_SDK_ROOT set to such an SDK directory, e.g. MODAVD_TEST_SDK_ROOT=<SDK 目录>.
func TestDiskCompactIntegration(t *testing.T) {
	t.Run("EmptyBacking", func(t *testing.T) {
		testDiskCompactIntegration(t, false)
	})
	t.Run("BackingData", func(t *testing.T) {
		testDiskCompactIntegration(t, true)
	})
}

func testDiskCompactIntegration(t *testing.T, backingData bool) {
	t.Helper()
	sdk := os.Getenv("MODAVD_TEST_SDK_ROOT")
	if sdk == "" {
		t.Skip("set MODAVD_TEST_SDK_ROOT to an SDK with emulator\\qemu-img.exe to run the compact integration test")
	}
	qemuImg := filepath.Join(sdk, "emulator", "qemu-img.exe")
	if fi, err := os.Stat(qemuImg); err != nil || fi.IsDir() {
		t.Skipf("no qemu-img at %s: %v", qemuImg, err)
	}

	// A temp root whose SDK is the real one, with one powered-off instance.
	dir := opsTestTempDir(t)
	meta := `{"adbServerPort":20391,"scriptAdbServerPort":20392,"sdkRoot":` + strconv.Quote(sdk) + `}`
	if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	const i = 2
	avdDir := filepath.Join(r.AvdHome(), root.AvdName(i)+".avd")
	if err := os.MkdirAll(avdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.AvdHome(), root.AvdName(i)+".ini"), []byte("path="+avdDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(avdDir, "config.ini"), []byte("hw.cpu.ncore=4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if fs, _ := win.VolumeFileSystem(avdDir); !compactFileSystems[strings.ToUpper(fs)] {
		t.Skipf("compact runs only on NTFS/ReFS; %s is on %s", avdDir, fs)
	}
	if free, _ := win.DiskFree(avdDir); free < 3<<30 {
		t.Skipf("need >3 GiB free on the volume of %s for the compact integration test", avdDir)
	}

	// Both fixtures use the same real compact path below.
	backing := filepath.Join(avdDir, userdataBacking)
	overlay := filepath.Join(avdDir, userdataOverlay)
	src := filepath.Join(dir, "src.raw")
	qemu := func(args ...string) []byte {
		t.Helper()
		t.Logf("qemu-img %v", args)
		cmd := exec.Command(qemuImg, args...)
		cmd.Dir = avdDir // so the relative -B backing name resolves next to the output
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("qemu-img %v: %v\n%s", args, err, out)
		}
		return out
	}
	const inheritedOffset = 1 << 20
	const overwrittenOffset = 32 << 20
	inherited := bytes.Repeat([]byte{0x31}, 64<<10)
	overwritten := bytes.Repeat([]byte{0xa5}, 64<<10)
	if backingData {
		data := make([]byte, 64<<20)
		copy(data[inheritedOffset:], inherited)
		copy(data[overwrittenOffset:], bytes.Repeat([]byte{0x72}, len(overwritten)))
		if err := os.WriteFile(src, data, 0o644); err != nil {
			t.Fatal(err)
		}
		qemu("convert", "-f", "raw", "-O", "qcow2", src, userdataBacking)

		// Convert a delta with only the overwritten region allocated, then attach
		// the backing. The holes must inherit data rather than store a copy of it.
		clear(data)
		copy(data[overwrittenOffset:], overwritten)
		if err := os.WriteFile(src, data, 0o644); err != nil {
			t.Fatal(err)
		}
		qemu("convert", "-f", "raw", "-O", "qcow2", src, userdataOverlay)
		qemu("rebase", "-u", "-f", "qcow2", "-F", "qcow2", "-b", userdataBacking, userdataOverlay)
	} else {
		writePattern(t, src, 64<<20)
		qemu("create", "-f", "qcow2", userdataBacking, "64M")
		qemu("convert", "-O", "qcow2", "-B", userdataBacking, "-o", "backing_fmt=qcow2", src, userdataOverlay)
	}
	backingBefore, err := os.ReadFile(backing)
	if err != nil {
		t.Fatal(err)
	}
	verifyBackingData := func(stage string) {
		t.Helper()
		if !backingData {
			return
		}
		var extents []struct {
			Start  int64 `json:"start"`
			Length int64 `json:"length"`
			Depth  int   `json:"depth"`
			Data   bool  `json:"data"`
		}
		if err := json.Unmarshal(qemu("map", "--output=json", overlay), &extents); err != nil {
			t.Fatal(err)
		}
		raw := filepath.Join(dir, stage+".raw")
		qemu("convert", "-f", "qcow2", "-O", "raw", overlay, raw)
		guest, err := os.Open(raw)
		if err != nil {
			t.Fatal(err)
		}
		defer guest.Close()
		for _, region := range []struct {
			offset int64
			want   []byte
			depth  int
		}{
			{inheritedOffset, inherited, 1},
			{overwrittenOffset, overwritten, 0},
		} {
			mapped := false
			for _, extent := range extents {
				if extent.Start <= region.offset && extent.Start+extent.Length >= region.offset+int64(len(region.want)) && extent.Data && extent.Depth == region.depth {
					mapped = true
				}
			}
			if !mapped {
				t.Fatalf("%s: region at %d is not data at backing depth %d: %+v", stage, region.offset, region.depth, extents)
			}
			got := make([]byte, len(region.want))
			if _, err := guest.ReadAt(got, region.offset); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, region.want) {
				t.Fatalf("%s: guest data changed at %d", stage, region.offset)
			}
		}
	}
	verifyBackingData("before")

	// Keep a pristine copy (overlay + its backing) to confirm the guest-visible content survives the rewrite.
	pristineDir := filepath.Join(dir, "pristine")
	addCompactGarbage(t, overlay) // keep the convert/check/compare path covered after low-benefit skips
	if err := os.MkdirAll(pristineDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pristineOverlay := filepath.Join(pristineDir, userdataOverlay)
	copyFile(t, overlay, pristineOverlay)
	copyFile(t, backing, filepath.Join(pristineDir, userdataBacking))

	// The instance is powered off for the whole test.
	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{} }
	t.Cleanup(func() { qemuScan = saved })

	m := New(r, nil)
	ctx := context.Background()

	// info first: with a real qemu-img it computes the allocated/reclaimable figures.
	ires, err := m.DiskInfo(ctx, i)
	if err != nil {
		t.Fatalf("DiskInfo: %v", err)
	}
	if ires.AllocatedBytes == nil {
		t.Fatalf("DiskInfo did not compute allocated for a stopped instance: %+v", ires)
	}

	// compact: the whole convert -> check -> compare -> swap pipeline must succeed on a real qcow2 overlay.
	res, err := m.DiskCompact(ctx, i)
	if err != nil {
		t.Fatalf("DiskCompact: %v", err)
	}
	if res.Overlay != overlay {
		t.Errorf("result overlay = %q, want %q", res.Overlay, overlay)
	}
	if res.Skipped {
		t.Fatal("reclaimable fixture skipped the convert/check/compare path")
	}
	if res.FreedBytes < 0 {
		t.Errorf("freed bytes negative: %d", res.FreedBytes)
	}
	t.Logf("DiskCompact completed: %+v", res)
	verifyBackingData("after")
	if _, err := os.Stat(filepath.Join(avdDir, userdataCompactTmp)); !os.IsNotExist(err) {
		t.Errorf("temp file left behind after a successful compact: %v", err)
	}

	// The swapped-in overlay is a sound qcow2 ...
	if out, failure, err := m.runQemuImgCheck(ctx, overlay); err != nil || failure != "" {
		t.Fatalf("qemu-img check after compact: failure=%q err=%v\n%s", failure, err, out)
	}
	// ... and holds exactly the content it had before the rewrite.
	equal, err := m.compareEqual(ctx, pristineOverlay, overlay)
	if err != nil {
		t.Fatalf("compare after compact: %v", err)
	}
	if !equal {
		t.Fatal("content changed across compact")
	}

	// A stray temp from an interrupted run is removed and compact still runs (ModAVD/ModAVD#2 P2-1, R-1).
	strayTmp := filepath.Join(avdDir, userdataCompactTmp)
	if err := os.WriteFile(strayTmp, []byte("half-written junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.DiskCompact(ctx, i); err != nil {
		t.Fatalf("DiskCompact with a stray temp present: %v", err)
	}
	if _, err := os.Stat(strayTmp); !os.IsNotExist(err) {
		t.Errorf("stray temp not cleared: %v", err)
	}
	verifyBackingData("after-stray-temp")
	backingAfter, err := os.ReadFile(backing)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(backingBefore, backingAfter) {
		t.Fatal("backing file changed across compact")
	}
}

// writePattern writes n bytes of a deterministic non-zero pattern, so a convert onto an empty backing allocates
// clusters for all of it.
func writePattern(t *testing.T, path string, n int) {
	t.Helper()
	buf := make([]byte, n)
	for k := range buf {
		buf[k] = byte(k*31 + 7)
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// ==================== disk_links_windows_test.go ====================
// No SDK or process scan is needed: linked overlays must be refused before
// qemu-img, lock creation, or cleanup of a previous compact's scratch file.
func TestDiskCompactLinkedOverlay(t *testing.T) {
	for _, kind := range []string{"hardlink", "hardlink with alias", "symlink", "dangling symlink"} {
		for _, stray := range []bool{false, true} {
			name := kind
			if stray {
				name += "/stray temp"
			}
			t.Run(name, func(t *testing.T) {
				r := managerTestRoot(t, 2)
				avdDir := filepath.Join(r.AvdHome(), root.AvdName(2)+".avd")
				overlay := filepath.Join(avdDir, userdataOverlay)
				target := filepath.Join(r.Dir, "target.qcow2")
				alias := filepath.Join(r.Dir, "other-name.qcow2")
				data := bytes.Repeat([]byte("keep the original data\x00"), 64)
				if err := os.WriteFile(target, data, 0o600); err != nil {
					t.Fatal(err)
				}
				if kind != "hardlink" {
					if err := os.Link(target, alias); err != nil {
						t.Fatal(err) // NTFS hardlinks need no symlink privilege.
					}
				}
				linkTarget := target
				want := "个名称"
				if strings.HasPrefix(kind, "hardlink") {
					if err := os.Link(target, overlay); err != nil {
						t.Fatal(err)
					}
				} else {
					want = "链接或重定向"
					if kind == "dangling symlink" {
						linkTarget = filepath.Join(r.Dir, "missing.qcow2")
					}
					if err := os.Symlink(linkTarget, overlay); err != nil {
						if errors.Is(err, syscall.ERROR_PRIVILEGE_NOT_HELD) {
							t.Skipf("account cannot create file symlinks: %v", err)
						}
						t.Fatal(err)
					}
				}
				tmp := filepath.Join(avdDir, userdataCompactTmp)
				if stray {
					if err := os.WriteFile(tmp, []byte("previous compact scratch"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				paths := []string{overlay, target}
				if kind != "hardlink" {
					paths = append(paths, alias)
				}
				before := make([]os.FileInfo, len(paths))
				for k, path := range paths {
					var err error
					before[k], err = os.Lstat(path)
					if err != nil {
						t.Fatal(err)
					}
				}
				entries := compactLinkTree(t, r.Dir)
				res, err := New(r, nil).DiskCompact(context.Background(), 2)
				if res != nil || errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), want) ||
					strings.Contains(err.Error(), overlay) || !strings.Contains(errs.OutputOf(err), overlay) || errs.As(err).Advice == "" {
					t.Fatalf("DiskCompact = %+v, %v; want unsupported %s with path and advice", res, err, want)
				}
				t.Logf("refused before compact: %v", err)
				if got := compactLinkTree(t, r.Dir); !reflect.DeepEqual(got, entries) {
					t.Errorf("directory entries changed: before=%v after=%v", entries, got)
				}
				for k, path := range paths {
					after, err := os.Lstat(path)
					if err != nil || !os.SameFile(before[k], after) || before[k].Mode() != after.Mode() {
						t.Fatalf("file/link identity changed at %s: %v", path, err)
					}
					if kind == "dangling symlink" && path == overlay {
						continue
					}
					if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
						t.Errorf("content changed at %s: %v", path, err)
					}
				}
				if !strings.HasPrefix(kind, "hardlink") {
					if got, err := os.Readlink(overlay); err != nil || got != linkTarget {
						t.Errorf("symlink target changed: %q, %v", got, err)
					}
				}
				if stray {
					if got, err := os.ReadFile(tmp); err != nil || string(got) != "previous compact scratch" {
						t.Errorf("stray compact temp changed: %q, %v", got, err)
					}
				} else if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
					t.Errorf("compact copy created: %v", err)
				}
			})
		}
	}
}

func compactLinkTree(t *testing.T, dir string) []string {
	t.Helper()
	var entries []string
	if err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if err == nil {
			entries = append(entries, path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return entries
}

type compactReparseInfo struct{ os.FileInfo }

func (st compactReparseInfo) Sys() any {
	attrs := *st.FileInfo.Sys().(*syscall.Win32FileAttributeData)
	attrs.FileAttributes |= syscall.FILE_ATTRIBUTE_REPARSE_POINT
	return &attrs
}

func TestCompactOverlayLinkMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), userdataOverlay)
	if err := os.WriteFile(path, []byte("ordinary overlay"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("ordinary file", func(t *testing.T) {
		if err := checkCompactOverlayLinks(path, st); err != nil {
			t.Fatalf("ordinary file refused: %v", err)
		}
	})
	t.Run("reparse attribute without symlink mode", func(t *testing.T) {
		// Not all Windows reparse tags are reported as ModeSymlink by Go.
		// Supply the raw attribute while retaining an ordinary file's Mode.
		if err := checkCompactOverlayLinks(path, compactReparseInfo{st}); errs.CodeOf(err) != errs.Unsupported ||
			!strings.Contains(err.Error(), "链接或重定向") {
			t.Fatalf("non-symlink reparse attribute not refused: %v", err)
		}
	})
	t.Run("metadata unavailable", func(t *testing.T) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		// A stale Lstat must not allow compact to proceed if the handle query fails.
		if err := checkCompactOverlayLinks(path, st); errs.CodeOf(err) != errs.Internal ||
			!strings.Contains(errs.OutputOf(err), path) {
			t.Fatalf("metadata failure not reported: %v", err)
		}
	})
}

func TestDiskCompactMissingOverlay(t *testing.T) {
	for _, directory := range []bool{false, true} {
		t.Run(strconv.FormatBool(directory), func(t *testing.T) {
			r := managerTestRoot(t, 2)
			if directory {
				if err := os.Mkdir(filepath.Join(r.AvdHome(), root.AvdName(2)+".avd", userdataOverlay), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if res, err := New(r, nil).DiskCompact(context.Background(), 2); res != nil || errs.CodeOf(err) != errs.NotFound {
				t.Fatalf("missing/non-file overlay: %+v, %v", res, err)
			}
		})
	}
}

// ==================== disk_next_windows_test.go ====================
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
	if errs.CodeOf(err) != errs.NotFound || !strings.Contains(errs.OutputOf(err), "userdata.img.qcow2") ||
		strings.Contains(errs.LogText(err), "userdata-qemu.img.qcow2") {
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

// ==================== qemu_errors_windows_test.go ====================
func TestQemuUnsupportedReachesOperations(t *testing.T) {
	ctx := context.Background()
	for name, call := range map[string]func(*Manager) error{
		"show":    func(m *Manager) error { _, err := m.SetWindowVisible(ctx, 1, true); return err },
		"hide":    func(m *Manager) error { _, err := m.SetWindowVisible(ctx, 1, false); return err },
		"info":    func(m *Manager) error { _, err := m.Info(ctx, 1); return err },
		"running": func(m *Manager) error { _, err := m.StopTargets(ctx); return err },
		"list":    func(m *Manager) error { _, err := m.List(ctx); return err },
		"stop":    func(m *Manager) error { _, err := m.Stop(ctx, 1, StopOptions{}); return err },
		"start":   func(m *Manager) error { _, err := m.Start(ctx, 1, StartOptions{NoBridge: true}); return err },
		"bridge":  func(m *Manager) error { _, err := m.Bridge(ctx, 1, "verify"); return err },
		"shell":   func(m *Manager) error { _, err := m.Shell(ctx, 1, "id", time.Second); return err },
		"update": func(m *Manager) error {
			title := "test"
			_, err := m.Update(ctx, 1, UpdateRequest{Title: &title})
			return err
		},
		"delete": func(m *Manager) error { _, err := m.Delete(ctx, 1); return err },
		"install": func(m *Manager) error {
			apk := filepath.Join(m.Root.Dir, "test.apk")
			if err := os.WriteFile(apk, []byte("PK"), 0o644); err != nil {
				return err
			}
			_, err := m.InstallAPK(ctx, 1, apk)
			return err
		},
		"resume": func(m *Manager) error {
			if err := m.creationAttempt().Set(1, creationFailed, "test interrupted", ""); err != nil {
				return err
			}
			i := 1
			_, err := m.resumeCreate(ctx, CreateRequest{Index: &i, Resume: true})
			return err
		},
		"afterBoot": func(m *Manager) error {
			in, err := m.instance(1)
			if err != nil {
				return err
			}
			_, err = m.afterBoot(ctx, in, instsettings.Defaults(), setupLaunched, in.Orientation(), time.Time{}, "", "", nil)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := New(managerTestRoot(t, 1), nil)
			failure := errs.New(errs.Unsupported, "test snapshot unsupported")
			calls := injectQemuSnapshotError(t, failure)
			if err := call(m); !errors.Is(err, failure) {
				t.Fatalf("lost snapshot unsupported: %v", err)
			}
			if *calls == 0 {
				t.Fatal("operation never reached snapshot API")
			}
		})
	}
}

// ==================== qemu_img_job_windows_test.go ====================
var lifetimeKernel32 = syscall.NewLazyDLL("kernel32.dll")

type lifetimeJobBasicLimits struct {
	PerProcessUserTimeLimit, PerJobUserTimeLimit int64
	LimitFlags                                   uint32
	MinimumWorkingSetSize, MaximumWorkingSetSize uintptr
	ActiveProcessLimit                           uint32
	Affinity                                     uintptr
	PriorityClass, SchedulingClass               uint32
}

type lifetimeJobLimits struct {
	Basic                                                                        lifetimeJobBasicLimits
	IOCounters                                                                   [6]uint64
	ProcessMemoryLimit, JobMemoryLimit, PeakProcessMemoryUsed, PeakJobMemoryUsed uintptr
}

// The controller owns this job. Both test managers join it before their launch
// gates open, and neither can break away. They must create independent inner jobs.
func lifetimeOuterJob(t *testing.T) syscall.Handle {
	t.Helper()
	h, _, err := lifetimeKernel32.NewProc("CreateJobObjectW").Call(0, 0)
	if h == 0 {
		t.Fatal(err)
	}
	job := syscall.Handle(h)
	t.Cleanup(func() { syscall.CloseHandle(job) })
	var limits lifetimeJobLimits
	const killOnClose = 0x2000
	limits.Basic.LimitFlags = killOnClose // no BREAKAWAY_OK or SILENT_BREAKAWAY_OK
	if ok, _, err := lifetimeKernel32.NewProc("SetInformationJobObject").Call(h, 9, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
		t.Fatal(err)
	}
	var actual lifetimeJobLimits
	if ok, _, err := lifetimeKernel32.NewProc("QueryInformationJobObject").Call(h, 9, uintptr(unsafe.Pointer(&actual)), unsafe.Sizeof(actual), 0); ok == 0 {
		t.Fatal(err)
	}
	if actual.Basic.LimitFlags != killOnClose {
		t.Fatalf("outer job limits=%#x, want only KILL_ON_JOB_CLOSE", actual.Basic.LimitFlags)
	}
	return job
}

func lifetimeAssignOuterJob(t *testing.T, job syscall.Handle, pid uint32) {
	t.Helper()
	const processSetQuota = 0x100
	h, err := syscall.OpenProcess(processSetQuota|syscall.PROCESS_TERMINATE|syscall.PROCESS_QUERY_INFORMATION, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(h)
	if ok, _, err := lifetimeKernel32.NewProc("AssignProcessToJobObject").Call(uintptr(job), uintptr(h)); ok == 0 {
		t.Fatal(err)
	}
	lifetimeAssertInJob(t, h, job)
}

func lifetimeAssertInJob(t *testing.T, process, job syscall.Handle) {
	t.Helper()
	var member uint32
	if ok, _, err := lifetimeKernel32.NewProc("IsProcessInJob").Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&member))); ok == 0 {
		t.Fatal(err)
	}
	if member == 0 {
		t.Fatal("process escaped the outer job")
	}
}

// ==================== reclaim_test.go ====================
// reclaimHooks replaces what reclaim does to a guest for one test.
type reclaimHooks struct {
	running  bool
	windowed bool
	// windowedUnknown: whether it ran with a window cannot be told.
	windowedUnknown bool
	calls           []string
	starts          []StartOptions
	// startAdopts: Start finds the instance already running (another task's boot).
	startAdopts bool
	// launcher: what a failed start names as the emulator.exe it ran (qemu not yet registered).
	launcher host.Process
	// rooted answers the running boot's root probe.
	rooted bool
	// expects are what each stop was told to expect (nil for none).
	expects []*host.Process
	// what the steps return
	startErr, preflightErr, trimErr, stopErr, compactErr error
	wait                                                 trimWaitResult
	marker                                               float64
	marked                                               bool
}

func (h *reclaimHooks) install(t *testing.T) {
	t.Helper()
	find, start, stop, trim, wait, compact, windowed, marker, preflight, hasRoot := reclaimFindQemu, reclaimStart, reclaimStop,
		reclaimTrim, reclaimWaitTrim, reclaimCompact, reclaimWindowed, reclaimMarker, reclaimPreflight, reclaimHasRoot
	t.Cleanup(func() {
		reclaimFindQemu, reclaimStart, reclaimStop, reclaimTrim, reclaimWaitTrim, reclaimCompact,
			reclaimWindowed, reclaimMarker, reclaimPreflight, reclaimHasRoot = find, start, stop, trim, wait, compact, windowed, marker, preflight, hasRoot
	})
	reclaimFindQemu = func(*Manager, int) (host.Process, bool, error) {
		h.calls = append(h.calls, "find")
		if h.running {
			return host.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe"}, true, nil
		}
		return host.Process{}, false, nil
	}
	reclaimWindowed = func(*Manager, int, host.Process) (bool, bool) {
		h.calls = append(h.calls, "windowed")
		return h.windowed, !h.windowedUnknown
	}
	reclaimPreflight = func(*Manager, context.Context, int, bool) error {
		h.calls = append(h.calls, "preflight")
		return h.preflightErr
	}
	reclaimStart = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		h.calls = append(h.calls, "start")
		h.starts = append(h.starts, opt)
		if h.startErr != nil {
			if h.launcher.PID == 0 {
				return nil, h.startErr
			}
			// A cancel after the launch: the launcher ran, qemu is not registered yet.
			return &StartResult{Launched: true, launcher: h.launcher}, h.startErr
		}
		if h.startAdopts {
			return &StartResult{}, nil
		}
		return &StartResult{Launched: true, qemu: host.Process{PID: 900, Created: 7}}, nil
	}
	reclaimStop = func(_ *Manager, ctx context.Context, _ int, expect *host.Process) ([]string, error) {
		h.calls = append(h.calls, "stop")
		h.expects = append(h.expects, expect)
		if ctx.Err() != nil {
			h.calls = append(h.calls, "stop-canceled")
		}
		return nil, h.stopErr
	}
	reclaimHasRoot = func(*Manager, context.Context, int) bool {
		h.calls = append(h.calls, "root")
		return h.rooted
	}
	reclaimTrim = func(_ *Manager, _ context.Context, i int) (*DiskTrimResult, error) {
		h.calls = append(h.calls, "trim")
		if h.trimErr != nil {
			return nil, h.trimErr
		}
		return &DiskTrimResult{Index: i, DiscardMaxBytes: 4096}, nil
	}
	reclaimWaitTrim = func(_ *Manager, _ context.Context, _ int, marker float64) trimWaitResult {
		h.calls = append(h.calls, fmt.Sprintf("wait %.1f", marker))
		return h.wait
	}
	reclaimCompact = func(_ *Manager, _ context.Context, i int, _ func(Progress)) (*DiskCompactResult, error) {
		h.calls = append(h.calls, "compact")
		if h.compactErr != nil {
			return nil, h.compactErr
		}
		return &DiskCompactResult{Index: i, FreedBytes: 1 << 30}, nil
	}
	reclaimMarker = func(*Manager, context.Context, int) (float64, bool) {
		h.calls = append(h.calls, "marker")
		return h.marker, h.marked
	}
}

func (h *reclaimHooks) trace() string { return strings.Join(h.calls, " ") }

// An instance that is off is booted headless, trimmed and waited for, shut down
// and compacted, and stays off.
func TestDiskReclaimStoppedInstance(t *testing.T) {
	h := &reclaimHooks{marked: true, marker: 12.5, wait: trimWaitResult{Confirmed: true}}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Stopped || res.WasRunning || res.Restarted || !res.TrimConfirmed || res.TrimTimedOut ||
		res.TrimMessage != "" || res.DiscardMaxBytes != 4096 || res.Compact == nil || res.Compact.FreedBytes != 1<<30 {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find preflight start marker trim wait 12.5 stop compact" {
		t.Fatalf("steps: %s", got)
	}
	if len(h.starts) != 1 || !h.starts[0].Headless || h.starts[0].Window || !h.starts[0].noAutoTrim {
		t.Fatalf("start options %+v", h.starts)
	}
}

// A running instance is refused without Yes, and with it is trimmed, shut down,
// compacted and started again the way it ran (window or headless).
func TestDiskReclaimRunningNeedsYes(t *testing.T) {
	for _, windowed := range []bool{true, false} {
		h := &reclaimHooks{running: true, windowed: windowed, marked: true, marker: 7, wait: trimWaitResult{Confirmed: true}}
		h.install(t)
		m := New(managerTestRoot(t, 3), nil)
		if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); errs.CodeOf(err) != errs.Busy ||
			!strings.Contains(err.Error(), "--yes") {
			t.Fatalf("windowed %v without yes: %v", windowed, err)
		}
		if got := h.trace(); got != "find" {
			t.Fatalf("windowed %v asked nothing more: %s", windowed, got)
		}
		h.calls = nil
		res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
		if err != nil {
			t.Fatalf("windowed %v: %v", windowed, err)
		}
		if !res.WasRunning || !res.Restarted || res.Stopped {
			t.Fatalf("windowed %v result %+v", windowed, res)
		}
		if got := h.trace(); got != "find windowed preflight marker trim wait 7.0 stop compact start" {
			t.Fatalf("windowed %v steps: %s", windowed, got)
		}
		if len(h.starts) != 1 || h.starts[0].Window != windowed || h.starts[0].Headless != !windowed {
			t.Fatalf("windowed %v start options %+v", windowed, h.starts)
		}
	}
}

// Another task boots the instance between the look and this start: Start adopts
// that boot, and this call neither trims it nor shuts it down.
func TestDiskReclaimDoesNotStopBootStartedElsewhere(t *testing.T) {
	h := &reclaimHooks{startAdopts: true, marked: true}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if errs.CodeOf(err) != errs.Busy || res != nil {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if !strings.Contains(err.Error(), "别的任务") {
		t.Fatalf("err %v does not say whose boot it is", err)
	}
	if got := h.trace(); got != "find preflight start" {
		t.Fatalf("steps: %s", got)
	}
}

// Every stop is told which qemu this call answers for: the one found running, or
// the one its own start launched.
func TestDiskReclaimStopsOnlyItsOwnBoot(t *testing.T) {
	h := &reclaimHooks{running: true, marked: true}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	if len(h.expects) != 1 || h.expects[0] == nil || h.expects[0].PID != 4242 {
		t.Fatalf("running: expects %+v", h.expects)
	}

	h = &reclaimHooks{marked: true}
	h.install(t)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(h.expects) != 1 || h.expects[0] == nil || h.expects[0].PID != 900 {
		t.Fatalf("launched: expects %+v", h.expects)
	}
}

// A stop that kept another boot is busy, not a shutdown this reclaim did.
func TestReclaimStopKeptIsBusy(t *testing.T) {
	saved := qemuScan
	t.Cleanup(func() { qemuScan = saved })
	m := New(managerTestRoot(t, 3), nil)
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: {PID: 30, Created: 300}} }
	other := host.Process{PID: 31, Created: 301}
	if _, err := reclaimStop(m, t.Context(), 3, &other); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("err = %v", err)
	} else if d := errs.DetailsOf(err); d[errs.Reason] != "running" {
		t.Fatalf("details %v", d)
	}
}

// nextPlayInstance turns managerTestRoot's instance 3 into a Next Play one.
func nextPlayInstance(t *testing.T, m *Manager) *avd.Instance {
	t.Helper()
	markInstanceEngine(t, m, 3, engine.Next)
	in, err := m.instance(3)
	if err != nil {
		t.Fatal(err)
	}
	// avd.Instance.NextPlay reads the image from the sysdir.
	f, err := os.OpenFile(filepath.Join(in.Dir, "config.ini"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("image.sysdir.1=android-37.0\\google_apis_playstore\\x86_64\n"); err == nil {
		err = f.Close()
	} else {
		f.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	in, err = m.instance(3)
	if err != nil {
		t.Fatal(err)
	}
	if !in.NextPlay() {
		t.Fatalf("not a Play instance: %q", in.Config.Value("image.sysdir.1"))
	}
	return in
}

// A Next Play instance with KernelSU off boots without root: no boot for a reclaim
// that cannot run, only the offline compact, and the result says so.
func TestDiskReclaimNextPlayKernelSUOffStaysOff(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	in := nextPlayInstance(t, m)
	writeSettingsFile(t, in.Dir, "[guest]\nnext_kernelsu = \"off\"\n")
	h := &reclaimHooks{}
	h.install(t)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.ReclaimSkipped || res.ReclaimMessage == "" || res.Compact == nil || !res.Stopped || res.WasRunning ||
		res.TrimConfirmed || res.Restarted {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find compact" {
		t.Fatalf("steps: %s", got)
	}
}

// A running Next Play instance is judged by the root this boot really has, not by
// modavd.toml: without root there is no trim, but it is still compacted and
// started again.
func TestDiskReclaimNextPlayRunningWithoutRoot(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	in := nextPlayInstance(t, m)
	writeSettingsFile(t, in.Dir, "[guest]\nnext_kernelsu = \"off\"\n")
	h := &reclaimHooks{running: true, rooted: false}
	h.install(t)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.ReclaimSkipped || res.ReclaimMessage == "" || res.Compact == nil || !res.Restarted || res.Stopped ||
		res.TrimConfirmed {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find windowed root preflight stop compact start" {
		t.Fatalf("steps: %s", got)
	}
	if len(h.starts) != 1 || h.starts[0].noAutoTrim {
		t.Fatalf("restart options %+v: a boot without root may run its own trim", h.starts)
	}
}

// The next boot's setting says nothing about a running one: with the file off but
// root really there, the trim runs.
func TestDiskReclaimRunningJudgedByActualRoot(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	in := nextPlayInstance(t, m)
	writeSettingsFile(t, in.Dir, "[guest]\nnext_kernelsu = \"off\"\n")
	h := &reclaimHooks{running: true, rooted: true, marked: true, marker: 3, wait: trimWaitResult{Confirmed: true}}
	h.install(t)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.ReclaimSkipped || !res.TrimConfirmed {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find windowed root preflight marker trim wait 3.0 stop compact start" {
		t.Fatalf("steps: %s", got)
	}
}

// An engine without the disk tools is refused before anything boots.
func TestDiskReclaimUnsupportedEngineDoesNotBoot(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	markInstanceEngine(t, m, 3, engine.Kind("bogus"))
	h := &reclaimHooks{marked: true}
	h.install(t)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("err = %v", err)
	}
	if got := h.trace(); got != "" {
		t.Fatalf("touched something: %s", got)
	}
}

// A wait that hits its limit is reported, and the compaction still runs.
func TestDiskReclaimTrimTimeoutStillCompacts(t *testing.T) {
	h := &reclaimHooks{marked: true, wait: trimWaitResult{TimedOut: true}}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.TrimConfirmed || !res.TrimTimedOut || res.Compact == nil || !res.Stopped {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find preflight start marker trim wait 0.0 stop compact" {
		t.Fatalf("steps: %s", got)
	}
}

// Without a marker there is nothing to wait for.
func TestDiskReclaimNoMarkerDoesNotWait(t *testing.T) {
	h := &reclaimHooks{marked: false}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.TrimConfirmed || res.TrimMessage == "" || !res.Stopped {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find preflight start marker trim stop compact" {
		t.Fatalf("steps: %s", got)
	}
}

// A failed step ends the run there; an instance that was off is shut down again.
func TestDiskReclaimFailureStopsStoppedInstance(t *testing.T) {
	cases := []struct {
		name string
		set  func(*reclaimHooks)
		want string
	}{
		// A start canceled while another task's boot held the lock names no qemu:
		// there is nothing here to stop (it must not shut that boot down).
		{"start canceled without a qemu", func(h *reclaimHooks) {
			h.startErr = errs.Wrap(errs.Canceled, context.Canceled, "已取消")
		}, "find preflight start"},
		{"trim", func(h *reclaimHooks) { h.trimErr = errs.New(errs.Internal, "trim 失败") },
			"find preflight start marker trim stop"},
		{"stop", func(h *reclaimHooks) { h.stopErr = errs.New(errs.Internal, "关不掉") },
			"find preflight start marker trim wait 0.0 stop stop"},
		{"compact", func(h *reclaimHooks) { h.compactErr = errs.New(errs.Internal, "整理失败") },
			"find preflight start marker trim wait 0.0 stop compact"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &reclaimHooks{marked: true}
			c.set(h)
			h.install(t)
			m := New(managerTestRoot(t, 3), nil)
			if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); err == nil {
				t.Fatal("no error")
			}
			if got := h.trace(); got != c.want {
				t.Fatalf("steps: %s, want %s", got, c.want)
			}
		})
	}
}

// A start canceled after its launcher ran but before qemu registered is still this
// round's: the qemu that registers as that launcher's child is stopped, and only it.
func TestDiskReclaimCancelAfterLauncherStopsChildQemu(t *testing.T) {
	savedScan := qemuScan
	t.Cleanup(func() { qemuScan = savedScan })
	launcher := host.Process{PID: 30, Created: 300}
	q := host.Process{PID: 31, Created: 301, PPID: 30}
	scans := 0
	qemuScan = func([]int) map[int]host.Process {
		scans++
		if scans < 3 {
			return map[int]host.Process{}
		}
		return map[int]host.Process{3: q}
	}
	savedAlive := bootLauncherAlive
	bootLauncherAlive = func(host.Process) bool { return true }
	t.Cleanup(func() { bootLauncherAlive = savedAlive })
	setTestVar(t, &startingQemuWait, time.Second)
	setTestVar(t, &startingQemuPoll, time.Millisecond)

	h := &reclaimHooks{marked: true, launcher: launcher, startErr: errs.Wrap(errs.Canceled, context.Canceled, "已取消")}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("err = %v", err)
	}
	if len(h.expects) != 1 || h.expects[0] == nil || *h.expects[0] != q {
		t.Fatalf("expects %+v", h.expects)
	}
	if got := h.trace(); got != "find preflight start stop" {
		t.Fatalf("steps: %s", got)
	}
}

// A qemu that is not the launcher's child is not this call's: after the wait the
// launcher tree is ended instead, never the instance's current qemu.
func TestDiskReclaimCancelAfterLauncherLeavesForeignQemu(t *testing.T) {
	savedScan := qemuScan
	t.Cleanup(func() { qemuScan = savedScan })
	foreign := host.Process{PID: 41, Created: 401, PPID: 40}
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: foreign} }
	launcher := host.Process{PID: 30, Created: 300}
	savedAlive, savedKill := bootLauncherAlive, bootKillTree
	bootLauncherAlive = func(host.Process) bool { return true }
	var killed []host.Process
	bootKillTree = func(p host.Process) error { killed = append(killed, p); return nil }
	t.Cleanup(func() { bootLauncherAlive, bootKillTree = savedAlive, savedKill })
	setTestVar(t, &startingQemuWait, 20*time.Millisecond)
	setTestVar(t, &startingQemuPoll, time.Millisecond)

	h := &reclaimHooks{marked: true, launcher: launcher, startErr: errs.Wrap(errs.Canceled, context.Canceled, "已取消")}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("err = %v", err)
	}
	if len(h.expects) != 0 {
		t.Fatalf("stopped the instance's qemu by index: %+v", h.expects)
	}
	if len(killed) != 1 || killed[0] != launcher {
		t.Fatalf("killed %+v", killed)
	}
}

func TestDiskReclaimDoesNotRestartChangedDisk(t *testing.T) {
	failure := errs.WithDetail(errs.New(errs.Busy, "disk changed"), errs.Reason, emudisk.CompactImageChanged)
	h := &reclaimHooks{running: true, marked: true, compactErr: failure}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
	if err != failure || !res.Stopped || res.Restarted || len(h.starts) != 0 {
		t.Fatalf("steps: %s, result %+v, error %v", h.trace(), res, err)
	}
}

func TestDiskReclaimRunningRestartedOnCompactFailure(t *testing.T) {
	h := &reclaimHooks{running: true, marked: true, compactErr: errs.New(errs.Internal, "整理失败")}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
	if errs.CodeOf(err) != errs.Internal || !res.Restarted || res.Compact != nil {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if got := h.trace(); got != "find windowed preflight marker trim wait 0.0 stop compact start" {
		t.Fatalf("steps: %s", got)
	}
	if len(h.starts) != 1 || h.starts[0].Window || !h.starts[0].Headless {
		t.Fatalf("restart options %+v", h.starts)
	}
}

// What the compact would surely refuse is refused before the instance is booted
// or shut down.
func TestDiskReclaimPreflightRefusal(t *testing.T) {
	refused := errs.New(errs.Unsupported, "数据盘所在卷是 exFAT")
	for _, running := range []bool{false, true} {
		h := &reclaimHooks{running: running, preflightErr: refused}
		h.install(t)
		m := New(managerTestRoot(t, 3), nil)
		opt := DiskReclaimOptions{Yes: true}
		res, err := m.DiskReclaim(t.Context(), 3, opt)
		if errs.CodeOf(err) != errs.Unsupported || res == nil {
			t.Fatalf("running %v: res %+v, err %v", running, res, err)
		}
		want := "find preflight"
		if running {
			want = "find windowed preflight"
		}
		if got := h.trace(); got != want {
			t.Fatalf("running %v steps: %s", running, got)
		}
	}
}

// When it cannot be told whether the instance ran with a window, it is brought
// back with one: the user at least sees it.
func TestDiskReclaimUnknownWindowStartsWindowed(t *testing.T) {
	h := &reclaimHooks{running: true, windowed: false, windowedUnknown: true, marked: true}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
	if err != nil || !res.Restarted {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if len(h.starts) != 1 || !h.starts[0].Window || h.starts[0].Headless {
		t.Fatalf("start options %+v", h.starts)
	}
}

// The preflight refuses before any boot or shutdown what the compact would
// surely refuse: a missing overlay, a snapshots directory, a non-journaled
// volume, and not even the minimum free space.
func TestReclaimPreflight(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	markInstanceEngine(t, m, 3, engine.Next)
	in, err := m.instance(3)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := requireDiskEngine(in, func(d engine.DiskOps) bool { return d.Compact }, "整理磁盘")
	if err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(in.Dir, spec.DataDiskOverlay())
	withVar(t, &volumeFileSystem, func(string) (string, error) { return "NTFS", nil })
	free := uint64(500 << 30)
	withVar(t, &hostDiskFree, func(string) (uint64, error) { return free, nil })

	if err := m.reclaimPreflight(t.Context(), 3, true); err != nil {
		t.Fatalf("a boot creates the overlay: %v", err)
	}
	if err := m.reclaimPreflight(t.Context(), 3, false); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("missing overlay: %v", err)
	}
	writeQcow2TestImage(t, overlay, 64<<30, 16)
	if err := m.reclaimPreflight(t.Context(), 3, false); err != nil {
		t.Fatalf("a plain overlay: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(in.Dir, "snapshots", "saved"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.reclaimPreflight(t.Context(), 3, false); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "快照") {
		t.Fatalf("snapshots: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(in.Dir, "snapshots")); err != nil {
		t.Fatal(err)
	}
	withVar(t, &volumeFileSystem, func(string) (string, error) { return "exFAT", nil })
	if err := m.reclaimPreflight(t.Context(), 3, false); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "NTFS") {
		t.Fatalf("exFAT: %v", err)
	}
	withVar(t, &volumeFileSystem, func(string) (string, error) { return "NTFS", nil })
	free = 1 << 30
	if err := m.reclaimPreflight(t.Context(), 3, false); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "可用空间") {
		t.Fatalf("no space: %v", err)
	}
}

// A boot marked as a reclaim boot leaves the automatic trim to reclaim, which does its own.
func TestAfterBootNextNoAutoTrim(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fakeNextQemu(t)
	fastDebloatWait(t)
	f := &nextBootFake{discard: 4096}
	m.ADB.Exec = f.exec
	run := func(ctx context.Context) {
		t.Helper()
		if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}
	run(t.Context()) // the first setup: its fresh disk is not trimmed
	if n := f.count("sm idle-maint run"); n != 0 {
		t.Fatalf("the first setup trimmed %d times", n)
	}
	run(withoutAutoTrim(t.Context()))
	if n := f.count("sm idle-maint run"); n != 0 {
		t.Fatalf("a reclaim boot trimmed %d times itself", n)
	}
	run(t.Context())
	if n := f.count("sm idle-maint run"); n != 1 {
		t.Fatalf("a normal later boot trimmed %d times, want 1", n)
	}
}

// ---- the vold wait -------------------------------------------------------------------

// voldLog is one line in logcat's -v monotonic format.
func voldLog(at float64, pid, tid int, msg string) string {
	return fmt.Sprintf("%10.3f %4d %4d I vold    : %s", at, pid, tid, msg)
}

// guestAnswers answers the guest commands of the wait through the reclaimGuest hook.
type guestAnswers struct {
	cmds []string
	// answer gets the command and its number (1 for the first) and returns adb's result.
	answer func(cmd string, n int) adb.Result
}

func (g *guestAnswers) install(t *testing.T) {
	t.Helper()
	guest := reclaimGuest
	t.Cleanup(func() { reclaimGuest = guest })
	reclaimGuest = func(_ *Manager, _ context.Context, _ int, command string) adb.Result {
		g.cmds = append(g.cmds, command)
		return g.answer(command, len(g.cmds))
	}
}

func countPrefix(cmds []string, prefix string) int {
	n := 0
	for _, c := range cmds {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func fastReclaimWait(t *testing.T) {
	t.Helper()
	limit, every := emureclaim.WaitLimit, emureclaim.WaitEvery
	emureclaim.WaitLimit, emureclaim.WaitEvery = 50*time.Millisecond, time.Millisecond
	t.Cleanup(func() { emureclaim.WaitLimit, emureclaim.WaitEvery = limit, every })
}

// The marker is taken in logcat's own clock: a log line written and read back.
// When that fails, /proc/uptime is the fallback.
func TestGuestMarker(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(cmd string, n int) adb.Result {
		switch {
		case strings.Contains(cmd, "reclaim-marker"):
			if n != 1 {
				t.Fatalf("marker asked again after a good answer: %q", cmd)
			}
			return adb.Result{Code: 0, Out: "  12.345  101  202 I ModAVD  : reclaim-marker\n"}
		case cmd == "cat /proc/uptime":
			return adb.Result{Code: 0, Out: "99.5 400.0\n"}
		}
		t.Fatalf("command %q", cmd)
		return adb.Result{}
	}}
	g.install(t)
	if at, ok := m.guestMarker(t.Context(), 3); !ok || at != 12.345 {
		t.Fatalf("marker = %v %v", at, ok)
	}

	g = &guestAnswers{answer: func(cmd string, _ int) adb.Result {
		if strings.Contains(cmd, "reclaim-marker") {
			return adb.Result{Code: 1}
		}
		if cmd == "cat /proc/uptime" {
			return adb.Result{Code: 0, Out: "99.5 400.0\n"}
		}
		t.Fatalf("command %q", cmd)
		return adb.Result{}
	}}
	g.install(t)
	if at, ok := m.guestMarker(t.Context(), 3); !ok || at != 99.5 {
		t.Fatalf("fallback marker = %v %v", at, ok)
	}
}

func TestWaitTrimDone(t *testing.T) {
	fastReclaimWait(t)
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(cmd string, n int) adb.Result {
		if !strings.HasSuffix(cmd, `-v monotonic -b main,system -s "vold:*"`) {
			t.Fatalf("command %q", cmd)
		}
		start := voldLog(10, 1, 2, "Starting trim of /data") + "\n"
		if n == 1 {
			return adb.Result{Code: 0, Out: voldLog(7, 1, 2, "Starting trim of /data") + "\n" +
				voldLog(8, 1, 2, "Trimmed 4096 bytes on /data in 900ms") + "\n" + start}
		}
		// A burst of unrelated boot logs pushes the start out of logcat's tail before tag filtering.
		if strings.Contains(cmd, " -t ") {
			start = ""
		}
		return adb.Result{Code: 0, Out: start + voldLog(11, 1, 2, "Trimmed 4096 bytes on /data in 900ms") + "\n"}
	}}
	g.install(t)
	if got := m.waitTrimDone(t.Context(), 3, 9); !got.Confirmed || got.TimedOut || got.Message != "" {
		t.Fatalf("wait = %+v after %d polls", got, len(g.cmds))
	}
	if n := countPrefix(g.cmds, "logcat"); n != 2 {
		t.Fatalf("logcat polls = %d, want 2", n)
	}
}

func TestWaitTrimDoneTimeout(t *testing.T) {
	fastReclaimWait(t)
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(string, int) adb.Result { return adb.Result{Code: 0, Out: "nothing\n"} }}
	g.install(t)
	got := m.waitTrimDone(t.Context(), 3, 9)
	if !got.TimedOut || got.Confirmed || got.Message != "" {
		t.Fatalf("wait = %+v", got)
	}
}

func TestWaitTrimDoneCanceled(t *testing.T) {
	fastReclaimWait(t)
	emureclaim.WaitEvery = 10 * time.Millisecond
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(string, int) adb.Result { return adb.Result{Code: 0, Out: "nothing\n"} }}
	g.install(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
	defer cancel()
	if got := m.waitTrimDone(ctx, 3, 9); got.Confirmed || got.TimedOut {
		t.Fatalf("wait = %+v", got)
	}
}

// The off path uses Start's own progress, the on path has a final restart,
// and an unrooted offline instance uses the entire bar for just the compact.
func TestReclaimBarThroughDiskReclaim(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		running, noRoot, fail bool
		want                  string
	}{
		{"off", false, false, false, "reclaim_boot reclaim_trim reclaim_wait reclaim_stop reclaim_compact done"},
		{"on", true, false, false, "reclaim_trim reclaim_wait reclaim_stop reclaim_compact reclaim_restart done"},
		{"compact only", false, true, false, "reclaim_compact done"},
		{"running without root", true, true, false, "reclaim_stop reclaim_compact reclaim_restart done"},
		{"failed rewrite", false, true, true, "reclaim_compact"},
		{"restored after failure", true, false, true, "reclaim_trim reclaim_wait reclaim_stop reclaim_compact reclaim_restart"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &reclaimHooks{running: tc.running, marked: true, wait: trimWaitResult{Confirmed: true}}
			if tc.fail {
				h.compactErr = fmt.Errorf("rewrite failed")
			}
			h.install(t)
			m := New(managerTestRoot(t, 3), nil)
			if tc.noRoot {
				in := nextPlayInstance(t, m)
				writeSettingsFile(t, in.Dir, "[guest]\nnext_kernelsu = \"off\"\n")
			}
			originalStart := reclaimStart
			reclaimStart = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
				if opt.Progress == nil {
					t.Fatal("missing nested start progress")
				}
				opt.Progress(Progress{Step: "boot", Done: 250, Total: 1000})
				opt.Progress(Progress{Step: "done", Done: 1000, Total: 1000})
				return originalStart(m, ctx, i, opt)
			}
			originalCompact := reclaimCompact
			reclaimCompact = func(m *Manager, ctx context.Context, i int, send func(Progress)) (*DiskCompactResult, error) {
				if send == nil {
					t.Fatal("missing compact progress")
				}
				send(Progress{Done: 45, Total: 100})
				return originalCompact(m, ctx, i, send)
			}
			var events []Progress
			_, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true, Progress: func(p Progress) { events = append(events, p) }})
			if (err != nil) != tc.fail {
				t.Fatalf("err %v", err)
			}
			wantSteps := len(strings.Fields(strings.TrimSuffix(tc.want, " done")))
			var steps []string
			last := -1
			sawCompact := false
			for _, p := range events {
				if p.Total != progressTotal || p.Done < last || (p.Done == p.Total) != (p.Step == "done") {
					t.Fatalf("bad event %+v after %d", p, last)
				}
				last = p.Done
				if len(steps) == 0 || steps[len(steps)-1] != p.Step {
					steps = append(steps, p.Step)
				}
				if p.Step != "done" && !strings.Contains(p.Message, fmt.Sprintf("第 %d/%d 步：", len(steps), wantSteps)) {
					t.Fatalf("unnumbered step %+v", p)
				}
				if p.Step == "reclaim_compact" && p.StepPercent == 45 {
					sawCompact = true
					if p.Done == 0 || p.Done == p.Total || (wantSteps == 1 && p.Done != 450) {
						t.Fatalf("compact not mapped: %+v", p)
					}
				}
			}
			if !sawCompact || strings.Join(steps, " ") != tc.want || events[0].Done != 0 {
				t.Fatalf("steps %q, events %+v", steps, events)
			}
		})
	}
}

// ==================== syncio_test.go ====================
func syncIOManager(t *testing.T) (*Manager, *avd.Instance) {
	t.Helper()
	dir := t.TempDir()
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	instDir := filepath.Join(r.AvdHome(), "mas_3.avd")
	for _, d := range []string{filepath.Dir(r.EmulatorExe()), instDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := filepath.Join(instDir, "config.ini")
	if err := os.WriteFile(cfg, []byte("hw.cpu.ncore=4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ini, err := avd.ReadIni(cfg)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Root: r, Log: logx.Nop(), ADB: adb.New(r, logx.Nop())}
	return m, &avd.Instance{Index: 3, Name: "mas_3", Dir: instDir, Config: ini}
}

func TestSyncIOQemuArgs(t *testing.T) {
	t.Setenv(hostlaunch.SyncIOEnv, "")
	m, inst := syncIOManager(t)
	rel, err := filepath.Rel(filepath.Dir(m.Root.EmulatorExe()), filepath.Join(inst.Dir, hostlaunch.CSTFileName))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-global", "virtio-blk-pci.ioeventfd=off", "-acpitable", "file=" + rel}
	if got := hostlaunch.SyncIOArgs(m.Root, m.Log, inst, envSettings(inst).SyncIO); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if b, err := os.ReadFile(filepath.Join(inst.Dir, hostlaunch.CSTFileName)); err != nil || !bytes.Equal(b, hostlaunch.CSTTable(4, hostlaunch.CSTLatencyUS)) {
		t.Errorf("table for the instance's 4 CPUs: %d bytes, err %v", len(b), err)
	}
	// they end up after the manager's other QEMU arguments
	args := hostlaunch.SDKArgs("mas_3", 20030, 4096, hostlaunch.ArgsOptions{Headless: true}, hostlaunch.SyncIOArgs(m.Root, m.Log, inst, envSettings(inst).SyncIO)...)
	if n := len(masArgsHeadless); !reflect.DeepEqual(args[:n], masArgsHeadless) || !reflect.DeepEqual(args[n:], want) {
		t.Errorf("launch arguments: %q", args)
	}

	// no CPU count: the disk argument alone, no table
	os.Remove(filepath.Join(inst.Dir, hostlaunch.CSTFileName))
	for _, cfg := range []string{"", "hw.cpu.ncore=0\n", "hw.cpu.ncore=256\n", "hw.cpu.ncore=many\n"} {
		path := filepath.Join(inst.Dir, "config.ini")
		if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
			t.Fatal(err)
		}
		ini, err := avd.ReadIni(path)
		if err != nil {
			t.Fatal(err)
		}
		got := hostlaunch.SyncIOArgs(m.Root, m.Log, &avd.Instance{Index: 3, Name: "mas_3", Dir: inst.Dir, Config: ini}, envSettings(inst).SyncIO)
		if !reflect.DeepEqual(got, want[:2]) {
			t.Errorf("config %q: got %q", cfg, got)
		}
		if _, err := os.Stat(filepath.Join(inst.Dir, hostlaunch.CSTFileName)); err == nil {
			t.Errorf("config %q: a table was written", cfg)
		}
	}

	// the table cannot be written (the instance folder is gone): still the disk argument
	gone := &avd.Instance{Index: 3, Name: "mas_3", Dir: filepath.Join(m.Root.AvdHome(), "mas_8.avd"), Config: inst.Config}
	if got := hostlaunch.SyncIOArgs(m.Root, m.Log, gone, envSettings(gone).SyncIO); !reflect.DeepEqual(got, want[:2]) {
		t.Errorf("missing folder: got %q", got)
	}
}

func TestSyncIOOff(t *testing.T) {
	m, inst := syncIOManager(t)
	for _, v := range []string{"off", "OFF", " off ", "0", "no"} {
		t.Setenv(hostlaunch.SyncIOEnv, v)
		if got := hostlaunch.SyncIOArgs(m.Root, m.Log, inst, envSettings(inst).SyncIO); got != nil {
			t.Errorf("%s=%q: got %q", hostlaunch.SyncIOEnv, v, got)
		}
		if got := hostlaunch.SDKArgs("mas_3", 20030, 4096, hostlaunch.ArgsOptions{Headless: true}, hostlaunch.SyncIOArgs(m.Root, m.Log, inst, envSettings(inst).SyncIO)...); !reflect.DeepEqual(got, masArgsHeadless) {
			t.Errorf("%s=%q: launch arguments %q", hostlaunch.SyncIOEnv, v, got)
		}
	}
	if _, err := os.Stat(filepath.Join(inst.Dir, hostlaunch.CSTFileName)); err == nil {
		t.Error("switched off, yet a table was written")
	}
	// anything else is not off
	for _, v := range []string{"1", "yes", "on", "enable"} {
		t.Setenv(hostlaunch.SyncIOEnv, v)
		if got := hostlaunch.SyncIOArgs(m.Root, m.Log, inst, envSettings(inst).SyncIO); len(got) != 4 {
			t.Errorf("%s=%q: got %q", hostlaunch.SyncIOEnv, v, got)
		}
	}

	// sync_io = false in the instance's modavd.toml (ModAVD/ModAVD#491): off as well, unless the variable is set
	if err := os.WriteFile(instsettings.Path(inst.Dir), []byte("[emulator]\nsync_io = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(hostlaunch.SyncIOEnv, "")
	if got := hostlaunch.SyncIOArgs(m.Root, m.Log, inst, envSettings(inst).SyncIO); got != nil {
		t.Errorf("sync_io = false: got %q", got)
	}
	t.Setenv(hostlaunch.SyncIOEnv, "on")
	if got := hostlaunch.SyncIOArgs(m.Root, m.Log, inst, envSettings(inst).SyncIO); len(got) != 4 {
		t.Errorf("sync_io = false, %s=on: got %q", hostlaunch.SyncIOEnv, got)
	}
}

// envSettings is inst's modavd.toml under this process's environment, as a start reads it.
func envSettings(inst *avd.Instance) instsettings.Settings {
	s, _ := instsettings.Load(inst.Dir, os.Getenv)
	return s
}

// ==================== launch_backing_windows_test.go ====================
func TestNextColdLaunchStopsBeforeLosingKeyDisk(t *testing.T) {
	m := imageChoiceManager(t, false, true, true)
	noQemuProcesses(t)
	withVar(t, &hostDiskFree, func(string) (uint64, error) { return 1 << 40, nil })
	i := nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := strictEngine(in)
	if err != nil {
		t.Fatal(err)
	}
	dir, imageDir := in.Dir, filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir)
	if err := m.prepareNextKeyDisk(t.Context(), in, spec, false); err != nil {
		t.Fatalf("first boot without an overlay: %v", err)
	}
	if err := m.Root.EditInstanceMeta(i, func(o *jsonord.Obj) error {
		o.Set("initialized", jsonord.NewBool(true))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	setup := m.setupMarkerPath(i)
	data := filepath.Join(dir, "userdata.img.qcow2")
	base := filepath.Join(imageDir, "encryptionkey.img")
	writeTestFile(t, setup, "previous setup")
	writeTestFile(t, data, "existing data")
	writeTestFile(t, base, "original image")
	savedFind := startFindQemu
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil }
	t.Cleanup(func() { startFindQemu = savedFind })
	regPath := avd.IniPath(m.Root, i)
	reg, err := avd.ReadIni(regPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(t.TempDir(), "old", root.AvdDir, in.Name+".avd"), dir} {
		reg.Set("path", p)
		if err := avd.WriteIni(regPath, reg); err != nil {
			t.Fatal(err)
		}
		paths := []string{m.Root.MetadataPath(), regPath, avd.ConfigPath(m.Root, i), setup, data}
		before := make([][32]byte, len(paths))
		for j, path := range paths {
			before[j] = fileHash(t, path)
		}
		if _, err := m.Start(t.Context(), i, StartOptions{}); errs.CodeOf(err) != errs.PrecheckFailed ||
			!strings.Contains(err.Error(), "已停止开机以保留原文件") {
			t.Fatalf("must stop even if the registration was edited manually: %v", err)
		}
		for j, path := range paths {
			if fileHash(t, path) != before[j] {
				t.Errorf("preflight changed %s", path)
			}
		}
	}
	if err := os.Remove(base); err != nil {
		t.Fatal(err)
	}
	if err := m.prepareNextKeyDisk(t.Context(), in, spec, false); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("both key files missing from an initialized Play instance: %v", err)
	}
}

func TestNextKeyDiskMove(t *testing.T) {
	for _, mode := range []string{
		"moved", "created", "wrong raw", "wrong old root", "old instance still present",
		"old base still present", "wrong data", "missing data", "nonportable sdk", "snapshots",
		"bad format", "changed copy", "rebase failure", "wrong chain", "check failure", "canceled",
		"relative wrong raw", "relative missing data", "manual ini", "manual confirmed",
		"manual wrong id", "manual wrong sdk", "custom registration",
		"shared moved", "shared manual confirmed", "shared relative moved",
		"shared wrong id", "shared wrong format", "shared missing data", "shared missing object",
	} {
		t.Run(mode, func(t *testing.T) {
			mode, shared := strings.CutPrefix(mode, "shared ")
			m, _, i, dir, imageDir := nextCloneSetup(t)
			in, err := m.instance(i)
			if err != nil {
				t.Fatal(err)
			}
			spec, err := strictEngine(in)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Root.EditInstanceMeta(i, func(o *jsonord.Obj) error {
				o.Set("initialized", jsonord.NewBool(true))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			created := mode == "created"
			old := filepath.Join(t.TempDir(), "original package")
			if created {
				old = m.Root.Dir
			}
			ini := avd.IniPath(m.Root, i)
			reg, err := avd.ReadIni(ini)
			if err != nil {
				t.Fatal(err)
			}
			previousDir := filepath.Join(old, root.AvdDir, in.Name+".avd")
			reg.Set("path", previousDir)
			if err := avd.WriteIni(ini, reg); err != nil {
				t.Fatal(err)
			}
			const raw = "synthetic raw base"
			base := filepath.Join(imageDir, "encryptionkey.img")
			overlay := filepath.Join(dir, "encryptionkey.img.qcow2")
			data := filepath.Join(dir, spec.DataDiskOverlay())
			dataBase := filepath.Join(dir, spec.DataDisk[0])
			former := filepath.Join(old, root.SDKDir, spec.ImageSysdir, "encryptionkey.img")
			rel, err := filepath.Rel(dir, base)
			if err != nil {
				t.Fatal(err)
			}
			rel = filepath.ToSlash(rel)
			writeTestFile(t, base, raw)
			writeTestFile(t, data, "instance data")
			writeTestFile(t, dataBase, "local data base")
			dataName, dataFormat := spec.DataDiskBacking(), "raw"
			if shared {
				dataName, dataFormat = writeSharedNextDisk(t, dir, spec), "qcow2"
				switch mode {
				case "wrong id":
					dataName = strings.Replace(dataName, strings.Repeat("3", 64), strings.Repeat("4", 64), 1)
				case "wrong format":
					dataFormat = "raw"
				case "missing object":
					objectDir := filepath.Dir(filepath.Join(dir, filepath.FromSlash(dataName)))
					if err := os.Remove(filepath.Join(objectDir, "object.json")); err != nil {
						t.Fatal(err)
					}
				}
			}
			switch mode {
			case "wrong raw", "relative wrong raw":
				writeTestFile(t, base, "X"+raw[1:])
			case "manual ini", "manual confirmed", "manual wrong id", "manual wrong sdk", "custom registration":
				if mode != "custom registration" {
					reg.Set("path", dir)
					if mode != "manual ini" {
						id, sdk := in.Name, filepath.Join(old, root.SDKDir)
						if mode == "manual wrong id" {
							id = "mas_9"
						}
						if mode == "manual wrong sdk" {
							sdk = imageDir
						}
						writeTestFile(t, filepath.Join(dir, "hardware-qemu.ini"),
							fmt.Sprintf("avd.id = %s\nandroid.avd.home = %s\nandroid.sdk.root = %s\n", id, filepath.Join(old, root.AvdDir), sdk))
					}
				} else {
					reg.Set("path.rel", "other")
				}
				if err := avd.WriteIni(ini, reg); err != nil {
					t.Fatal(err)
				}
			case "wrong old root":
				former = filepath.Join(t.TempDir(), root.SDKDir, spec.ImageSysdir, "encryptionkey.img")
			case "old instance still present":
				writeTestFile(t, filepath.Join(previousDir, "config.ini"), "another instance")
			case "old base still present":
				writeTestFile(t, former, raw)
			case "missing data", "relative missing data":
				if err := os.Remove(dataBase); err != nil {
					t.Fatal(err)
				}
			case "nonportable sdk":
				if err := m.Root.EditMetadata(func(o *jsonord.Obj) (bool, error) {
					o.Set("sdkRoot", jsonord.NewString(m.Root.SDK()))
					return true, nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if strings.HasPrefix(mode, "relative ") {
				former = rel
			}
			writeTestFile(t, overlay, former)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rebases := 0
			key := emudisk.KeyOverlay{Path: overlay, Base: base, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))}
			key.Run = func(_ context.Context, _ time.Duration, args ...string) ([]byte, []byte, int, error) {
				path := args[len(args)-1]
				staged := path != data && path != overlay
				if filepath.Dir(path) != dir || (args[0] != "info" && !staged) {
					t.Fatalf("unexpected disk command %v", args)
				}
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				switch args[0] {
				case "info":
					v := emudisk.QemuImgInfoResult{Format: "qcow2", VirtualSize: int64(len(raw)), BackingFilenameFmt: "raw", BackingFilename: string(b)}
					if path == data {
						v.BackingFilename, v.BackingFilenameFmt = dataName, dataFormat
						if mode == "wrong data" {
							v.BackingFilename = "elsewhere.img"
						}
					} else if mode == "snapshots" {
						v.Snapshots = []json.RawMessage{json.RawMessage("{}")}
					} else if mode == "bad format" {
						v.BackingFilenameFmt = "qcow2"
					} else if staged && mode == "changed copy" {
						v.VirtualSize++
					}
					var result any = v
					if slices.Contains(args, "--backing-chain") {
						if mode == "wrong chain" {
							v.BackingFilename = "other.img"
						}
						result = []emudisk.QemuImgInfoResult{v, {Format: "raw", VirtualSize: int64(len(raw))}}
					}
					out, err := json.Marshal(result)
					return out, nil, 0, err
				case "rebase":
					if !slices.Equal(args[1:len(args)-1], []string{"-u", "-f", "qcow2", "-F", "raw", "-b", rel}) || string(b) != former {
						t.Fatalf("unexpected rebase: %v", args)
					}
					rebases++
					if mode == "rebase failure" {
						return nil, nil, 0, errors.New("interrupted rebase")
					}
					return nil, nil, 0, os.WriteFile(path, []byte(rel), 0600)
				case "check":
					if mode == "check failure" {
						return nil, []byte("invalid disk"), 2, nil
					}
					if mode == "canceled" {
						cancel()
					}
					return nil, nil, 0, nil
				}
				t.Fatalf("unexpected command: %v", args)
				return nil, nil, 1, nil
			}
			iniBefore, dataBefore := fileHash(t, ini), fileHash(t, data)
			prepare := func() error { return m.diskService().PrepareKeyOverlay(ctx, in, spec, key, created) }
			err = prepare()
			success := created || mode == "moved" || mode == "manual confirmed" || mode == "relative moved"
			if (err == nil) != success {
				t.Fatalf("prepared=%t, err=%v", success, err)
			}
			if strings.Contains(mode, "missing data") && (strings.Contains(err.Error(), filepath.Base(dataBase)) || !strings.Contains(errs.LogText(err), filepath.Base(dataBase))) {
				t.Fatalf("missing data file not identified: %v", err)
			}
			if fileHash(t, ini) != iniBefore || fileHash(t, data) != dataBefore {
				t.Fatal("key preparation touched registration or user data")
			}
			want, backupCount := former, 0
			if success {
				want = rel
				if !created && mode != "relative moved" {
					backupCount = 1
				}
				// A failed registration write after a successful disk repair
				// must be retryable without another rebase or backup.
				wantRebases := 1
				if mode == "relative moved" {
					wantRebases = 0
				}
				if err := prepare(); err != nil || rebases != wantRebases {
					t.Fatalf("second pass: %v, %d rebases", err, rebases)
				}
				if changed, err := avd.RepairMovedRegistration(m.Root, i); err != nil || changed != (mode == "moved" || mode == "relative moved") {
					t.Fatalf("registration: %t, %v", changed, err)
				}
			} else if !slices.Contains([]string{"rebase failure", "wrong chain", "check failure", "canceled"}, mode) && rebases != 0 {
				t.Fatalf("called rebase before validation: %d", rebases)
			}
			if got, err := os.ReadFile(overlay); err != nil || !bytes.Equal(got, []byte(want)) {
				t.Fatalf("disk %q, expected %q: %v", got, want, err)
			}
			backups, _ := filepath.Glob(filepath.Join(dir, emudisk.KeyBackupPrefix+"*.bak"))
			if len(backups) != backupCount {
				t.Fatalf("backups %v, expected %d", backups, backupCount)
			}
			for _, path := range backups {
				if b, err := os.ReadFile(path); err != nil || string(b) != former || !m.cloneFiles().Skips(filepath.Base(path), false) {
					t.Fatalf("backup lost or would be cloned: %s", path)
				}
			}
			if files, _ := filepath.Glob(filepath.Join(dir, ".modavd-key-*.tmp")); len(files) > 0 {
				t.Fatalf("abandoned staging files: %v", files)
			}
		})
	}
}

// A boot that adb refused cannot be synced or shut down, so a reclaim that started it leaves it running.
func TestReclaimLeavesARefusedBootRunning(t *testing.T) {
	h := &reclaimHooks{marked: true, startErr: errs.Wrap(errs.Timeout, contract.ErrADBRefused, "拒绝")}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true}); !errors.Is(err, contract.ErrADBRefused) {
		t.Fatalf("err %v, want the refusal", err)
	}
	if slices.Contains(h.calls, "stop") || slices.Contains(h.calls, "compact") {
		t.Fatalf("calls %q, want neither a stop nor a compact", h.calls)
	}
}
