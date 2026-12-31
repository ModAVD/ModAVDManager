package guestime

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"modavd/internal/adb"
	"modavd/internal/logx"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	gboard   = "com.google.android.inputmethod.latin/com.android.inputmethod.latin.LatinIME"
	aospIME  = "com.android.inputmethod.latin/.LatinIME"
	sogouIME = "com.sohu.inputmethod.sogou/.SogouIME"
)

// TestHostImeScripts: the guest scripts and constants are byte-identical to AUTO-MAS (printed by its own code) and
// the launcher; the marker especially, or the two would take the default back and forth. The probe's base.apk hash
// (the last part, 10-30) is in the launcher too, not in AUTO-MAS's own step, which modavd start replaces.
func TestHostImeScripts(t *testing.T) {
	checks := map[string][2]string{
		"read_default": {ReadDefaultCommand, `if d=$(settings get secure default_input_method 2>/dev/null); then [ "$d" = null ] && d=; echo "def=$d"; else echo def_err; fi`},
		"probe":        {ProbeCommand, `if p=$(pm list packages --show-versioncode org.modavd.ime 2>/dev/null); then echo "$p"; echo pm_ok; else echo pm_err; fi; if d=$(settings get secure default_input_method 2>/dev/null); then [ "$d" = null ] && d=; echo "def=$d"; else echo def_err; fi; if [ -e /data/local/tmp/modavd-ime.autoselected ]; then echo mark=1; else echo mark=0; fi; s=; for a in $(pm path org.modavd.ime 2>/dev/null); do case $a in package:*/base.apk) s=$(sha256sum "${a#package:}" 2>/dev/null) ;; esac; done; echo "sha=${s%% *}"`},
		"wait":         {WaitCommand, `i=0; while [ $i -lt 20 ]; do ime list -a -s | grep -qx org.modavd.ime/.HostImeService && { echo ok; exit 0; }; sleep 0.25; i=$((i+1)); done; echo timeout`},
		"marker":       {Marker, "/data/local/tmp/modavd-ime.autoselected"},
		"id":           {ID, "org.modavd.ime/.HostImeService"},
	}
	for name, c := range checks {
		if c[0] != c[1] {
			t.Errorf("%s differs from AUTO-MAS:\n got %s\nwant %s", name, c[0], c[1])
		}
	}
	if len(hostImeStockDefaults) != 3 || !hostImeStockDefaults[""] || !hostImeStockDefaults[gboard] || !hostImeStockDefaults[aospIME] {
		t.Errorf("stock defaults: %v", hostImeStockDefaults)
	}
}

