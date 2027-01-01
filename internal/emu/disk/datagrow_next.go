// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package disk

import (
	"context"
	"encoding/binary"
	"fmt"
	"modavd/internal/emu/contract"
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

const (
	NextGrowthKey    = "nextDataGrowth"
	NextGrowthUnsafe = "next_growth_unsafe_disk"
)

func nextGrowthUnsafeDisk(err error) error {
	return errs.WithDetail(err, NextGrowthUnsafe, "true")
}

// DataGrowth describes a pending host resize or an unconfirmed/incomplete guest resize.
type DataGrowth struct {
	State           string `json:"state"`
	ActualBytes     int64  `json:"actual_bytes"`
	DeviceBytes     int64  `json:"device_bytes,omitempty"`
	GuestBytes      int64  `json:"guest_bytes,omitempty"`
	GuestLimitBytes int64  `json:"guest_limit_bytes,omitempty"`
	TargetGB        int    `json:"target_gb"`
	Message         string `json:"message"`
	Advice          string `json:"advice,omitempty"`
}

// PauseSharedGrowth keeps the requested size until detach. Guest filesystem
// warnings for a disk already grown to the target still apply while shared.
func (d *DataGrowth) PauseSharedGrowth(i int) {
	if d == nil {
		return
	}
	if d.ActualBytes < int64(d.TargetGB)<<30 {
		d.State = "pending"
		d.Message = fmt.Sprintf("数据盘待扩容：当前 %s，目标 %d GB", GiB(d.ActualBytes), d.TargetGB)
		d.Advice = sharedGrowthAdvice(i)
	} else if d.State == GuestLimited {
		// Retrying a limited guest resize requires a manual size change.
		d.Advice = sharedGrowthAdvice(i)
	}
}

// UpdateNextGrowth validates and persists a Next-engine data disk size/mode change.
func (s *Service) UpdateNextGrowth(ctx context.Context, i int, spec engine.Spec, opt avd.UpdateOptions) (map[string]any, error) {
	lock, ok, err := host.TryLock(s.LockPath(i, "start"))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errs.Newf(errs.Busy, "实例 %d 正在开机，不能修改数据盘大小或模式", i)
	}
	defer lock.Unlock()
	in, err := avd.Get(s.Root, i)
	if err != nil {
		return nil, err
	}
	if !spec.Disk.Grow || !in.NextPlay() {
		return nil, errs.New(errs.Unsupported, "这个系统镜像不支持改数据盘大小或磁盘模式")
	}
	if opt.DataPartitionGB != nil && opt.DataDiskAuto {
		return nil, errs.New(errs.InvalidArgument, "数据盘只能二选一：自动扩盘，或者指定大小")
	}
	if running, err := s.QemuRunning(i); err != nil {
		return nil, err
	} else if running {
		return nil, errs.Newf(errs.Busy, "请先关闭实例 %d，再修改数据盘大小或模式", i)
	}
	path := filepath.Join(in.Dir, spec.DataDiskOverlay())
	// A clone could have switched the instance to a shared disk between
	// the manager's preflight and acquiring the start lock. Even a mode-only
	// change must be refused before writing the configuration.
	if err := s.requirePrivate(i, path); err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return avd.Update(s.Root, i, opt)
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errs.New(errs.Unsupported, "数据盘文件不是独立普通文件，不能扩容")
	}
	hdr, err := ReadQcow2Header(path)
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
		if err := NextGrowthSource(in, spec, path, hdr); err != nil {
			return nil, err
		}
		if err := s.checkNextGrow(ctx, in, spec, st, int64(target)<<30, true); err != nil {
			return nil, err
		}
	}
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	applied, err := avd.Update(s.Root, i, opt)
	if err == nil && int64(target)<<30 == hdr.VirtualSize {
		if last := NextGrowthStatus(in, s.Root.InstanceMeta(i), false, hdr.VirtualSize); last != nil && last.State == GuestLimited {
			s.recordNextGrowth(i, target, hdr.VirtualSize, GuestPending, "")
		}
	}
	return applied, err
}

