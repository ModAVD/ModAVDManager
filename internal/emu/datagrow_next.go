// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

const nextGrowthKey = "nextDataGrowth"
const nextGrowthUnsafe = "next_growth_unsafe_disk"

func nextGrowthUnsafeDisk(err error) error {
	return errs.WithDetail(err, nextGrowthUnsafe, "true")
}

func (m *Manager) updateNextGrowth(ctx context.Context, i int, spec engine.Spec, opt avd.UpdateOptions) (map[string]any, error) {
	lock, ok, err := host.TryLock(m.lockPath(i, "start"))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errs.Newf(errs.Busy, "实例 %d 正在开机，不能修改数据盘大小或模式", i)
	}
	defer lock.Unlock()
	in, err := avd.Get(m.Root, i)
	if err != nil {
		return nil, err
	}
	if !spec.Disk.Grow || !in.NextPlay() {
		return nil, errs.New(errs.Unsupported, "这个系统镜像不支持改数据盘大小或磁盘模式")
	}
	if opt.DataPartitionGB != nil && opt.DataDiskAuto {
		return nil, errs.New(errs.InvalidArgument, "数据盘只能二选一：自动扩盘，或者指定大小")
	}
	if _, running, err := m.qemuOf(i); err != nil {
		return nil, err
	} else if running {
		return nil, errs.Newf(errs.Busy, "请先关闭实例 %d，再修改数据盘大小或模式", i)
	}
	path := filepath.Join(in.Dir, spec.DataDiskOverlay())
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		// First boot creates a fresh disk, not a replacement of an existing
		// overlay. Keep avd.Update's ordinary bounds and no-shrink rule.
		return avd.Update(m.Root, i, opt)
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errs.New(errs.Unsupported, "数据盘文件不是独立普通文件，不能扩容")
	}
	hdr, err := readQcow2Header(path)
	if err != nil {
		return nil, err
	}
	if hdr.VirtualSize <= 0 || hdr.VirtualSize > avd.MaxDataPartitionGB<<30 {
		return nil, errs.New(errs.Unsupported, "数据盘格式或容量不符合扩容条件，原盘未动")
	}
	opt.DataDiskExistingGB = int((hdr.VirtualSize + (1 << 30) - 1) >> 30)
	gb, known := in.DataPartitionGB()
	var target int
	if opt.DataDiskAuto {
		target = max(avd.AutoDataTarget(gb, known), opt.DataDiskExistingGB)
	} else {
		target = *opt.DataPartitionGB
	}
	if target >= avd.MinDataPartitionGB && target <= avd.MaxDataPartitionGB && target >= opt.DataDiskExistingGB && int64(target)<<30 > hdr.VirtualSize {
		if err := nextGrowthSource(in, spec, path, hdr); err != nil {
			return nil, err
		}
		if err := m.checkNextGrow(ctx, in, spec, st, int64(target)<<30, true); err != nil {
			return nil, err
		}
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	applied, err := avd.Update(m.Root, i, opt)
	if err == nil && int64(target)<<30 == hdr.VirtualSize {
		// Explicitly setting the same size (or auto again) requests a retry.
		// Ordinary boots, unrelated settings and failed sets must not do this.
		if last := nextGrowthStatus(in, m.Root.InstanceMeta(i), false, hdr.VirtualSize); last != nil && last.State == guestLimited {
			m.recordNextGrowth(i, target, hdr.VirtualSize, guestPending, "")
		}
	}
	return applied, err
}

// DataGrowth describes a pending host resize or an unconfirmed/incomplete
// guest resize. ActualBytes always remains the qcow2 virtual size: settings
// use it as the no-shrink floor. GuestBytes is ext4, not statfs or free space.
type DataGrowth struct {
	State           string `json:"state"` // pending, growing or a guest_* state
	ActualBytes     int64  `json:"actual_bytes"`
	DeviceBytes     int64  `json:"device_bytes,omitempty"`
	GuestBytes      int64  `json:"guest_bytes,omitempty"`
	GuestLimitBytes int64  `json:"guest_limit_bytes,omitempty"`
	TargetGB        int    `json:"target_gb"`
	Message         string `json:"message"`
	Advice          string `json:"advice,omitempty"`
}