func TestDefaultImeFrom(t *testing.T) {
	// same inputs as given to AUTO-MAS _default_ime_from: "", "a/b", None, None, "b"
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"def=", "", true},
		{"x\ndef=a/b\n", "a/b", true},
		{"def_err", "", false},
		{"", "", false},
		{"def=a\ndef=b", "b", true},
		{"  def=" + gboard + "  \r\n", gboard, true},
	}
	for _, c := range cases {
		got, ok := defaultImeFrom(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("defaultImeFrom(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestParseHostImeProbe(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want Probe
		ok   bool
	}{
		{"not installed, unset", "pm_ok\r\ndef=\r\nmark=0\r\nsha=", Probe{}, true},
		{"installed, ours, marked", "package:org.modavd.ime versionCode:3\npm_ok\ndef=" + ID + "\nmark=1\nsha=" + fakeApkSHA,
			Probe{Installed: 3, Default: ID, Marked: true, SHA: fakeApkSHA}, true},
		// the hash only matters for the same versionCode: unknown is not a probe failure
		{"installed, hash unknown", "package:org.modavd.ime versionCode:3\npm_ok\ndef=\nmark=0\nsha=",
			Probe{Installed: 3}, true},
		{"installed, no sha line", "package:org.modavd.ime versionCode:3\npm_ok\ndef=\nmark=0",
			Probe{Installed: 3}, true},
		{"installed, not a hash", "package:org.modavd.ime versionCode:3\npm_ok\ndef=\nmark=0\nsha=" + strings.ToUpper(fakeApkSHA[:40]),
			Probe{Installed: 3}, true},
		// pm filters by substring: the test app must not count
		{"substring package", "package:org.modavd.ime.testapp versionCode:9\npm_ok\ndef=" + gboard + "\nmark=0",
			Probe{Default: gboard}, true},
		{"pm failed", "pm_err\ndef=\nmark=0", Probe{}, false},
		{"settings failed", "pm_ok\ndef_err\nmark=0", Probe{}, false},
		{"no marker line", "pm_ok\ndef=", Probe{}, false},
		{"adb error", "error: device offline", Probe{}, false},
	}
	for _, c := range cases {
		got, ok := parseHostImeProbe(c.out)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("%s: got %+v, %v; want %+v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestHostImeInstallAction(t *testing.T) {
	apk, dev := fakeApkSHA, guestSHA(devSigner, 3)
	cases := []struct {
		name                 string
		installed, apkVer    int64
		installedSHA, apkSHA string
		want                 imeInstallAction
	}{
		{"not installed", 0, 3, "", apk, imeInstall},
		{"older", 2, 3, dev, apk, imeInstall},
		{"older, hash unknown", 2, 3, "", "", imeInstall},
		{"same version, same bytes", 3, 3, apk, apk, imeUpToDate},
		// a dev build and the release build share the versionCode
		{"same version, other bytes", 3, 3, dev, apk, imeReplace},
		{"same version, guest hash unknown", 3, 3, "", apk, imeHashUnknown},
		{"same version, APK hash unknown", 3, 3, dev, "", imeHashUnknown},
		{"newer, same bytes", 4, 3, apk, apk, imeKeepNewer},
		{"newer, other bytes: never downgrade", 4, 3, dev, apk, imeKeepNewer},
	}
	for _, c := range cases {
		if got := hostImeInstallAction(c.installed, c.apkVer, c.installedSHA, c.apkSHA); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

// TestPlanHostIme is the decision table of the launcher / AUTO-MAS rules.
func TestPlanHostIme(t *testing.T) {
	enable := "ime enable " + ID + " >/dev/null"
	set := "ime set " + ID + " >/dev/null"
	confirm := `[ "$(settings get secure default_input_method)" = ` + ID + ` ] && touch ` + Marker
	touch := "touch " + Marker
	cases := []struct {
		name                       string
		prior                      string
		marked, fresh, reinstalled bool
		installedBefore            int64
		want                       hostImePlan
		cmds                       []string
	}{
		{"new install over Gboard", gboard, false, true, false, 0,
			hostImePlan{SetDefault: true, Enable: true}, []string{enable, set, confirm}},
		{"new install over AOSP keyboard", aospIME, false, true, false, 0,
			hostImePlan{SetDefault: true, Enable: true}, []string{enable, set, confirm}},
		{"up to date, default unset, undecided", "", false, false, false, 3,
			hostImePlan{SetDefault: true, Enable: true}, []string{enable, set, confirm}},
		{"new install, user has another IME", sogouIME, false, true, false, 0,
			hostImePlan{Enable: true, TouchMarker: true}, []string{enable, touch}},
		{"up to date, user has another IME", sogouIME, false, false, false, 3,
			hostImePlan{TouchMarker: true}, []string{touch}},
		{"already ours, undecided (marker lost)", ID, false, false, false, 3,
			hostImePlan{TouchMarker: true}, []string{touch}},
		{"decided, back on Gboard: user's choice", gboard, true, false, false, 3,
			hostImePlan{}, nil},
		{"upgrade keeps a user's disabled state", ID, true, true, false, 2,
			hostImePlan{}, nil},
		{"upgrade, undecided, stock default", gboard, false, true, false, 2,
			hostImePlan{SetDefault: true, Enable: true}, []string{enable, set, confirm}},
		// the marker was dropped before the uninstall when the default was ours
		{"signer change over our default", ID, false, true, true, 2,
			hostImePlan{SetDefault: true, Enable: true}, []string{enable, set, confirm}},
		{"signer change, user's IME, decided", sogouIME, true, true, true, 2,
			hostImePlan{Enable: true}, []string{enable}},
	}
	for _, c := range cases {
		got := planHostIme(c.prior, c.marked, c.fresh, c.reinstalled, c.installedBefore)
		if got != c.want {
			t.Errorf("%s: plan %+v, want %+v", c.name, got, c.want)
		}
		if cmds := got.commands(); !reflect.DeepEqual(cmds, c.cmds) {
			t.Errorf("%s: commands %q, want %q", c.name, cmds, c.cmds)
		}
	}
}

// fakeImeGuest is the guest side of the IME step: package manager, input method service and settings, driven by
// exactly the commands runHostIme / recheckHostIme send. Unknown commands are recorded and fail the test.
type fakeImeGuest struct {
	imeState
	imeFaults
	installs int
	shells   int // adb shell commands
	adbCalls []string
	unknown  []string
}

type imeState struct {
	installed int64  // versionCode, 0 = not installed
	build     string // the installed build: its signer, or "<signer>-<n>" for other bytes under that signer
	enabled   bool
	def       string // secure default_input_method
	marker    bool
}

type imeFaults struct {
	probeFails     bool
	hashFails      bool // the probe cannot hash base.apk (prints "sha=")
	noApkSHA       bool // the host could not hash the APK
	uninstallFails bool
	installFails   int // the n-th install attempt fails (1-based), 0 = none
	setFails       bool
}

const (
	fakeApkPath   = `D:\root\components\modavd-ime.apk`
	releaseSigner = "release"
	devSigner     = "dev"
	releaseOther  = "release-2" // another build under the release key, same versionCode
)

// fakeApkSHA is the SHA-256 of the APK the fake installs (versionCode 3, the release build).
var fakeApkSHA = guestSHA(releaseSigner, 3)

// guestSHA is the fake base.apk hash of a build at a versionCode.
func guestSHA(build string, version int64) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s/%d", build, version))
	return hex.EncodeToString(sum[:])
}

func signerOf(build string) string {
	signer, _, _ := strings.Cut(build, "-")
	return signer
}

func (g *fakeImeGuest) io() IO {
	return IO{
		Shell: func(cmd string, _ time.Duration) adb.Result { return g.shell(cmd) },
		ADB: func(_ time.Duration, args ...string) adb.Result {
			g.adbCalls = append(g.adbCalls, strings.Join(args, " "))
			return g.adb(args)
		},
	}
}

func flag01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func (g *fakeImeGuest) shell(cmd string) adb.Result {
	g.shells++
	switch cmd {
	case ProbeCommand:
		if g.probeFails {
			return adb.Result{Out: "pm_err\ndef=\nmark=0\nsha="}
		}
		var lines []string
		sha := ""
		if g.installed > 0 {
			lines = append(lines, fmt.Sprintf("package:%s versionCode:%d", Package, g.installed))
			if !g.hashFails {
				sha = guestSHA(g.build, g.installed)
			}
		}
		lines = append(lines, "package:org.modavd.ime.testapp versionCode:99", "pm_ok", "def="+g.def, "mark="+flag01(g.marker),
			"sha="+sha)
		return adb.Result{Out: strings.Join(lines, "\r\n")}
	case WaitCommand:
		if g.installed > 0 {
			return adb.Result{Out: "ok"}
		}
		return adb.Result{Out: "timeout"}
	case "rm -f " + Marker:
		g.marker = false
		return adb.Result{}
	}
	rest, readBack := strings.CutSuffix(cmd, ReadDefaultCommand)
	for _, piece := range strings.Split(strings.TrimSuffix(rest, "; "), "; ") {
		switch piece {
		case "", "sync":
		case "ime enable " + ID + " >/dev/null":
			if g.installed > 0 {
				g.enabled = true
			}
		case "ime set " + ID + " >/dev/null":
			if g.installed > 0 && g.enabled && !g.setFails {
				g.def = ID
			}
		case `[ "$(settings get secure default_input_method)" = ` + ID + ` ] && touch ` + Marker:
			if g.def == ID {
				g.marker = true
			}
		case "touch " + Marker:
			g.marker = true
		default:
			g.unknown = append(g.unknown, piece)
			return adb.Result{Code: 127, Out: "sh: unknown command"}
		}
	}
	if readBack {
		return adb.Result{Out: "def=" + g.def}
	}
	return adb.Result{}
}

func (g *fakeImeGuest) adb(args []string) adb.Result {
	const apkVersion, signer = 3, releaseSigner
	switch {
	case len(args) == 2 && args[0] == "uninstall" && args[1] == Package:
		if g.uninstallFails || g.installed == 0 {
			return adb.Result{Code: 1, Out: "Failure [DELETE_FAILED_INTERNAL_ERROR]"}
		}
		g.installed, g.build, g.enabled = 0, "", false
		if g.def == ID {
			g.def = gboard // the system picks another keyboard
		}
		return adb.Result{Out: "Success"}
	case len(args) >= 2 && args[0] == "install" && args[len(args)-1] == fakeApkPath:
		g.installs++
		replace := len(args) == 3 && args[1] == "-r"
		if g.installs == g.installFails {
			return adb.Result{Code: 1, Out: "Performing Streamed Install\nadb: failed to install " + fakeApkPath +
				": Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE]"}
		}
		if g.installed > 0 {
			if !replace {
				return adb.Result{Code: 1, Out: "Failure [INSTALL_FAILED_ALREADY_EXISTS: Attempt to re-install org.modavd.ime without first uninstalling.]"}
			}
			if signerOf(g.build) != signer {
				return adb.Result{Code: 1, Out: "Performing Streamed Install\nadb: failed to install " + fakeApkPath +
					": Failure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: Existing package org.modavd.ime signatures do not match newer version; ignoring!]"}
			}
		} else {
			g.enabled = false
		}
		g.installed, g.build = apkVersion, signer
		return adb.Result{Out: "Performing Streamed Install\r\nSuccess"}
	}
	g.unknown = append(g.unknown, "adb "+strings.Join(args, " "))
	return adb.Result{Code: 1, Out: "adb: unknown command"}
}

type logLine struct {
	level logx.Level
	msg   string
}

func recordingLog() (*logx.Logger, *[]logLine) {
	var lines []logLine
	m := logx.New(func(level logx.Level, msg string) { lines = append(lines, logLine{level, msg}) })
	return m, &lines
}

var imeSeconds = regexp.MustCompile(`（\d+\.\d 秒）$`)

// TestRunHostIme walks the whole IME step against a fake guest: installs, signer changes, the default and the
// marker, and the one log line AUTO-MAS writes for each case.
func TestRunHostIme(t *testing.T) {
	const prefix = "实例 0 宿主输入法: org.modavd.ime "
	type S = imeState
	type F = imeFaults
	const rel, dev, rel2 = releaseSigner, devSigner, releaseOther
	install := "install -r " + fakeApkPath
	reinstall := []string{install, "uninstall " + Package, "install " + fakeApkPath}
	cases := []struct {
		name   string
		before S
		faults F
		after  S
		ours   bool
		warn   bool
		msg    string // without the timing
		adb    []string
	}{
		{"new install over Gboard", S{def: gboard}, F{},
			S{3, rel, true, ID, true}, true, false,
			prefix + "3 新装，默认 " + ID + "（原来是 " + gboard + "）", []string{install}},
		{"new install, default unset", S{}, F{},
			S{3, rel, true, ID, true}, true, false,
			prefix + "3 新装，默认 " + ID + "（原来是 没设）", []string{install}},
		{"up to date, decided, ours", S{3, rel, true, ID, true}, F{},
			S{3, rel, true, ID, true}, true, false,
			prefix + "3 已是最新，默认 " + ID, nil},
		{"user went back to Gboard", S{3, rel, true, gboard, true}, F{},
			S{3, rel, true, gboard, true}, false, false,
			prefix + "3 已是最新，默认 " + gboard + "（保持用户选的）", nil},
		{"new install, user has Sogou", S{def: sogouIME}, F{},
			S{3, rel, true, sogouIME, true}, false, false,
			prefix + "3 新装，默认 " + sogouIME + "（保持用户选的）", []string{install}},
		{"upgrade keeps the user's disabled state", S{2, rel, false, gboard, true}, F{},
			S{3, rel, false, gboard, true}, false, false,
			prefix + "3 从 2 升级，默认 " + gboard + "（保持用户选的）", []string{install}},
		{"marker lost, already ours", S{3, rel, true, ID, false}, F{},
			S{3, rel, true, ID, true}, true, false,
			prefix + "3 已是最新，默认 " + ID, nil},
		{"installed is newer: never downgrade", S{4, rel, true, gboard, false}, F{},
			S{4, rel, true, ID, true}, true, false,
			prefix + "保留已装的 4（安装包是 3），默认 " + ID + "（原来是 " + gboard + "）", nil},
		{"signer change over our default", S{2, dev, true, ID, true}, F{},
			S{3, rel, true, ID, true}, true, false,
			prefix + "3 换签名重装（原来是 2），默认 " + ID, reinstall},
		{"signer change, user's IME stays", S{2, dev, true, sogouIME, true}, F{},
			S{3, rel, true, sogouIME, true}, false, false,
			prefix + "3 换签名重装（原来是 2），默认 " + sogouIME + "（保持用户选的）", reinstall},
		// AUTO-MAS WIP: an uninstall that fails leaves the old one and installs nothing
		{"signer change, uninstall fails", S{2, dev, true, ID, true}, F{uninstallFails: true},
			S{2, dev, true, ID, true}, true, true,
			prefix + "签名不同，卸载旧版 2 失败（DELETE_FAILED_INTERNAL_ERROR），默认 " + ID, reinstall[:2]},
		{"signer change, reinstall fails", S{2, dev, true, ID, true}, F{installFails: 2},
			S{def: gboard}, false, true,
			prefix + "安装失败（INSTALL_FAILED_INSUFFICIENT_STORAGE），旧签名的已卸掉，默认 " + gboard + "（原来是 " + ID + "）",
			reinstall},
		{"new install fails", S{def: gboard}, F{installFails: 1},
			S{def: gboard}, false, true,
			prefix + "安装失败（INSTALL_FAILED_INSUFFICIENT_STORAGE），默认 " + gboard, []string{install}},
		{"ime set does not take: no marker, retried next boot", S{def: gboard}, F{setFails: true},
			S{3, rel, true, gboard, false}, false, true,
			prefix + "3 新装，没能设成默认（下次开机再试），默认 " + gboard, []string{install}},

		// same versionCode (a dev build and the release build are both 1): the bytes decide
		{"same version, other bytes, same signer: installed again, disabled stays", S{3, rel2, false, gboard, true}, F{},
			S{3, rel, false, gboard, true}, false, false,
			prefix + "3 内容不同，重装，默认 " + gboard + "（保持用户选的）", []string{install}},
		{"same version, other bytes, same signer, ours", S{3, rel2, true, ID, true}, F{},
			S{3, rel, true, ID, true}, true, false,
			prefix + "3 内容不同，重装，默认 " + ID, []string{install}},
		// ime-pkg step c: the dev build set up by hand, the marker there
		{"same version, other signer over our default", S{3, dev, true, ID, true}, F{},
			S{3, rel, true, ID, true}, true, false,
			prefix + "3 签名不同，卸了重装，默认 " + ID, reinstall},
		{"same version, other signer, user's IME, disabled: enabled again", S{3, dev, false, sogouIME, true}, F{},
			S{3, rel, true, sogouIME, true}, false, false,
			prefix + "3 签名不同，卸了重装，默认 " + sogouIME + "（保持用户选的）", reinstall},
		{"same version, other signer, uninstall fails", S{3, dev, true, ID, true}, F{uninstallFails: true},
			S{3, dev, true, ID, true}, true, true,
			prefix + "签名不同，卸载旧版 3 失败（DELETE_FAILED_INTERNAL_ERROR），默认 " + ID, reinstall[:2]},
		{"same version, other bytes, install fails", S{3, rel2, true, ID, true}, F{installFails: 1},
			S{3, rel2, true, ID, true}, true, true,
			prefix + "安装失败（INSTALL_FAILED_INSUFFICIENT_STORAGE），默认 " + ID, []string{install}},
		{"same version, guest hash unknown: up to date", S{3, dev, true, ID, true}, F{hashFails: true},
			S{3, dev, true, ID, true}, true, false,
			prefix + "3 已是最新（哈希读不出，没比内容），默认 " + ID, nil},
		{"same version, APK hash unknown: up to date", S{3, dev, true, ID, true}, F{noApkSHA: true},
			S{3, dev, true, ID, true}, true, false,
			prefix + "3 已是最新（哈希读不出，没比内容），默认 " + ID, nil},
		{"older, hash unknown: upgraded", S{2, rel, true, ID, true}, F{hashFails: true},
			S{3, rel, true, ID, true}, true, false,
			prefix + "3 从 2 升级，默认 " + ID, []string{install}},
		{"newer, other signer: kept", S{4, dev, true, ID, true}, F{},
			S{4, dev, true, ID, true}, true, false,
			prefix + "保留已装的 4（安装包是 3），默认 " + ID, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := fakeImeGuest{imeState: c.before, imeFaults: c.faults}
			m, lines := recordingLog()
			apkSHA := fakeApkSHA
			if c.faults.noApkSHA {
				apkSHA = ""
			}
			var installing int
			ours := Run(m, 0, fakeApkPath, 3, 0, apkSHA, g.io(), func() { installing++ })
			// the take-over's record (emuboot.go) starts exactly when the package is about to be installed or replaced
			if (installing > 0) != (len(c.adb) > 0) || installing > 1 {
				t.Errorf("onInstall called %d times with adb calls %q", installing, c.adb)
			}
			if len(g.unknown) > 0 {
				t.Fatalf("unexpected guest commands: %q", g.unknown)
			}
			if ours != c.ours {
				t.Errorf("returned %v, want %v", ours, c.ours)
			}
			if got := g.imeState; got != c.after {
				t.Errorf("guest after:\n got %+v\nwant %+v", got, c.after)
			}
			if !reflect.DeepEqual(g.adbCalls, c.adb) {
				t.Errorf("adb calls %q, want %q", g.adbCalls, c.adb)
			}
			if len(*lines) != 1 {
				t.Fatalf("log lines %v, want one", *lines)
			}
			l := (*lines)[0]
			if (l.level == logx.Warn) != c.warn {
				t.Errorf("level %v, warn wanted %v", l.level, c.warn)
			}
			if !imeSeconds.MatchString(l.msg) {
				t.Errorf("no timing at the end: %q", l.msg)
			}
			if msg := imeSeconds.ReplaceAllString(l.msg, ""); msg != c.msg {
				t.Errorf("message\n got %s\nwant %s", msg, c.msg)
			}
		})
	}
}

// TestRunHostImeSteadyState: an up-to-date, decided guest costs one adb shell (the probe) and nothing else, hash
// included; so does a guest that cannot hash.
func TestRunHostImeSteadyState(t *testing.T) {
	for _, hashFails := range []bool{false, true} {
		g := fakeImeGuest{imeState: imeState{3, releaseSigner, true, ID, true}, imeFaults: imeFaults{hashFails: hashFails}}
		m, _ := recordingLog()
		if !Run(m, 0, fakeApkPath, 3, 0, fakeApkSHA, g.io()) {
			t.Errorf("hash fails %v: returned false", hashFails)
		}
		if g.shells != 1 || len(g.adbCalls) != 0 || len(g.unknown) != 0 {
			t.Errorf("hash fails %v: %d shell commands, adb %q, unknown %q; want only the probe", hashFails, g.shells,
				g.adbCalls, g.unknown)
		}
	}
}

func TestRunHostImeProbeFails(t *testing.T) {
	g := fakeImeGuest{imeState: imeState{def: gboard}, imeFaults: imeFaults{probeFails: true}}
	m, lines := recordingLog()
	if Run(m, 0, fakeApkPath, 3, 0, fakeApkSHA, g.io()) {
		t.Error("returned true")
	}
	if len(g.adbCalls) != 0 || g.installed != 0 || g.marker {
		t.Errorf("guest touched: %+v", g)
	}
	want := "实例 0 宿主输入法这次跳过，读不出客体现状: pm_err | def= | mark=0 | sha="
	if len(*lines) != 1 || (*lines)[0].level != logx.Warn || (*lines)[0].msg != want {
		t.Errorf("log %v, want warning %q", *lines, want)
	}
}

func TestInstallFailure(t *testing.T) {
	cases := []struct {
		res  adb.Result
		want string
	}{
		{adb.Result{Code: 1, Out: "Performing Streamed Install\nadb: failed to install x.apk: Failure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: Package org.modavd.ime signatures do not match]"}, "INSTALL_FAILED_UPDATE_INCOMPATIBLE"},
		{adb.Result{Code: 1, Out: "Performing Streamed Install\nerror: device offline\n"}, "error: device offline"},
		{adb.Result{Code: 7, Out: "  "}, "退出码 7"},
	}
	for _, c := range cases {
		if got := installFailure(c.res); got != c.want {
			t.Errorf("installFailure(%q) = %q, want %q", c.res.Out, got, c.want)
		}
	}
}

func TestMacBuildKeepsInstalledSigner(t *testing.T) {
	original := imeState{2, devSigner, true, ID, true}
	g := fakeImeGuest{imeState: original}
	log, _ := recordingLog()
	if run(log, 0, fakeApkPath, 3, 1, fakeApkSHA, g.io(), false) || g.imeState != original ||
		len(g.adbCalls) != 1 || g.adbCalls[0] != "install -r "+fakeApkPath {
		t.Fatal("unexpected signer replacement", g.adbCalls)
	}
}