// NextDiskHeader reads the qcow2 header of a Next Play instance's data overlay if present.
func NextDiskHeader(in *avd.Instance) (Qcow2Header, bool) {
	if !in.NextPlay() {
		return Qcow2Header{}, false
	}
	spec, _ := engine.For(engine.Next)
	path := filepath.Join(in.Dir, spec.DataDiskOverlay())
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return Qcow2Header{}, false
	}
	hdr, err := ReadQcow2Header(path)
	return hdr, err == nil && hdr.VirtualSize > 0
}

// NextGrowthStatus summarizes pending or guest-incomplete Next data disk growth for InstanceInfo.
func NextGrowthStatus(in *avd.Instance, meta *jsonord.Obj, startHeld bool, actual int64) *DataGrowth {
	gb, ok := in.DataPartitionGB()
	if !ok || gb < avd.MinDataPartitionGB || gb > avd.MaxDataPartitionGB || actual <= 0 {
		return nil
	}
	rec := meta.Get(NextGrowthKey).Obj()
	want, _ := rec.Get("wantGB").Int()
	from, _ := rec.Get("actualBytes").Int()
	phase, _ := rec.Get("state").Str()
	if phase == "growing" && want == int64(gb) && from > 0 && from < actual && actual == int64(gb)<<30 {
		return NextGuestStatus(gb, actual, GuestPending, nil)
	}
	if want != int64(gb) || from != actual {
		rec, phase = nil, ""
	}
	if actual >= int64(gb)<<30 {
		return NextGuestStatus(gb, actual, phase, rec)
	}
	d := &DataGrowth{State: "pending", ActualBytes: actual, TargetGB: gb,
		Message: fmt.Sprintf("数据盘待扩容：当前 %s，目标 %d GB", GiB(actual), gb)}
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

func (s *Service) recordNextGrowth(i, gb int, actual int64, state, detail string) {
	s.saveNextGrowth(i, gb, actual, state, detail, DataSize{})
}

// SetNextGrowth writes or clears the nextDataGrowth entry on meta.
func SetNextGrowth(meta *jsonord.Obj, gb int, actual int64, state, detail string, guest DataSize) {
	if state == "" {
		meta.Delete(NextGrowthKey)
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
	meta.Set(NextGrowthKey, v)
}

func (s *Service) saveNextGrowth(i, gb int, actual int64, state, detail string, guest DataSize) {
	if err := s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		SetNextGrowth(meta, gb, actual, state, detail, guest)
		return nil
	}); err != nil {
		s.log().Warnf("实例 %d 的数据盘扩容状态未能保存", i)
		s.log().Infof("%s", errs.LogText(err))
	}
}

