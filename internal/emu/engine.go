package emu

import (
	"path/filepath"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// requireBootableEngine refuses to boot an engine this version cannot boot. The
// new engine boots behind the preview switch, on Windows only (engine.For); an
// unknown engine never boots.
func requireBootableEngine(in *avd.Instance) error {
	switch in.Engine {
	case "", engine.Classic:
		return nil
	case engine.Next:
		spec, hostOK := engine.For(engine.Next)
		if spec.Features.PreviewOnly && !engine.PreviewEnabled() {
			return errs.New(errs.Unsupported, "新引擎还是预览功能，还没有打开").
				WithAdvice("设置环境变量 " + engine.PreviewEnv + "=1 后再试")
		}
		if !hostOK {
			return errs.Newf(errs.Unsupported, "这台电脑上跑不了%s（新引擎第一版只支持 Windows）", spec.Name)
		}
		return nil
	default:
		return errs.Newf(errs.Unsupported, "实例 %d 用的是未知引擎 %q，不能开机", in.Index, in.Engine)
	}
}

// requireEngineFeature refuses a feature the engine does not have, before any
// file, overlay or state is touched.
func requireEngineFeature(in *avd.Instance, have bool, feature string) error {
	if have {
		return nil
	}
	if in.Engine == engine.Next {
		return errs.Newf(errs.Unsupported, "新引擎第一版不支持%s", feature)
	}
	return errs.Newf(errs.Unsupported, "实例 %d 用的是未知引擎 %q，不能使用%s", in.Index, in.Engine, feature)
}

// requireBridgeEngine refuses the execution bridge on an engine without it,
// before any setting, marker or boot is touched.
func requireBridgeEngine(in *avd.Instance) error {
	spec, _ := engine.For(in.Engine)
	return requireEngineFeature(in, spec.Features.Bridge, "执行桥")
}

// engineOps is one engine's behavior on the emu side. Behavior that needs avd,
// host or emu types stays here; engine.Spec is the pure data.
type engineOps interface {
	Spec() engine.Spec
	LaunchArgs(avdName string, console, memoryMB int, o launchOptions, qemuExtra ...string) ([]string, error)
	ClaimProcess(r *root.Root, p host.Process, i int) bool
}

// launcherExe is an engine's emulator executable:
// <sdk>\emulator\<Spec.Dir>\<Spec.Launcher>. For the classic engine it is
// exactly Root.EmulatorExe().
func launcherExe(r *root.Root, k engine.Kind) string {
	spec, _ := engine.For(k)
	return filepath.Join(r.RuntimeSDK(), "emulator", spec.Dir, spec.Launcher)
}

// opsFor is the behavior of an engine kind. Unknown kinds get none: an
// instance with an engine this version does not know is refused before it is
// launched (engine.For), never run as classic.
func opsFor(k engine.Kind) engineOps {
	switch k {
	case "", engine.Classic:
		return classicOps{}
	case engine.Next:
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

// discoveryDirFor is where an engine's processes of root r write their runtime files:
// the user's shared directory for the classic engine (unchanged), the root's own for
// the new one.
func discoveryDirFor(r *root.Root, k engine.Kind) string {
	if k == engine.Next {
		return adb.NextDiscoveryDir(r)
	}
	return adb.EmulatorDiscoveryDir()
}

// classicOps keeps the classic path on the existing functions: nothing moved,
// the dispatcher only calls them.
type classicOps struct{}

func (classicOps) Spec() engine.Spec {
	s, _ := engine.For(engine.Classic)
	return s
}

func (classicOps) LaunchArgs(avdName string, console, memoryMB int, o launchOptions, qemuExtra ...string) ([]string, error) {
	return buildLaunchArgs(avdName, console, memoryMB, o, qemuExtra...), nil
}

func (classicOps) ClaimProcess(r *root.Root, p host.Process, i int) bool {
	return adb.QemuBelongsTo(r, p, i)
}
