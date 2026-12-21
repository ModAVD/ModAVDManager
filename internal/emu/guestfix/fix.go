// Package guestfix holds the libfix.sh protocol and decision rules for the guest library patches: how statuses are
// read, what a mounted or missing fix means for the messages, and which boot may mount an owed fix. It does not run
// scripts or touch the guest; Manager binds the guest I/O and calls the scripts.
package guestfix

import (
	"fmt"
	"strings"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
)

// Report is one log line: a warning or an info.
type Report struct {
	Warn bool
	Msg  string
}

// ImageOf names the guest image an instance runs (guestpatch.Image): its Android release from config.ini's
// target (or image.sysdir.1), and when config has neither, its engine's image. API 34 and API 37 are both x86_64 but
// have different libraries, so guest patches are selected by image, not by ABI alone.
func ImageOf(inst *avd.Instance) guestpatch.Image {
	if inst == nil {
		return guestpatch.ImageUnknown
	}
	var target, sysdir string
	if inst.Config != nil {
		target = inst.Config.Value("target")
		sysdir = inst.Config.Value("image.sysdir.1")
	}
	// target first, then the image directory it names (a path, so matched anywhere in it)
	for _, s := range []string{target, sysdir} {
		switch {
		case strings.Contains(s, "android-37"):
			return guestpatch.ImageAPI37
		case strings.Contains(s, "android-35"):
			return guestpatch.ImageAPI35
		case strings.Contains(s, "android-34"):
			return guestpatch.ImageAPI34
		}
	}
	switch inst.Engine {
	case engine.Next:
		return guestpatch.ImageAPI37
	case "", engine.Classic:
		return guestpatch.ImageAPI34
	}
	return guestpatch.ImageUnknown
}

// PatchOptions are the switches of settings that select guest library patches.
func PatchOptions(settings instsettings.Settings) guestpatch.Options {
	return guestpatch.Options{GfxWatchdog: settings.GfxWatchdogPatch, NDKTable: settings.NDKTablePatch}
}

// Result judges p's final status line of libfix.sh (out is the whole output, for a missing line). ok: p was
// mounted in this run.
func Result(i int, p guestpatch.Profile, status, out string) (r Report, ok bool) {
	kind, rest := Kind(status)
	switch kind {
	case "MOUNTED":
		return Report{false, fmt.Sprintf("实例 %d %s已挂上（sha256 %s）", i, p.Name, rest)}, true
	case "ALREADY":
		if rest == p.FixSHA256 {
			return Report{false, fmt.Sprintf("实例 %d %s本次开机已挂上（sha256 %s）", i, p.Name, rest)}, false
		}
		return Report{true, fmt.Sprintf("实例 %d %s上已经挂着别的文件（sha256 %s），不是这次的补丁，没有动它", i, p.Lib, rest)}, false
	case "IMAGE_PATCHED":
		return Report{false, fmt.Sprintf("实例 %d 镜像自带的%s已是补丁版，不用挂", i, p.Lib)}, false
	case "ABSENT":
		return Report{false, fmt.Sprintf("实例 %d 镜像里没有%s（%s），不用挂", i, p.Lib, p.GuestPath)}, false
	case "":
		return Report{true, fmt.Sprintf("实例 %d %s没挂: 客体脚本没有报这个库的结果: %s", i, p.Name,
			contract.OrText(contract.Tail(out, 200), "无输出"))}, false
	}
	// SKIPPED image: not the expected image; SKIPPED patched: the guest cache was bad, removed, re-uploaded next time;
	// FAILED: the mount did not take; READY / NEED_UPLOAD after the second run: another upload went wrong meanwhile
	return Report{true, fmt.Sprintf("实例 %d %s没挂: %s", i, p.Name, status)}, false
}

// Kind splits a status: its first word when that is one of libfix.sh's, and what follows the first space (the
// sha256 for MOUNTED / ALREADY). "" for anything else.
func Kind(status string) (kind, rest string) {
	word, rest, _ := strings.Cut(status, " ")
	switch word {
	case "NEED_UPLOAD", "READY", "ALREADY", "ABSENT", "IMAGE_PATCHED", "MOUNTED", "SKIPPED", "FAILED":
		return word, rest
	}
	return "", ""
}

// Status maps each profile's target to its status in libfix.sh's output ("<target> <STATUS> [details]"; the
// last line for a target wins). A target without a line is missing from the map.
func Status(out string, profiles []guestpatch.Profile) map[string]string {
	status := map[string]string{}
	for _, line := range contract.OutputLines(out) {
		line = strings.TrimSpace(line)
		for _, p := range profiles {
			if rest, ok := strings.CutPrefix(line, p.GuestPath+" "); ok {
				status[p.GuestPath] = strings.TrimSpace(rest)
			}
		}
	}
	return status
}

