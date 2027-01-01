package engine

import (
	"path/filepath"
	"testing"

	"modavd/internal/root"
)

func TestAppleSiliconPolicy(t *testing.T) {
	host := root.DarwinPlatform()
	for _, preview := range []bool{true, false} {
		policy := PolicyFor(host, preview)
		for _, request := range []Kind{"", Next} {
			s, why := policy.Select(request)
			if why != Allowed || s.Kind != Next || s.TargetAPI != "android-37.0" ||
				s.GuestABI != "arm64-v8a" || s.GuestArch != "arm64" ||
				filepath.ToSlash(filepath.Clean(s.ImageSysdir)) != root.MacOSNextImageDir ||
				s.Launcher != "emulator" || s.QemuDir != "bin" || s.Qemu != "qemu-system-aarch64" ||
				s.Window != WindowNone || s.Screenshot != "" || s.Setup != SetupStock ||
				s.ConfigKeys["trampoline.force_version"] != "" || s.Features != (Features{Clone: true}) || s.Disk != (DiskOps{Info: true}) {
				t.Fatalf("request %q, preview %t: %+v, %v", request, preview, s, why)
			}
		}
		if _, reason := policy.Check(Classic); reason != UnsupportedHost {
			t.Fatal("accepted Classic on Apple silicon")
		}
	}
	host.MirrorArch = "x64"
	for _, k := range []Kind{"", Classic, Next} {
		if _, reason := PolicyFor(host, true).Select(k); reason != UnsupportedHost {
			t.Fatalf("unverified Mac architecture accepted %q", k)
		}
	}
}
