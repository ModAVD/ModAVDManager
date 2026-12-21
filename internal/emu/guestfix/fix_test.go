package guestfix

import (
	"reflect"
	"strings"
	"testing"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/guestpatch"
	"modavd/internal/ndkfix"
	"modavd/internal/vkfix"
)

var (
	gfVK  = guestpatch.Vulkan()
	gfNDK = guestpatch.NDK()
	gfAll = []guestpatch.Profile{gfVK, gfNDK}
)

// gfLine is p's status line of libfix.sh (or of the check script).
func gfLine(p guestpatch.Profile, s string) string { return p.GuestPath + " " + s + "\r\n" }

func TestKind(t *testing.T) {
	fix := ndkfix.FixSHA256
	cases := []struct {
		status     string
		kind, rest string
	}{
		{"MOUNTED " + fix, "MOUNTED", fix},
		{"ALREADY " + fix, "ALREADY", fix},
		{"ALREADY 1234abcd", "ALREADY", "1234abcd"},
		{"IMAGE_PATCHED", "IMAGE_PATCHED", ""},
		{"ABSENT", "ABSENT", ""},
		{"NEED_UPLOAD", "NEED_UPLOAD", ""},
		{"READY", "READY", ""},
		{"SKIPPED image 0000", "SKIPPED", "image 0000"},
		{"SKIPPED patched 1111", "SKIPPED", "patched 1111"},
		{"FAILED chcon u:object_r:system_lib_file:s0 -> u:object_r:shell_data_file:s0", "FAILED",
			"chcon u:object_r:system_lib_file:s0 -> u:object_r:shell_data_file:s0"},
		{"", "", ""},
		{"MOUNTEDX", "", ""},
		{"/system/bin/sh: libfix.sh: not found", "", ""},
	}
	for _, c := range cases {
		if kind, rest := Kind(c.status); kind != c.kind || rest != c.rest {
			t.Errorf("Kind(%q) = %q %q; want %q %q", c.status, kind, rest, c.kind, c.rest)
		}
	}
}

// TestStatus: one status per target, adb noise and the script's last line ignored, CR stripped.
func TestStatus(t *testing.T) {
	out := "some noise\r\n" + gfLine(gfVK, "READY") + gfLine(gfNDK, "NEED_UPLOAD") + "UNCHANGED\r\n"
	want := map[string]string{gfVK.GuestPath: "READY", gfNDK.GuestPath: "NEED_UPLOAD"}
	if got := Status(out, gfAll); !reflect.DeepEqual(got, want) {
		t.Errorf("Status = %v", got)
	}
	// a target not asked about is not read; a later line wins
	out = gfLine(gfVK, "MOUNTED x") + gfLine(gfNDK, "READY") + gfLine(gfNDK, "MOUNTED y")
	if got := Status(out, []guestpatch.Profile{gfNDK}); !reflect.DeepEqual(got, map[string]string{gfNDK.GuestPath: "MOUNTED y"}) {
		t.Errorf("Status(ndk) = %v", got)
	}
}

// TestMountCommand: the script's mount arguments, five per library in the order libfix.sh reads them.
func TestMountCommand(t *testing.T) {
	got := MountCommand("/data/local/tmp/libfix.sh", "", []guestpatch.Profile{gfNDK})
	want := "su 0 sh /data/local/tmp/libfix.sh mount /system/lib64/libndk_translation.so " +
		"/data/local/tmp/libndk_translation.hintnop1.so /data/local/tmp/ndkfix-upload.so " + ndkfix.OrigSHA256 + " " +
		ndkfix.FixSHA256
	if got != want {
		t.Errorf("command\n got %s\nwant %s", got, want)
	}
	if got := MountCommand("r", "", gfAll); strings.Count(got, " ") != 4+2*5 {
		t.Errorf("two libraries: %s", got)
	}
	// with the base images' id (guestbake.go) it comes right after mount
	if got := MountCommand("r", "aaaa-bbbb", []guestpatch.Profile{gfNDK}); !strings.HasPrefix(got, "su 0 sh r mount image=aaaa-bbbb "+gfNDK.GuestPath+" ") {
		t.Errorf("with image id: %s", got)
	}
}

