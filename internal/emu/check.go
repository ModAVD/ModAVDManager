package emu

// Host checks before a boot. Port of AUTO-MAS precheck.py (+ host.py check_acceleration / parse_accel_check):
// directory path, components, emulator version, hardware virtualization, Vulkan, disk, memory. Each item has ok,
// reason and advice; a boot refuses on the blocking ones that fail. Read only: nothing on the host is changed.
//
//   - path: no non-ASCII characters in the root (emulator and qemu are unreliable there); spaces are fine. Blocking.
//   - components: platform tools and the system image (fetched by the manager's “补全组件” action or components fetch). Blocking.
//   - emulator: only our own build from the ModAVD package, with Pkg.BuildId (legacy mas-N, or the version X.Y.Z) >= MinEmulatorBuild. Blocking.
//   - acceleration: emulator -accel-check (WHPX). Blocking.
//   - disk: free space on the instances' volume >= 8 GB (data disks are sparse and grow). Blocking.
//   - vulkan: a child process loads vulkan-1.dll and lists the devices. Only a warning: without hardware Vulkan the
//     emulator falls back to SwiftShader, boots and renders correctly, only slowly; the probe can also be wrong
//     (loader trouble, remote desktop sessions), and blocking would stop machines that work.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

const (
	accelAdvice = "先在 BIOS/UEFI 里打开 VT-x/SVM，再在「启用或关闭 Windows 功能」里勾选" +
		"「Windows 虚拟机监控程序平台」，然后重启"
	vulkanAdvice = "安装或更新显卡驱动（NVIDIA / AMD / Intel 官网驱动自带 Vulkan）。没有可用的显卡时模拟器只能" +
		"软件渲染，游戏会占满 CPU，性能会很差"
	testPackageAdvice = `请把 ModAVD 内测包解压到这个目录（解压后目录里应有 sdk\emulator）`

	// How long a result of the same check is reused within one process (MCP server): AUTO-MAS
	// _ACCEL_CACHE_SECONDS, VULKAN_PROBE_CACHE_SECONDS, VULKAN_PROBE_TIMEOUT_CACHE_SECONDS.
	accelCacheFor         = 120 * time.Second
	vulkanCacheFor        = 600 * time.Second
	vulkanTimeoutCacheFor = 60 * time.Second
)