func nextDiskHeader(in *avd.Instance) (qcow2Header, bool) {
	if !in.NextPlay() {
		return qcow2Header{}, false
	}
	spec, _ := engine.For(engine.Next)
	path := filepath.Join(in.Dir, spec.DataDiskOverlay())
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return qcow2Header{}, false
	}
	hdr, err := readQcow2Header(path)
	return hdr, err == nil && hdr.VirtualSize > 0
}

func nextGrowthStatus(in *avd.Instance, meta *jsonord.Obj, startHeld bool, actual int64) *DataGrowth {
	gb, ok := in.DataPartitionGB()
	if !ok || gb < avd.MinDataPartitionGB || gb > avd.MaxDataPartitionGB || actual <= 0 {
		return nil
	}
	rec := meta.Get(nextGrowthKey).Obj()
	want, _ := rec.Get("wantGB").Int()
	from, _ := rec.Get("actualBytes").Int()
	phase, _ := rec.Get("state").Str()
	// A crash (or failed metadata write) between the atomic host swap and
	// recording guest_pending must not make the resize look complete.
	if phase == "growing" && want == int64(gb) && from > 0 && from < actual && actual == int64(gb)<<30 {
		return nextGuestStatus(gb, actual, guestPending, nil)
	}
	if want != int64(gb) || from != actual {
		rec, phase = nil, ""
	}
	if actual >= int64(gb)<<30 {
		return nextGuestStatus(gb, actual, phase, rec)
	}
	d := &DataGrowth{State: "pending", ActualBytes: actual, TargetGB: gb,
		Message: fmt.Sprintf("数据盘待扩容：当前 %s，目标 %d GB", gib(actual), gb)}
	switch {
	case phase == "growing" && startHeld:
		d.State, d.Message = "growing", "正在扩容数据盘"
	case phase == "growing":
		d.Advice = "上次扩容中断，仍使用原容量"
	default:
		d.Advice, _ = rec.Get("detail").Str()
	}
	return d
}

func (m *Manager) recordNextGrowth(i, gb int, actual int64, state, detail string) {
	m.saveNextGrowth(i, gb, actual, state, detail, dataSize{})
}

func setNextGrowth(meta *jsonord.Obj, gb int, actual int64, state, detail string, guest dataSize) {
	if state == "" {
		meta.Delete(nextGrowthKey)
		return
	}
	v := jsonord.NewObject()
	v.Obj().Set("state", jsonord.NewString(state))
	v.Obj().Set("wantGB", jsonord.NewInt(int64(gb)))
	v.Obj().Set("actualBytes", jsonord.NewInt(actual))
	v.Obj().Set("detail", jsonord.NewString(detail))
	if guest.Device > 0 {
		v.Obj().Set("deviceBytes", jsonord.NewInt(guest.Device))
		v.Obj().Set("guestBytes", jsonord.NewInt(guest.FSSize))
	}
	meta.Set(nextGrowthKey, v)
}

func (m *Manager) saveNextGrowth(i, gb int, actual int64, state, detail string, guest dataSize) {
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		setNextGrowth(meta, gb, actual, state, detail, guest)
		return nil
	}); err != nil {
		m.Log.Warnf("实例 %d 没能记录数据盘扩容状态: %v", i, err)
	}
}