// MountCommand runs `libfix.sh mount` as root for profiles, with the base images' id when there is one (it checks
// the fixes baked into the overlay against it, guestbake.go).
func MountCommand(remote, image string, profiles []guestpatch.Profile) string {
	var b strings.Builder
	b.WriteString("su 0 sh " + remote + " mount" + imageArg(image))
	for _, p := range profiles {
		for _, a := range []string{p.GuestPath, p.CachePath, p.UploadPath, p.OrigSHA256, p.FixSHA256} {
			b.WriteString(" " + a)
		}
	}
	return b.String()
}

// CheckScript is the check of the libraries (no root, nothing changed), one line per target: "<target>
// mounted" when something is mounted over it this boot (the test libfix.sh starts with), "<target> image <sha256>"
// of the image's own, or "<target> absent".
func CheckScript(profiles []guestpatch.Profile) string {
	targets := make([]string, len(profiles))
	for k, p := range profiles {
		targets[k] = p.GuestPath
	}
	return `for t in ` + strings.Join(targets, " ") + `; do if grep -qF " $t " /proc/self/mountinfo; then echo "$t mounted"; ` +
		`elif [ -e $t ]; then echo "$t image $(sha256sum $t | cut -d' ' -f1)"; else echo "$t absent"; fi; done`
}

// CheckReport judges p's line of CheckScript (line: what follows the target; out: the whole output,
// for the message when it is unreadable). A warning only when the fix applies to this image and is missing: the
// instance runs a whole boot without it then, and the warning says how to get it. Otherwise this boot's state is only
// logged: an image whose library already is the patched one or has none, or an unexpected image (the start that
// booted it reported that already).
func CheckReport(i int, line, out string, p guestpatch.Profile) Report {
	switch sha, isImage := strings.CutPrefix(line, "image "); {
	case line == "mounted":
		return Report{false, fmt.Sprintf("实例 %d %s: 本次开机已挂上", i, p.Name)}
	case line == "absent":
		return Report{false, fmt.Sprintf("实例 %d 镜像里没有%s（%s），不用挂", i, p.Lib, p.GuestPath)}
	case isImage && sha == p.FixSHA256:
		return Report{false, fmt.Sprintf("实例 %d 镜像自带的%s已是补丁版，不用挂", i, p.Lib)}
	case isImage && sha == p.OrigSHA256:
		return Report{true, fmt.Sprintf("实例 %d %s这次开机没挂上：实例已在运行，挂它要重启 zygote（会结束正在运行的应用），"+
			"这次不挂；要挂就先关掉这个实例再启动", i, p.Name)}
	case isImage && len(sha) == 64:
		return Report{false, fmt.Sprintf("实例 %d %s不是预期的镜像版本（sha256 %s），不挂%s", i, p.Lib, sha, p.Name)}
	}
	return Report{true, fmt.Sprintf("实例 %d 读不出%s这次开机挂没挂: %s", i, p.Name, contract.OrText(contract.Tail(out, 200), "无输出"))}
}

// CheckReports is CheckReport for every profile.
func CheckReports(i int, out string, profiles []guestpatch.Profile) []Report {
	lines := Status(out, profiles)
	reports := make([]Report, len(profiles))
	for k, p := range profiles {
		reports[k] = CheckReport(i, lines[p.GuestPath], out, p)
	}
	return reports
}

// EarlyBootProbe prints the zygote service state and sys.boot_completed (no root needed).
const EarlyBootProbe = `echo "zygote=$(getprop init.svc.zygote) booted=$(getprop sys.boot_completed)"`

// BootState is EarlyBootProbe's answer: zygote runs, the boot has completed.
type BootState struct{ Zygote, Booted bool }

// EarlyBootState reads EarlyBootProbe's output; ok=false when adb failed or the line is missing.
func EarlyBootState(res adb.Result) (BootState, bool) {
	if res.Code != 0 {
		return BootState{}, false
	}
	for _, line := range contract.OutputLines(res.Out) {
		f := strings.Fields(line)
		if len(f) == 0 || !strings.HasPrefix(f[0], "zygote=") {
			continue
		}
		var s BootState
		s.Zygote = f[0] == "zygote=running"
		s.Booted = len(f) > 1 && f[1] == "booted=1"
		return s, true
	}
	return BootState{}, false
}