// Check runs all host checks (path, components, emulator, acceleration, vulkan, disk).
func (m *Manager) Check(ctx context.Context, opt CheckOptions) (*CheckResult, error) {
	// The check panel reflects requirements for new Next instances and any existing Classic instances.
	// Keep the separate per-engine boot checks, especially when only one engine is ready.
	showEngines := len(m.engineOptions()) > 0
	needClassic, hasNext, knownMixed := false, false, false
	if showEngines {
		needClassic, hasNext, knownMixed = m.instanceEngines()
	}
	// A single-engine folder checks its own requirements (or Next for the
	// first create on Windows). A verified mixed folder can boot if either
	// of its existing engines passes. The engine gates are always separate.
	nextRequired := showEngines && (hasNext || !needClassic)
	classicOnly := showEngines && !nextRequired
	mixed := showEngines && needClassic && hasNext
	classicRows := m.Root.Components()
	nextRows := componentsFor(m.Root, engine.Next)
	comps := checkComponentRows(classicRows, nextRows, showEngines, needClassic)

	// The slow ones (a child process each) run side by side, like AUTO-MAS run_prechecks.
	// The acceleration probe is per engine (its own launcher, its own cache entry, as
	// in precheckBeforeLaunch): the classic result is the check's own item, and when
	// another engine is offered it is probed too, so neither engine's result decides
	// for the other.
	var accel, nextAccel, vulkan CheckItem
	var wg sync.WaitGroup
	wg.Go(func() { accel = m.accelerationCheckItem(ctx, !opt.Refresh, engine.Classic, mixed) })
	if showEngines {
		wg.Go(func() { nextAccel = m.accelerationCheckItem(ctx, !opt.Refresh, engine.Next, mixed || classicOnly) })
	}
	wg.Go(func() { vulkan = m.graphicsItem(ctx, !opt.Refresh) })
	wg.Wait()
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}

	classicEmulator := platformEmulatorItem(m.emulatorFacts())
	var nextFacts emulatorFacts
	var nextEmulator CheckItem
	if showEngines {
		nextFacts = m.emulatorFactsFor(engine.Next)
		nextEmulator = platformEmulatorItem(nextFacts)
	}
	hostAccel, hostEmulator := accel, classicEmulator
	if nextRequired {
		hostAccel, hostEmulator = nextAccel, nextEmulator
	}
	var componentCheck CheckItem
	var newInstance *CheckItem
	switch {
	case classicOnly:
		componentCheck = componentsItem(classicRows, func(missing []string) string { return m.missingAdviceFor(engine.Classic, missing) })
		missing := requiredMissing(nextRows)
		// The ordinary component check leaves the emulator to its own
		// blocking item. In a Classic-only root the missing Next package
		// instead belongs in the same nonblocking hint as other missing files.
		if !nextFacts.Present {
			missing = append(missing, root.EmulatorName)
		}
		if len(missing) > 0 {
			newInstance = &CheckItem{ID: "new-instance", Title: "新建实例", OK: checkOK(false), Blocking: false,
				Reason: "新建实例还缺：" + strings.Join(missing, "、"), Advice: m.missingAdviceFor(engine.Next, missing)}
		}
	case showEngines:
		componentCheck = componentsItem(comps, func(missing []string) string { return m.missingAdviceFor(engine.Next, missing) })
	default:
		componentCheck = componentsItem(comps, func(missing []string) string { return m.missingAdviceFor(engine.Classic, missing) })
	}
	if mixed {
		hostEmulator.Title, hostAccel.Title = "新引擎模拟器版本", "新引擎硬件虚拟化"
	}
	items := []CheckItem{pathItem(m.Root.Dir), componentCheck, hostEmulator, hostAccel}
	if mixed {
		classicEmulator.ID, classicEmulator.Title = "emulator-classic", "经典引擎模拟器版本"
		classicAccel := accel
		classicAccel.ID, classicAccel.Title = "acceleration-classic", "经典引擎硬件虚拟化"
		items = append(items, classicEmulator, classicAccel)
	}
	items = append(items, vulkan, m.diskItemNow())
	if newInstance != nil {
		items = append(items, *newInstance)
	}
	if classicOnly {
		// Missing engine programs, including the acceleration probe, are
		// already in the component hint. Only a present engine can add
		// separate build or acceleration diagnostics here.
		if nextFacts.Present && nextEmulator.OK != nil && !*nextEmulator.OK {
			nextEmulator.ID, nextEmulator.Title, nextEmulator.Blocking = "emulator-next", "新引擎模拟器版本", false
			items = append(items, nextEmulator)
		}
		if nextFacts.Present && nextAccel.OK != nil && !*nextAccel.OK {
			hint := nextAccel
			hint.ID, hint.Title, hint.Blocking = "acceleration-next", "新引擎硬件虚拟化", false
			items = append(items, hint)
		}
	}
	items = append(items, m.platformCheckItems()...)
	if it, ok := portsItem(m.Root.Ports(), m.Root.CheckPorts()); ok {
		items = append(items[:1], append([]CheckItem{it}, items[1:]...)...)
	}
	res := &CheckResult{RootInfo: m.RootInfo(), Ready: true, Items: items, Components: ComponentStatuses(comps)}
	if showEngines {
		// Explicitly distinguish this direct list of required rows from the older either-image view.
		res.SystemImage = &SystemImageInfo{Choice: false, SatisfiedBy: []string{}, Images: []SystemImageState{}}
		for _, c := range comps {
			kind := ""
			switch c.ID {
			case "system-image":
				kind = root.NextEngineName
			case "classic-system-image":
				kind = root.ClassicEngineName
			}
			if kind != "" {
				res.SystemImage.Images = append(res.SystemImage.Images, SystemImageState{Kind: kind, Name: c.Name, Installed: c.Installed})
				if c.Installed {
					res.SystemImage.SatisfiedBy = append(res.SystemImage.SatisfiedBy, kind)
				}
			}
		}
	}
	if _, failed := firstBlockingFailure(items); failed {
		res.Ready = false
	}
	// The page judges each instance by its engine: the engine entries are there
	// whenever the create form can offer one.
	if res.PreviewEngines {
		res.EngineChecks = m.engineChecks(items, map[engine.Kind]CheckItem{
			engine.Classic: accel,
			engine.Next:    nextAccel,
		})
		if knownMixed {
			summarizeMixedEngineChecks(res)
		}
	}
	return res, nil
}

// With both engines in use, the root is usable if at least one can boot.
// Keep all diagnoses visible, but do not report another engine's failure as
// a root-wide blocker to consumers that still read the root item list.
func summarizeMixedEngineChecks(res *CheckResult) {
	var classic, next bool
	for _, gate := range res.EngineChecks {
		switch engine.Kind(gate.Kind) {
		case engine.Classic:
			classic = gate.Ready
		case engine.Next:
			next = gate.Ready
		}
	}
	res.Ready = classic || next
	if classic == next {
		return
	}
	for i := range res.Items {
		it := &res.Items[i]
		if it.OK == nil || *it.OK {
			continue
		}
		switch it.ID {
		case "components":
			// The combined component row can fail because of either engine.
			it.Blocking = false
		case "emulator", "acceleration":
			it.Blocking = !classic
		case "emulator-classic", "acceleration-classic":
			it.Blocking = !next
		}
	}
}

// An unknown engine keeps the Classic requirements visible, but does not
// establish that an actual Classic instance can boot. An unreadable inventory
// retains both sets of requirements without claiming a verified mixed root.
func (m *Manager) instanceEngines() (needClassic, next, knownMixed bool) {
	instances, err := avd.List(m.Root)
	if err != nil {
		return true, true, false
	}
	var classic bool
	for _, in := range instances {
		switch in.Engine {
		case engine.Next:
			next = true
		case engine.Classic:
			classic, needClassic = true, true
		default:
			needClassic = true
		}
	}
	return needClassic, next, classic && next
}

// checkComponentRows is the component list of the root's check: the new
// engine's rows (what a new instance needs) plus, only while a classic instance
// exists, its Android 14 image under an ID of its own. Without one the classic
// image is not required at all. It changes neither the components status nor
// the per-engine boot checks.
func checkComponentRows(classic, next []root.ComponentStatus, useNext, needClassic bool) []root.ComponentStatus {
	if !useNext {
		// a host without the new engine keeps its whole component table, whatever instances there are
		return classic
	}
	out := append([]root.ComponentStatus(nil), next...)
	if needClassic {
		for _, c := range classic {
			if c.ID == "system-image" {
				c.ID = "classic-system-image"
				out = append(out, c)
			}
		}
	}
	return out
}

