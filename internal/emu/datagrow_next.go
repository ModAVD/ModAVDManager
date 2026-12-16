// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

import (
	"context"
	"os"
	"path/filepath"
	"strconv"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
)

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
	if err := checkCompactOverlayLinks(path, st); err != nil {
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
	backing := filepath.Join(in.Dir, spec.DataDiskBacking())
	raw, err := os.Lstat(backing)
	if err != nil || !raw.Mode().IsRegular() || raw.Size() <= 0 || raw.Size() > hdr.VirtualSize {
		return errs.New(errs.Unsupported, "数据盘格式或容量不符合扩容条件，原盘未动")
	}
	if err := checkCompactOverlayLinks(backing, raw); err != nil {
		return err
	}
	if err := requireCompactFS(path); err != nil {
		return err
	}
	_, err = m.rewriteDataDisk(ctx, in, spec, st, want)
	return err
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
