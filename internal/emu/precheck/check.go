package precheck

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
	"os"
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
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const (
	accelAdvice = "先在 BIOS/UEFI 里打开 VT-x/SVM，再在「启用或关闭 Windows 功能」里勾选" +
		"「Windows 虚拟机监控程序平台」，然后重启"
	vulkanAdvice         = "请到显卡厂商官网下载并安装最新驱动，然后重启电脑"
	classicPackageAdvice = "安卓 14 实例要用经典引擎，0.56.1 起的整包不带它：先按 " +
		"https://modavd.github.io/guide/upgrade#manual 手动换成 0.56.0 整包，再在管理器里更新"

	accelCheckTimeout  = 60 * time.Second
	vulkanProbeTimeout = 30 * time.Second

	// How long a result of the same check is reused within one process (MCP server): AUTO-MAS
	// _ACCEL_CACHE_SECONDS, VULKAN_PROBE_CACHE_SECONDS, VULKAN_PROBE_TIMEOUT_CACHE_SECONDS.
	accelCacheFor         = 120 * time.Second
	vulkanCacheFor        = 600 * time.Second
	vulkanTimeoutCacheFor = 60 * time.Second
)

// Checker runs read-only host and component checks on one ModAVD root.
type Checker struct {
	Root          *root.Root
	Log           *logx.Logger
	Env           func() []string
	RootInfo      func() contract.RootInfo
	EngineOptions func() []contract.EngineOption
	DiskFree      func(string) (uint64, error)
}

// hostBootOptions reads what Windows was started with (a variable so tests can give their own).
var hostBootOptions = host.ReadBootOptions

func (c *Checker) log() *logx.Logger {
	if c.Log != nil {
		return c.Log
	}
	return logx.Nop()
}

func (c *Checker) diskFree(path string) (uint64, error) {
	probe := c.DiskFree
	if probe == nil {
		probe = host.DiskFree
	}
	free, err := probe(path)
	if err != nil {
		c.log().Infof("disk free %s: %v", path, err)
	}
	return free, err
}

func (c *Checker) rootInfo() contract.RootInfo {
	if c.RootInfo != nil {
		return c.RootInfo()
	}
	return contract.RootInfo{}
}

func (c *Checker) engineOptions() []contract.EngineOption {
	if c.EngineOptions != nil {
		return c.EngineOptions()
	}
	return nil
}