// TestCheckReport: an adopted instance warns only when a fix applies to its image and is not mounted.
func TestCheckReport(t *testing.T) {
	cases := []struct {
		p    guestpatch.Profile
		line string
		warn bool
		has  string
	}{
		{gfVK, "mounted", false, "客体 Vulkan 驱动补丁: 本次开机已挂上"},
		{gfNDK, "mounted", false, "ARM 转译层补丁: 本次开机已挂上"},
		{gfNDK, "image " + ndkfix.FixSHA256, false, "镜像自带的ARM 转译层库已是补丁版"},
		{gfVK, "image " + vkfix.OrigSHA256, true, "客体 Vulkan 驱动补丁这次开机没挂上：实例已在运行"},
		{gfNDK, "image " + ndkfix.OrigSHA256, true, "要挂就先关掉这个实例再启动"},
		{gfNDK, "image " + strings.Repeat("ab", 32), false, "ARM 转译层库不是预期的镜像版本"},
		{gfNDK, "absent", false, "镜像里没有ARM 转译层库（/system/lib64/libndk_translation.so）"},
		{gfNDK, "image ", true, "读不出"}, // sha256sum failed
		{gfNDK, "", true, "读不出ARM 转译层补丁这次开机挂没挂"},
	}
	for _, c := range cases {
		r := CheckReport(4, c.line, "error: device offline", c.p)
		if r.Warn != c.warn || !strings.HasPrefix(r.Msg, "实例 4 ") || !strings.Contains(r.Msg, c.has) {
			t.Errorf("CheckReport(%s, %q) = %v %q", c.p.Name, c.line, r.Warn, r.Msg)
		}
	}
	// adb failed: every library unreadable, the message carries adb's text
	rs := CheckReports(4, "error: device offline\n", gfAll)
	if len(rs) != 2 || !rs[0].Warn || !rs[1].Warn || !strings.Contains(rs[1].Msg, "device offline") {
		t.Errorf("adb failed: %v", rs)
	}
	// the check reads the same mount test as libfix.sh, covers every target and never needs root
	s := CheckScript(gfAll)
	if !strings.HasPrefix(s, "for t in "+vkfix.GuestPath+" "+ndkfix.GuestPath+"; do ") ||
		!strings.Contains(s, `grep -qF " $t " /proc/self/mountinfo`) || strings.Contains(s, "su ") {
		t.Errorf("check script = %s", s)
	}
}

// TestImageOf: the image comes from config.ini's target (or image.sysdir.1), the engine is only the fallback.
// API 34 and API 37 are both x86_64 and must never read as each other.
func TestImageOf(t *testing.T) {
	ini := func(target, sysdir string) *avd.Ini {
		c := avd.NewIni()
		if target != "" {
			c.Set("target", target)
		}
		if sysdir != "" {
			c.Set("image.sysdir.1", sysdir)
		}
		return c
	}
	cases := []struct {
		name   string
		cfg    *avd.Ini
		engine engine.Kind
		want   guestpatch.Image
	}{
		{"api 34", ini("android-34", ""), "", guestpatch.ImageAPI34},
		{"api 35", ini("android-35", ""), "", guestpatch.ImageAPI35},
		{"api 37", ini("android-37.0", ""), "", guestpatch.ImageAPI37},
		{"api 37 by sysdir", ini("", "system-images/android-37.0/google_apis/x86_64/"), "", guestpatch.ImageAPI37},
		{"no target, classic", ini("", ""), engine.Classic, guestpatch.ImageAPI34},
		{"no target, next", ini("", ""), engine.Next, guestpatch.ImageAPI37},
		{"no config, next", nil, engine.Next, guestpatch.ImageAPI37},
		{"no config, unknown engine", nil, "bogus", guestpatch.ImageUnknown},
	}
	for _, c := range cases {
		inst := &avd.Instance{Config: c.cfg, Engine: c.engine}
		if got := ImageOf(inst); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestEarlyBootState(t *testing.T) {
	for _, c := range []struct {
		name string
		res  adb.Result
		want BootState
		ok   bool
	}{
		{"booting", adb.Result{Out: "zygote=running booted=\r\n"}, BootState{Zygote: true}, true},
		{"booted", adb.Result{Out: "zygote=running booted=1\n"}, BootState{Zygote: true, Booted: true}, true},
		{"zygote not yet", adb.Result{Out: "zygote= booted=\n"}, BootState{}, true},
		{"zygote restarting", adb.Result{Out: "zygote=restarting booted=\n"}, BootState{}, true},
		{"noise before", adb.Result{Out: "WARNING: linker\nzygote=running booted=\n"}, BootState{Zygote: true}, true},
		{"adb failed", adb.Result{Code: 1, Out: "error: device offline"}, BootState{}, false},
		{"no line", adb.Result{Out: "something else\n"}, BootState{}, false},
	} {
		got, ok := EarlyBootState(c.res)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %+v %v, want %+v %v", c.name, got, ok, c.want, c.ok)
		}
	}
	if !strings.Contains(EarlyBootProbe, "getprop init.svc.zygote") || !strings.Contains(EarlyBootProbe, "getprop sys.boot_completed") {
		t.Errorf("probe %q", EarlyBootProbe)
	}
}