// nextGrowthSource proves the original pair still looks launchable without
// trusting qemu-img. In particular the launcher can delete a raw file whose
// ext4 magic is missing. Do not promise fallback for that, or a missing /
// unrelated backing. Do not open a path taken from the image header.
func nextGrowthSource(in *avd.Instance, spec engine.Spec, overlay string, hdr qcow2Header) error {
	backingName := spec.DataDiskBacking()
	backing := filepath.Join(in.Dir, backingName)
	bad := errs.New(errs.Unsupported, "无法确认原数据盘的后备链，未动原盘")
	raw, err := os.Lstat(backing)
	if err != nil || !raw.Mode().IsRegular() || raw.Size() <= 0 || raw.Size() > hdr.VirtualSize {
		return bad
	}
	f, err := root.OpenShared(backing)
	if err != nil {
		return bad
	}
	var magic [2]byte
	_, rawErr := f.ReadAt(magic[:], 0x438)
	f.Close()
	if rawErr != nil || binary.LittleEndian.Uint16(magic[:]) != 0xef53 {
		return bad
	}
	if !hasNextRawBacking(overlay, hdr, backingName) {
		return bad
	}
	return nil
}

func hasNextRawBacking(path string, hdr qcow2Header, backingName string) bool {
	f, err := root.OpenShared(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var h [20]byte
	if _, err := f.ReadAt(h[:], 0); err != nil {
		return false
	}
	off, n := binary.BigEndian.Uint64(h[8:]), binary.BigEndian.Uint32(h[16:])
	if n != uint32(len(backingName)) || off < 20 || off > uint64(hdr.ClusterSize)-uint64(n) {
		return false
	}
	name := make([]byte, n)
	_, err = f.ReadAt(name, int64(off))
	return err == nil && string(name) == backingName
}

func compactTempPath(in *avd.Instance, spec engine.Spec) string {
	return filepath.Join(in.Dir, strings.TrimSuffix(spec.DataDiskBacking(), ".img")+".cmp")
}

// trustedNextGrowthDir requires the configured AVD directory without following
// a linked directory or ancestor. Comparing EvalSymlinks' spelling is not an
// identity check on Windows: it expands an ordinary NTFS 8.3 name too.
func trustedNextGrowthDir(path, expected string) bool {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) || !strings.EqualFold(path, filepath.Clean(expected)) {
		return false
	}
	for {
		fi, err := os.Lstat(path)
		if err != nil || !fi.IsDir() || checkCompactOverlayLinks(path, fi) != nil {
			return false
		}
		parent := filepath.Dir(path)
		if parent == path {
			return true
		}
		path = parent
	}
}

// clearInterruptedNextGrow runs before the host's launch-space check. Even
// under the start lock, don't delete anything unless the fixed slot is under
// the expected instance directory and the original pair is still intact.
func (m *Manager) clearInterruptedNextGrow(in *avd.Instance, spec engine.Spec) error {
	tmp := compactTempPath(in, spec)
	if _, err := os.Lstat(tmp); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	refuse := errs.New(errs.Unsupported, "无法确认扩容临时副本的归属，未删除文件")
	if !trustedNextGrowthDir(in.Dir, avd.Dir(m.Root, in.Index)) {
		return refuse
	}
	if _, running, err := m.qemuOf(in.Index); err != nil {
		return err
	} else if running {
		return refuse
	}
	overlay := filepath.Join(in.Dir, spec.DataDiskOverlay())
	st, err := os.Lstat(overlay)
	if err != nil || !st.Mode().IsRegular() || checkNextGrowFile(overlay, st) != nil {
		return refuse
	}
	hdr, err := readQcow2Header(overlay)
	if err != nil || hdr.VirtualSize <= 0 || nextGrowthSource(in, spec, overlay, hdr) != nil {
		return refuse
	}
	return m.clearStaleNextGrowCopy(tmp, spec.DataDiskBacking(), st)
}

