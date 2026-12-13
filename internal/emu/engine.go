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

// requireBootableEngine refuses to boot an engine this version cannot boot
// yet. B2 only creates the new engine's files; its boot comes with B4/B5.
func requireBootableEngine(in *avd.Instance) error {
	switch in.Engine {
	case "", engine.Classic:
		return nil
	case engine.Next:
		return errs.New(errs.Unsupported, "这个版本还不能开新引擎的实例")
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