// engineChecks is each engine's boot gate for the page, next to the root's one
// check: the common items (path, ports, disk …) plus that engine's components,
// emulator and acceleration, judged as a boot of it would be. accel is each
// engine's own acceleration item, from the same per-engine probe and cache as
// precheckBeforeLaunch, so one launcher's failure never blocks the other engine.
// Each existing instance has its own boot verdict; the other engine's
// failures and new-instance notices are not common requirements.
func (m *Manager) engineChecks(items []CheckItem, accel map[engine.Kind]CheckItem) []EngineCheck {
	common := make([]CheckItem, 0, len(items))
	for _, it := range items {
		// these are about one engine's own files or launcher; each engine gets its own below
		switch it.ID {
		case "components", "emulator", "acceleration", "emulator-classic", "acceleration-classic",
			"emulator-next", "acceleration-next", "new-instance":
		default:
			common = append(common, it)
		}
	}
	var out []EngineCheck
	for _, k := range []engine.Kind{engine.Classic, engine.Next} {
		comps := componentsFor(m.Root, k)
		own := make([]CheckItem, 0, len(common)+1)
		own = append(own, common...)
		if it, ok := accel[k]; ok {
			own = append(own, it)
		}
		out = append(out, engineCheck(k, comps, platformEmulatorItem(m.emulatorFactsFor(k)), own,
			func(missing []string) string { return m.missingAdviceFor(k, missing) }))
	}
	return out
}

// engineCheck is one engine's boot gate: the common items, its components and its emulator.
func engineCheck(k engine.Kind, comps []root.ComponentStatus, emuItem CheckItem, common []CheckItem,
	advice func([]string) string) EngineCheck {
	e := EngineCheck{Kind: string(k), Ready: true, Missing: missingComponentIDs(comps)}
	items := make([]CheckItem, 0, len(common)+2)
	items = append(items, common...)
	items = append(items, componentsItem(comps, advice), emuItem)
	if _, failed := firstBlockingFailure(items); failed {
		e.Ready = false
	}
	return e
}