// staleNextGrowCopy is the shared read-only ownership check for set and
// cold launch. Only the latter may remove the file.
func staleNextGrowCopy(tmp, backingName string, source os.FileInfo) (bool, error) {
	st, err := os.Lstat(tmp)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法清理扩容临时文件，原盘未动")
	}
	refuse := errs.New(errs.Unsupported, "无法确认扩容临时副本的归属，未删除文件").
		WithAdvice("请关机后核对实例目录里的 userdata.cmp，再重试扩容")
	if !st.Mode().IsRegular() || os.SameFile(source, st) || checkCompactOverlayLinks(tmp, st) != nil {
		return false, refuse
	}
	hdr, err := readQcow2Header(tmp)
	if err != nil || hdr.VirtualSize <= 0 || !hasNextRawBacking(tmp, hdr, backingName) {
		return false, refuse
	}
	now, err := os.Lstat(tmp)
	if err != nil || !os.SameFile(st, now) || st.Size() != now.Size() || !st.ModTime().Equal(now.ModTime()) ||
		checkCompactOverlayLinks(tmp, now) != nil {
		return false, refuse
	}
	return true, nil
}

// An interrupted Next disk rewrite may leave a large copy in the reserved
// userdata.cmp slot. Clear only a standalone qcow2 copy with the exact same
// relative backing name, never a linked file, an unknown file or the original.
// The instance must be stopped and its start lock held. An unrecognized file
// is left in place for inspection (startup can still use the intact disk).
func (m *Manager) clearStaleNextGrowCopy(tmp, backingName string, source os.FileInfo) error {
	if owned, err := staleNextGrowCopy(tmp, backingName, source); !owned {
		return err
	}
	if err := os.Remove(tmp); err != nil {
		return errs.Wrap(errs.Internal, err, "无法清理扩容临时文件，原盘未动")
	}
	m.Log.Infof("已清理中断的扩容副本，原盘未动")
	return nil
}

func checkNextGrowFile(path string, st os.FileInfo) error {
	if err := checkCompactOverlayLinks(path, st); err != nil {
		return errs.Wrap(errs.Unsupported, err, "数据盘文件不是独立普通文件，不能扩容")
	}
	return nil
}

// checkNextGrow handles the same offline safety gate for startup and set.
// The only write in the apply path is to the checked, staged copy until the
// final atomic replacement; the check-only path does not even clean scratch.
func (m *Manager) checkNextGrow(ctx context.Context, in *avd.Instance, spec engine.Spec, st os.FileInfo, want int64, checkOnly bool) error {
	overlay := filepath.Join(in.Dir, spec.DataDiskOverlay())
	if err := checkNextGrowFile(overlay, st); err != nil {
		return err
	}
	raw := filepath.Join(in.Dir, spec.DataDiskBacking())
	rawSt, err := os.Lstat(raw)
	if err != nil {
		return err
	}
	if err := checkNextGrowFile(raw, rawSt); err != nil {
		return err
	}
	fs, err := volumeFileSystem(overlay)
	if err != nil {
		return errs.Wrap(errs.PrecheckFailed, err, "无法读取数据盘所在卷的文件系统，不能扩容")
	}
	if !compactFileSystems[strings.ToUpper(fs)] {
		return errs.Newf(errs.Unsupported, "数据盘所在卷是 %s，扩容要求 NTFS 或 ReFS", fs)
	}
	_, err = m.rewriteDataDisk(ctx, in, spec, st, want, checkOnly, nil)
	return err
}

