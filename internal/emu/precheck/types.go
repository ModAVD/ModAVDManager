package precheck

import (
	"modavd/internal/emu/contract"
	"modavd/internal/root"
)

// MinFreeDiskGBToBoot is the minimum free space required on the instances' volume before booting.
const MinFreeDiskGBToBoot = 8

// CheckItem is one host check (AUTO-MAS precheck.PrecheckItem). ID: path / components / emulator / acceleration /
// vulkan / disk, and clock where Windows runs with useplatformclock. Root checks can add scoped host checks for the other engine
// and a new-instance hint. Ports is only for a root with portBase set.
type CheckItem struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	OK       *bool  `json:"ok"` // null = could not be checked now
	Blocking bool   `json:"blocking"`
	Reason   string `json:"reason"`
	Advice   string `json:"advice"`
	// Cause says which of several things failed where the page explains what to do in steps: CauseNoVirtualization.
	Cause string `json:"cause,omitempty"`
}

// CauseNoVirtualization: the probe ran and hardware virtualization is off or not there. The same item also fails when the
// package has no probe or the probe cannot be started, which turning virtualization on would not help.
const CauseNoVirtualization = "no_virtualization"

type CheckOptions struct {
	// MemoryMB is not used: host memory is not checked (check --memory and MCP memory_mb are still accepted).
	MemoryMB int
	// Refresh: run the acceleration check and the Vulkan probe again instead of using their cached results
	// (AUTO-MAS run_prechecks(refresh=True), the "重新检查" button). Only long-running processes (MCP, the manager)
	// have a cache at all.
	Refresh bool
}

type CheckResult struct {
	contract.RootInfo
	// Ready is the root-level boot summary. In a mixed root, either existing
	// engine can make it true; common failures still block both. EngineChecks
	// contains the authoritative readiness for a specific instance's engine.
	Ready      bool              `json:"ready"`
	Items      []CheckItem       `json:"items"`
	Components []ComponentStatus `json:"components"`
	// EngineChecks: each engine's own boot gate. Omitted when no engine beyond
	// classic is offered, so the classic-only output does not change.
	EngineChecks []EngineCheck `json:"engine_checks,omitempty"`
	// SystemImage lists the image rows of Components by engine. Choice is false
	// now (the rows are required directly); the field is also what components
	// status has always returned for the image choice.
	SystemImage *SystemImageInfo `json:"system_image,omitempty"`
}

// SystemImageInfo reports how the system image requirement is met. Choice
// lists both images where either may be used. A Next-only package lists only
// its Android 17 image, with Choice false. SatisfiedBy lists installed kinds.
type SystemImageInfo struct {
	Choice      bool               `json:"choice"`
	SatisfiedBy []string           `json:"satisfied_by"`
	Images      []SystemImageState `json:"images"`
}

// SystemImageState is one of the two system images: Kind is "classic" (Android 14) or "next" (Android 17).
type SystemImageState struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
}

// SystemImageInfoFor is the system_image field for c, nil when c is the classic-only check (see root.ImageChoice.Differs).
func SystemImageInfoFor(c root.ImageChoice) *SystemImageInfo {
	if !c.Differs() {
		return nil
	}
	return &SystemImageInfo{
		Choice:      true,
		SatisfiedBy: c.SatisfiedBy(),
		Images: []SystemImageState{
			{Kind: root.ClassicEngineName, Name: root.SystemImageName, Installed: c.Classic},
			{Kind: root.NextEngineName, Name: root.NextSystemImageName, Installed: c.Next},
		},
	}
}

// EngineCheck is one engine's boot gate: the common items (path, ports,
// acceleration, disk …) plus that engine's components and emulator. Ready is
// false when a blocking one failed; Missing names the required components that
// are not installed (ids: system-image, emulator, platform-tools …), which tells
// the page where a blocked boot should lead.
type EngineCheck struct {
	Kind    string   `json:"kind"`
	Ready   bool     `json:"ready"`
	Missing []string `json:"missing,omitempty"`
}

// ComponentStatus mirrors root.ComponentStatus for the JSON contract.
type ComponentStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	Build     string `json:"build"`
	Installed bool   `json:"installed"`
	Optional  bool   `json:"optional"`
	LocalSDK  bool   `json:"local_sdk"`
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

// AccelResult is the parsed outcome of an engine's hardware acceleration probe.
type AccelResult struct {
	OK     bool
	Detail string
}
