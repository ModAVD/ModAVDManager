// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/jsonord"
)

const e12Invalid = "resize2fs: Invalid argument While checking for on-line resizing support"
const e12Geometry = "Filesystem features: has_journal resize_inode extent encrypt casefold sparse_super uninit_bg\n" +
	"Blocks per group: 32768\nReserved GDT blocks: 1022\n"

func e12Reading(t *testing.T, target int, blocks int64, geometry string) dataSize {
	t.Helper()
	s, ok := parseDataSize(fmt.Sprintf("dev: /dev/block/dm-6\ndevice: %d\nBlock count: %d\nBlock size: 4096\n%s",
		int64(target)<<30, blocks, geometry))
	if !ok {
		t.Fatal("invalid mock reading")
	}
	return s
}

// All geometry and metadata are in memory. No filesystem, emulator or guest required.
func TestE12GuestGrowth(t *testing.T) {
	for _, target := range []int{32, 64, 256} {
		t.Run(fmt.Sprint(target), func(t *testing.T) {
			in := &avd.Instance{Engine: engine.Next, Config: avd.NewIni()}
			in.Config.Set("disk.dataPartition.size", fmt.Sprintf("%dG", target))
			actual := int64(target) << 30
			meta := jsonord.NewObject().Obj()
			status := func() *DataGrowth { return nextGrowthStatus(in, meta, false, actual) }
			setNextGrowth(meta, target, 16<<30, "growing", "", dataSize{})
			if d := status(); d == nil || d.State != guestPending {
				t.Fatalf("interruption after swap lost pending guest resize: %+v", d)
			}
			if d := nextGrowthStatus(in, meta, true, 16<<30); d == nil || d.State != "growing" {
				t.Fatalf("host conversion no longer visible: %+v", d)
			}
			setNextGrowth(meta, target, actual, guestPending, "", dataSize{})
			if d := status(); d == nil || d.State != guestPending || d.GuestBytes != 0 {
				t.Fatalf("host swap cannot confirm ext4: %+v", d)
			}
			before := e12Reading(t, target, 4194304, "")
			after := e12Reading(t, target, 7962624, e12Geometry)
			if status().skipGuestResize(after) {
				t.Fatal("geometry alone must not prevent an attempt")
			}
			state := nextGuestResult(before, after, 1, e12Invalid)
			setNextGrowth(meta, target, actual, state, "", after)
			d := status()
			if d == nil || d.State != guestLimited || d.GuestBytes != 32614907904 || d.GuestLimitBytes != d.GuestBytes ||
				d.ActualBytes != actual || d.DeviceBytes != actual || d.TargetGB != target || !d.skipGuestResize(after) ||
				!strings.Contains(d.Message, "30.375 GiB") || !strings.Contains(d.Message, fmt.Sprintf("%d GiB", target)) || d.Advice == "" {
				t.Fatalf("lost measured boundary: %+v", d)
			}
			b, err := json.Marshal(d)
			if err != nil || !strings.Contains(string(b), `"guest_bytes":32614907904`) ||
				!strings.Contains(string(b), fmt.Sprintf(`"actual_bytes":%d`, actual)) {
				t.Fatalf("guest must not lower the virtual size used by settings: %s (%v)", b, err)
			}
			if changed := nextGrowthStatus(in, meta, false, actual+gb); changed != nil {
				t.Fatalf("reused record for a different disk size: %+v", changed)
			}
			if pending := nextGrowthStatus(in, meta, false, 16<<30); pending == nil || pending.State != "pending" || pending.GuestBytes != 0 {
				t.Fatalf("lost host fallback: %+v", pending)
			}
			in.Config.Set("disk.dataPartition.size", "512G")
			if d := status(); d == nil || d.State != "pending" || d.skipGuestResize(after) {
				t.Fatalf("stale target blocked a new request: %+v", d)
			}
			in.Config.Set("disk.dataPartition.size", fmt.Sprintf("%dG", target))
			if d.skipGuestResize(before) {
				t.Fatal("changed measurement suppressed a retry")
			}
			setNextGrowth(meta, target, actual, guestPending, "", dataSize{})
			if status().skipGuestResize(after) {
				t.Fatal("explicit retry stayed blocked")
			}
			full := e12Reading(t, target, actual/4096, e12Geometry)
			setNextGrowth(meta, target, actual, nextGuestResult(after, full, 0, ""), "", full)
			if d := status(); d != nil || meta.Has(nextGrowthKey) {
				t.Fatalf("stale guest warning after recovery: %+v", d)
			}
		})
	}
}

func TestE12GuestGrowthEvidence(t *testing.T) {
	before := e12Reading(t, 32, 4194304, "")
	for _, tc := range []struct {
		name, geometry, output string
		code                   int
		want                   string
	}{
		{"missing", "", e12Invalid, 1, guestPartial},
		{"other-layout", strings.ReplaceAll(e12Geometry, "1022", "1023"), e12Invalid, 1, guestPartial},
		{"other-group", strings.ReplaceAll(e12Geometry, "32768", "16384"), e12Invalid, 1, guestPartial},
		{"meta-bg", strings.ReplaceAll(e12Geometry, "resize_inode", "meta_bg"), e12Invalid, 1, guestPartial},
		{"64bit", strings.ReplaceAll(e12Geometry, "extent", "extent 64bit"), e12Invalid, 1, guestPartial},
		{"no-sparse", strings.ReplaceAll(e12Geometry, "sparse_super", "sparse_super2"), e12Invalid, 1, guestPartial},
		{"transient", e12Geometry, "device disconnected", 1, guestPartial},
		{"exit-zero-short", e12Geometry, "", 0, guestPartial},
		{"unrelated-error", e12Geometry, "Invalid argument", 1, guestPartial},
		{"group", e12Geometry, "resize2fs: Invalid argument While trying to add group #243", 1, guestLimited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := e12Reading(t, 32, 7962624, tc.geometry)
			state := nextGuestResult(before, after, tc.code, tc.output)
			meta := jsonord.NewObject().Obj()
			setNextGrowth(meta, 32, 32<<30, state, "", after)
			d := nextGuestStatus(32, 32<<30, state, meta.Get(nextGrowthKey).Obj())
			if state != tc.want || d == nil || d.skipGuestResize(after) != (tc.want == guestLimited) ||
				d.GuestBytes != 32614907904 || (d.GuestLimitBytes != 0) != (tc.want == guestLimited) {
				t.Fatalf("wrong retry decision: %+v", d)
			}
		})
	}
	meta := jsonord.NewObject().Obj()
	state := nextGuestResult(before, before, 1, e12Invalid)
	setNextGrowth(meta, 32, 32<<30, state, "", before)
	d := nextGuestStatus(32, 32<<30, state, meta.Get(nextGrowthKey).Obj())
	if d == nil || d.State != guestFailed || d.GuestLimitBytes != 0 || d.skipGuestResize(before) || d.GuestBytes != 16<<30 {
		t.Fatalf("no progress: %+v", d)
	}
	meta.Get(nextGrowthKey).Obj().Set("deviceBytes", jsonord.NewInt(24<<30))
	if got := nextGuestStatus(32, 32<<30, state, meta.Get(nextGrowthKey).Obj()); got != nil {
		t.Fatalf("stale device reading: %+v", got)
	}
	if got := nextGuestResult(before, e12Reading(t, 32, 7864320, e12Geometry), 1, e12Invalid); got != guestPartial {
		t.Fatalf("other size: %s", got)
	}
}
