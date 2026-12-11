package emu

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/guestpatch"
	"modavd/internal/hmfix"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/ndkfix"
	"modavd/internal/vkfix"
	"modavd/internal/win"
)

// TestBakeImageID: the id is made of both recorded SHA-256s; without the record, or without either of the two
// overlays in it, there is none (nothing is baked then).
func TestBakeImageID(t *testing.T) {
	dir := t.TempDir()
	if id := bakeImageID(dir); id != "" {
		t.Errorf("no record: %q", id)
	}
	sys, ven := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, bridgeBackingFile), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"system.img": {"path": "x", "size": 1, "sha256": "` + sys + `"}, "vendor.img": {"path": "y", "size": 1, "sha256": "` + ven + `"}}`)
	if id := bakeImageID(dir); id != sys[:16]+"-"+ven[:16] {
		t.Errorf("both: %q", id)
	}
	write(`{"system.img": {"path": "x", "size": 1, "sha256": "` + sys + `"}}`)
	if id := bakeImageID(dir); id != "" {
		t.Errorf("vendor missing: %q", id)
	}
	write(`{"system.img": {"sha256": "nothex"}, "vendor.img": {"sha256": "` + ven + `"}}`)
	if id := bakeImageID(dir); id != "" {
		t.Errorf("bad hash: %q", id)
	}
	write(`not json`)
	if id := bakeImageID(dir); id != "" {
		t.Errorf("broken record: %q", id)
	}
}

// TestBakePlan: switched on, this boot's fixes are baked and only the targets no fix of this boot has are unbaked
// (gfx_watchdog_patch off: the graphics library); switched off, every target any fix may have is unbaked, once each.
func TestBakePlan(t *testing.T) {
	on := guestpatch.ForABI("x86_64", guestpatch.Options{GfxWatchdog: true, NDKTable: true})
	bake, unbake := bakePlan("x86_64", on, true)
	if !reflect.DeepEqual(bake, on) || len(unbake) != 0 {
		t.Errorf("all on: bake %d, unbake %v", len(bake), unbake)
	}
	noWD := guestpatch.ForABI("x86_64", guestpatch.Options{NDKTable: true})
	if _, unbake := bakePlan("", noWD, true); !reflect.DeepEqual(unbake, []string{hmfix.GuestPath}) {
		t.Errorf("watchdog patch off: unbake %v", unbake)
	}
	bake, unbake = bakePlan("x86_64", on, false)
	if bake != nil || !reflect.DeepEqual(unbake, []string{vkfix.GuestPath, ndkfix.GuestPath, hmfix.GuestPath}) {
		t.Errorf("switched off: bake %d, unbake %v", len(bake), unbake)
	}
	if bake, unbake := bakePlan("arm64-v8a", nil, true); bake != nil || unbake != nil {
		t.Errorf("arm64: %v %v", bake, unbake)
	}
}

// TestLibFixBakeCommand: unbake first, then bake with the image id, four arguments per library in the order libfix.sh
// reads them; a part with nothing is left out.
func TestLibFixBakeCommand(t *testing.T) {
	ndk := guestpatch.NDKTable()
	got := libFixBakeCommand("r", "id", []guestpatch.Profile{ndk}, []string{hmfix.GuestPath})
	want := "su 0 sh r unbake " + hmfix.GuestPath + "; su 0 sh r bake image=id " + ndk.GuestPath + " " + ndk.CachePath + " " +
		ndk.OrigSHA256 + " " + ndk.FixSHA256
	if got != want {
		t.Errorf("command\n got %s\nwant %s", got, want)
	}
	if got := libFixBakeCommand("r", "", nil, []string{"/a", "/b"}); got != "su 0 sh r unbake /a /b" {
		t.Errorf("unbake only: %s", got)
	}
	if got := libFixBakeCommand("r", "id", gfAll, nil); strings.Contains(got, "unbake") || strings.Count(got, " ") != 5+2*4 {
		t.Errorf("bake only: %s", got)
	}
}

// TestBakeReports: written and taken away are infos, a failure a warning; lines that had nothing to do and adb noise
// are not reported.
func TestBakeReports(t *testing.T) {
	out := "Remount succeeded\r\n" + gfLine(gfVK, "BAKED_ALREADY") + gfLine(gfNDK, "BAKED "+ndkfix.FixSHA256) +
		hmfix.GuestPath + " UNBAKED\r\n/vendor/lib64/libx.so NOT_BAKED\r\n" + gfLine(gfVK, "FAILED write abc u:object_r:x:s0") +
		gfLine(gfNDK, "SKIPPED cache") + "DONE\r\n"
	rs := bakeReports(2, out, gfAll, []string{hmfix.GuestPath})
	if len(rs) != 4 {
		t.Fatalf("%d reports: %v", len(rs), rs)
	}
	if rs[0].warn || !strings.Contains(rs[0].msg, "ARM 转译层补丁已写进实例自己的覆盖层（sha256 "+ndkfix.FixSHA256) {
		t.Errorf("baked: %v", rs[0])
	}
	if rs[1].warn || !strings.Contains(rs[1].msg, "删掉写进去的 "+hmfix.GuestPath) {
		t.Errorf("unbaked: %v", rs[1])
	}
	if !rs[2].warn || !strings.Contains(rs[2].msg, "客体 Vulkan 驱动补丁没写进覆盖层（下次开机照旧挂）: FAILED write") {
		t.Errorf("failed: %v", rs[2])
	}
	if rs[3].warn || !strings.Contains(rs[3].msg, "这次不写进覆盖层: SKIPPED cache") {
		t.Errorf("skipped: %v", rs[3])
	}
}

// TestLibFixBakedOld: the targets of mount's BAKED_OLD lines, whatever follows them.
func TestLibFixBakedOld(t *testing.T) {
	out := gfLine(gfNDK, "BAKED_OLD "+ndkfix.FixSHA256) + gfLine(gfNDK, "NEED_UPLOAD") + gfLine(gfVK, "IMAGE_PATCHED") + "UNCHANGED\r\n"
	if got := libFixBakedOld(out); !reflect.DeepEqual(got, map[string]bool{gfNDK.GuestPath: true}) {
		t.Errorf("libFixBakedOld = %v", got)
	}
}

// TestBakeApplies: a plain adopt bakes nothing; nor does an instance without the bridge's boot marker.
func TestBakeApplies(t *testing.T) {
	dir := t.TempDir()
	if bakeApplies(setupLaunched, dir) {
		t.Error("no marker")
	}
	if err := os.WriteFile(filepath.Join(dir, bridgeMarkerName), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !bakeApplies(setupLaunched, dir) || !bakeApplies(setupOwed, dir) || bakeApplies(setupAdopted, dir) {
		t.Error("with the marker: launched and owed bake, an adopt does not")
	}
}

// TestBakeWith: the one guest command a boot runs (unbake, then bake with the image id), and when there is none: no
// image record (unbake still runs when switched off), another modavd holding the bridge lock, libfix.sh not pushed.
func TestBakeWith(t *testing.T) {
	sys, ven := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	all := guestpatch.ForABI("x86_64", guestpatch.Options{GfxWatchdog: true, NDKTable: true})
	on, off := instsettings.Defaults(), instsettings.Defaults()
	off.BakeLibPatches = false
	cases := []struct {
		name     string
		record   bool
		settings instsettings.Settings
		locked   bool
		pushFail bool
		out      string
		want     string // the command; "" none
		has      string // in an info line
	}{
		{name: "bake", record: true, settings: on, out: gfLine(gfNDK, "BAKED "+ndkfix.TableFixSHA256) + "DONE\r\n",
			want: libFixBakeCommand("/r", sys[:16]+"-"+ven[:16], all, nil), has: "已写进实例自己的覆盖层"},
		{name: "no image record", settings: on, has: "没有系统镜像的核对记录"},
		{name: "switched off", settings: off, out: hmfix.GuestPath + " UNBAKED\r\nDONE\r\n",
			want: libFixBakeCommand("/r", "", nil, []string{vkfix.GuestPath, ndkfix.GuestPath, hmfix.GuestPath}), has: "已从覆盖层删掉"},
		{name: "bridge lock held", record: true, settings: on, locked: true, has: "执行桥正由另一次 modavd 在动"},
		{name: "push failed", record: true, settings: on, pushFail: true},
	}
	for _, c := range cases {
		m := markerTestManager(t)
		var lines []logLine
		m.Log = logx.New(func(level logx.Level, msg string) { lines = append(lines, logLine{level, msg}) })
		dir := t.TempDir()
		if c.record {
			data := `{"system.img": {"sha256": "` + sys + `"}, "vendor.img": {"sha256": "` + ven + `"}}`
			if err := os.WriteFile(filepath.Join(dir, bridgeBackingFile), []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if c.locked {
			l, ok, err := win.TryLock(m.lockPath(3, "bridge"))
			if err != nil || !ok {
				t.Fatal(err)
			}
			defer l.Unlock()
		}
		var got []string
		m.bakeWith(3, dir, "x86_64", all, c.settings, func() (string, bool) { return "/r", !c.pushFail },
			func(command string, _ time.Duration) adb.Result {
				got = append(got, command)
				return adb.Result{Out: c.out}
			})
		var want []string
		if c.want != "" {
			want = []string{c.want}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: commands %q, want %q", c.name, got, want)
		}
		found := c.has == ""
		for _, l := range lines {
			found = found || (l.level == logx.Info && strings.Contains(l.msg, c.has))
			if l.level == logx.Warn {
				t.Errorf("%s: warning %q", c.name, l.msg)
			}
		}
		if !found {
			t.Errorf("%s: no line with %q in %v", c.name, c.has, lines)
		}
	}
}
