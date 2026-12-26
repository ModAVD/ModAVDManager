// Package guesthome owns the bundled HOME launcher and reads back the user's active selection.
package guesthome

import (
	"context"
	_ "embed"
	"encoding/base64"
	"fmt"
	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/appctl"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
	"slices"
	"strconv"
	"strings"
	"time"
)

type IO struct {
	Shell func(string, time.Duration) adb.Result
	ADB   func(time.Duration, ...string) adb.Result
}

type Service struct {
	Root    *root.Root
	Log     *logx.Logger
	GuestAt func(context.Context, int) IO
	Su      func(context.Context, int, string, time.Duration) adb.Result
}

const installTimeout = 180 * time.Second

type report struct {
	warn bool
	msg  string
}

func (s Service) logReport(r report) {
	if r.warn {
		s.Log.Warnf("%s", r.msg)
	} else {
		s.Log.Infof("%s", r.msg)
	}
}

// The list-only HOME launcher shipped in <root>\components is a small MIT-licensed Android app. It shows every
// launchable app directly, so HOME and wake-up never pass through a second clock-only page.
const (
	Package       = root.LauncherPackage
	HomeComponent = root.LauncherPackage + "/.MainActivity"
	// the stock launcher the light one replaces
	ClassicStockPackage = "com.google.android.apps.nexuslauncher"
	// the µLauncher package used by instances created before the list-only launcher was shipped
	LegacyPackage = root.LegacyLauncherPackage
)

// stockLauncherPackages is the stock launcher's package per engine image: the classic API 34 image and the new
// engine's API 37 one. Both ship Pixel Launcher as com.google.android.apps.nexuslauncher (the API 37 name was read
// on a new-engine instance, 12-14). The table is per engine so an image that renames it changes only its row and
// never the classic constant.
var stockLauncherPackages = map[engine.Kind]string{
	engine.Classic: ClassicStockPackage,
	engine.Next:    "com.google.android.apps.nexuslauncher",
}

// stockPackage is the stock launcher of k's image.
func stockPackage(k engine.Kind) string {
	if p, ok := stockLauncherPackages[k]; ok {
		return p
	}
	return ClassicStockPackage
}

// A resolver, a failed query or a malformed component is never consent to replace a user's HOME.
const ResolveHomeCommand = "cmd package resolve-activity --brief --user 0 -a android.intent.action.MAIN -c android.intent.category.HOME"

func isDefaultHome(g IO, pkg string) bool {
	res := g.Shell(ResolveHomeCommand, 0)
	_, ok := appctl.ParseLauncherComponent(pkg, res.Out)
	return res.Code == 0 && ok
}

func (m Service) installListAPK(i int, g IO, path string) bool {
	res := g.ADB(installTimeout, "install", "-r", path)
	if res.Code != 0 || !strings.Contains(res.Out, "Success") {
		m.Log.Warnf("实例 %d 安装轻量桌面失败", i)
		m.Log.Infof("exit %d: %s", res.Code, res.Out)
		return false
	}
	return true
}

func (m Service) setListHome(i int, g IO) bool {
	// Verify the switch before uninstalling any launcher or recording success.
	if res := g.Shell("cmd package set-home-activity --user 0 "+HomeComponent, 0); res.Code != 0 || !isDefaultHome(g, Package) {
		m.Log.Warnf("实例 %d 设置轻量桌面失败", i)
		m.Log.Infof("exit %d: %s", res.Code, res.Out)
		return false
	}
	return true
}

func (m Service) showListHome(i int, g IO) {
	if res := g.Shell("input keyevent KEYCODE_HOME", 0); res.Code != 0 {
		m.Log.Warnf("实例 %d 回到轻量桌面失败", i)
		m.Log.Infof("exit %d: %s", res.Code, res.Out)
	}
}

// installLauncher sets up a new instance of the classic image. Only the stock launcher needs removing on a fresh
// image.
// installLauncherPackage is installLauncher for an image whose stock launcher is stock (stockPackage).
func (m Service) Install(ctx context.Context, i int, k engine.Kind, rooted bool) string {
	launcher, err := m.Root.PackagedLauncher()
	if err == nil {
		err = launcher.Verify()
	}
	if err != nil {
		m.Log.Warnf("实例 %d 的应用列表桌面文件缺失或校验失败，请检查整包", i)
		m.Log.Infof("%s", errs.LogText(err))
		return "pixel"
	}
	stock := stockPackage(k)
	g := m.GuestAt(ctx, i)
	if !m.installListAPK(i, g, launcher.Path) || !m.setListHome(i, g) {
		return "pixel"
	}

	// The stock launcher is uninstalled for user 0 (the system partition keeps it; `cmd package install-existing`
	// restores it), not disabled: disabling sends PACKAGE_CHANGED, SystemUI's OverviewProxyService then looks for
	// the stock launcher's recents service and crashes on null, which breaks the home switch transition and leaves
	// only the wallpaper on the first boot. Uninstalling sends PACKAGE_REMOVED, which it ignores (10-08). The removal
	// is waited for until it is on disk (pixelLauncherRemoveScript); one that fails is retried at the next boot
	// (ensurePixelLauncherRemoved), the light launcher is home all the same.
	if rooted {
		ok, saved, out := m.removeLauncherPackage(ctx, i, stock, k == engine.Next)
		if r := pixelLauncherRemoveReport(i, "卸载原生 Pixel 桌面", ok, saved, out); r.warn {
			m.logReport(r)
		}
	}
	m.showListHome(i, g)
	return Package
}