// Check runs all host checks (path, components, emulator, acceleration, vulkan, disk).
func (c *Checker) Check(ctx context.Context, opt CheckOptions) (*CheckResult, error) {
	// The check panel reflects requirements for new Next instances and any existing Classic instances.
	// Keep the separate per-engine boot checks, especially when only one engine is ready.
	nextOnly := engine.NextOnlyHost()
	showEngines := nextOnly || len(c.engineOptions()) > 0
	needClassic, hasNext, knownMixed := false, false, false
	if showEngines && !nextOnly {
		needClassic, hasNext, knownMixed = c.instanceEngines()
	}
	// A single-engine folder checks its own requirements (or Next for the
	// first create on Windows). A verified mixed folder can boot if either
	// of its existing engines passes. The engine gates are always separate.
	nextRequired := showEngines && (hasNext || !needClassic)
	classicOnly := showEngines && !nextRequired
	mixed := showEngines && needClassic && hasNext
	classicRows := c.Root.Components()
	nextRows := ComponentsFor(c.Root, engine.Next)
	comps := checkComponentRows(classicRows, nextRows, showEngines, needClassic)

	// The slow ones (a child process each) run side by side, like AUTO-MAS run_prechecks.
	// The acceleration probe is per engine (its own launcher, its own cache entry, as
	// in BeforeLaunch): the classic result is the check's own item, and when
	// another engine is offered it is probed too, so neither engine's result decides
	// for the other.
	var accel, nextAccel, vulkan CheckItem
	var wg sync.WaitGroup
	if !nextOnly {
		wg.Go(func() { accel = c.accelerationCheckItem(ctx, !opt.Refresh, engine.Classic, mixed) })
	}
	if showEngines {
		wg.Go(func() { nextAccel = c.accelerationCheckItem(ctx, !opt.Refresh, engine.Next, mixed || classicOnly) })
	}
	wg.Go(func() { vulkan = c.graphicsItem(ctx, !opt.Refresh) })
	wg.Wait()
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}

	classicEmulator := platformEmulatorItem(c.emulatorFacts())
	var nextFacts EmulatorFacts
	var nextEmulator CheckItem
	if showEngines {
		nextFacts = c.EmulatorFactsFor(engine.Next)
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
		componentCheck = ComponentsItem(classicRows, func(missing []string) string { return c.MissingAdviceFor(engine.Classic, missing) })
		missing := requiredMissing(nextRows)
		// The ordinary component check leaves the emulator to its own
		// blocking item. In a Classic-only root the missing Next package
		// instead belongs in the same nonblocking hint as other missing files.
		if !nextFacts.Present {
			missing = append(missing, root.EmulatorName)
		}
		if len(missing) > 0 {
			newInstance = &CheckItem{ID: "new-instance", Title: "新建实例", OK: checkOK(false), Blocking: false,
				Reason: "新建实例还缺：" + strings.Join(missing, "、"), Advice: c.MissingAdviceFor(engine.Next, missing)}
		}
	case showEngines:
		componentCheck = ComponentsItem(comps, func(missing []string) string { return c.MissingAdviceFor(engine.Next, missing) })
	default:
		componentCheck = ComponentsItem(comps, func(missing []string) string { return c.MissingAdviceFor(engine.Classic, missing) })
	}
	if mixed {
		hostEmulator.Title, hostAccel.Title = "新引擎模拟器版本", "新引擎硬件虚拟化"
	}
	items := []CheckItem{pathItem(c.Root.Dir), componentCheck, hostEmulator, hostAccel}
	if mixed {
		classicEmulator.ID, classicEmulator.Title = "emulator-classic", "经典引擎模拟器版本"
		classicAccel := accel
		classicAccel.ID, classicAccel.Title = "acceleration-classic", "经典引擎硬件虚拟化"
		items = append(items, classicEmulator, classicAccel)
	}
	items = append(items, vulkan, c.DiskItemNow())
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
	items = append(items, c.platformCheckItems(false)...)
	if it, ok := portsItem(c.Root.Ports(), c.Root.CheckPorts()); ok {
		items = append(items[:1], append([]CheckItem{it}, items[1:]...)...)
	}
	res := &CheckResult{RootInfo: c.rootInfo(), Ready: true, Items: items, Components: ComponentStatuses(comps)}
	if showEngines {
		// Explicitly distinguish this direct list of required rows from the older either-image view.
		res.SystemImage = &SystemImageInfo{Choice: false, SatisfiedBy: []string{}, Images: []SystemImageState{}}
		for _, comp := range comps {
			kind := ""
			switch comp.ID {
			case "system-image":
				kind = root.NextEngineName
			case "classic-system-image":
				kind = root.ClassicEngineName
			}
			if kind != "" {
				res.SystemImage.Images = append(res.SystemImage.Images, SystemImageState{Kind: kind, Name: comp.Name, Installed: comp.Installed})
				if comp.Installed {
					res.SystemImage.SatisfiedBy = append(res.SystemImage.SatisfiedBy, kind)
				}
			}
		}
	}
	if _, failed := FirstBlockingFailure(items); failed {
		res.Ready = false
	}
	// The page judges each instance by its engine: the engine entries are there
	// whenever the create form can offer one.
	if res.PreviewEngines {
		res.EngineChecks = c.EngineChecks(items, map[engine.Kind]CheckItem{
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
func (c *Checker) instanceEngines() (needClassic, next, knownMixed bool) {
	instances, err := avd.List(c.Root)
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
		for _, comp := range classic {
			if comp.ID == "system-image" {
				comp.ID = "classic-system-image"
				out = append(out, comp)
			}
		}
	}
	return out
}

// EngineChecks is each engine's boot gate for the page, next to the root's one
// check: the common items (path, ports, disk …) plus that engine's components,
// emulator and acceleration, judged as a boot of it would be. accel is each
// engine's own acceleration item, from the same per-engine probe and cache as
// BeforeLaunch, so one launcher's failure never blocks the other engine.
// Each existing instance has its own boot verdict; the other engine's
// failures and new-instance notices are not common requirements.
func (c *Checker) EngineChecks(items []CheckItem, accel map[engine.Kind]CheckItem) []EngineCheck {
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
		if k == engine.Classic && engine.NextOnlyHost() {
			continue
		}
		comps := ComponentsFor(c.Root, k)
		own := make([]CheckItem, 0, len(common)+1)
		own = append(own, common...)
		if it, ok := accel[k]; ok {
			own = append(own, it)
		}
		out = append(out, engineCheck(k, comps, platformEmulatorItem(c.EmulatorFactsFor(k)), own,
			func(missing []string) string { return c.MissingAdviceFor(k, missing) }))
	}
	return out
}

// engineCheck is one engine's boot gate: the common items, its components and its emulator.
func engineCheck(k engine.Kind, comps []root.ComponentStatus, emuItem CheckItem, common []CheckItem,
	advice func([]string) string) EngineCheck {
	e := EngineCheck{Kind: string(k), Ready: true, Missing: missingComponentIDs(comps)}
	items := make([]CheckItem, 0, len(common)+2)
	items = append(items, common...)
	items = append(items, ComponentsItem(comps, advice), emuItem)
	if _, failed := FirstBlockingFailure(items); failed {
		e.Ready = false
	}
	return e
}

// missingComponentIDs names the required components that are not installed, in the
// engine's table order.
func missingComponentIDs(comps []root.ComponentStatus) []string {
	var ids []string
	for _, comp := range comps {
		if !comp.Optional && !comp.Installed {
			ids = append(ids, comp.ID)
		}
	}
	return ids
}

// BeforeLaunch runs the blocking checks before a boot (path, components, emulator, acceleration, disk),
// returning errs.PrecheckFailed / errs.NotReady for the first failing one; vulkan and clock only warn. Order and messages as
// AUTO-MAS check_before_launch. Host memory is not checked: the page file makes up for physical memory, so only the
// emulator knows whether it gets the instance's memory, and a boot that does not is reported as such (bootOutOfMemory).
//
// k is the engine of the instance about to boot: the component check reads the same engine as prepareLaunch.
func (c *Checker) BeforeLaunch(ctx context.Context, k engine.Kind, launchDisk func() CheckItem) error {
	comps := ComponentsFor(c.Root, k)
	items := []CheckItem{
		pathItem(c.Root.Dir),
		ComponentsItem(comps, func(missing []string) string { return c.MissingAdviceFor(k, missing) }),
		platformEmulatorItem(c.EmulatorFactsFor(k)),
	}
	graphics, stopGraphics := launchGraphics(ctx, k, items, c.graphicsItem)
	defer stopGraphics()
	items = append(items, c.accelerationItem(ctx, true, k))
	if err := contract.CtxErr(ctx); err != nil {
		return err
	}
	items = append(items, launchDisk())
	items = append(items, c.platformCheckItems(true)...)
	if err := contract.CtxErr(ctx); err != nil {
		return err
	}
	// Components that are not installed (ok == nil) are stopped by the components item first; only clear failures
	// stop the boot.
	if bad, failed := FirstBlockingFailure(items); failed {
		return precheckError(bad, func() error {
			// MissingError returns *errs.Error: keep a nil pointer from becoming a non-nil error.
			if e := c.Root.MissingErrorFor(string(k), requiredMissing(comps)); e != nil {
				return e
			}
			return nil
		})
	}
	vulkan := graphics()
	if err := contract.CtxErr(ctx); err != nil {
		return err
	}
	if vulkan.OK != nil && !*vulkan.OK {
		c.log().Warnf("ModAVD 开机前检查：%s", itemMessage(vulkan))
	}
	for _, it := range items {
		if it.ID == "clock" {
			c.log().Warnf("ModAVD 开机前检查：%s", itemMessage(it))
		}
	}
	items = append(items, vulkan)
	c.log().Infof("%s", precheckSummary(items))
	return nil
}

// Windows Next runs two independent child probes, as in Check. Keep Vulkan
// advisory: only consume its result after all blocking checks have passed.
// An early return must cancel and reap the child before releasing the boot lock.
func launchGraphics(ctx context.Context, k engine.Kind, items []CheckItem, probe func(context.Context, bool) CheckItem) (func() CheckItem, context.CancelFunc) {
	if _, failed := FirstBlockingFailure(items); failed || k.Runtime().Process != engine.WindowsNextProcess || ctx.Err() != nil {
		return func() CheckItem { return probe(ctx, true) }, func() {}
	}
	child, cancel := context.WithCancel(ctx)
	var result CheckItem
	var wg sync.WaitGroup
	wg.Go(func() { result = probe(child, true) })
	wait := func() CheckItem {
		wg.Wait()
		return result
	}
	stop := func() {
		cancel()
		wg.Wait()
	}
	return wait, stop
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

// FirstBlockingFailure is the first blocking failure. On macOS and Linux an unknown
// blocking result also prevents readiness; a failed host query is no approval
// to boot. The existing Windows treatment of unknown results is preserved.
func FirstBlockingFailure(items []CheckItem) (CheckItem, bool) {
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
		err := errs.New(errs.PrecheckFailed, it.Reason).WithAdvice(it.Advice)
		switch it.ID {
		case "path":
			return errs.WithBootResult(err, errs.BootResultPrecheckPath)
		case "acceleration":
			return errs.WithBootResult(err, errs.BootResultPrecheckAcceleration)
		case "disk":
			return errs.WithBootResult(err, errs.BootResultPrecheckDisk)
		}
		return err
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
		Advice: "请退出 ModAVD，把整个 ModAVD 文件夹移到只含英文字符的路径",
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
	for _, comp := range comps {
		if !comp.Optional && comp.ID != "emulator" {
			out = append(out, comp)
		}
	}
	return out
}

func requiredMissing(comps []root.ComponentStatus) []string {
	var missing []string
	for _, comp := range requiredComponents(comps) {
		if !comp.Installed {
			missing = append(missing, comp.Name)
		}
	}
	return missing
}

// MissingFor is Root.Missing for an engine: every required component that is
// not installed. For the classic engine it is exactly Root.Missing().
func MissingFor(r *root.Root, k engine.Kind) []string {
	var missing []string
	for _, comp := range ComponentsFor(r, k) {
		if !comp.Optional && !comp.Installed {
			missing = append(missing, comp.Name)
		}
	}
	return missing
}

// ComponentsFor is the component list the boot checks read for engine k, so
// prepareLaunch and BeforeLaunch always judge the same engine. The
// classic engine keeps root.Components() exactly; the new engine's list (its
// launcher, the API 37 image) is root.EngineComponents.
func ComponentsFor(r *root.Root, k engine.Kind) []root.ComponentStatus {
	return r.EngineComponents(string(k))
}

// ComponentsItem: advice gives the advice for the missing names.
func ComponentsItem(comps []root.ComponentStatus, advice func(missing []string) string) CheckItem {
	required := requiredComponents(comps)
	missing := requiredMissing(comps)
	if len(missing) == 0 {
		names := make([]string, len(required))
		for k, comp := range required {
			names[k] = comp.Name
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

// MissingAdviceFor is the advice for one engine's missing components. A
// missing Android 14 image says it is no longer downloaded, with no fetch
// fallback for it; other missing parts keep their advice (the new engine's
// image is fetched with components fetch --engine next, its own files only
// come with the package).
func (c *Checker) MissingAdviceFor(k engine.Kind, missing []string) string {
	// only Windows stopped downloading the Android 14 image; other hosts keep the advice they had
	if root.CurrentPlatform().Windows() && slices.Contains(missing, root.SystemImageName) {
		rest := slices.DeleteFunc(slices.Clone(missing), func(name string) bool { return name == root.SystemImageName })
		if len(rest) == 0 {
			return root.ClassicImageMissing
		}
		return root.ClassicImageMissing + "；" + c.MissingAdviceFor(k, rest)
	}
	if e := c.Root.MissingErrorFor(string(k), missing); e != nil && e.Advice != "" {
		return e.Advice
	}
	if k == engine.Next {
		return root.NextFetchComponentsAdvice
	}
	return root.FetchAdvice()
}

// EmulatorFacts is what emulatorItem judges.
type EmulatorFacts struct {
	Present    bool          // the key files are there (any build)
	SelfBuilt  bool          // our own build (classic: root.SelfBuiltMark; next: the engine marker)
	Version    string        // Pkg.Revision, "" when unknown
	Shown      string        // the ModAVD version for people ("0.35.0"), "" when unknown
	Build      root.EmuBuild // Pkg.BuildId (mas-N or X.Y.Z); zero when unknown
	Next       bool          // the new engine's facts
	NotSelfBlt string        // why not our build, for the new engine ("" for classic)
	Missing    []string      // programs gone from an installed new engine; empty when it was never installed
}

// EmulatorFactsFor is EmulatorFacts for one engine: the classic engine reads
// sdk\emulator exactly as before, the new engine its own directory and marker.
func (c *Checker) EmulatorFactsFor(k engine.Kind) EmulatorFacts {
	if k.Runtime().Setup == engine.SetupStock {
		return EmulatorFacts{Next: true, Present: c.Root.StockPreviewReady(), Version: c.Root.EmulatorVersionFor(root.NextEngineName)}
	}
	if k.Runtime().Launch == engine.LaunchPackage {
		f := EmulatorFacts{
			Next:    true,
			Present: c.Root.EmulatorPresentFor(root.NextEngineName),
			Version: c.Root.EmulatorVersionFor(root.NextEngineName),
			Shown:   c.Root.VersionTextFor(root.NextEngineName),
		}
		if !f.Present {
			f.Missing = c.Root.MissingNextFiles()
		}
		f.SelfBuilt, f.NotSelfBlt = c.Root.EmulatorSelfBuiltFor(root.NextEngineName)
		f.Build, _ = c.Root.EmulatorBuildFor(root.NextEngineName)
		return f
	}
	return c.emulatorFacts()
}

func (c *Checker) emulatorFacts() EmulatorFacts {
	f := EmulatorFacts{
		Present:   c.Root.EmulatorPresent(),
		SelfBuilt: c.Root.EmulatorSelfBuilt(),
		Version:   c.Root.EmulatorVersion(),
		Shown:     c.Root.VersionText(),
	}
	f.Build, _ = c.Root.EmulatorBuild()
	return f
}

// PlatformEmulatorItem selects the engine check for the host process model.
func PlatformEmulatorItem(f EmulatorFacts) CheckItem {
	return platformEmulatorItem(f)
}

func platformEmulatorItem(f EmulatorFacts) CheckItem {
	process := engine.Next.Runtime().Process
	if process == engine.LinuxNextProcess && f.Next {
		item := CheckItem{ID: "emulator", Title: "模拟器版本", Blocking: true, OK: checkOK(f.Present),
			Reason: "Android Emulator Preview " + f.Version}
		if !f.Present {
			item.Reason = "当前安装中未找到可用的 Linux 新引擎"
			item.Advice = root.LinuxSDKAdvice
		}
		return item
	}
	if process == engine.LinuxNextProcess && f.Present && !f.SelfBuilt && !f.Next {
		item := CheckItem{ID: "emulator", Title: "模拟器版本", Blocking: true, OK: checkOK(root.OfficialEmulatorVersionSupported(f.Version)),
			Reason: fmt.Sprintf("官方 Linux x64 Emulator %s（实验性支持）", f.Version)}
		if !*item.OK {
			item.Reason = "当前官方 Emulator 版本尚未验证：" + f.Version
			item.Advice = root.LinuxSDKAdvice
		}
		return item
	}
	if process == engine.DarwinNextProcess {
		if f.Next {
			return macPreviewItem(f)
		}
		if !f.Present || f.SelfBuilt {
			return emulatorItem(f)
		}
		ok := root.OfficialEmulatorVersionSupported(f.Version)
		item := CheckItem{ID: "emulator", Title: "模拟器版本", OK: checkOK(ok), Blocking: true,
			Reason: fmt.Sprintf("官方 ARM64 Emulator %s", f.Version)}
		if !ok {
			item.Reason = "当前官方 Emulator 版本尚未验证：" + f.Version
			item.Advice = root.MacOSSDKToolsAdvice
		}
		return item
	}
	return emulatorItem(f)
}

// emulatorItem: only the self-built emulator of the ModAVD package (user decision: Google's builds are not
// supported), and its build must be new enough. Blocking.
func emulatorItem(f EmulatorFacts) CheckItem {
	const title = "模拟器版本"
	if !f.Present {
		if f.Next && len(f.Missing) > 0 {
			return CheckItem{
				ID: "emulator", Title: title, OK: checkOK(false), Blocking: true,
				Reason: fmt.Sprintf("新引擎缺少文件：%s", strings.Join(f.Missing, "、")), Advice: root.NextRepairAdvice,
			}
		}
		if f.Next {
			return CheckItem{
				ID: "emulator", Title: title, OK: checkOK(false), Blocking: true,
				Reason: "这套 ModAVD 未安装新引擎", Advice: root.NextPackageAdvice,
			}
		}
		return CheckItem{
			ID: "emulator", Title: title, OK: checkOK(false), Blocking: true,
			Reason: "这个目录里没有安卓 14 实例要用的经典引擎", Advice: platformPackageAdvice(),
		}
	}
	version := f.Version
	if version == "" {
		version = "版本未知"
	}
	if !f.SelfBuilt {
		if f.Next {
			reason := fmt.Sprintf("这里的模拟器（%s）不是 ModAVD 整包里的版本", version)
			if f.NotSelfBlt != "" {
				reason += "（" + f.NotSelfBlt + "）"
			}
			reason += "，只支持整包自带的模拟器"
			return CheckItem{
				ID: "emulator", Title: title, OK: checkOK(false), Blocking: true,
				Reason: reason, Advice: root.NextPackageAdvice,
			}
		}
		return CheckItem{
			ID: "emulator", Title: title, OK: checkOK(false), Blocking: true,
			Reason: fmt.Sprintf("这里的模拟器（%s）不是 ModAVD 整包里的版本，只支持整包自带的模拟器", version),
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
			Reason: fmt.Sprintf("经典引擎 %s（%s）", f.Shown, version),
		}
	}
	shown := f.Shown
	if shown == "" {
		shown = "未标版本号"
	}
	name := "经典引擎"
	if f.Next {
		name = "新引擎"
	}
	return CheckItem{
		ID: "emulator", Title: title, OK: checkOK(false), Blocking: true,
		Reason: fmt.Sprintf("%s版本过旧（%s）", name, shown),
		Advice: fmt.Sprintf("请把 ModAVD 更新到 %s 或更新的版本，实例和游戏数据不受影响", root.MinEmulatorBuild.VersionText()),
	}
}

// DiskItem checks the free space of the volume holding <root>\avd (drive like `E:\`).
func DiskItem(drive string, free uint64, err error) CheckItem {
	if err != nil {
		return CheckItem{ID: "disk", Title: "磁盘", OK: nil, Blocking: true, Reason: fmt.Sprintf("无法读取 %s 的可用磁盘空间", drive)}
	}
	text := fmt.Sprintf("实例所在盘 %s 剩余 %.1f GB", drive, float64(free)/(1<<30))
	if free >= MinFreeDiskGBToBoot<<30 {
		return CheckItem{ID: "disk", Title: "磁盘", OK: checkOK(true), Blocking: true, Reason: text}
	}
	return CheckItem{
		ID: "disk", Title: "磁盘", OK: checkOK(false), Blocking: true,
		Reason: fmt.Sprintf("%s，低于开机所需的 %d GB：数据盘随游戏写入增长，盘写满时实例数据会损坏", text, MinFreeDiskGBToBoot),
		Advice: fmt.Sprintf("清理 %s 的空间，或把 ModAVD 根目录放到空间更大的盘", drive),
	}
}

// DiskItemNow checks the current free space of the volume holding <root>\avd.
func (c *Checker) DiskItemNow() CheckItem {
	target := DiskExistingAncestor(c.Root.AvdHome())
	drive := DiskDrive(target)
	free, err := c.diskFree(target)
	it := DiskItem(drive, free, err)
	// A storage record pins its instance to this bundle's absolute path.
	// Even an offline disk must not prompt the user to move the bundle.
	if it.OK != nil && !*it.OK {
		for i := 0; i <= root.MaxIndex; i++ {
			if root.ValidIndex(i) && fileOrDirExists(c.Root.StorageRecord(i)) {
				it.Advice = fmt.Sprintf("请清理 %s 的空间后重试", drive)
				break
			}
		}
	}
	return it
}

// ExternalDiskItem checks the selected existing directory itself. Unlike the
// default location it has no earlier check, so an unreadable volume must stop
// create and launch instead of falling back to another directory.
func (c *Checker) ExternalDiskItem(dir string) CheckItem {
	free, err := c.diskFree(dir)
	drive := DiskDrive(dir)
	it := DiskItem(drive, free, err)
	if err != nil {
		it.OK = checkOK(false)
	} else if it.OK != nil && !*it.OK {
		// Moving the bundle does not move an external instance.
		it.Advice = fmt.Sprintf("请清理 %s 的空间后重试", drive)
	}
	return it
}

// DiskExistingAncestor is path or its nearest existing parent.
func DiskExistingAncestor(path string) string {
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

// DiskDrive is the volume root of path (`E:\`, `\\server\share\`), like Python's Path.anchor; path itself when it has
// no volume.
func DiskDrive(path string) string {
	if v := filepath.VolumeName(path); v != "" {
		return v + `\`
	}
	return path
}

// ---- hardware virtualization -------------------------------------------------------------------------------------

var accelCache = struct {
	sync.Mutex
	m map[string]accelCacheEntry
}{m: map[string]accelCacheEntry{}}

type accelCacheEntry struct {
	at  time.Time
	res AccelResult
}

func accelCacheKey(rootDir string, k engine.Kind) string {
	key := strings.ToLower(rootDir)
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		// Paths can be case sensitive; different roots must not share a result.
		key = rootDir
	}
	if k == engine.Next {
		// The same root can have both engines: their launchers give different results.
		key += "|" + root.NextEngineName
	}
	return key
}

// SetAccelCacheForTest seeds the in-process acceleration cache for integration tests.
func SetAccelCacheForTest(rootDir string, k engine.Kind, res AccelResult) {
	key := accelCacheKey(rootDir, k)
	accelCache.Lock()
	accelCache.m[key] = accelCacheEntry{at: time.Now(), res: res}
	accelCache.Unlock()
}

// ClearAccelCacheForTest removes an entry seeded by SetAccelCacheForTest.
func ClearAccelCacheForTest(rootDir string, k engine.Kind) {
	key := accelCacheKey(rootDir, k)
	accelCache.Lock()
	delete(accelCache.m, key)
	accelCache.Unlock()
}

// CachedAccelForTest reads the cached acceleration entry for integration tests.
func CachedAccelForTest(rootDir string, k engine.Kind) (AccelResult, bool) {
	key := accelCacheKey(rootDir, k)
	accelCache.Lock()
	e, ok := accelCache.m[key]
	accelCache.Unlock()
	return e.res, ok
}

func (c *Checker) accelerationItem(ctx context.Context, useCache bool, k engine.Kind) CheckItem {
	return c.accelerationCheckItem(ctx, useCache, k, false)
}

func (c *Checker) accelerationCheckItem(ctx context.Context, useCache bool, k engine.Kind, engineScoped bool) CheckItem {
	spec, _ := engine.For(k)
	exe := c.AccelCheckExe(spec)
	if !fileOrDirExists(exe) {
		if spec.AccelCheck.Exe != spec.Launcher {
			c.log().Infof("missing acceleration check: %s", exe)
			// A probe that is its own program (the new engine's
			// emulator-check.exe) missing is an incomplete package, not a
			// hardware virtualization problem.
			advice := root.NextPackageAdvice
			if root.CurrentPlatform().Linux() {
				advice = root.LinuxSDKAdvice
			} else if spec.Window == engine.WindowNone {
				advice = root.MacOSNextProgramAdvice
			}
			return CheckItem{
				ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(false), Blocking: true,
				Reason: fmt.Sprintf("%s缺少检查硬件虚拟化所需的组件", spec.Name),
				Advice: advice,
			}
		}
		return CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: nil, Blocking: true, Reason: "模拟器组件还没装好，装好后再检查"}
	}
	res, err := c.checkAcceleration(ctx, useCache, k)
	if err != nil {
		// The probe could not start. A workspace error says nothing
		// about the availability of the hypervisor.
		c.log().Infof("acceleration check: %s", errs.LogText(err))
		return CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(false), Blocking: true, Reason: "未能开始硬件虚拟化检查"}
	}
	summary := accelSummary(res.Detail)
	if res.OK {
		c.log().Debugf("-accel-check 输出: %s", summary)
	} else {
		c.log().Infof("-accel-check: %s", res.Detail)
	}
	if engineScoped {
		return accelItemForEngine(res, summary, true)
	}
	return accelItem(res, summary)
}

// AccelCheckExe is spec's probe program: <sdk>\emulator\<Dir>\<Exe>.
func (c *Checker) AccelCheckExe(spec engine.Spec) string {
	if spec.Launch == engine.LaunchPackage {
		return filepath.Join(c.Root.EngineEmulatorDir(), spec.AccelCheck.Exe)
	}
	return filepath.Join(c.Root.CoreDir(), spec.AccelCheck.Exe)
}

// AccelItem builds the host acceleration check item from a parsed probe result.
func AccelItem(res AccelResult) CheckItem {
	return accelItem(res, accelSummary(res.Detail))
}

func accelItem(res AccelResult, summary string) CheckItem {
	return accelItemForEngine(res, summary, false)
}

func accelItemForEngine(res AccelResult, summary string, engineScoped bool) CheckItem {
	if res.OK {
		return CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(true), Blocking: true, Reason: accelOKText(summary)}
	}

	backend, advice := "Windows 虚拟机监控程序平台", accelAdvice
	switch engine.Next.Runtime().Process {
	case engine.LinuxNextProcess:
		backend, advice = "KVM", "请确认已启用 KVM 且当前用户可以读写 /dev/kvm，再运行 emulator -accel-check"
	case engine.DarwinNextProcess:
		backend = "Hypervisor.framework"
		advice = "请在 Apple Silicon Mac 本机运行 macos-arm64 版 ModAVD，确认模拟器带 com.apple.security.hypervisor 签名权限；用 engine-next/emulator-check accel 检查 HVF"
	}
	reason := fmt.Sprintf("硬件虚拟化（%s）不可用，模拟器不能开机", backend)
	if engineScoped {
		reason = fmt.Sprintf("硬件虚拟化（%s）不可用", backend)
	}
	if strings.HasPrefix(res.Detail, "-accel-check 超时（") {
		reason = fmt.Sprintf("硬件虚拟化检查超过 %.0f 秒仍未完成", accelCheckTimeout.Seconds())
	}
	return CheckItem{
		ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(false), Blocking: true,
		Reason: reason, Advice: advice, Cause: CauseNoVirtualization,
	}
}

// accelCommandContext builds the probe's command; tests replace it with a
// stand-in process so no emulator is started.
var accelCommandContext = exec.CommandContext

// checkAcceleration is the engine's acceleration probe (the classic launcher's -accel-check, AUTO-MAS
// check_acceleration; the new engine's emulator-check.exe accel), cached per root and engine for 120 s: it runs before
// every boot, but several boots within seconds need not start it again.
func (c *Checker) checkAcceleration(ctx context.Context, useCache bool, k engine.Kind) (AccelResult, error) {
	key := accelCacheKey(c.Root.Dir, k)
	if useCache {
		accelCache.Lock()
		e, ok := accelCache.m[key]
		accelCache.Unlock()
		if ok && time.Since(e.at) < accelCacheFor {
			return e.res, nil
		}
	}
	cctx, cancel := context.WithTimeout(ctx, accelCheckTimeout)
	defer cancel()
	spec, _ := engine.For(k)
	exe := c.AccelCheckExe(spec)
	if spec.Process == engine.DarwinNextProcess {
		if !c.Root.StockPreviewReady() {
			return AccelResult{}, errors.New(root.MacOSNextProgramAdvice)
		}
		if err := c.Root.PrepareNextHome(); err != nil {
			return AccelResult{}, err
		}
	}
	cmd := accelCommandContext(cctx, exe, spec.AccelCheck.Args...)
	if c.Env != nil {
		cmd.Env = c.Env()
	}
	if spec.Process == engine.DarwinNextProcess {
		cmd.Env = c.Root.NextEnvironment(cmd.Env, c.Root.AdbServerPort())
	}
	// Like the boot itself (launch.go): our working directory may be anywhere, the emulator's own is always there.
	cmd.Dir = filepath.Dir(exe)
	host.HideConsoleCmd(cmd)
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	text := adb.DecodeOutput(out.Bytes())
	var res AccelResult
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		res = parseAccelProbe(0, text, spec.AccelCheck.Code)
	case ctx.Err() != nil:
		// The caller gave up: not a result, not cached.
		return AccelResult{OK: false, Detail: "已取消"}, nil
	case cctx.Err() != nil:
		res = AccelResult{OK: false, Detail: fmt.Sprintf("-accel-check 超时（%.0f 秒）", accelCheckTimeout.Seconds())}
	case errors.As(err, &exitErr):
		res = parseAccelProbe(exitErr.ExitCode(), text, spec.AccelCheck.Code)
	default:
		res = AccelResult{OK: false, Detail: err.Error()}
	}
	accelCache.Lock()
	accelCache.m[key] = accelCacheEntry{at: time.Now(), res: res}
	accelCache.Unlock()
	return res, nil
}

// ProbeHVF prints an OS version rather than "usable". Accept its known success
// line only alongside a successful process exit; keep the Windows parser intact.
var hvfNameVersion = regexp.MustCompile(`(?m)^Hypervisor\.Framework OS X Version ([0-9]+\.[0-9]+(?:\.[0-9]+)?)[\t ]*\r?$`)

var kvmUsable = regexp.MustCompile(`(?mi)^KVM(?:[[:blank:]]*\([^\r\n]*\))?[[:blank:]]+is installed and usable\.?[[:blank:]]*\r?$`)

// ParseAccelCheck parses the output of an acceleration check command.
func ParseAccelCheck(code int, output string) AccelResult {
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
	return AccelResult{OK: code == 0 && ready, Detail: text}
}

// parseAccelProbe is ParseAccelCheck plus, with checkCode, the framed return
// code: a non-zero number between `accel:` and `accel` is a failure even when
// the explanation says usable. The classic engine keeps ParseAccelCheck's
// reading (checkCode false), unchanged.
func parseAccelProbe(code int, output string, checkCode bool) AccelResult {
	res := ParseAccelCheck(code, output)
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
	switch engine.Next.Runtime().Process {
	case engine.LinuxNextProcess:
		return root.LinuxSDKAdvice
	case engine.DarwinNextProcess:
		return root.MacOSSDKToolsAdvice
	}
	return classicPackageAdvice
}

func fileOrDirExists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Lstat(path)
	return err == nil
}

func cutRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
