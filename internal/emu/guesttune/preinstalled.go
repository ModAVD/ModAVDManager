package guesttune

import (
	"context"
	"slices"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/jsonord"
)

// debloatPackages are disabled after the first boot (`pm disable-user --user 0`, `pm enable` undoes it): about
// 480 MB of guest RAM. Google services, WebView, Chrome, keyboards, the file picker, the installer, network and
// telephony stay (AUTO-MAS DEBLOAT_PACKAGES).
var debloatPackages = []string{
	"com.google.android.googlequicksearchbox",
	"com.google.android.youtube",
	"com.google.android.apps.youtube.music",
	"com.google.android.gm",
	"com.google.android.apps.messaging",
	"com.google.android.dialer",
	"com.google.android.contacts",
	"com.google.android.apps.photos",
	"com.google.android.apps.maps",
	"com.google.android.apps.docs",
	"com.google.android.calendar",
	"com.google.android.deskclock",
	"com.google.android.apps.wellbeing",
	"com.google.android.as",
	"com.google.android.as.oss",
	"com.google.android.projection.gearhead",
	"com.google.android.marvin.talkback",
	"com.google.android.apps.restore",
	"com.google.android.feedback",
	"com.google.android.printservice.recommendation",
	"com.google.android.markup",
}

// nextDebloatPackages is the new engine's manifest: the classic list (firstboot.go) plus the two Google apps the
// API 37 image carries that the API 34 one did not (Gemini, Personal Safety; read on a real instance, 12-14). The
// classic first boot keeps using debloatPackages alone; bumping PreinstalledVersion re-runs the step on instances
// whose record is older.
var nextDebloatPackages = slices.Concat(debloatPackages,
	[]string{"com.google.android.apps.bard", "com.google.android.apps.safetyhub"})

// PreinstalledVersionKey is the mas-avd.json instances.<i> key recording which version of the manifest an instance
// has been processed with; PreinstalledVersion is the current one. Keep the persisted key name stable for existing instances.
const PreinstalledVersionKey = "nextDebloatVersion"

// PreinstalledVersion is the version of nextDebloatPackages instances are processed with: the first boot records it
// when the setup had no failure, and afterBootNextChecks runs the disable step again on an initialized instance
// whose record is missing or older. Bump it when the manifest changes.
const PreinstalledVersion = 1

// SettingsPackage anchors the list-readiness check: a complete `pm list packages` always has it.
const SettingsPackage = "com.android.settings"

type DebloatPolicy struct {
	Timeout                   time.Duration
	MinLines                  int
	ListInterval, ListTimeout time.Duration
	Rounds                    int
}

func DefaultDebloatPolicy() DebloatPolicy {
	return DebloatPolicy{Timeout: 120 * time.Second, MinLines: 200, ListInterval: 2 * time.Second, ListTimeout: 60 * time.Second, Rounds: 3}
}