// NextGrowthSource verifies the intact original raw+qcow2 pair before growing.
func NextGrowthSource(in *avd.Instance, spec engine.Spec, overlay string, hdr Qcow2Header) error {
	backingName := spec.DataDiskBacking()
	backing := filepath.Join(in.Dir, backingName)
	bad := errs.New(errs.Unsupported, "无法确认原数据盘所依赖的基础磁盘，原盘未动")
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

func hasNextRawBacking(path string, hdr Qcow2Header, backingName string) bool {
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

// CompactTempPath returns the scratch path in in.Dir used for compact/growth.
func CompactTempPath(in *avd.Instance, spec engine.Spec) string {
	return filepath.Join(in.Dir, strings.TrimSuffix(spec.DataDiskBacking(), ".img")+".cmp")
}

// TrustedNextGrowthDir verifies path equals expected with no linked ancestors.
func TrustedNextGrowthDir(path, expected string) bool {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) || !strings.EqualFold(path, filepath.Clean(expected)) {
		return false
	}
	for {
		fi, err := os.Lstat(path)
		if err != nil || !fi.IsDir() || CheckCompactOverlayLinks(path, fi) != nil {
			return false
		}
		parent := filepath.Dir(path)
		if parent == path {
			return true
		}
		path = parent
	}
}

// ClearInterruptedNextGrow removes a verified stale growth scratch file before precheck free-space checks.
func (s *Service) ClearInterruptedNextGrow(in *avd.Instance, spec engine.Spec) error {
	tmp := CompactTempPath(in, spec)
	if _, err := os.Lstat(tmp); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	refuse := errs.New(errs.Unsupported, "无法确认扩容临时副本的归属，未删除文件")
	if !TrustedNextGrowthDir(in.Dir, avd.Dir(s.Root, in.Index)) {
		return refuse
	}
	if running, err := s.QemuRunning(in.Index); err != nil {
		return err
	} else if running {
		return refuse
	}
	overlay := filepath.Join(in.Dir, spec.DataDiskOverlay())
	st, err := os.Lstat(overlay)
	if err != nil || !st.Mode().IsRegular() || checkNextGrowFile(overlay, st) != nil {
		return refuse
	}
	hdr, err := ReadQcow2Header(overlay)
	if err != nil || hdr.VirtualSize <= 0 || NextGrowthSource(in, spec, overlay, hdr) != nil {
		return refuse
	}
	return s.clearStaleNextGrowCopy(tmp, spec.DataDiskBacking(), st)
}

// StaleNextGrowCopy checks read-only ownership of a userdata.cmp scratch copy.
func StaleNextGrowCopy(tmp, backingName string, source os.FileInfo) (bool, error) {
	if err := CheckCompactRecovery(tmp); err != nil {
		return false, err
	}
	st, err := os.Lstat(tmp)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法清理扩容临时文件，原盘未动")
	}
	refuse := errs.New(errs.Unsupported, "无法确认扩容临时副本的归属，未删除文件").
		WithAdvice("请关机后核对实例目录里的 userdata.cmp，再重试扩容")
	if !st.Mode().IsRegular() || os.SameFile(source, st) || CheckCompactOverlayLinks(tmp, st) != nil {
		return false, refuse
	}
	hdr, err := ReadQcow2Header(tmp)
	if err != nil || hdr.VirtualSize <= 0 || !hasNextRawBacking(tmp, hdr, backingName) {
		return false, refuse
	}
	now, err := os.Lstat(tmp)
	if err != nil || !os.SameFile(st, now) || st.Size() != now.Size() || !st.ModTime().Equal(now.ModTime()) ||
		CheckCompactOverlayLinks(tmp, now) != nil {
		return false, refuse
	}
	return true, nil
}

func (s *Service) clearStaleNextGrowCopy(tmp, backingName string, source os.FileInfo) error {
	if owned, err := StaleNextGrowCopy(tmp, backingName, source); !owned {
		return err
	}
	if err := os.Remove(tmp); err != nil {
		return errs.Wrap(errs.Internal, err, "无法清理扩容临时文件，原盘未动")
	}
	s.log().Infof("已清理中断的扩容副本，原盘未动")
	return nil
}

func checkNextGrowFile(path string, st os.FileInfo) error {
	if err := CheckCompactOverlayLinks(path, st); err != nil {
		return errs.Wrap(errs.Unsupported, err, "数据盘文件不是独立普通文件，不能扩容")
	}
	return nil
}

func (s *Service) checkNextGrow(ctx context.Context, in *avd.Instance, spec engine.Spec, st os.FileInfo, want int64, checkOnly bool) error {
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
	fs, err := VolumeFileSystem(overlay)
	if err != nil {
		return errs.WithBootResult(
			errs.Wrap(errs.PrecheckFailed, err, "无法读取数据盘所在卷的文件系统，不能扩容"),
			errs.BootResultPrecheckDisk)
	}
	if !CompactFileSystems[strings.ToUpper(fs)] {
		return errs.Newf(errs.Unsupported, "数据盘所在卷是 %s，扩容要求 NTFS 或 ReFS", fs)
	}
	_, err = s.rewriteDataDisk(ctx, in, spec, st, want, checkOnly, nil)
	return err
}

