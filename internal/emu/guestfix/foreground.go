package guestfix

import (
	"fmt"
	"strings"
	"time"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
	"modavd/internal/guestpatch"
)

// ForegroundProbeScript prints, without root and without changing anything, the activity in front ("top: " and the
// first topResumedActivity / mResumedActivity line of dumpsys) and the default HOME activity ("home: " and the last
// line of resolve-activity --brief). Tagged lines: a dumpsys cut short by grep -m1 may add a "Broken pipe" line, and
// adb errors come without the tags.
const ForegroundProbeScript = `echo "top: $(dumpsys activity activities | grep -m1 -E 'topResumedActivity|mResumedActivity')"; ` +
	`echo "home: $(cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.HOME | tail -n1)"`

// systemUIPackage in front (lock screen, notification shade) is no app in use.
const systemUIPackage = "com.android.systemui"

// MountAllowed decides from ForegroundProbeScript's output whether an owed fix may be mounted now, i.e.
// whether restarting zygote ends nothing anybody uses: the resumed activity belongs to the default HOME app, to
// SystemUI, or there is none (topResumedActivity=null). A user app in front, or output that cannot be read, defers
// it: a needless deferral costs one more start, a wrong guess ends a running game.
//
// A HOME that resolves to the "android" package is the resolver (no default home set); the chooser activities of that
// package can also sit over a game, so it does not count as home. front names what is in front for the messages
// ("无" for nothing, "" when unreadable).
func MountAllowed(out string) (allowed bool, front string) {
	top, home, topOK, homeOK := parseForegroundProbe(out)
	if !topOK {
		return false, ""
	}
	pkg, none, ok := resumedPackage(top)
	switch {
	case !ok:
		return false, ""
	case none:
		return true, "无"
	case pkg == systemUIPackage:
		return true, pkg
	}
	if homeOK {
		if h, ok := componentPackage(home); ok && h == pkg && h != "android" {
			return true, pkg
		}
	}
	return false, pkg
}

// parseForegroundProbe returns the values of ForegroundProbeScript's tagged lines; ok=false for a tag that is missing.
func parseForegroundProbe(out string) (top, home string, topOK, homeOK bool) {
	for _, line := range contract.OutputLines(out) {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "top:"); ok {
			top, topOK = strings.TrimSpace(v), true
		} else if v, ok := strings.CutPrefix(line, "home:"); ok {
			home, homeOK = strings.TrimSpace(v), true
		}
	}
	return top, home, topOK, homeOK
}

// resumedPackage reads a dumpsys line "topResumedActivity=ActivityRecord{1d5b2a5 u0 <pkg>/<activity> t5}" or
// "mResumedActivity: ActivityRecord{...}". none: the record is null (nothing resumed). ok=false when the line is
// neither (empty: dumpsys failed or printed something else).
func resumedPackage(line string) (pkg string, none, ok bool) {
	for _, mark := range []string{"topResumedActivity=", "mResumedActivity:"} {
		k := strings.Index(line, mark)
		if k < 0 {
			continue
		}
		v := strings.TrimSpace(line[k+len(mark):])
		if v == "null" {
			return "", true, true
		}
		if p, ok := componentPackage(v); ok {
			return p, false, true
		}
		return "", false, false
	}
	return "", false, false
}

// componentPackage is the package of the first "<pkg>/<class>" field of s (braces around it stripped); ok=false when
// there is none or the part before the slash is no package name ("No activity found", an error text).
func componentPackage(s string) (string, bool) {
	for _, f := range strings.Fields(s) {
		f = strings.Trim(f, "{}")
		pkg, _, found := strings.Cut(f, "/")
		if !found {
			continue
		}
		return pkg, validPackageName(pkg)
	}
	return "", false
}

// validPackageName: letters, digits, '_' and '.', starting with a letter (Android package names).
func validPackageName(s string) bool {
	if s == "" {
		return false
	}
	for k, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case k > 0 && (r >= '0' && r <= '9' || r == '_' || r == '.'):
		default:
			return false
		}
	}
	return true
}

// MountBlocker is why an owed fix is not mounted now, for the messages: what is in the way ("有应用在前台"), what to
// do before the next start ("关掉应用后") and details ("" none).
type MountBlocker struct {
	What, Then, Detail string
}

// ForegroundBlocker: MountAllowed refused (front as it returned it, "" when unreadable).
func ForegroundBlocker(front string) MountBlocker {
	b := MountBlocker{What: "有应用在前台", Then: "关掉应用后", Detail: "前台: " + front}
	if front == "" {
		b.Detail = "读不出前台是什么，按有应用在用处理"
	}
	return b
}

// InstallBlocker: the guest lock is held (err == nil) or cannot be taken for another reason, which counts the same
// (a needless deferral costs one more start, a wrong guess breaks an install).
func InstallBlocker(err error) MountBlocker {
	b := MountBlocker{What: "有安装正在进行", Then: "等安装完"}
	if err != nil {
		b.Detail = fmt.Sprintf("安装锁读不了（%v），按有安装正在进行处理", err)
	}
	return b
}

// DeferredReport judges CheckScript's output for owed fixes that were not mounted because the guest
// is in use (b from the gate). pending: one of them applies to this image and is missing, or that cannot be
// read; one warning (DeferredMessage) then names those, and the setup marker stays. The others (mounted
// already, patched image, no such library, unexpected image) are reported as CheckReport says.
func DeferredReport(i int, out string, b MountBlocker, until, now time.Time, profiles []guestpatch.Profile) (pending bool,
	reports []Report) {
	lines := Status(out, profiles)
	var owed []guestpatch.Profile
	unknown := false
	for _, p := range profiles {
		r := CheckReport(i, lines[p.GuestPath], out, p)
		if !r.Warn {
			reports = append(reports, r)
			continue
		}
		owed = append(owed, p)
		if lines[p.GuestPath] != "image "+p.OrigSHA256 {
			unknown = true
		}
	}
	if len(owed) == 0 {
		return false, reports
	}
	detail := b.Detail
	if unknown {
		u := "这次开机挂没挂也读不出: " + contract.OrText(contract.Tail(out, 200), "无输出")
		if detail == "" {
			detail = u
		} else {
			detail += "；" + u
		}
	}
	return true, append(reports, Report{true, DeferredMessage(i, owed, b, detail, until, now)})
}

// DeferredMessage is the warning of owed fixes left out (b: why), with detail in brackets when not "". It
// names the marker's deadline (until) as local time and that only the next boot mounts them after that: a start after
// the deadline adopts the boot as an ordinary running instance and only checks the fixes.
func DeferredMessage(i int, profiles []guestpatch.Profile, b MountBlocker, detail string, until, now time.Time) string {
	var retry string
	switch {
	case until.IsZero():
		retry = b.Then + "再 start 一次，或下次开机自动挂"
	case !now.Before(until):
		retry = "这次开机接着做设置的期限（" + emuboot.ClockText(until, now) + "）已过，等下次开机自动挂"
	default:
		retry = b.Then + "在 " + emuboot.ClockText(until, now) + " 前再 start 一次，过了这个时间就等下次开机自动挂"
	}
	names := make([]string, len(profiles))
	for k, p := range profiles {
		names[k] = p.Name
	}
	msg := fmt.Sprintf("实例 %d 的%s还没挂：现在%s，挂上要重启 zygote；%s", i, strings.Join(names, "、"), b.What, retry)
	if detail != "" {
		msg += "（" + detail + "）"
	}
	return msg
}