func waitDebloat(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ClassicPreinstalled gives a copy of the original Classic first-boot list.
func ClassicPreinstalled() []string { return slices.Clone(debloatPackages) }

// Only package names from the built-in manifests go into this command.
func disableCommand(packages []string) string {
	disable := make([]string, len(packages))
	for k, p := range packages {
		disable[k] = "pm disable-user --user 0 " + p
	}
	return strings.Join(disable, " ; ")
}

// DisableClassicPreinstalled preserves the Classic combined shell operation and exit-code handling.
func (m Service) DisableClassicPreinstalled(ctx context.Context, i int) string {
	if res := m.Shell(ctx, i, disableCommand(debloatPackages), 120*time.Second); res.Code != 0 {
		return "禁用预装应用: " + contract.Tail(res.Out, 200)
	}
	return ""
}

// BeginNextDebloat reads the first sample now. The caller can disable Bluetooth
// during the required gap between reads. Only finish changes packages, after
// another matching sample. Both deadlines include that gap.
func (m Service) BeginNextDebloat(ctx context.Context, i int, policy DebloatPolicy) (finish func() string, cancel context.CancelFunc) {
	ctx, stop := context.WithTimeout(ctx, policy.Timeout)
	listCtx, stopList := context.WithTimeout(ctx, policy.ListTimeout)
	first := m.Shell(listCtx, i, listPackages, 0)
	next := time.Now().Add(policy.ListInterval)
	finish = func() string {
		installed, fail := m.waitNextDebloatList(listCtx, i, policy, first, next)
		stopList()
		if fail != "" {
			return fail
		}
		return m.disableNextPreinstalled(ctx, i, policy, installed)
	}
	return finish, func() {
		stopList()
		stop()
	}
}

// disableNextPreinstalled disables the apps of nextDebloatPackages that this image actually has. The
// installed list is waited for until complete (waitNextDebloatList); a short read is never taken as "nothing to
// disable". After the passes, a verification read of the disabled list decides what is still enabled: what is
// missing is retried on its own for up to policy.Rounds rounds, and what is left is returned as a failure
// (initErrors on the first boot, a warning on the catch-up) with the packages' names and the contract.Tail of their last
// command output. "" means every package the image has is disabled.
func (m Service) disableNextPreinstalled(ctx context.Context, i int, policy DebloatPolicy, installed map[string]bool) string {
	var targets []string
	for _, pkg := range nextDebloatPackages {
		if installed[pkg] {
			targets = append(targets, pkg)
		}
	}
	m.Log.Infof("实例 %d 预装应用列表读到 %d 个包，清单命中 %d 个", i, len(installed), len(targets))
	if ctx.Err() != nil {
		return nextDebloatInterrupted(ctx, targets)
	}
	if len(targets) == 0 {
		return ""
	}
	// Already-disabled packages are not touched again: the catch-up of an instance initialized by an older
	// version meets them here.
	disabled := m.nextDebloatDisabledSet(ctx, i)
	if ctx.Err() != nil {
		return nextDebloatInterrupted(ctx, targets)
	}
	pending := nextDebloatMissing(targets, disabled)
	already := len(targets) - len(pending)
	lastOut := map[string]string{}
	for round := 1; round <= policy.Rounds && len(pending) > 0; round++ {
		// Avoid starting adb.exe for every package on the first pass. The
		// combined exit code says nothing about earlier packages. Verify the
		// whole set below and keep individual output on all retries.
		if round == 1 && policy.Rounds > 1 && len(pending) > 1 {
			// Keep the normal per-command timeout so a stalled batch leaves
			// time for verification and individual retries.
			m.Shell(ctx, i, disableCommand(pending), 0)
			if ctx.Err() != nil {
				return nextDebloatInterrupted(ctx, pending)
			}
		} else {
			for _, pkg := range pending {
				res := m.Shell(ctx, i, "pm disable-user --user 0 "+pkg, 0)
				if ctx.Err() != nil {
					return nextDebloatInterrupted(ctx, pending)
				}
				lastOut[pkg] = res.Out
			}
		}
		// The verification read is what decides, not the command's own answer: a command can exit 0 and print
		// disabled-user without the package being off.
		disabled = m.nextDebloatDisabledSet(ctx, i)
		if ctx.Err() != nil {
			return nextDebloatInterrupted(ctx, pending)
		}
		pending = nextDebloatMissing(pending, disabled)
	}
	m.Log.Infof("实例 %d 预装应用停用了 %d 个，%d 个已是停用", i, len(targets)-already-len(pending), already)
	if len(pending) == 0 {
		return ""
	}
	var parts []string
	for _, pkg := range pending {
		parts = append(parts, pkg+"（"+contract.OrText(contract.Tail(lastOut[pkg], 200), "无输出")+"）")
	}
	m.Log.Warnf("实例 %d 预装应用没停用: %s", i, strings.Join(pending, ", "))
	return "禁用预装应用失败: " + strings.Join(parts, ", ")
}

// Only the last completed verification can tell which packages are off.
func nextDebloatInterrupted(ctx context.Context, pending []string) string {
	if ctx.Err() == context.Canceled {
		return "已取消"
	}
	return "停用预装应用超时，尚未确认停用的包: " + strings.Join(pending, ", ")
}

const listPackages = "pm list packages --user 0"

// waitNextDebloatList reads `pm list packages --user 0` until the list is ready: a read counts when it exits 0,
// lists at least nextDebloatListMinLines packages, has the Settings package and matches the previous read's set
// (two reads policy.ListInterval apart, at most policy.ListTimeout in total). Right after boot pm can
// answer with a short or empty list while exiting 0, so a list that never gets there is a failure, never "nothing
// to disable".
func (m Service) waitNextDebloatList(ctx context.Context, i int, policy DebloatPolicy, res adb.Result, next time.Time) (map[string]bool, string) {
	var prev map[string]bool
	for ctx.Err() == nil {
		if res.Code == 0 {
			set := nextDebloatPackageSet(res.Out)
			if nextDebloatListReady(set, prev, policy.MinLines) {
				return set, ""
			}
			prev = set
		}
		if !waitDebloat(ctx, time.Until(next)) || ctx.Err() != nil {
			break
		}
		res = m.Shell(ctx, i, listPackages, 0)
		next = time.Now().Add(policy.ListInterval)
	}
	if ctx.Err() == context.Canceled {
		return nil, "已取消"
	}
	return nil, "预装应用列表没就绪（读取超时）: " + contract.OrText(contract.Tail(res.Out, 200), "无输出")
}

// nextDebloatPackageSet parses `pm list packages` output into the set of its "package:<name>" lines.
func nextDebloatPackageSet(out string) map[string]bool {
	set := map[string]bool{}
	for _, line := range contract.OutputLines(out) {
		if pkg, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"); ok {
			set[pkg] = true
		}
	}
	return set
}

