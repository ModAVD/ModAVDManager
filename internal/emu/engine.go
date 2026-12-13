package emu

import (
	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
)

// engineOps is one engine's behavior on the emu side. Behavior that needs avd,
// host or emu types stays here; engine.Spec is the pure data.
type engineOps interface {
	Spec() engine.Spec
	LaunchArgs(avdName string, console, memoryMB int, o launchOptions, qemuExtra ...string) []string
	ClaimProcess(r *root.Root, p host.Process, i int) bool
}

// opsFor is the behavior of an engine kind. Unknown kinds get none: an
// instance with an engine this version does not know is refused before it is
// launched (engine.For), never run as classic.
func opsFor(k engine.Kind) engineOps {
	switch k {
	case "", engine.Classic:
		return classicOps{}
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

func (classicOps) LaunchArgs(avdName string, console, memoryMB int, o launchOptions, qemuExtra ...string) []string {
	return buildLaunchArgs(avdName, console, memoryMB, o, qemuExtra...)
}

func (classicOps) ClaimProcess(r *root.Root, p host.Process, i int) bool {
	return adb.QemuBelongsTo(r, p, i)
}