// missingComponentIDs names the required components that are not installed, in the
// engine's table order.
func missingComponentIDs(comps []root.ComponentStatus) []string {
	var ids []string
	for _, c := range comps {
		if !c.Optional && !c.Installed {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// ComponentStatuses is root's component list in the JSON shape of check's "components" (every field always present),
// which `components status` returns too. Never nil.
func ComponentStatuses(comps []root.ComponentStatus) []ComponentStatus {
	out := []ComponentStatus{}
	for _, c := range comps {
		out = append(out, ComponentStatus{
			ID: c.ID, Name: c.Name, Version: c.Version, Build: c.Build,
			Installed: c.Installed, Optional: c.Optional, LocalSDK: c.LocalSDK,
		})
	}
	return out
}

// precheckBeforeLaunch: the blocking checks before a boot (path, components, emulator, acceleration, disk),
// errs.PrecheckFailed / errs.NotReady for the first failing one; vulkan only warns. Order and messages as AUTO-MAS
// check_before_launch. Host memory is not checked: the page file makes up for physical memory, so only the emulator
// knows whether it gets the instance's memory, and a boot that does not is reported as such (bootOutOfMemory).
//
// k is the engine of the instance about to boot: the component check reads the same engine as prepareLaunch.
func (m *Manager) precheckBeforeLaunch(ctx context.Context, k engine.Kind, launchDisk func() CheckItem) error {
	comps := componentsFor(m.Root, k)
	items := []CheckItem{
		pathItem(m.Root.Dir),
		componentsItem(comps, func(missing []string) string { return m.missingAdviceFor(k, missing) }),
		platformEmulatorItem(m.emulatorFactsFor(k)),
		m.accelerationItem(ctx, true, k),
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	items = append(items, launchDisk())
	items = append(items, m.platformCheckItems()...)
	if err := ctxErr(ctx); err != nil {
		return err
	}
	// Components that are not installed (ok == nil) are stopped by the components item first; only clear failures
	// stop the boot.
	if bad, failed := firstBlockingFailure(items); failed {
		return precheckError(bad, func() error {
			// MissingError returns *errs.Error: keep a nil pointer from becoming a non-nil error.
			if e := m.Root.MissingErrorFor(string(k), requiredMissing(comps)); e != nil {
				return e
			}
			return nil
		})
	}
	vulkan := m.graphicsItem(ctx, true)
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if vulkan.OK != nil && !*vulkan.OK {
		m.Log.Warnf("ModAVD 开机前检查：%s", itemMessage(vulkan))
	}
	items = append(items, vulkan)
	m.Log.Infof("%s", precheckSummary(items))
	return nil
}

// ---- item builders (pure, so they are testable with injected values) ---------------------------------------------

func checkOK(b bool) *bool { return &b }

// itemMessage is reason + "。" + advice (AUTO-MAS PrecheckItem.message, same as errs.Error.Error()).
func itemMessage(it CheckItem) string {
	if it.Advice != "" {
		return it.Reason + "。" + it.Advice
	}
	return it.Reason
}

// firstBlockingFailure is the first blocking failure. On macOS and Linux an unknown
// blocking result also prevents readiness; a failed host query is no approval
// to boot. The existing Windows treatment of unknown results is preserved.
func firstBlockingFailure(items []CheckItem) (CheckItem, bool) {
	blockUnknown := runtime.GOOS == "darwin" || root.CurrentPlatform().Linux()
	for _, it := range items {
		if it.Blocking && ((it.OK != nil && !*it.OK) || (blockUnknown && it.OK == nil)) {
			return it, true
		}
	}
	return CheckItem{}, false
}

// precheckError maps a failed blocking item to the error a start returns: components -> the root's NotReady error
// (with the package / manager component-fetch advice), emulator -> NotReady, the rest -> PrecheckFailed.
func precheckError(it CheckItem, missingErr func() error) error {
	switch it.ID {
	case "components":
		if err := missingErr(); err != nil {
			return err
		}
		return errs.New(errs.NotReady, it.Reason).WithAdvice(it.Advice)
	case "emulator":
		return errs.New(errs.NotReady, it.Reason).WithAdvice(it.Advice)
	default:
		return errs.New(errs.PrecheckFailed, it.Reason).WithAdvice(it.Advice)
	}
}

// precheckSummary is AUTO-MAS's one log line: "ModAVD 开机前检查：目录路径通过（<根目录>）；组件通过（...）；...".
func precheckSummary(items []CheckItem) string {
	parts := make([]string, len(items))
	for k, it := range items {
		verdict := "未查"
		if it.OK != nil {
			verdict = "未通过"
			if *it.OK {
				verdict = "通过"
			}
		}
		parts[k] = fmt.Sprintf("%s%s（%s）", it.Title, verdict, it.Reason)
	}
	return "ModAVD 开机前检查：" + strings.Join(parts, "；")
}

func pathIsASCII(s string) bool {
	for k := 0; k < len(s); k++ {
		if s[k] >= 0x80 {
			return false
		}
	}
	return true
}

func pathItem(dir string) CheckItem {
	if pathIsASCII(dir) {
		return CheckItem{ID: "path", Title: "目录路径", OK: checkOK(true), Blocking: true, Reason: dir}
	}
	return CheckItem{
		ID: "path", Title: "目录路径", OK: checkOK(false), Blocking: true,
		Reason: fmt.Sprintf("模拟器目录路径里有中文等非英文字符（%s），模拟器在这类路径下不可靠", dir),
		Advice: "把模拟器目录放到不含中文的路径下",
	}
}

// portsItem is the root's own port plan (ModAVD/ModAVD#75), right after the path; only for a root whose mas-avd.json
// sets one (a portBase other than 20000, or one that is not valid), so a root without it checks as before. bad is
// root.CheckPorts: a boot refuses those ports, so the item blocks.
func portsItem(plan root.PortPlan, bad *errs.Error) (CheckItem, bool) {
	if bad == nil && plan.Base == root.DefaultPortBase {
		return CheckItem{}, false
	}
	it := CheckItem{ID: "ports", Title: "端口段", Blocking: true}
	if bad != nil {
		it.OK, it.Reason, it.Advice = checkOK(false), bad.Message, bad.Advice
	} else {
		it.OK, it.Reason = checkOK(true), fmt.Sprintf("%d–%d（mas-avd.json 的 portBase）", plan.Base, plan.Last())
	}
	return it, true
}

// requiredComponents are the components of the components item: required ones except the emulator, which has its
// own item (AUTO-MAS REQUIRED_COMPONENTS = platform tools, system image).
func requiredComponents(comps []root.ComponentStatus) []root.ComponentStatus {
	var out []root.ComponentStatus
	for _, c := range comps {
		if !c.Optional && c.ID != "emulator" {
			out = append(out, c)
		}
	}
	return out
}

func requiredMissing(comps []root.ComponentStatus) []string {
	var missing []string
	for _, c := range requiredComponents(comps) {
		if !c.Installed {
			missing = append(missing, c.Name)
		}
	}
	return missing
}

// missingFor is Root.Missing for an engine: every required component that is
// not installed. For the classic engine it is exactly Root.Missing().
func missingFor(r *root.Root, k engine.Kind) []string {
	var missing []string
	for _, c := range componentsFor(r, k) {
		if !c.Optional && !c.Installed {
			missing = append(missing, c.Name)
		}
	}
	return missing
}

// componentsFor is the component list the boot checks read for engine k, so
// prepareLaunch and precheckBeforeLaunch always judge the same engine. The
// classic engine keeps root.Components() exactly; the new engine's list (its
// launcher, the API 37 image) is root.EngineComponents.
func componentsFor(r *root.Root, k engine.Kind) []root.ComponentStatus {
	return r.EngineComponents(string(k))
}

// componentsItem: advice gives the advice for the missing names.
func componentsItem(comps []root.ComponentStatus, advice func(missing []string) string) CheckItem {
	required := requiredComponents(comps)
	missing := requiredMissing(comps)
	if len(missing) == 0 {
		names := make([]string, len(required))
		for k, c := range required {
			names[k] = c.Name
		}
		return CheckItem{ID: "components", Title: "组件", OK: checkOK(true), Blocking: true, Reason: strings.Join(names, "、")}
	}
	return CheckItem{
		ID: "components", Title: "组件", OK: checkOK(false), Blocking: true,
		Reason: "这个目录里缺少：" + strings.Join(missing, "、"),
		Advice: advice(missing),
	}
}

// ImageChoiceOf is the state of the two system images of r: the new engine counts when this host runs it (the same
// condition as the create form offering it) and its programs are in the package.
func ImageChoiceOf(r *root.Root) root.ImageChoice {
	spec, ok := engine.For(engine.Next)
	return r.ImageChoice(ok && engine.Offered(spec) && r.NextEngineAvailable())
}

// missingAdviceFor is the advice for one engine's missing components. A
// missing Android 14 image says it is no longer downloaded, with no fetch
// fallback for it; other missing parts keep their advice (the new engine's
// image is fetched with components fetch --engine next, its own files only
// come with the package).
func (m *Manager) missingAdviceFor(k engine.Kind, missing []string) string {
	// only Windows stopped downloading the Android 14 image; other hosts keep the advice they had
	if root.CurrentPlatform().Windows() && slices.Contains(missing, root.SystemImageName) {
		rest := slices.DeleteFunc(slices.Clone(missing), func(name string) bool { return name == root.SystemImageName })
		if len(rest) == 0 {
			return root.ClassicImageMissing
		}
		return root.ClassicImageMissing + "；" + m.missingAdviceFor(k, rest)
	}
	if e := m.Root.MissingErrorFor(string(k), missing); e != nil && e.Advice != "" {
		return e.Advice
	}
	if k == engine.Next {
		return root.NextFetchComponentsAdvice
	}
	return root.FetchAdvice()
}

// emulatorFacts is what emulatorItem judges.
type emulatorFacts struct {
	Present    bool          // the key files are there (any build)
	SelfBuilt  bool          // our own build (classic: root.SelfBuiltMark; next: the engine marker)
	Version    string        // Pkg.Revision, "" when unknown
	Shown      string        // the ModAVD version for people ("0.35.0"), "" when unknown
	Build      root.EmuBuild // Pkg.BuildId (mas-N or X.Y.Z); zero when unknown
	Next       bool          // the new engine's facts
	NotSelfBlt string        // why not our build, for the new engine ("" for classic)
}

// emulatorFactsFor is emulatorFacts for one engine: the classic engine reads
// sdk\emulator exactly as before, the new engine its own directory and marker.
func (m *Manager) emulatorFactsFor(k engine.Kind) emulatorFacts {
	if k == engine.Next {
		f := emulatorFacts{
			Next:    true,
			Present: m.Root.EmulatorPresentFor(root.NextEngineName),
			Version: m.Root.EmulatorVersionFor(root.NextEngineName),
			Shown:   m.Root.VersionTextFor(root.NextEngineName),
		}
		f.SelfBuilt, f.NotSelfBlt = m.Root.EmulatorSelfBuiltFor(root.NextEngineName)
		f.Build, _ = m.Root.EmulatorBuildFor(root.NextEngineName)
		return f
	}
	return m.emulatorFacts()
}

func (m *Manager) emulatorFacts() emulatorFacts {
	f := emulatorFacts{
		Present:   m.Root.EmulatorPresent(),
		SelfBuilt: m.Root.EmulatorSelfBuilt(),
		Version:   m.Root.EmulatorVersion(),
		Shown:     m.Root.VersionText(),
	}
	f.Build, _ = m.Root.EmulatorBuild()
	return f
}

// platformEmulatorItem keeps the Windows package contract unchanged. Other
// supported hosts each pin one official SDK emulator for the classic engine.
func platformEmulatorItem(f emulatorFacts) CheckItem {
	if root.CurrentPlatform().Linux() && f.Present && !f.SelfBuilt && !f.Next {
		item := CheckItem{ID: "emulator", Title: "模拟器版本", Blocking: true, OK: checkOK(root.OfficialEmulatorVersionSupported(f.Version)),
			Reason: fmt.Sprintf("官方 Linux x64 Emulator %s（实验性支持）", f.Version)}
		if !*item.OK {
			item.Reason = "当前官方 Emulator 版本尚未验证：" + f.Version
			item.Advice = root.LinuxSDKAdvice
		}
		return item
	}
	if root.CurrentPlatform().MirrorOS == "macos" && f.Present && !f.SelfBuilt {
		ok := root.OfficialEmulatorVersionSupported(f.Version)
		item := CheckItem{ID: "emulator", Title: "模拟器版本", OK: checkOK(ok), Blocking: true,
			Reason: fmt.Sprintf("官方 ARM64 Emulator %s", f.Version)}
		if !ok {
			item.Reason = "当前官方 Emulator 版本尚未验证：" + f.Version
			item.Advice = "macOS 当前支持官方 ARM64 Emulator 37.2.13 与 API35 arm64-v8a 镜像"
		}
		return item
	}
	return emulatorItem(f)
}

// emulatorItem: only the self-built emulator of the ModAVD package (user decision: Google's builds are not
// supported), and its build must be new enough. Blocking.
func emulatorItem(f emulatorFacts) CheckItem {
	const title = "模拟器版本"
	if !f.Present {
		if f.Next {
			return CheckItem{
				ID: "emulator", Title: title, OK: checkOK(false), Blocking: true,
				Reason: `这个目录里还没有新引擎（sdk\emulator\engine-next）`, Advice: root.NextPackageAdvice,
			}
		}
		return CheckItem{
			ID: "emulator", Title: title, OK: checkOK(false), Blocking: true,
			Reason: "这个目录里还没有 ModAVD 内测包", Advice: platformPackageAdvice(),
		}
	}
	version := f.Version
	if version == "" {
		version = "版本未知"
	}
	if !f.SelfBuilt {
		if f.Next {
			reason := fmt.Sprintf("这里的模拟器（%s）不是 ModAVD 内测包里的版本", version)
			if f.NotSelfBlt != "" {
				reason += "（" + f.NotSelfBlt + "）"
			}
			reason += "，只支持内测包"
			return CheckItem{
				ID: "emulator", Title: title, OK: checkOK(false), Blocking: true,
				Reason: reason, Advice: root.NextPackageAdvice,
			}
		}
		return CheckItem{
			ID: "emulator", Title: title, OK: checkOK(false), Blocking: true,
			Reason: fmt.Sprintf("这里的模拟器（%s）不是 ModAVD 内测包里的版本，只支持内测包", version),
			Advice: platformPackageAdvice(),
		}
	}
	if f.Build.AtLeast(root.MinEmulatorBuild) {
		if f.Next {
			return CheckItem{
				ID: "emulator", Title: title, OK: checkOK(true), Blocking: true,
				Reason: fmt.Sprintf("新引擎 %s（%s）", f.Shown, version),
			}
		}
		return CheckItem{
			ID: "emulator", Title: title, OK: checkOK(true), Blocking: true,
			Reason: fmt.Sprintf("内测包 %s（%s）", f.Shown, version),
		}
	}
	shown := f.Shown
	if shown == "" {
		shown = "未标版本号"
	}
	name := "内测包"
	if f.Next {
		name = "新引擎"
	}
	return CheckItem{
		ID: "emulator", Title: title, OK: checkOK(false), Blocking: true,
		Reason: fmt.Sprintf("%s版本过旧（%s）", name, shown),
		Advice: fmt.Sprintf("请把 ModAVD 更新到 %s 或更新的版本，实例和游戏数据不受影响", root.MinEmulatorBuild.VersionText()),
	}
}

// diskItem: free space of the volume holding <root>\avd (drive like `E:\`).
func diskItem(drive string, free uint64, err error) CheckItem {
	if err != nil {
		return CheckItem{ID: "disk", Title: "磁盘", OK: nil, Blocking: true, Reason: fmt.Sprintf("查不了 %s 的剩余空间: %v", drive, err)}
	}
	text := fmt.Sprintf("实例所在盘 %s 剩余 %.1f GB", drive, float64(free)/(1<<30))
	if free >= minFreeDiskGBToBoot<<30 {
		return CheckItem{ID: "disk", Title: "磁盘", OK: checkOK(true), Blocking: true, Reason: text}
	}
	return CheckItem{
		ID: "disk", Title: "磁盘", OK: checkOK(false), Blocking: true,
		Reason: fmt.Sprintf("%s，低于开机所需的 %d GB：数据盘随游戏写入增长，盘写满时实例数据会损坏", text, minFreeDiskGBToBoot),
		Advice: fmt.Sprintf("清理 %s 的空间，或把 ModAVD 根目录放到空间更大的盘", drive),
	}
}

// launchDiskItem is called only on a cold launch with the instance's start
// lock held. Reclaim a verified interrupted Next copy before testing the
// unchanged host-space floor; standalone health checks remain read-only.
// A verified abandoned host copy can consume launch space even when KernelSU
// is disabled for this boot. The actual resize still has its own KernelSU gate.
func (m *Manager) launchDiskItem(in *avd.Instance, spec engine.Spec) CheckItem {
	if spec.Kind == engine.Next && spec.Disk.Grow && in.NextPlay() {
		if err := m.clearInterruptedNextGrow(in, spec); err != nil {
			m.Log.Warnf("实例 %d 开机前无法清理扩容临时副本，未动原盘: %v", in.Index, err)
		}
	}
	return m.diskItemNow()
}

func (m *Manager) diskItemNow() CheckItem {
	target := diskExistingAncestor(m.Root.AvdHome())
	drive := diskDrive(target)
	free, err := hostDiskFree(target)
	return diskItem(drive, free, err)
}

// diskExistingAncestor is path or its nearest existing parent.
func diskExistingAncestor(path string) string {
	cur := filepath.Clean(path)
	for !fileOrDirExists(cur) {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return cur
}

// diskDrive is the volume root of path (`E:\`, `\\server\share\`), like Python's Path.anchor; path itself when it has
// no volume.
func diskDrive(path string) string {
	if v := filepath.VolumeName(path); v != "" {
		return v + `\`
	}
	return path
}

// ---- hardware virtualization -------------------------------------------------------------------------------------

type accelResult struct {
	OK     bool
	Detail string
}

var accelCache = struct {
	sync.Mutex
	m map[string]accelCacheEntry
}{m: map[string]accelCacheEntry{}}

type accelCacheEntry struct {
	at  time.Time
	res accelResult
}

func (m *Manager) accelerationItem(ctx context.Context, useCache bool, k engine.Kind) CheckItem {
	return m.accelerationCheckItem(ctx, useCache, k, false)
}

func (m *Manager) accelerationCheckItem(ctx context.Context, useCache bool, k engine.Kind, engineScoped bool) CheckItem {
	spec, _ := engine.For(k)
	exe := m.accelCheckExe(spec)
	if !fileOrDirExists(exe) {
		if spec.AccelCheck.Exe != spec.Launcher {
			// A probe that is its own program (the new engine's
			// emulator-check.exe) missing is an incomplete package, not a
			// hardware virtualization problem.
			return CheckItem{
				ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(false), Blocking: true,
				Reason: fmt.Sprintf("%s目录里没有 %s，包不完整", spec.Name, spec.AccelCheck.Exe),
				Advice: root.NextPackageAdvice,
			}
		}
		return CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: nil, Blocking: true, Reason: "模拟器组件还没装好，装好后再检查"}
	}
	res := m.checkAcceleration(ctx, useCache, k)
	summary := accelSummary(res.Detail)
	m.Log.Debugf("-accel-check 输出: %s", summary)
	if engineScoped {
		return accelItemForEngine(res, summary, true)
	}
	return accelItem(res, summary)
}

// accelCheckExe is spec's probe program: <sdk>\emulator\<Dir>\<Exe>.
func (m *Manager) accelCheckExe(spec engine.Spec) string {
	return filepath.Join(m.Root.RuntimeSDK(), "emulator", spec.Dir, spec.AccelCheck.Exe)
}

func accelItem(res accelResult, summary string) CheckItem {
	return accelItemForEngine(res, summary, false)
}

func accelItemForEngine(res accelResult, summary string, engineScoped bool) CheckItem {
	if res.OK {
		return CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(true), Blocking: true, Reason: accelOKText(summary)}
	}
	summary = accelFailureSummary(res.Detail, summary)
	if summary == "" {
		summary = "无输出"
	}
	backend, advice := "Windows 虚拟机监控程序平台", accelAdvice
	if root.CurrentPlatform().Linux() {
		backend, advice = "KVM", "请确认已启用 KVM 且当前用户可以读写 /dev/kvm，再运行 emulator -accel-check"
	}
	if runtime.GOOS == "darwin" {
		backend = "Hypervisor.framework"
		advice = "请在 Apple Silicon Mac 本机运行 macos-arm64 版 ModAVD，确认模拟器带 com.apple.security.hypervisor 签名权限；用 emulator -accel-check 检查 HVF"
	}
	reason := fmt.Sprintf("硬件虚拟化（%s）不可用，ModAVD 无法启动（检查结果：%s）", backend, summary)
	if engineScoped {
		reason = fmt.Sprintf("硬件虚拟化（%s）不可用（检查结果：%s）", backend, summary)
	}
	return CheckItem{
		ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(false), Blocking: true,
		Reason: reason, Advice: advice,
	}
}

// accelCommandContext builds the probe's command; tests replace it with a
// stand-in process so no emulator is started.
var accelCommandContext = exec.CommandContext

// checkAcceleration is the engine's acceleration probe (the classic launcher's -accel-check, AUTO-MAS
// check_acceleration; the new engine's emulator-check.exe accel), cached per root and engine for 120 s: it runs before
// every boot, but several boots within seconds need not start it again.
func (m *Manager) checkAcceleration(ctx context.Context, useCache bool, k engine.Kind) accelResult {
	key := strings.ToLower(m.Root.Dir)
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		// Paths can be case sensitive; different roots must not share a result.
		key = m.Root.Dir
	}
	if k == engine.Next {
		// The same root can have both engines: their launchers give different results.
		key += "|" + root.NextEngineName
	}
	if useCache {
		accelCache.Lock()
		e, ok := accelCache.m[key]
		accelCache.Unlock()
		if ok && time.Since(e.at) < accelCacheFor {
			return e.res
		}
	}
	cctx, cancel := context.WithTimeout(ctx, accelCheckTimeout)
	defer cancel()
	spec, _ := engine.For(k)
	exe := m.accelCheckExe(spec)
	cmd := accelCommandContext(cctx, exe, spec.AccelCheck.Args...)
	cmd.Env = m.ADB.Env()
	// Like the boot itself (launch.go): our working directory may be anywhere, the emulator's own is always there.
	cmd.Dir = filepath.Dir(exe)
	host.HideConsoleCmd(cmd)
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	text := adb.DecodeOutput(out.Bytes())
	var res accelResult
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		res = parseAccelProbe(0, text, spec.AccelCheck.Code)
	case ctx.Err() != nil:
		// The caller gave up: not a result, not cached.
		return accelResult{OK: false, Detail: "已取消"}
	case cctx.Err() != nil:
		res = accelResult{OK: false, Detail: fmt.Sprintf("-accel-check 超时（%.0f 秒）", accelCheckTimeout.Seconds())}
	case errors.As(err, &exitErr):
		res = parseAccelProbe(exitErr.ExitCode(), text, spec.AccelCheck.Code)
	default:
		res = accelResult{OK: false, Detail: err.Error()}
	}
	accelCache.Lock()
	accelCache.m[key] = accelCacheEntry{at: time.Now(), res: res}
	accelCache.Unlock()
	return res
}

// ProbeHVF prints an OS version rather than "usable". Accept its known success
// line only alongside a successful process exit; keep the Windows parser intact.
var hvfNameVersion = regexp.MustCompile(`(?m)^Hypervisor\.Framework OS X Version ([0-9]+\.[0-9]+(?:\.[0-9]+)?)[\t ]*\r?$`)

var kvmUsable = regexp.MustCompile(`(?mi)^KVM(?:[[:blank:]]*\([^\r\n]*\))?[[:blank:]]+is installed and usable\.?[[:blank:]]*\r?$`)

func parseAccelCheck(code int, output string) accelResult {
	text := strings.TrimSpace(output)
	ready := strings.Contains(strings.ToLower(text), "usable")
	if root.CurrentPlatform().Linux() {
		// The launcher may exit zero while the framed check reports failure.
		n, framed := accelFrameCode(text)
		ready = kvmUsable.MatchString(text) && (!framed || n == 0)
	}
	if runtime.GOOS == "darwin" {
		ready = root.CurrentPlatform().GuestABI == "arm64-v8a" && hvfNameVersion.MatchString(text)
	}
	return accelResult{OK: code == 0 && ready, Detail: text}
}

// parseAccelProbe is parseAccelCheck plus, with checkCode, the framed return
// code: a non-zero number between `accel:` and `accel` is a failure even when
// the explanation says usable. The classic engine keeps parseAccelCheck's
// reading (checkCode false), unchanged.
func parseAccelProbe(code int, output string, checkCode bool) accelResult {
	res := parseAccelCheck(code, output)
	if checkCode {
		if n, ok := accelFrameCode(output); ok && n != 0 {
			res.OK = false
		}
	}
	return res
}

// AccelerationProbeOK reports the same acceleration result as the boot check.
func AccelerationProbeOK(code int, output string, checkCode bool) bool {
	return parseAccelProbe(code, output, checkCode).OK
}

// accelFrameCode is the return code inside a framed probe output (`accel:`, the
// code, the explanation, `accel`).
func accelFrameCode(output string) (int, bool) {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != "accel:" {
			continue
		}
		for _, next := range lines[i+1:] {
			if t := strings.TrimSpace(next); t != "" {
				n, err := strconv.Atoi(t)
				return n, err == nil
			}
		}
		return 0, false
	}
	return 0, false
}

// hasAccelFrame reports whether detail is a framed probe output: a line
// `accel:` and, after it, a line `accel`.
func hasAccelFrame(detail string) bool {
	opened := false
	for _, line := range strings.Split(strings.ReplaceAll(detail, "\r\n", "\n"), "\n") {
		switch strings.TrimSpace(line) {
		case "accel:":
			opened = true
		case "accel":
			if opened {
				return true
			}
		}
	}
	return false
}

// accelSummaryLimit is how much of an unframed probe output is kept: the
// launcher's welcome banner is long and buries the reason.
const accelSummaryLimit = 240

// accelFailureSummary shortens a failed probe's summary when its output has no
// frame: only the lines starting with ERROR (with none, the last non-empty
// line), cut to accelSummaryLimit runes. A framed output keeps summary as it
// was, so the classic engine's normal output reads exactly as before.
func accelFailureSummary(detail, summary string) string {
	if hasAccelFrame(detail) {
		return summary
	}
	var keep []string
	for _, line := range strings.Split(strings.ReplaceAll(detail, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "ERROR") {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		lines := strings.Split(strings.ReplaceAll(detail, "\r\n", "\n"), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if t := strings.TrimSpace(lines[i]); t != "" {
				keep = []string{t}
				break
			}
		}
	}
	if len(keep) == 0 {
		return summary
	}
	return cutRunes(strings.Join(keep, " "), accelSummaryLimit)
}

// accelSummary drops the frame lines of the -accel-check output ("accel:", the return code, "accel") and keeps the
// explanation (AUTO-MAS _accel_summary).
func accelSummary(detail string) string {
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(detail, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || t == "accel" || t == "accel:" || accelDigitsOnly(strings.TrimLeft(t, "-")) {
			continue
		}
		lines = append(lines, t)
	}
	if len(lines) == 0 {
		return strings.TrimSpace(detail)
	}
	return strings.Join(lines, " ")
}

func accelDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for k := 0; k < len(s); k++ {
		if s[k] < '0' || s[k] > '9' {
			return false
		}
	}
	return true
}

var accelNameVersion = regexp.MustCompile(`(\w+)\s*\(([\d.]+)\)`)

// accelOKText: "WHPX(10.0.26200) is installed and usable." -> "可用（WHPX 10.0.26200）"; just "可用" when the name and
// version cannot be found.
func accelOKText(summary string) string {
	if runtime.GOOS == "darwin" {
		if mm := hvfNameVersion.FindStringSubmatch(summary); mm != nil {
			return fmt.Sprintf("可用（HVF；macOS %s）", mm[1])
		}
	}
	if mm := accelNameVersion.FindStringSubmatch(summary); mm != nil {
		return fmt.Sprintf("可用（%s %s）", mm[1], mm[2])
	}
	return "可用"
}

func platformPackageAdvice() string {
	if root.CurrentPlatform().Linux() {
		return root.LinuxSDKAdvice
	}
	if runtime.GOOS == "darwin" {
		return "请把 ModAVD 的 macos-arm64 内测包解压到这个目录（解压后应有 sdk/emulator）"
	}
	return testPackageAdvice
}