// nextDebloatListReady is the readiness rule of waitNextDebloatList: enough packages for the list to be the whole
// image's, the Settings package in it, and the previous read's set the same (the list has stopped changing). prev
// is nil before the first read.
func nextDebloatListReady(set, prev map[string]bool, minLines int) bool {
	if len(set) < minLines || !set[SettingsPackage] {
		return false
	}
	if prev == nil || len(set) != len(prev) {
		return false
	}
	for pkg := range set {
		if !prev[pkg] {
			return false
		}
	}
	return true
}

// nextDebloatMissing lists the packages of targets that disabled does not have, in targets' order.
func nextDebloatMissing(targets []string, disabled map[string]bool) []string {
	var missing []string
	for _, pkg := range targets {
		if !disabled[pkg] {
			missing = append(missing, pkg)
		}
	}
	return missing
}

// nextDebloatDisabledSet reads the disabled list (`pm list packages -d --user 0`). A read that fails gives the
// empty set: the disable commands are idempotent, and the verification read after them decides what is still off.
func (m Service) nextDebloatDisabledSet(ctx context.Context, i int) map[string]bool {
	res := m.Shell(ctx, i, "pm list packages -d --user 0", 0)
	if res.Code != 0 {
		return map[string]bool{}
	}
	return nextDebloatPackageSet(res.Out)
}

// RecordPreinstalledVersion writes which manifest version this instance has been processed with.
func (m Service) RecordPreinstalledVersion(i int) {
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(PreinstalledVersionKey, jsonord.NewInt(PreinstalledVersion))
		return nil
	}); err != nil {
		m.Log.Warnf("实例 %d 预装应用停用做完了，但处理记录没更新: %v", i, err)
	}
}

// nextDebloatCatchUp runs the disable step on the later boots of an initialized instance whose record is missing
// or older than PreinstalledVersion (an instance initialized before the manifest grew, or before the record
// existed). It runs the disable step and nothing else: the launcher, orientation and language/time-zone checks
// are the caller's own. A failed run is only logged and the record is left alone, so the next boot tries again.
func (m Service) CatchUpPreinstalled(ctx context.Context, i int, policy DebloatPolicy) {
	meta := m.Root.InstanceMeta(i)
	if meta == nil {
		return
	}
	if v, ok := meta.Get(PreinstalledVersionKey).Int(); ok && v >= PreinstalledVersion {
		return
	}
	finish, cancel := m.BeginNextDebloat(ctx, i, policy)
	defer cancel()
	if f := finish(); f != "" {
		m.Log.Warnf("实例 %d 预装应用停用补做没做完，下次开机再试: %s", i, f)
		return
	}
	m.RecordPreinstalledVersion(i)
}
