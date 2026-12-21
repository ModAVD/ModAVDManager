// Package guestlinker mounts the API 37 linker64 symbol-name alias in an already-selected Android instance.
package guestfix

import (
	"context"
	"path/filepath"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/guestpatch"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// The linker64 symbol-name alias (ModAVD/ModAVD#580). A security SDK opens the x86_64 /apex/com.android.runtime/bin/
// linker64 itself and reads its .symtab/.strtab to find the loaded-library list by the API 34 name __dl__ZL6solist.
// API 37's LLVM LTO build renamed it (__dl__ZL11solist_head.llvm.<digits>), and the SDK then calls solist_get_head()
// instead: an arm64 game's translated call lands in x86_64 code and hangs. internal/lnkfix makes a copy of the image's
// linker with only those names rewritten; this package mounts that copy over the original.
//
// Play boots mount before zygote starts. On legacy images and during a module update the fallback must mount
// inside zygote64's namespace after boot. The copy in /data/local/tmp survives a reboot, and a
// host record of "original hash -> copy hash" lets the next boot skip pulling and patching it. Once mounted it cannot
// be unmounted in the same boot (busy): nothing here unmounts, the shutdown takes it away.
//
// The fallback runs after the boot, before a game is started: only app processes started after the mount
// see it, and an app already running neither sees it nor needs it. Failures (no root, no zygote64, no nsenter, a hash
// that does not match) are logged and never fail the boot.

const (
	ImagePath  = "/apex/com.android.runtime/bin/linker64"
	AliasPath  = "/data/local/tmp/linker64.alias"
	CacheName  = "linker64.alias"             // the host's copy, in <root>\guest-patches
	RecordName = "modavd-linker64-alias.json" // the host's note, in the instance directory
	Timeout    = 120 * time.Second
)

// LinkerProbeScript prints what the step needs to know before it starts: the zygote64 PID (the mount namespace to
// enter), whether su gives root, and where nsenter is. Each line is tagged; a missing tag is a failed probe.
const LinkerProbeScript = `echo "zygote=$(pidof zygote64)"; echo "uid=$(su 0 id -u 2>&1)"; echo "nsenter=$(command -v nsenter)"`

// LinkerStateScript prints the image linker's hash and the copy's hash in /data/local/tmp ("" when there is none).
const LinkerStateScript = `echo "orig=$(sha256sum ` + ImagePath + ` | cut -d' ' -f1)"; ` +
	`echo "alias=$(sha256sum ` + AliasPath + ` 2>/dev/null | cut -d' ' -f1)"`

// LinkerLabelCommand gives the copy the original's owner (0:2000), mode and SELinux label, so the mount reads like
// the image's file.
const LinkerLabelCommand = `su 0 sh -c 'chown 0:2000 ` + AliasPath + ` && chmod 755 ` + AliasPath +
	` && chcon u:object_r:system_linker_exec:s0 ` + AliasPath + `'`

// LinkerIO is the instance's guest I/O: the real one goes through Manager, tests use a fake guest.
type LinkerIO struct {
	Shell func(command string, timeout time.Duration) adb.Result
	ADB   func(timeout time.Duration, args ...string) adb.Result
}

// AliasIO is what Mount works through: the instance's adb in Manager, a fake guest in tests. Cache is the host's
// copy of the patched linker, LinkerRecord the host's original-to-copy note, Play a verified host alias for the Play
// namespace fallback.
type AliasIO struct {
	LinkerIO
	Cache  string
	Record string
	Play   *LinkerRecord
}

// LinkerState is what the step knows when it ends: a mount command that was sent but could not be checked is
// not the same as no mount.
type LinkerState int

const (
	// NotMounted: no mount is in effect: nothing was done, or the check after it saw the original linker.
	NotMounted LinkerState = iota
	// Mounted: checked, the image linker has the copy's hash.
	Mounted
	// Unknown: the mount command was sent but the guest could not be checked afterwards; it may be mounted.
	Unknown
)

// LinkerService binds the linker64 alias step to a Manager's root, log and selected-guest I/O.
type LinkerService struct {
	Root    *root.Root
	Log     *logx.Logger
	GuestAt func(context.Context, int) LinkerIO
}

// Ensure mounts the linker64 symbol-name alias on an API 37 x86_64 instance (ModAVD/ModAVD#580), next to
// the guest library fixes after boot. It does nothing on any other image. Every failure is only logged: the boot goes
// on without the alias. The returned state is Unknown when the mount was sent but could not be checked:
// the guest may have it, and a start must not report ready then.
func (s LinkerService) Ensure(ctx context.Context, inst *avd.Instance) LinkerState {
	if !LinkerApplies(inst) {
		return NotMounted
	}
	fx := AliasIO{
		LinkerIO: s.GuestAt(ctx, inst.Index),
		Cache:    filepath.Join(s.Root.GuestPatchDir(), CacheName),
		Record:   filepath.Join(inst.Dir, RecordName),
	}
	if inst.NextPlay() {
		if rec, ok := ReadRecord(fx.Record); ok {
			if PlayAliasMounted(fx, rec.FixSHA256) {
				s.Log.Infof("实例 %d 的 zygote64 已使用 linker64 别名（sha256 %s）", inst.Index, rec.FixSHA256)
				return Mounted
			}
			fx.Cache = PlayAliasCache(fx.Cache, rec.OrigSHA256)
			fx.Play = &rec
		}
	}
	return s.Mount(ctx, inst.Index, fx)
}

// LinkerApplies: the API 37 x86_64 image, the only one whose linker has the renamed solist names.
func LinkerApplies(inst *avd.Instance) bool {
	if inst == nil || inst.Config == nil {
		return false
	}
	abi := inst.Config.Value("abi.type")
	if abi == "" {
		abi = "x86_64"
	}
	return abi == "x86_64" && ImageOf(inst) == guestpatch.ImageAPI37
}
