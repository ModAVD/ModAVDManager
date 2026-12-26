// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package disk

import (
	"fmt"
	"slices"
	"strings"

	"modavd/internal/jsonord"
)

const (
	GuestPending    = "guest_pending"
	GuestPartial    = "guest_partial"
	GuestFailed     = "guest_failed"
	GuestLimited    = "guest_limited"
	NextBackupBytes = 243 * 32768 * 4096
)

// NextBackupLayout detects the exact 16 GiB ext4 geometry where sparse_super group #243 hits EINVAL.
func NextBackupLayout(fields map[string]string, size int64) bool {
	if size != NextBackupBytes || fields["Block size"] != "4096" ||
		fields["Blocks per group"] != "32768" || fields["Reserved GDT blocks"] != "1022" {
		return false
	}
	f := strings.Fields(fields["Filesystem features"])
	return slices.Contains(f, "resize_inode") && slices.Contains(f, "sparse_super") &&
		!slices.Contains(f, "64bit") && !slices.Contains(f, "meta_bg") && !slices.Contains(f, "sparse_super2")
}

// NextGuestResult classifies the outcome of a Next online resize2fs run.
func NextGuestResult(before, after DataSize, code int, output string) string {
	if after.Device-after.FSSize < DataGrowMin {
		return ""
	}
	if after.AtNextBackup && code == 1 && strings.Contains(output, "Invalid argument") &&
		(strings.Contains(output, "While checking for on-line resizing support") ||
			strings.Contains(output, "While trying to add group #243")) {
		return GuestLimited
	}
	if after.FSSize > before.FSSize {
		return GuestPartial
	}
	return GuestFailed
}

// SkipGuestResize suppresses repeated automatic resize attempts when a previously recorded limit still matches.
func (d *DataGrowth) SkipGuestResize(now DataSize) bool {
	return d != nil && d.State == GuestLimited && now.AtNextBackup &&
		d.GuestBytes == now.FSSize && d.DeviceBytes == now.Device
}

// NextGuestStatus builds user-facing DataGrowth status for guest-side resize states.
func NextGuestStatus(gb int, actual int64, state string, rec *jsonord.Obj) *DataGrowth {
	d := &DataGrowth{State: state, ActualBytes: actual, TargetGB: gb}
	switch state {
	case GuestPending:
		d.Message = fmt.Sprintf("数据盘已扩大到 %d GB，安卓内可用的容量尚未确认", actual>>30)
		return d
	case GuestLimited, GuestPartial, GuestFailed:
	default:
		return nil
	}
	d.DeviceBytes, _ = rec.Get("deviceBytes").Int()
	d.GuestBytes, _ = rec.Get("guestBytes").Int()
	if d.DeviceBytes > actual || d.DeviceBytes < actual-DataSizeSlack || d.GuestBytes <= 0 ||
		d.DeviceBytes-d.GuestBytes < DataGrowMin {
		return nil
	}
	size := fmt.Sprintf("%.3f GB", float64(d.GuestBytes)/(1<<30))
	switch state {
	case GuestLimited:
		if d.GuestBytes != NextBackupBytes {
			return nil
		}
		d.GuestLimitBytes = d.GuestBytes
		d.Message = fmt.Sprintf("安卓内的数据盘目前最多只能扩大到 %s，目标为 %d GB", size, gb)
		d.Advice = "已暂停自动重试。关机后用命令行重新设置相同容量或自动扩盘即可重试"
		return d
	case GuestPartial:
		d.Message = fmt.Sprintf("安卓内的数据盘只扩大到 %s，目标为 %d GB", size, gb)
	case GuestFailed:
		d.Message = fmt.Sprintf("安卓内的数据盘未能扩容，容量仍为 %s，目标为 %d GB", size, gb)
	}
	d.Advice = "下次开机会自动重试，请在开机后查看数据盘容量"
	return d
}