// Older managers did not record the version. Upgrade in place only while our launcher is still HOME.
// A newer or unreadable version, or a signer mismatch, must never lead to an uninstall.
func (m Service) updateListLauncher(i int, g IO, launcher root.PackagedLauncher) bool {
	res := g.Shell("pm list packages --show-versioncode --user 0 "+Package, 0)
	if res.Code != 0 {
		return false
	}
	for _, line := range contract.OutputLines(res.Out) {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"+Package+" versionCode:")
		if !ok {
			continue
		}
		code, err := strconv.ParseInt(v, 10, 64)
		if err != nil || code <= 0 || code > launcher.VersionCode {
			return false
		}
		return code == launcher.VersionCode || (isDefaultHome(g, Package) && m.installListAPK(i, g, launcher.Path))
	}
	return false
}

// migrateListHome can lose adb or the final metadata write after Android has changed HOME. Save the
// intent first so a later cold boot can finish our switch without claiming a user's manual selection.
func (m Service) migrateListHome(i int, g IO, launcher root.PackagedLauncher, previous, pending string) bool {
	res := g.Shell(ResolveHomeCommand, 0)
	if res.Code != 0 {
		return false
	}
	_, oldHome := appctl.ParseLauncherComponent(previous, res.Out)
	if oldHome {
		if !m.installListAPK(i, g, launcher.Path) {
			return false
		}
		if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
			"launcherMigrationFrom": jsonord.NewString(previous),
		}); err != nil {
			m.Log.Warnf("实例 %d 桌面迁移记录写入失败，保留原桌面", i)
			m.Log.Infof("%s", errs.LogText(err))
			return false
		}
		if !m.setListHome(i, g) {
			return false
		}
	} else {
		home := contract.LastNonEmptyLine(res.Out)
		if pending != previous || (home != HomeComponent && home != Package+"/"+Package+".MainActivity") {
			return false
		}
		if !m.updateListLauncher(i, g, launcher) {
			return false
		}
	}
	// A previous attempt may already have removed µLauncher. Pixel has its own check after this step.
	if previous == LegacyPackage {
		if !oldHome {
			listed := g.Shell("pm list packages --user 0 "+LegacyPackage, 0)
			if listed.Code != 0 {
				return false
			}
			if !slices.Contains(contract.OutputLines(listed.Out), "package:"+LegacyPackage) {
				return true
			}
		}
		removed := g.Shell("pm uninstall --user 0 "+LegacyPackage, 0)
		if removed.Code != 0 || contract.LastNonEmptyLine(removed.Out) != "Success" {
			m.Log.Warnf("实例 %d 卸载旧桌面失败，下次开机再试", i)
			m.Log.Infof("exit %d: %s", removed.Code, removed.Out)
			return false
		}
	}
	if oldHome {
		m.showListHome(i, g)
	}
	return true
}

// ensureListLauncher only migrates an initialized instance on a fresh launch. The previous start may have
// been interrupted while the emulator kept running, so even setupOwed can have a user app in front.
func (m Service) EnsureClassic(i int, launched bool, g IO) {
	if !launched {
		return
	}
	launcher, err := m.Root.PackagedLauncher()
	if err != nil || launcher.Verify() != nil {
		return
	}
	meta := m.Root.InstanceMeta(i)
	if meta == nil {
		return
	}
	// The record says what we installed, not what the user has since selected in Settings.
	previous, _ := meta.Get("launcher").Str()
	switch previous {
	case Package:
		if code, _ := meta.Get("launcherVersionCode").Int(); code >= launcher.VersionCode || !m.updateListLauncher(i, g, launcher) {
			return
		}
	case LegacyPackage, "pixel":
		if previous == "pixel" {
			previous = ClassicStockPackage
		}
		pending, _ := meta.Get("launcherMigrationFrom").Str()
		if !m.migrateListHome(i, g, launcher, previous, pending) {
			return
		}
	default:
		return
	}
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set("launcher", jsonord.NewString(Package))
		meta.Set("launcherVersionCode", jsonord.NewInt(launcher.VersionCode))
		meta.Delete("launcherMigrationFrom")
		return nil
	}); err != nil {
		m.Log.Warnf("实例 %d 已切换应用列表桌面，但初始化记录没更新", i)
		m.Log.Infof("%s", errs.LogText(err))
		return
	}
	if previous != Package {
		m.Log.Infof("实例 %d 桌面已换成应用列表", i)
	}
}