// PrepareNextDataDisk performs offline staged qcow2 growth for Next before cold launch.
func (s *Service) PrepareNextDataDisk(ctx context.Context, i int, spec engine.Spec) error {
	in, err := avd.Get(s.Root, i)
	if err != nil {
		return err
	}
	if spec.Kind != engine.Next || !spec.Disk.Grow || !in.NextPlay() {
		return errs.New(errs.Unsupported, "这个系统镜像不支持改数据盘大小或磁盘模式")
	}
	gb, ok := in.DataPartitionGB()
	if !ok || gb < avd.MinDataPartitionGB || gb > avd.MaxDataPartitionGB {
		return nil
	}
	want := int64(gb) << 30
	path := filepath.Join(in.Dir, spec.DataDiskOverlay())
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errs.New(errs.Unsupported, "数据盘格式或容量不符合扩容条件，原盘未动")
	}
	hdr, err := ReadQcow2Header(path)
	if err != nil {
		return err
	}
	if hdr.VirtualSize >= want {
		return nil
	}
	if running, err := s.QemuRunning(i); err != nil {
		return err
	} else if running {
		return errs.Newf(errs.Busy, "实例 %d 正在运行，无法扩展数据盘", i)
	}
	if err := NextGrowthSource(in, spec, path, hdr); err != nil {
		return err
	}
	s.recordNextGrowth(i, gb, hdr.VirtualSize, "growing", "")
	s.log().Infof("实例 %d 正在扩容数据盘：从 %s 到 %d GB", i, GiB(hdr.VirtualSize), gb)
	if err := s.checkNextGrow(ctx, in, spec, st, want, false); err != nil {
		if stop := contract.CtxErr(ctx); stop != nil {
			return stop
		}
		if errs.DetailsOf(err)[NextGrowthUnsafe] == "true" {
			s.recordNextGrowth(i, gb, hdr.VirtualSize, "pending", errs.As(err).Message)
			return err
		}
		current, statErr := os.Lstat(path)
		if statErr != nil || !os.SameFile(st, current) || st.Size() != current.Size() ||
			!st.ModTime().Equal(current.ModTime()) || NextGrowthSource(in, spec, path, hdr) != nil {
			return errs.New(errs.Busy, "扩容期间原数据盘已变化，未继续开机")
		}
		s.recordNextGrowth(i, gb, hdr.VirtualSize, "pending", errs.As(err).Message)
		warning := errs.WrapCause(errs.CodeOf(err), err, "实例 %d 数据盘扩容未完成，按原容量 %s 开机：%s", i, GiB(hdr.VirtualSize))
		s.log().Warnf("%s", warning)
		s.log().Infof("%s", errs.LogText(warning))
		return nil
	}
	s.recordNextGrowth(i, gb, want, GuestPending, "")
	return nil
}

func (s *Service) prepareNextCopy(ctx context.Context, tmp string, original, growTo int64) error {
	checkSize := func(want int64) error {
		hdr, err := ReadQcow2Header(tmp)
		if err != nil {
			return err
		}
		if hdr.VirtualSize != want {
			return errs.Newf(errs.Internal, "数据盘副本容量应为 %s，实际为 %s，原盘未动", GiB(want), GiB(hdr.VirtualSize))
		}
		return nil
	}
	if err := checkSize(original); err != nil || growTo == 0 {
		return err
	}
	so, se, code, err := s.runQemuImg(ctx, diskCheckTimeout, "resize", "-f", "qcow2", tmp, strconv.FormatInt(growTo, 10))
	if err != nil {
		return err
	}
	if code != 0 {
		return errs.Newf(errs.Internal, "数据盘未能从 %s 扩容到 %s，原盘未动，没能识别原因", GiB(original), GiB(growTo)).WithOutput(fmt.Sprintf("qemu-img resize (exit %d): %s", code, qemuImgFail(so, se))).WithAdvice("可先按原容量使用实例")
	}
	return checkSize(growTo)
}
