// Copyright 2026 jinghero

package usage

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func fixture(t *testing.T, dir, rel string) string {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, 8192), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBreakdown(t *testing.T) {
	dir := testutil.TempDir(t)
	for _, rel := range []string{
		"avd/mas_2.ini", "avd/mas_2.avd/userdata-qemu.img", "avd/mas_2.avd/userdata-qemu.img.qcow2",
		"avd/mas_2.avd/system.img.qcow2", "avd/mas_2.avd/vendor.img.qcow2", "avd/mas_2.avd/snapshots/disk",
		"AVD/MAS_12.AVD/cache.img", "avd/mas_1.avd.old/data", "avd/mas_1.ini.old", "extra.txt",
		"sdk/emulator/emulator.exe", "sdk/system-images/system.img", "components/ime.apk", "guest-patches/x", "tools/modavd.exe", "ModAVD.exe",
		"ModAVD.app/Contents/MacOS/ModAVD", "modavd", "sdk/.staging/platform-tools/adb.exe",
		"logs/session", "ModAVD-问题信息-2026.zip", "downloads/file.part", ".update/download/item", "shader-cache/a", "app-icons/a",
		"MoDaVd-问题信息-new.ZIP", "ModAVD-问题信息-dir.zip/file", "avd/mas_2.avd/missing",
	} {
		fixture(t, dir, rel)
	}
	got, err := scan(t.Context(), dir, func(_ *os.File, path string, _ fs.FileInfo) (uint64, fileID, error) {
		if filepath.Base(path) == "missing" {
			return 0, fileID{}, fs.ErrPermission
		}
		return 1, fileID{}, nil
	}, func(string) (uint64, error) { return 0, fs.ErrPermission },
		func(int) []string { return []string{"userdata-qemu.img", "userdata-qemu.img.qcow2"} })
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalBytes != 27 || got.InstancesBytes != 7 || got.OtherBytes != 4 || got.ComponentsBytes != 8 ||
		got.CacheBytes != 5 || got.LogsBytes != 3 || got.FreeBytes != nil || got.Unreadable != 1 || got.SkippedLinks != 0 {
		t.Fatalf("usage %+v", got)
	}
	want := Instance{Index: 2, TotalBytes: 6, DataBytes: 2, OverlayBytes: 2, OtherBytes: 2}
	if len(got.Instances) != 2 || *got.Instances[0] != want || got.Instances[1].Index != 12 {
		t.Fatalf("instances %+v", got.Instances)
	}
}

// TestDataDiskPerEngine: each instance's data disk files are its own engine's
// names: the classic instance's two classic files and the new engine's two
// count as the data disk, while the other engine's names count as other bytes.
func TestDataDiskPerEngine(t *testing.T) {
	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		"avd/mas_2.ini", "avd/mas_2.avd/userdata-qemu.img", "avd/mas_2.avd/userdata-qemu.img.qcow2",
		"avd/mas_2.avd/userdata.img",
		"avd/mas_4.ini", "avd/mas_4.avd/userdata.img", "avd/mas_4.avd/userdata.img.qcow2",
		"avd/mas_4.avd/userdata-qemu.img",
	} {
		fixture(t, dir, rel)
	}
	if err := r.UpdateInstanceMeta(4, map[string]*jsonord.Value{"engine": jsonord.NewString("next")}); err != nil {
		t.Fatal(err)
	}
	one := func(*os.File, string, fs.FileInfo) (uint64, fileID, error) { return 1, fileID{}, nil }
	got, err := scan(t.Context(), dir, one, func(string) (uint64, error) { return 0, nil },
		func(i int) []string { return dataDiskNames(r, i) })
	if err != nil {
		t.Fatal(err)
	}
	byIndex := map[int]Instance{}
	for _, in := range got.Instances {
		byIndex[in.Index] = *in
	}
	// The .ini and the other engine's file are other bytes; the two own files are the data disk.
	if x := byIndex[2]; root.CurrentPlatform().SDKEngine() == root.ClassicEngineName && (x.DataBytes != 2 || x.OtherBytes != 2 || x.TotalBytes != 4) {
		t.Errorf("classic instance: %+v", x)
	}
	if x := byIndex[4]; x.DataBytes != 2 || x.OtherBytes != 2 || x.TotalBytes != 4 {
		t.Errorf("new-engine instance: %+v", x)
	}
}

func TestLinksAndCancel(t *testing.T) {
	dir := testutil.TempDir(t)
	file := fixture(t, dir, "logs/one")
	r := &root.Root{Dir: dir}
	before, err := Scan(t.Context(), r)
	if err != nil || before.TotalBytes == 0 || before.FreeBytes == nil || before.Instances == nil {
		t.Fatalf("initial scan %+v %v", before, err)
	}
	if err := os.Link(file, filepath.Join(dir, "two")); err != nil {
		t.Fatal(err)
	}
	links := 0
	outside := testutil.TempDir(t)
	fixture(t, outside, "not-in-root")
	if err := os.Symlink(outside, filepath.Join(dir, "outside")); err == nil {
		links++
		if _, err := Scan(t.Context(), &root.Root{Dir: filepath.Join(dir, "outside")}); err == nil || !strings.Contains(err.Error(), "当前文件夹是链接") {
			t.Fatalf("linked root: %v", err)
		}
	} else {
		t.Log(err)
	}
	result, err := Scan(t.Context(), r)
	if err != nil || result.TotalBytes != before.TotalBytes || result.SkippedLinks != links || result.Unreadable != 0 {
		t.Fatalf("links %+v %v", result, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Scan(ctx, r); errs.CodeOf(err) != errs.Canceled {
		t.Errorf("cancellation: %v", err)
	}
	if _, err := Scan(t.Context(), &root.Root{Dir: file}); err == nil {
		t.Error("expected root error")
	}
}