// ensureNextLauncher runs on later boots of an initialized instance. An old
// preview instance has no launcher record (the first new-engine setup installed
// none): it gets the list launcher here, the way classic ensureListLauncher
// finishes a known old launcher's migration. A user's own HOME recorded as
// something else is left alone; so is a "pixel" record (a first boot without
// the launcher APK) once the actual HOME is not the stock launcher. Only a launched boot, as in classic: an adopted
// one may have a user app in front.
func (m Service) EnsureNext(ctx context.Context, inst *avd.Instance, launched, rooted bool) {
	if !launched {
		return
	}
	launcher, err := m.Root.PackagedLauncher()
	if err != nil || launcher.Verify() != nil {
		// A bundle without a valid replacement cannot change the active HOME.
		return
	}
	i := inst.Index
	meta := m.Root.InstanceMeta(i)
	if meta == nil {
		return
	}
	g := m.GuestAt(ctx, i)
	previous, _ := meta.Get("launcher").Str()
	switch previous {
	case Package:
		if code, _ := meta.Get("launcherVersionCode").Int(); code < launcher.VersionCode {
			if m.updateListLauncher(i, g, launcher) {
				m.recordNextLauncher(i, launcher.VersionCode)
			}
		}
	case "", "pixel", LegacyPackage:
		// The record is what we installed, not what is HOME now: an old preview
		// instance has none at all, and the user may have chosen a launcher since.
		// A first boot without the launcher APK records "pixel" and the user may
		// have chosen one after that too. An empty or "pixel" record migrates only
		// while the actual HOME is the stock launcher; a chosen or unreadable HOME
		// is kept, as classic ensureListLauncher reads HOME before migrating.
		if (previous == "" || previous == "pixel") && !isDefaultHome(g, stockPackage(inst.Engine)) {
			return
		}
		if !m.installListAPK(i, g, launcher.Path) || !m.setListHome(i, g) {
			return
		}
		if rooted {
			ok, saved, out := m.removeLauncherPackage(ctx, i, stockPackage(inst.Engine), false)
			m.logReport(pixelLauncherRemoveReport(i, "卸载原生 Pixel 桌面", ok, saved, out))
		}
		m.showListHome(i, g)
		m.recordNextLauncher(i, launcher.VersionCode)
		m.Log.Infof("实例 %d 桌面已换成应用列表", i)
	default:
		return
	}
	if rooted {
		m.ensureStockLauncherRemoved(ctx, i, stockPackage(inst.Engine))
	}
}

// recordNextLauncher writes what the launcher step installed, so the next boot
// checks it instead of installing it again.
func (m Service) recordNextLauncher(i int, versionCode int64) {
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set("launcher", jsonord.NewString(Package))
		meta.Set("launcherVersionCode", jsonord.NewInt(versionCode))
		return nil
	}); err != nil {
		m.Log.Warnf("实例 %d 已切换应用列表桌面，但初始化记录没更新", i)
		m.Log.Infof("%s", errs.LogText(err))
	}
}

//go:embed flush/classes.dex
var flushDex []byte

// Run only during Next initialization, in the existing root shell. Use a private
// directory under root-owned /data/local, not the shell-writable adb staging area.
// A failed or unavailable helper must leave the normal write check in charge.
func requestPackageWrite() string {
	return `( umask 077; d=$(mktemp -d /data/local/modavd-home.XXXXXXXX) || exit 1; ` +
		`trap "rm -f $d/flush.dex; rmdir $d" 0; ` +
		`printf %s ` + base64.StdEncoding.EncodeToString(flushDex) + ` | base64 -d > "$d/flush.dex" && ` +
		`chmod 400 "$d/flush.dex" && CLASSPATH="$d/flush.dex" timeout -k 1 3 app_process / org.modavd.home.FlushRestrictions ) >/dev/null 2>&1; `
}

