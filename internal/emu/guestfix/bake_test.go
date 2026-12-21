package guestfix

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/guestpatch"
	"modavd/internal/hmfix"
	"modavd/internal/ndkfix"
	"modavd/internal/vkfix"
)

// TestBakeImageID: the id is made of both recorded SHA-256s; without the record, or without either of the two
// overlays in it, there is none (nothing is baked then).
func TestBakeImageID(t *testing.T) {
	dir := t.TempDir()
	if id := BakeImageID(dir); id != "" {
		t.Errorf("no record: %q", id)
	}
	sys, ven := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, backingFile), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"system.img": {"path": "x", "size": 1, "sha256": "` + sys + `"}, "vendor.img": {"path": "y", "size": 1, "sha256": "` + ven + `"}}`)
	if id := BakeImageID(dir); id != sys[:16]+"-"+ven[:16] {
		t.Errorf("both: %q", id)
	}
	write(`{"system.img": {"path": "x", "size": 1, "sha256": "` + sys + `"}}`)
	if id := BakeImageID(dir); id != "" {
		t.Errorf("vendor missing: %q", id)
	}
	write(`{"system.img": {"sha256": "nothex"}, "vendor.img": {"sha256": "` + ven + `"}}`)
	if id := BakeImageID(dir); id != "" {
		t.Errorf("bad hash: %q", id)
	}
	write(`not json`)
	if id := BakeImageID(dir); id != "" {
		t.Errorf("broken record: %q", id)
	}
}

// TestBakePlan: switched on, this boot's fixes are baked and only the targets no fix of this boot has are unbaked
// (gfx_watchdog_patch off: the graphics library); switched off, every target any fix may have is unbaked, once each.
func TestBakePlan(t *testing.T) {
	on := guestpatch.ForImage(guestpatch.ImageAPI34, "x86_64", guestpatch.Options{GfxWatchdog: true, NDKTable: true})
	bake, unbake := BakePlan(guestpatch.ImageAPI34, "x86_64", on, true)
	if !reflect.DeepEqual(bake, on) || len(unbake) != 0 {
		t.Errorf("all on: bake %d, unbake %v", len(bake), unbake)
	}
	noWD := guestpatch.ForImage(guestpatch.ImageAPI34, "x86_64", guestpatch.Options{NDKTable: true})
	if _, unbake := BakePlan(guestpatch.ImageAPI34, "", noWD, true); !reflect.DeepEqual(unbake, []string{hmfix.GuestPath}) {
		t.Errorf("watchdog patch off: unbake %v", unbake)
	}
	bake, unbake = BakePlan(guestpatch.ImageAPI34, "x86_64", on, false)
	if bake != nil || !reflect.DeepEqual(unbake, []string{vkfix.GuestPath, ndkfix.GuestPath, hmfix.GuestPath}) {
		t.Errorf("switched off: bake %d, unbake %v", len(bake), unbake)
	}
	if bake, unbake := BakePlan(guestpatch.ImageAPI34, "arm64-v8a", nil, true); bake != nil || unbake != nil {
		t.Errorf("arm64: %v %v", bake, unbake)
	}
}

// TestBakeCommand: unbake first, then bake with the image id, four arguments per library in the order libfix.sh
// reads them; a part with nothing is left out.
func TestBakeCommand(t *testing.T) {
	ndk := guestpatch.NDKTable()
	got := BakeCommand("r", "id", []guestpatch.Profile{ndk}, []string{hmfix.GuestPath})
	want := "su 0 sh r unbake " + hmfix.GuestPath + "; su 0 sh r bake image=id " + ndk.GuestPath + " " + ndk.CachePath + " " +
		ndk.OrigSHA256 + " " + ndk.FixSHA256
	if got != want {
		t.Errorf("command\n got %s\nwant %s", got, want)
	}
	if got := BakeCommand("r", "", nil, []string{"/a", "/b"}); got != "su 0 sh r unbake /a /b" {
		t.Errorf("unbake only: %s", got)
	}
	if got := BakeCommand("r", "id", gfAll, nil); strings.Contains(got, "unbake") || strings.Count(got, " ") != 5+2*4 {
		t.Errorf("bake only: %s", got)
	}
}

// TestBakeReports: written and taken away are infos, a failure a warning; lines that had nothing to do and adb noise
// are not reported.
func TestBakeReports(t *testing.T) {
	out := "Remount succeeded\r\n" + gfLine(gfVK, "BAKED_ALREADY") + gfLine(gfNDK, "BAKED "+ndkfix.FixSHA256) +
		hmfix.GuestPath + " UNBAKED\r\n/vendor/lib64/libx.so NOT_BAKED\r\n" + gfLine(gfVK, "FAILED write abc u:object_r:x:s0") +
		gfLine(gfNDK, "SKIPPED cache") + "DONE\r\n"
	rs := BakeReports(2, out, gfAll, []string{hmfix.GuestPath})
	if len(rs) != 4 {
		t.Fatalf("%d reports: %v", len(rs), rs)
	}
	if rs[0].Warn || !strings.Contains(rs[0].Msg, "ARM 转译层补丁已写进实例自己的覆盖层（sha256 "+ndkfix.FixSHA256) {
		t.Errorf("baked: %v", rs[0])
	}
	if rs[1].Warn || !strings.Contains(rs[1].Msg, "删掉写进去的 "+hmfix.GuestPath) {
		t.Errorf("unbaked: %v", rs[1])
	}
	if !rs[2].Warn || !strings.Contains(rs[2].Msg, "客体 Vulkan 驱动补丁没写进覆盖层（下次开机照旧挂）: FAILED write") {
		t.Errorf("failed: %v", rs[2])
	}
	if rs[3].Warn || !strings.Contains(rs[3].Msg, "这次不写进覆盖层: SKIPPED cache") {
		t.Errorf("skipped: %v", rs[3])
	}
}

// TestBakedOld: the targets of mount's BAKED_OLD lines, whatever follows them.
func TestBakedOld(t *testing.T) {
	out := gfLine(gfNDK, "BAKED_OLD "+ndkfix.FixSHA256) + gfLine(gfNDK, "NEED_UPLOAD") + gfLine(gfVK, "IMAGE_PATCHED") + "UNCHANGED\r\n"
	if got := BakedOld(out); !reflect.DeepEqual(got, map[string]bool{gfNDK.GuestPath: true}) {
		t.Errorf("BakedOld = %v", got)
	}
}

// TestChainSwitchPlan: direct chaining's init script is baked with the fixes while the list has a target that fits,
// unbaked otherwise (baking off, an empty list, no name that fits); nothing for an ARM64 guest.
func TestChainSwitchPlan(t *testing.T) {
	target := "com.hypergryph.arknights"
	bake, unbake := ChainSwitchPlan(guestpatch.ImageAPI34, "x86_64", gfAll, []string{"/u"}, true, target)
	if len(bake) != len(gfAll)+1 || bake[len(bake)-1].GuestPath != ChainSwitchProfile.GuestPath || !reflect.DeepEqual(unbake, []string{"/u"}) {
		t.Errorf("on: %v %v", bake, unbake)
	}
	for name, c := range map[string]struct {
		on    bool
		chain string
	}{"off": {false, target}, "empty": {true, ""}} {
		bake, unbake := ChainSwitchPlan(guestpatch.ImageAPI34, "", gfAll, nil, c.on, c.chain)
		if len(bake) != len(gfAll) || !reflect.DeepEqual(unbake, []string{ChainSwitchProfile.GuestPath}) {
			t.Errorf("%s: %v %v", name, bake, unbake)
		}
	}
	if bake, unbake := ChainSwitchPlan(guestpatch.ImageAPI34, "arm64-v8a", nil, nil, true, target); bake != nil || unbake != nil {
		t.Errorf("arm64: %v %v", bake, unbake)
	}
}

// TestChainSwitchWrite: the command writes exactly ChainSwitchRC (what its SHA-256 says) to the cache, and the script
// sets the master switch at post-fs-data.
func TestChainSwitchWrite(t *testing.T) {
	cmd := ChainSwitchWrite()
	body, ok := strings.CutPrefix(cmd, "printf '")
	body, rest, ok2 := strings.Cut(body, "' > ")
	if !ok || !ok2 || rest != ChainSwitchProfile.CachePath || strings.ContainsAny(body, "%'\n") {
		t.Fatalf("command: %q", cmd)
	}
	if strings.ReplaceAll(body, `\n`, "\n") != ChainSwitchRC || ChainSwitchProfile.FixSHA256 != guestpatch.SHA256Hex([]byte(ChainSwitchRC)) {
		t.Errorf("content: %q", body)
	}
	if !strings.Contains(ChainSwitchRC, "on post-fs-data\n    setprop modavd.chain 1\n") || ChainSwitchProfile.OrigSHA256 != "-" {
		t.Errorf("script: %q", ChainSwitchRC)
	}
}