// prepareNextDataDisk is a cold-launch step, under the same start lock that
// excludes compact, clone and another boot. Next's getDiskConfigs reads the
// configured size only when creating userdata.img; WritableImgDrive reuses an
// existing qcow2 as-is. The top image determines what virtio exposes. Do not
// grow or recreate the raw backing, touch the key disk, or change launch flags.
func (m *Manager) prepareNextDataDisk(ctx context.Context, i int, spec engine.Spec) error {
	// applyAutoDisk may just have raised the configured size. Do not use the
	// old instance snapshot (or write a new target over a concurrent set).
	in, err := avd.Get(m.Root, i)
	if err != nil {
		return err
	}
	if spec.Kind != engine.Next || !spec.Disk.Grow || !in.NextPlay() {
		return errs.New(errs.Unsupported, "这个系统镜像不支持改数据盘大小或磁盘模式")
	}
	gb, ok := in.DataPartitionGB()
	if !ok || gb < avd.MinDataPartitionGB || gb > avd.MaxDataPartitionGB {
		return nil // Never infer a size for an unrecognized or hand-edited config.
	}
	want := int64(gb) << 30
	path := filepath.Join(in.Dir, spec.DataDiskOverlay())
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil // First boot: the launcher creates both files at the configured size.
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errs.New(errs.Unsupported, "数据盘格式或容量不符合扩容条件，原盘未动")
	}
	hdr, err := readQcow2Header(path)
	if err != nil {
		return err
	}
	if hdr.VirtualSize >= want {
		return nil // Already done, including a retry after the host swap. Never shrink.
	}
	if _, running, err := m.qemuOf(i); err != nil {
		return err
	} else if running {
		return errs.Newf(errs.Busy, "实例 %d 正在运行，无法扩展数据盘", i)
	}
	if err := nextGrowthSource(in, spec, path, hdr); err != nil {
		return err // A damaged original is not an ordinary expansion failure.
	}
	m.recordNextGrowth(i, gb, hdr.VirtualSize, "growing", "")
	m.Log.Infof("实例 %d 正在扩容数据盘：从 %s 到 %d GB", i, gib(hdr.VirtualSize), gb)
	if err := m.checkNextGrow(ctx, in, spec, st, want, false); err != nil {
		if stop := ctxErr(ctx); stop != nil {
			return stop // An intentional cancellation never proceeds to boot.
		}
		if errs.DetailsOf(err)[nextGrowthUnsafe] == "true" {
			m.recordNextGrowth(i, gb, hdr.VirtualSize, "pending", errs.As(err).Message)
			return err
		}
		// If another writer replaced the originals, do not claim that they
		// are the intact old pair or let the launcher recreate either file.
		current, statErr := os.Lstat(path)
		if statErr != nil || !os.SameFile(st, current) || st.Size() != current.Size() ||
			!st.ModTime().Equal(current.ModTime()) || nextGrowthSource(in, spec, path, hdr) != nil {
			return errs.New(errs.Busy, "扩容期间原数据盘已变化，未继续开机")
		}
		m.recordNextGrowth(i, gb, hdr.VirtualSize, "pending", errs.As(err).Message)
		m.Log.Warnf("实例 %d 数据盘扩容未完成，按原容量 %s 开机: %v", i, gib(hdr.VirtualSize), err)
		return nil
	}
	// A larger qcow2 says nothing about the encrypted guest filesystem yet.
	m.recordNextGrowth(i, gb, want, guestPending, "")
	return nil
}

// prepareNextCopy runs only on the staged layer. Non-strict qemu-img compare
// accepts a different length when the extra sectors are zero, so check the
// exact virtual length too, including on later compactions of a grown disk.
func (m *Manager) prepareNextCopy(ctx context.Context, tmp string, original, growTo int64) error {
	checkSize := func(want int64) error {
		hdr, err := readQcow2Header(tmp)
		if err != nil {
			return err
		}
		if hdr.VirtualSize != want {
			return errs.Newf(errs.Internal, "数据盘副本容量应为 %s，实际为 %s，原盘未动", gib(want), gib(hdr.VirtualSize))
		}
		return nil
	}
	if err := checkSize(original); err != nil || growTo == 0 {
		return err
	}
	so, se, code, err := m.runQemuImg(ctx, diskCheckTimeout, "resize", "-f", "qcow2", tmp, strconv.FormatInt(growTo, 10))
	if err != nil {
		return err
	}
	if code != 0 {
		return errs.Newf(errs.Internal, "qemu-img resize 失败（退出码 %d）: %s", code, qemuImgFail(so, se))
	}
	return checkSize(growTo)
}