// pixelLauncherRemoveScript removes the stock launcher for user 0 (run as root) and waits until the package manager
// has written that to disk: it only schedules the write of package-restrictions.xml (10 s later), so a framework
// restart or a power cut before then brings the launcher back at the next boot. 11-15: the first-boot setup removed
// it 2.6 s before the zygote restart of the guest library fixes, and every instance created since kept the stock
// launcher, which draws its taskbar over every home app once the display counts as a tablet (1080p, 280 dpi).
// Prints SAVED once the file's modification time changed, UNSAVED after 20 s without; exits 1 when pm fails. The time
// is taken after pm returns: a write that starts later has the removal in it, one that ran during pm may not have.
func pixelLauncherRemoveScriptFor(pkg string, flush bool) string {
	request := ""
	if flush {
		request = requestPackageWrite()
	}
	return `f=/data/system/users/0/package-restrictions.xml; ` +
		`pm uninstall --user 0 ` + pkg + ` || exit 1; b=$(stat -c %y $f 2>/dev/null); ` + request +
		`n=0; while :; do a=$(stat -c %y $f 2>/dev/null); ` +
		`[ -n "$b" ] && [ -n "$a" ] && [ "$a" != "$b" ] && { echo SAVED; exit 0; }; ` +
		`[ $n -lt 40 ] || break; sleep 0.5; n=$((n+1)); done; echo UNSAVED`
}

// pixelLauncherRemoveScript is the classic image's removal script (early_test reads it).
var pixelLauncherRemoveScript = pixelLauncherRemoveScriptFor(ClassicStockPackage, false)

// pixelLauncherRemoveTimeout covers the script's 20 s wait and pm itself.
const pixelLauncherRemoveTimeout = 45 * time.Second

// pixelLauncherListed: `pm list packages --user 0 <pkg>` lists the stock launcher itself (the filter also matches
// longer names).
func pixelLauncherListed(out string) bool {
	return pixelLauncherListedFor(out, ClassicStockPackage)
}

func pixelLauncherListedFor(out, pkg string) bool {
	for _, line := range contract.OutputLines(out) {
		if strings.TrimSpace(line) == "package:"+pkg {
			return true
		}
	}
	return false
}

// removeLauncherPackage is removePixelLauncher for an image whose stock launcher is pkg.
func (m Service) removeLauncherPackage(ctx context.Context, i int, pkg string, flush bool) (ok, saved bool, out string) {
	res := m.Su(ctx, i, pixelLauncherRemoveScriptFor(pkg, flush), pixelLauncherRemoveTimeout)
	ok, saved = pixelLauncherRemoveResult(res)
	return ok, saved, res.Out
}

// pixelLauncherRemoveResult reads pixelLauncherRemoveScript's result: ok when it exited 0 with SAVED or UNSAVED last.
func pixelLauncherRemoveResult(res adb.Result) (ok, saved bool) {
	last := contract.LastNonEmptyLine(res.Out)
	ok = res.Code == 0 && (last == "SAVED" || last == "UNSAVED")
	return ok, ok && last == "SAVED"
}

// pixelLauncherRemoveReport is the log line of removePixelLauncher's result (what: what was done, for the message).
func pixelLauncherRemoveReport(i int, what string, ok, saved bool, out string) report {
	switch {
	case !ok:
		return report{true, fmt.Sprintf("实例 %d %s失败，下次开机再试: %s", i, what, contract.OrText(contract.Tail(strings.TrimSpace(out), 200), "无输出"))}
	case !saved:
		return report{true, fmt.Sprintf("实例 %d %s：已卸载，但 20 秒内没见系统写盘，下次开机会再检查", i, what)}
	}
	return report{false, fmt.Sprintf("实例 %d %s：已卸载并写盘", i, what)}
}

// ensurePixelLauncherRemoved removes the stock launcher again when an instance set up with the light launcher still
// has it for user 0 (see pixelLauncherRemoveScript for how that happened). Instances whose first-boot setup kept the
// stock launcher (meta launcher "pixel") are left alone. Every boot after the first; failures are only logged.
func (m Service) EnsureClassicStockRemoved(ctx context.Context, i int) {
	m.ensureStockLauncherRemoved(ctx, i, ClassicStockPackage)
}

// ensureStockLauncherRemoved is ensurePixelLauncherRemoved for an image whose stock launcher is pkg.
func (m Service) ensureStockLauncherRemoved(ctx context.Context, i int, pkg string) {
	meta := m.Root.InstanceMeta(i)
	if meta == nil {
		return
	}
	if launcher, _ := meta.Get("launcher").Str(); launcher != Package {
		return
	}
	res := m.GuestAt(ctx, i).Shell("pm list packages --user 0 "+pkg, 0)
	if res.Code != 0 {
		m.Log.Debugf("实例 %d 读不出原生桌面在不在: %s", i, contract.Tail(res.Out, 200))
		return
	}
	// The user may have deliberately restored Pixel and selected it or another HOME.
	if !pixelLauncherListedFor(res.Out, pkg) || !isDefaultHome(m.GuestAt(ctx, i), Package) {
		return
	}
	ok, saved, out := m.removeLauncherPackage(ctx, i, pkg, false)
	m.logReport(pixelLauncherRemoveReport(i, "原生 Pixel 桌面又出现了（之前的卸载没写进磁盘），重新卸载", ok, saved, out))
}
