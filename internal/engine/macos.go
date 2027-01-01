package engine

import (
	"path/filepath"

	"modavd/internal/root"
)

// The Mac engine always boots headless. A separate session may attach after boot.
const WindowNone WindowMode = "none"

// UsesDisplaySession selects the post-boot control protocol. Whether this
// installation has a verified display is decided at the operation boundary.
func (r Runtime) UsesDisplaySession() bool { return r.Process == DarwinNextProcess }

// The Mac launcher owns the console and the AVD lock. Its QEMU child owns
// ADB and authenticated gRPC. The SDK emulator only supplies tools.
func darwinNext(p root.Platform) Spec {
	s := next(p)
	s.Launcher, s.Qemu, s.AccelCheck.Exe = p.Emulator, p.QEMU, "emulator-check"
	s.GuestABI, s.GuestArch = p.GuestABI, p.GuestArch
	s.TargetAPI, s.ImageName = p.TargetAPI, p.SystemImageName
	s.ImageSysdir = p.SystemImageDir + string(filepath.Separator)
	s.LocalAppDataRel, s.AndroidTmpRel = "", ""
	s.Disk, s.Features, s.Screenshot = DiskOps{Info: true}, Features{Clone: true}, ""
	s.RunLockDir = "hardware-qemu.ini.lock"
	s.ConfigKeys = map[string]string{"PlayStore.enabled": "yes", "tag.id": "google_apis_playstore", "tag.display": "Google Play"}
	return s
}
