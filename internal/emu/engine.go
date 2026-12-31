package emu

import (
	"fmt"
	"modavd/internal/emu/hostlaunch"
	"os"
	"path/filepath"
	"strconv"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/approot"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// strictEngine is the one engine check of every entry point that acts on an
// instance: boot, resume, the execution bridge, Play Store, KernelSU and the
// disk tools. It returns the engine's description only when this version knows
// the engine and this host can run it. An unknown engine, and a value that is
// there but not an engine name at all (instances.<i>.engine not a string,
// engine.Unknown), are refused here, before the caller touches any file,
// overlay or state.
func strictEngine(in *avd.Instance) (engine.Spec, error) {
	spec, hostOK := engine.For(in.Engine)
	if !hostOK && engine.NextOnlyHost() && (in.Engine == "" || in.Engine == engine.Classic) {
		return spec, errs.New(errs.Unsupported, avd.NextOnlyAdvice())
	}
	if spec.Kind == "" {
		return engine.Spec{}, unknownEngine(in)
	}
	if !hostOK {
		return spec, errs.Newf(errs.Unsupported, "这台电脑不支持%s", spec.Name)
	}
	return spec, nil
}

// readInstanceEngine reads instance i's engine strictly. avd.List shows an
// unreadable mas-avd.json as classic so the page keeps working; an entry point
// that writes must not: an engine that cannot be read, is not a string, or is
// not one this version knows is refused here, never taken for classic. action
// completes the unreadable message ("没有复制"). A variable for tests.
var readInstanceEngine = func(m *Manager, i int, action string) (engine.Kind, error) {
	v, err := m.Root.ReadMetadata()
	if err != nil {
		return "", errs.Wrap(errs.MetadataUnreadable, err, fmt.Sprintf("读不到实例 %d 的引擎类型，%s", i, action))
	}
	kind, known := engine.Of(v.Obj().Get("instances").Obj().Get(strconv.Itoa(i)).Obj())
	if !known {
		return "", unknownEngine(&avd.Instance{Index: i, Engine: kind})
	}
	return kind, nil
}

// strictEngineAt is readInstanceEngine plus strictEngine: the engine check of a
// write entry, which must not decide from the list's tolerant read.
func strictEngineAt(m *Manager, i int, action string) (engine.Spec, error) {
	kind, err := readInstanceEngine(m, i, action)
	if err != nil {
		return engine.Spec{}, err
	}
	return strictEngine(&avd.Instance{Index: i, Engine: kind})
}

// strictEngineMeta is strictEngine for the engine in one instance's metadata
// entry, read again under the metadata lock by the write itself.
func strictEngineMeta(i int, meta *jsonord.Obj) (engine.Spec, error) {
	kind, _ := engine.Of(meta)
	return strictEngine(&avd.Instance{Index: i, Engine: kind})
}

// unknownEngine refuses an instance whose engine value this version does not
// know. A key that is there but not a string is its own case: it must never
// read as the classic engine, which is what no key at all means.
func unknownEngine(in *avd.Instance) error {
	if in.Engine == engine.Unknown {
		return errs.Newf(errs.Unsupported,
			"实例 %d 的引擎不明：%s 里 instances.%d.engine 不是可识别的引擎名（只认识 classic 和 next）",
			in.Index, root.MetadataFile, in.Index).
			WithAdvice("把 engine 改成 classic 或 next，或者删掉这个键")
	}
	return errs.Newf(errs.Unsupported, "实例 %d 用的是未知引擎 %q（这一版只认识 classic 和 next）", in.Index, in.Engine).
		WithAdvice("升级 ModAVD，或者把 engine 改成 classic 或 next")
}

// engineCanBoot reports whether this version can boot an instance of the
// engine: an engine still behind the preview switch needs it on. It is the one
// judgment EngineCaps.Boot tells the page, which must not decide by the
// engine's name; requireBootableEngine is the matching entry check.
func engineCanBoot(spec engine.Spec) bool {
	return engine.Offered(spec)
}

// engineCanResume reports whether this version can run a failed setup again
// (重试初始化): a next instance's setup runs like a classic one, with the same
// engine check. EngineCaps.Resume tells the page.
func engineCanResume(spec engine.Spec) bool {
	return engineCanBoot(spec)
}

// requireBootableEngine refuses to boot an engine this version cannot boot. A
// preview-only engine needs the preview switch on; the host is checked by
// strictEngine first; an unknown engine never boots.
func requireBootableEngine(in *avd.Instance) error {
	spec, err := strictEngine(in)
	if err != nil {
		return err
	}
	if !in.VisibleOnHost() {
		return errs.New(errs.Unsupported, avd.NextOnlyAdvice())
	}
	// Preview uses userdata.img. Opening an SDK AVD as Next would
	// silently create a second data disk next to the user's original.
	if spec.Setup == engine.SetupStock && in.Dir != "" {
		for _, name := range []string{userdataBacking, userdataOverlay} {
			if _, err := os.Lstat(filepath.Join(in.Dir, name)); !os.IsNotExist(err) {
				return errs.New(errs.Unsupported, "此实例使用旧版 Linux 模拟器数据盘，请保留原文件并新建 Next 实例")
			}
		}
	}
	if in.LegacyNext() {
		return errs.Newf(errs.Unsupported, "实例 %d 是用 0.51 预览版新引擎创建的，当前版本不再支持这个 Android 17 Google APIs 镜像", in.Index).
			WithAdvice("请先备份需要保留的数据，再删除这个实例并新建一个实例。公告见 https://github.com/ModAVD/ModAVD/issues/614")
	}
	if !engine.Offered(spec) {
		return errs.New(errs.Unsupported, "这个引擎还是预览功能，还没有打开").
			WithAdvice("设置环境变量 " + engine.PreviewEnv + "=1 后再试")
	}
	return nil
}

// requireEngineFeature refuses a feature the engine does not have, before any
// file, overlay or state is touched. The engine is already known: strictEngine
// ran first.
func requireEngineFeature(spec engine.Spec, have bool, feature string) error {
	return engine.RequireFeature(spec, have, feature)
}

// engineCaps is what the page may offer for an engine, built from engine.Spec
// (the one description of an engine, see ENGINE-DESIGN §2.2). An engine this
// version does not know gets no capabilities at all: everything that would
// change the instance is hidden rather than offered and refused later.
func engineCaps(k engine.Kind) EngineCaps { return EngineCapsOn(root.CurrentPlatform(), k) }

// EngineCapsOn is engineCaps for a platform row: tests, also those of other packages, evaluate every row on any computer.
// Like Platform.Capabilities, it has what needs cgo on macOS only in a build that has it.
func EngineCapsOn(p root.Platform, k engine.Kind) EngineCaps {
	return engineCapsOn(p, k, root.NativeDarwin)
}

func engineCapsOn(p root.Platform, k engine.Kind, nativeDarwin bool) EngineCaps {
	spec, hostOK := engine.ForPlatform(p, k)
	if spec.Kind == "" {
		return EngineCaps{}
	}
	caps := EngineCaps{
		ForceStop:       hostOK && forceStopSupported(spec.Runtime),
		WindowShow:      hostOK && windowShowSupported(p, spec.Runtime, nativeDarwin),
		WindowHide:      hostOK && WindowHideSupported(p) && windowShowSupported(p, spec.Runtime, nativeDarwin),
		WindowDetach:    hostOK && windowDetachSupported(p, spec.Runtime, nativeDarwin),
		WindowFPS:       hostOK && windowFPSSupported(spec.Runtime, nativeDarwin),
		AppRoot:         hostOK && approot.Supported(spec.Runtime),
		DeviceProfile:   hostOK && avd.DeviceNamesSupported(spec.Process),
		StorageDir:      hostOK && spec.Features.StorageDir,
		Known:           true,
		Clone:           spec.Features.Clone,
		Boot:            hostOK && engineCanBoot(spec),
		Resume:          hostOK && engineCanResume(spec),
		Bridge:          spec.Features.Bridge,
		PlayStore:       spec.Features.PlayStore,
		KernelSU:        spec.Features.KernelSU,
		GuestLibPatches: spec.Features.GuestLibPatches,
		AppProxy:        spec.Features.AppProxy,
		ProxyNextBoot:   k == engine.Next && spec.Features.AppProxy,
		AppKeepalive:    spec.Features.AppKeepalive,

		SmartMemoryOptimization: smartMemoryEngine(p, k),
		Diagnostics:             spec.Features.Diagnostics,
		GLES32:                  spec.Features.GLES32,
		Disk: EngineDiskCaps{
			Info:         spec.Disk.Info,
			Compact:      spec.Disk.Compact,
			Trim:         spec.Disk.Trim,
			DownloadDisk: spec.Disk.DownloadDisk,
			Grow:         spec.Disk.Grow,
		},
		Keymap:          spec.Features.Keymap,
		KeymapManage:    hostOK && p.Windows() && (spec.Features.Keymap || k == engine.Next),
		MemoryChoices:   spec.MemoryChoices,
		DefaultMemoryMB: spec.DefaultMemoryMB,
	}
	if k == engine.Next {
		cpu := engine.NextCPURange(spec.Process)
		caps.MinCPU, caps.MaxCPU, caps.DefaultCPU, caps.CPUChoices = cpu.Min, cpu.Max, avd.DefaultCPU, cpu.Choices
		caps.RenderModes, caps.GraphicsBackends = engine.RenderModes(spec.Process), engine.GraphicsBackends(spec.Process)
		caps.MinMemoryMB, caps.MaxMemoryMB = engine.NextMinMemoryMB, engine.NextMaxMemoryMB
		caps.FPSChoices = engine.NextFPSChoices
		caps.MinFPS, caps.MaxFPS, caps.DefaultFPS = caps.FPSChoices[0], caps.FPSChoices[len(caps.FPSChoices)-1], avd.DefaultFPS
	}
	return caps
}

// The conditions below are both what EngineCaps declares and what the operation checks.

// forceStopSupported: the macOS engine is only shut down after its data is synced.
func forceStopSupported(rt engine.Runtime) bool { return rt.Process != engine.DarwinNextProcess }

// windowShowSupported: macOS has a display session in a build with cgo, Windows its windows, and Linux needs a display
// for the window program.
func windowShowSupported(p root.Platform, rt engine.Runtime, nativeDarwin bool) bool {
	if rt.UsesDisplaySession() {
		return nativeDarwin
	}
	return p.Windows() || p.X11Display()
}

// WindowHideSupported: a window that can be shown can also be hidden and come back. Linux can only open and close it.
func WindowHideSupported(p root.Platform) bool { return !p.Linux() }

// windowDetachSupported: a window that QEMU draws itself cannot be closed without ending the instance, and an engine this
// version does not know has no window mode at all.
func windowDetachSupported(p root.Platform, rt engine.Runtime, nativeDarwin bool) bool {
	return (rt.UsesDisplaySession() || rt.Window == engine.WindowManager) && windowShowSupported(p, rt, nativeDarwin)
}

// The macOS window attaches after boot and reads its own launch environment.
func windowFPSSupported(rt engine.Runtime, nativeDarwin bool) bool {
	return rt.Window == engine.WindowManager || (nativeDarwin && rt.UsesDisplaySession())
}

// requireBridgeEngine refuses the execution bridge on an engine without it,
// before any setting, marker or boot is touched.
func requireBridgeEngine(in *avd.Instance) error {
	spec, err := strictEngine(in)
	if err != nil {
		return err
	}
	return requireEngineFeature(spec, spec.Features.Bridge, "执行桥")
}

// requireDiskEngine refuses a disk tool the engine does not have, before the
// disk is read or written. op picks the tool from the engine's disk
// capabilities.
func requireDiskEngine(in *avd.Instance, op func(engine.DiskOps) bool, what string) (engine.Spec, error) {
	spec, err := strictEngine(in)
	if err != nil {
		return engine.Spec{}, err
	}
	if err := requireEngineFeature(spec, op(spec.Disk), what); err != nil {
		return engine.Spec{}, err
	}
	return spec, nil
}

// DiskInfo and the lock-free DiskDetails use the same capability and file names.
func requireDiskInfoEngine(in *avd.Instance) (engine.Spec, error) {
	return requireDiskEngine(in, func(d engine.DiskOps) bool { return d.Info }, "查看磁盘信息")
}

// engineOps is one engine's behavior on the emu side. Behavior that needs avd,
// host or emu types stays here; engine.Spec is the pure data.
type engineOps interface {
	Spec() engine.Spec
	LaunchArgs(avdName string, console, memoryMB int, o hostlaunch.ArgsOptions, qemuExtra ...string) ([]string, error)
	ClaimProcess(r *root.Root, p host.Process, i int) bool
}

// launcherExe is an engine's emulator executable:
// <sdk>\emulator\<Spec.Dir>\<Spec.Launcher>. For the classic engine it is
// exactly Root.EmulatorExe().
func launcherExe(r *root.Root, k engine.Kind) string {
	spec, _ := engine.For(k)
	if spec.Launch == engine.LaunchPackage {
		return filepath.Join(r.EngineEmulatorDir(), spec.Launcher)
	}
	return filepath.Join(r.CoreDir(), spec.Launcher)
}

// Resolve the engine once through the registry. Process ownership and launch
// must agree on the runtime, including the Linux Preview launcher.
func opsFor(k engine.Kind) engineOps {
	switch k.Runtime().Launch {
	case engine.LaunchSDK:
		if k == "" {
			k = engine.Classic
		}
		return sdkOps{kind: k}
	case engine.LaunchPackage:
		return nextOps{}
	}
	return nil
}

// instanceEngine reads instance i's engine from root r's metadata. ok=false is an
// unknown engine (it must not boot or be claimed); missing metadata is the classic
// default, which is what instances from before the key are.
func instanceEngine(r *root.Root, i int) (engine.Kind, bool) {
	return engine.Of(r.InstanceMeta(i))
}

// claimProcess is the per-engine ownership check for a qemu process already matched
// to instance i by name (and, for the classic engine, its command line). An unknown
// engine is never claimed.
func claimProcess(r *root.Root, i int, p host.Process) bool {
	k, ok := instanceEngine(r, i)
	if !ok {
		return false
	}
	ops := opsFor(k)
	return ops != nil && ops.ClaimProcess(r, p, i)
}

// Windows Next uses per-root registrations. Linux Preview and the other
// SDK launchers use the host discovery directory.
func discoveryDirFor(r *root.Root, k engine.Kind) string {
	switch k.Runtime().Process {
	case engine.WindowsNextProcess, engine.DarwinNextProcess:
		return adb.NextDiscoveryDir(r)
	}
	return adb.EmulatorDiscoveryDir()
}

// sdkOps launches the SDK emulator using its own QEMU window and run lock.
type sdkOps struct{ kind engine.Kind }

func (o sdkOps) Spec() engine.Spec {
	s, _ := engine.For(o.kind)
	return s
}

func (sdkOps) LaunchArgs(avdName string, console, memoryMB int, o hostlaunch.ArgsOptions, qemuExtra ...string) ([]string, error) {
	return hostlaunch.SDKArgs(avdName, console, memoryMB, o, qemuExtra...), nil
}

func (sdkOps) ClaimProcess(r *root.Root, p host.Process, i int) bool {
	return adb.QemuBelongsTo(r, p, i)
}

// requireWindows gates operations whose host implementation is still Windows-only.
// Keeping this check at the public operation boundary prevents a non-Windows stub
// from creating markers, metadata, locks, or other partial state before failing.
func requireWindows() error {
	if !root.CurrentPlatform().Windows() {
		return errs.New(errs.Unsupported, "当前平台暂不支持此操作")
	}
	return nil
}

// requireLifecycle only opens shared instance operations when the host can prove
// QEMU ownership, lock files and query ports. In particular a no-cgo Darwin build
// must fail before creating instance metadata or partial initialization state.
func requireLifecycle() error {
	p := root.CurrentPlatform()
	if p.Supported() && adb.OwnershipSupported {
		return nil
	}
	return errs.New(errs.Unsupported, "当前平台暂不支持实例管理")
}

// nextOps uses the packaged launcher and its per-root process registrations.
type nextOps struct{}

func (nextOps) Spec() engine.Spec {
	s, _ := engine.For(engine.Next)
	return s
}

func (nextOps) LaunchArgs(avdName string, console, memoryMB int, o hostlaunch.ArgsOptions, qemuExtra ...string) ([]string, error) {
	return hostlaunch.NextArgs(avdName, console, memoryMB, o, qemuExtra...)
}

func (nextOps) ClaimProcess(r *root.Root, p host.Process, i int) bool {
	// Only the runtime file in the root's own discovery directory: no run lock,
	// no executable, no command line (ENGINE-DESIGN §7.5).
	return adb.QemuBelongsToNext(r, p, i)
}
