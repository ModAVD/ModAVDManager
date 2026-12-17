// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

import (
	"fmt"
	"slices"
	"strings"

	"modavd/internal/jsonord"
)

const (
	guestPending = "guest_pending" // host grew; guest not yet verified
	guestPartial = "guest_partial"
	guestFailed  = "guest_failed"
	guestLimited = "guest_limited"

	// Next's ext4_utils formats 16 GiB as 128 groups, 32-byte descriptors,
	// one descriptor block and 1023 reserved blocks. Adding group 128 uses
	// one reserve. The first new sparse_super backup is group 3^5 = 243.
	// The old formatter left the last resize-inode slot empty, so the
	// kernel can stop here while checking the remaining 1022 reservations.
	// This is NOT a general limit on ext4 or even on 16 GiB disks.
	nextBackupBytes = 243 * 32768 * 4096
)

// A boundary alone is not a failure. Never cap a resize request in advance;
// only suppress a repeat after the same failure and a fresh matching probe.
func nextBackupLayout(fields map[string]string, size int64) bool {
	if size != nextBackupBytes || fields["Block size"] != "4096" ||
		fields["Blocks per group"] != "32768" || fields["Reserved GDT blocks"] != "1022" {
		return false
	}
	f := strings.Fields(fields["Filesystem features"])
	return slices.Contains(f, "resize_inode") && slices.Contains(f, "sparse_super") &&
		!slices.Contains(f, "64bit") && !slices.Contains(f, "meta_bg") && !slices.Contains(f, "sparse_super2")
}

func nextGuestResult(before, after dataSize, code int, output string) string {
	if after.Device-after.FSSize < dataGrowMin {
		return ""
	}
	// e2fsprogs 1.47.2 may report EINVAL either during its fallback
	// probe (after partial growth) or when adding the same backup group.
	if after.atNextBackup && code == 1 && strings.Contains(output, "Invalid argument") &&
		(strings.Contains(output, "While checking for on-line resizing support") ||
			strings.Contains(output, "While trying to add group #243")) {
		return guestLimited
	}
	if after.FSSize > before.FSSize {
		return guestPartial
	}
	return guestFailed
}

func (d *DataGrowth) skipGuestResize(now dataSize) bool {
	return d != nil && d.State == guestLimited && now.atNextBackup &&
		d.GuestBytes == now.FSSize && d.DeviceBytes == now.Device
}

func nextGuestStatus(gb int, actual int64, state string, rec *jsonord.Obj) *DataGrowth {
	d := &DataGrowth{State: state, ActualBytes: actual, TargetGB: gb}
	switch state {
	case guestPending:
		d.Message = fmt.Sprintf("虚拟盘已扩到 %d GiB，客体文件系统容量待确认", actual>>30)
		return d
	case guestLimited, guestPartial, guestFailed:
	default:
		return nil
	}
	d.DeviceBytes, _ = rec.Get("deviceBytes").Int()
	d.GuestBytes, _ = rec.Get("guestBytes").Int()
	if d.DeviceBytes > actual || d.DeviceBytes < actual-dataSizeSlack || d.GuestBytes <= 0 ||
		d.DeviceBytes-d.GuestBytes < dataGrowMin {
		return nil
	}
	size := fmt.Sprintf("%.3f GiB", float64(d.GuestBytes)/(1<<30))
	switch state {
	case guestLimited:
		if d.GuestBytes != nextBackupBytes {
			return nil
		}
		d.GuestLimitBytes = d.GuestBytes
		d.Message = fmt.Sprintf("客体文件系统目前只能扩到 %s，目标 %d GiB", size, gb)
		d.Advice = "已暂停自动重试。关机后用命令行重新设置相同容量或自动扩盘即可重试"
		return d
	case guestPartial:
		d.Message = fmt.Sprintf("客体文件系统只扩到 %s，目标 %d GiB", size, gb)
	case guestFailed:
		d.Message = fmt.Sprintf("客体扩容失败，文件系统仍为 %s，目标 %d GiB", size, gb)
	}
	d.Advice = "下次开机会重试，请查看开机日志中的 resize2fs 结果"
	return d
}
