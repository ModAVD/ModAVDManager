package engine_test

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

func metaWith(v *jsonord.Value) *jsonord.Obj {
	o := jsonord.NewObject().Obj()
	o.Set(root.InstanceEngineKey, v)
	return o
}

func TestOf(t *testing.T) {
	for _, c := range []struct {
		name string
		meta *jsonord.Obj
		want engine.Kind
		ok   bool
	}{
		{"nil metadata", nil, engine.Classic, true},
		{"no key", jsonord.NewObject().Obj(), engine.Classic, true},
		{"explicit classic", metaWith(jsonord.NewString("classic")), engine.Classic, true},
		{"empty string", metaWith(jsonord.NewString("")), engine.Classic, true},
		{"next", metaWith(jsonord.NewString("next")), engine.Next, true},
		{"unknown engine", metaWith(jsonord.NewString("bogus")), engine.Kind("bogus"), false},
		{"non-string", metaWith(jsonord.NewInt(1)), engine.Unknown, false},
		{"null", metaWith(jsonord.NewNull()), engine.Unknown, false},
		{"object", metaWith(jsonord.NewObject()), engine.Unknown, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := engine.Of(c.meta)
			if got != c.want || ok != c.ok {
				t.Errorf("Of = (%q, %v), want (%q, %v)", got, ok, c.want, c.ok)
			}
		})
	}
}

