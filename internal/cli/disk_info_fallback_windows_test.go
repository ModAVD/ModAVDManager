//go:build windows

package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"modavd/internal/emu"
)

func TestDiskInfoUnavailableAllocation(t *testing.T) {
	r := &emu.DiskInfoResult{Index: 3, LogicalBytes: 8 << 30, Warnings: []string{"正在整理磁盘"}}
	var out bytes.Buffer
	formatDiskInfo(&out, r)
	if strings.Contains(out.String(), "宿主上占用") || !strings.Contains(out.String(), "正在整理磁盘") {
		t.Fatal(out.String())
	}
	b, err := json.Marshal(r)
	if err != nil || strings.Contains(string(b), "on_disk_bytes") {
		t.Fatalf("unknown: %s %v", b, err)
	}
	r.OnDiskBytes = new(int64(0))
	b, err = json.Marshal(r)
	if err != nil || !strings.Contains(string(b), `"on_disk_bytes":0`) {
		t.Fatalf("known zero: %s %v", b, err)
	}
}

// TestDiskInfoNextFields: the new engine's sparse flag and raw backing get
// their own lines; a classic result (neither field) prints neither.
func TestDiskInfoNextFields(t *testing.T) {
	sparse, backingSparse := false, true
	onDisk, backingOnDisk := int64(12<<30), int64(2<<30)
	r := &emu.DiskInfoResult{Index: 3, LogicalBytes: 64 << 30, OnDiskBytes: &onDisk, Sparse: &sparse,
		Backing: &emu.DiskFileInfo{Path: `D:\r1\avd\mas_3.avd\userdata.img`, LogicalBytes: 64 << 30,
			OnDiskBytes: &backingOnDisk, Sparse: &backingSparse}}
	var out bytes.Buffer
	formatDiskInfo(&out, r)
	want := "实例：3（已关机）\n数据盘逻辑大小：64.0 GB\n覆盖层在宿主上占用：12.0 GB\n覆盖层是稀疏文件：否\n" +
		"后备数据盘逻辑大小：64.0 GB\n后备数据盘在宿主上占用：2.0 GB\n后备数据盘是稀疏文件：是\n"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
	out.Reset()
	formatDiskInfo(&out, &emu.DiskInfoResult{Index: 3, LogicalBytes: 8 << 30})
	if s := out.String(); strings.Contains(s, "稀疏") || strings.Contains(s, "后备") {
		t.Fatalf("classic result grew a line: %q", s)
	}
}