func TestSDKMatchesPlatform(t *testing.T) {
	p := root.CurrentPlatform()
	k := engine.Classic
	if p.SDKEngine() == root.NextEngineName {
		s, ok := engine.For(engine.Next)
		window := engine.WindowManager
		if p.MirrorOS == "macos" {
			window = engine.WindowNone
		}
		if !ok || s.Launch != engine.LaunchPackage || s.Window != window || s.Setup != engine.SetupStock ||
			s.Dir != root.NextEngineDir || s.Launcher != p.Emulator || s.Qemu != p.QEMU || s.QemuDir != "bin" ||
			s.QemuHeadless != "" || s.AccelCheck.Exe != "emulator-check" || !s.AccelCheck.Code ||
			!slices.Equal(s.AccelCheck.Args, []string{"accel"}) || s.ImageSysdir != p.SystemImageDir+"/" ||
			s.Disk != (engine.DiskOps{Info: true}) || s.Features != (engine.Features{Clone: true}) {
			t.Fatalf("stock Preview spec: %+v", s)
		}
		return
	}
	s, ok := engine.For(k)
	if !ok {
		t.Fatal(k)
	}
	for _, c := range []struct {
		name      string
		got, want string
	}{
		{"launcher", s.Launcher, p.Emulator},
		{"qemu", s.Qemu, p.QEMU},
		{"qemu dir", s.QemuDir, p.QemuDir},
		{"qemu headless", s.QemuHeadless, p.QEMUHeadless},
		{"accel check", s.AccelCheck.Exe, p.Emulator},
		{"target API", s.TargetAPI, p.TargetAPI},
		{"image sysdir", s.ImageSysdir, p.SystemImageDir + string(filepath.Separator)},
		{"image name", s.ImageName, p.SystemImageName},
		{"guest ABI", s.GuestABI, p.GuestABI},
		{"guest arch", s.GuestArch, p.GuestArch},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
	if s.Kind != k || s.Dir != "" || s.RunLockDir == "" || len(s.DataDisk) == 0 {
		t.Errorf("classic spec incomplete: %+v", s)
	}
	if !slices.Equal(s.AccelCheck.Args, []string{"-accel-check"}) || s.AccelCheck.Code {
		t.Errorf("classic accel check = %+v", s.AccelCheck)
	}
	if s.Window != engine.WindowEmulator || s.Screenshot != engine.ScreenshotSharedMemory {
		t.Errorf("classic window/screenshot = %q/%q", s.Window, s.Screenshot)
	}
	if d := s.Disk; !d.Info || !d.Compact || !d.Trim || !d.DownloadDisk || !d.Grow || !d.Prefetch {
		t.Errorf("classic disk ops = %+v", d)
	}
	if f := s.Features; !f.Bridge || !f.PlayStore || !f.KernelSU || !f.Clone || !f.GuestLibPatches || !f.AppProxy ||
		!f.AppKeepalive || !f.Diagnostics || !f.GLES32 || f.PreviewOnly {
		t.Errorf("classic features = %+v", f)
	}
	if len(s.SharedOverlays) != 2 || s.SharedOverlays[0].Name != "system.img.qcow2" ||
		s.SharedOverlays[1].Name != "vendor.img.qcow2" || s.SharedOverlays[0].CheckBacking || s.SharedOverlays[1].CheckBacking {
		t.Errorf("classic shared overlays = %+v", s.SharedOverlays)
	}
}

// TestClassicSpecMatchesAvdOptions: the spec's memory options are the ones avd
// validates against (engine cannot import avd, so the values are repeated).
func TestClassicSpecMatchesAvdOptions(t *testing.T) {
	if engine.NextOnlyHost() {
		s, ok := engine.For(engine.Next)
		if !ok || !slices.Equal(s.MemoryChoices, []int{1024, 1536, 2048, 3072, 4096, 6144, 8192}) || s.DefaultMemoryMB != avd.DefaultMemoryMB || s.ConfigKeys["PlayStore.enabled"] != "yes" || s.ConfigKeys["trampoline.force_version"] != "" {
			t.Fatalf("stock Next: %+v", s)
		}
		return
	}
	s, ok := engine.For(engine.Classic)
	if !ok {
		t.Fatal("For(Classic) not ok")
	}
	if !slices.Equal(s.MemoryChoices, avd.MemoryChoicesMB) {
		t.Errorf("memory choices = %v, want %v", s.MemoryChoices, avd.MemoryChoicesMB)
	}
	if s.DefaultMemoryMB != avd.DefaultMemoryMB {
		t.Errorf("default memory = %d, want %d", s.DefaultMemoryMB, avd.DefaultMemoryMB)
	}
}

func TestForKinds(t *testing.T) {
	for _, k := range []engine.Kind{"", engine.Classic} {
		if _, ok := engine.For(k); ok == engine.NextOnlyHost() {
			t.Errorf("For(%q) = %t", k, ok)
		}
	}
	if _, ok := engine.For("bogus"); ok {
		t.Error(`For("bogus") ok, want false`)
	}
	if _, ok := engine.For(engine.Unknown); ok {
		t.Error("For(Unknown) ok, want false: it is not an engine")
	}

	s, ok := engine.For(engine.Next)
	if engine.NextOnlyHost() {
		if !ok || engine.DefaultForHost() != engine.Next || s.Setup != engine.SetupStock || s.Kind != engine.Next {
			t.Errorf("stock Next = %+v", s)
		}
		return
	}
	if ok != root.CurrentPlatform().Windows() {
		t.Errorf("For(Next) ok = %v on %s/%s", ok, runtime.GOOS, runtime.GOARCH)
	}
	if s.Kind != engine.Next || s.Dir != "engine-next" || s.QemuDir != "bin" || s.QemuHeadless != "" {
		t.Errorf("next spec = %+v", s)
	}
	if got, want := filepath.Join(s.Dir, s.QemuDir, s.Qemu), filepath.Join("engine-next", "bin", "qemu-system-x86_64.exe"); got != want {
		t.Errorf("next qemu = %q, want %q", got, want)
	}
	if s.TargetAPI != "android-37.0" || !strings.Contains(s.ImageSysdir, "android-37.0") {
		t.Errorf("next image = %q / %q", s.TargetAPI, s.ImageSysdir)
	}
	if s.AccelCheck.Exe != "emulator-check.exe" || !slices.Equal(s.AccelCheck.Args, []string{"accel"}) || !s.AccelCheck.Code {
		t.Errorf("next accel check = %+v", s.AccelCheck)
	}
	if s.Window != engine.WindowManager || s.Screenshot != engine.ScreenshotSharedMemory {
		t.Errorf("next window/screenshot = %q/%q", s.Window, s.Screenshot)
	}
	if d := s.Disk; d != (engine.DiskOps{Info: true, Compact: true, Trim: true, DownloadDisk: true, Grow: true, Prefetch: true}) {
		t.Errorf("next disk ops = %+v, want info, compact, trim, download disk, growth and prefetch", d)
	}
	if f := s.Features; f.Bridge || !f.PlayStore || f.KernelSU || !f.Clone || f.GuestLibPatches || !f.AppProxy ||
		!f.AppKeepalive || !f.Diagnostics || f.GLES32 || f.PreviewOnly {
		t.Errorf("next features = %+v", f)
	}
	if len(s.SharedOverlays) != 1 || s.SharedOverlays[0].Name != "encryptionkey.img.qcow2" || !s.SharedOverlays[0].CheckBacking {
		t.Errorf("next shared overlays = %+v", s.SharedOverlays)
	}
	if !slices.Equal(s.MemoryChoices, []int{1024, 1536, 2048, 3072, 4096, 6144, 8192}) || s.DefaultMemoryMB != 6144 || s.LowRAMBelow != 4096 {
		t.Errorf("next memory = %v default %d lowram %d", s.MemoryChoices, s.DefaultMemoryMB, s.LowRAMBelow)
	}
	if want := []string{"userdata.img", "userdata.img.qcow2"}; !slices.Equal(s.DataDisk, want) {
		t.Errorf("next data disk = %v, want %v", s.DataDisk, want)
	}
	if s.DataDiskBacking() != "userdata.img" || s.DataDiskOverlay() != "userdata.img.qcow2" {
		t.Errorf("next data disk backing/overlay = %q/%q", s.DataDiskBacking(), s.DataDiskOverlay())
	}
	if s.ConfigKeys["trampoline.force_version"] != "10" || s.RunLockDir != "" {
		t.Errorf("next files = %+v", s)
	}
}

func TestParse(t *testing.T) {
	for _, c := range []struct {
		in   string
		want engine.Kind
		ok   bool
	}{
		{"", engine.Classic, true},
		{"classic", engine.Classic, true},
		{" NEXT ", engine.Next, true},
		{"bogus", "", false},
	} {
		got, ok := engine.Parse(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("Parse(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

// TestNextOfferedWithoutPreview: the new engine is open with the preview
// variable unset; only an engine still marked PreviewOnly needs the switch.
func TestNextOfferedWithoutPreview(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "")
	s, _ := engine.For(engine.Next)
	if s.Features.PreviewOnly {
		t.Fatal("the new engine is still marked PreviewOnly")
	}
	if !engine.Offered(s) {
		t.Fatal("the new engine is not offered with the preview variable unset")
	}
}

func TestPreviewEnabled(t *testing.T) {
	for _, c := range []struct {
		value string
		want  bool
	}{
		{"", false}, {"0", false}, {"false", false}, {"OFF", false}, {"no", false},
		{"1", true}, {"yes", true}, {"anything", true},
	} {
		t.Setenv(engine.PreviewEnv, c.value)
		if got := engine.PreviewEnabled(); got != c.want {
			t.Errorf("%s=%q: %v, want %v", engine.PreviewEnv, c.value, got, c.want)
		}
	}
}

// TestOffered: only an engine still marked PreviewOnly is held back by the
// switch; the new engine is offered with the variable unset, set or off.
func TestOffered(t *testing.T) {
	open := engine.Spec{Kind: engine.Next}
	preview := engine.Spec{Kind: "future", Features: engine.Features{PreviewOnly: true}}
	for _, env := range []string{"", "0", "1"} {
		t.Setenv(engine.PreviewEnv, env)
		if !engine.Offered(open) {
			t.Errorf("%s=%q: an open engine is not offered", engine.PreviewEnv, env)
		}
		if got, want := engine.Offered(preview), env == "1"; got != want {
			t.Errorf("%s=%q: preview engine offered = %v, want %v", engine.PreviewEnv, env, got, want)
		}
	}
}
