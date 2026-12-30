package boot

import (
	"modavd/internal/emu/contract"
	"modavd/internal/emu/provision"
)

type Status string

const (
	Offline      Status = "offline"
	Starting     Status = "starting"
	Online       Status = "online"
	Creating     Status = "creating"
	CreateFailed Status = "create_failed"
)

type Observation struct {
	Running, Booted, KnownBoot            bool
	Closing, StartHeld, OwnCompletedStart bool
	// WithoutADB: Booted, but adb does not reach the guest, so what is left of the setup cannot be checked or finished.
	WithoutADB bool
	Creation   string
}

// Readers belong to the same instance snapshot. They are called in order:
// setup for a queried running guest, then locks/bridge, then progress if needed.
type Readers struct {
	Ready    func() (contract.BootSetupState, bool)
	Locks    func() (stopping, bridging bool)
	Bridge   func() (contract.BridgeBootState, bool)
	Progress func() int
}

type View struct {
	Status                      Status
	Busy                        string
	ClosingItself               bool
	SetupStep, SetupUnfinished  string
	SetupProgress, BootProgress int
}

// Project interprets boot and transaction observations without owning any lock
// or making an emulator operation. Booted remains the guest's raw answer.
func Project(obs Observation, read Readers) View {
	info := View{Status: statusOf(obs.Running, obs.Booted)}
	if info.Status == Online && !obs.KnownBoot {
		setup, proxyPending := read.Ready()
		if !setup.Ready {
			info.Status, info.SetupStep, info.SetupProgress = Starting, setup.Step, setup.Progress
		}
		info.SetupUnfinished = setup.Unfinished
		if proxyPending && obs.WithoutADB {
			if info.SetupUnfinished == "" {
				info.SetupUnfinished = contract.ReadyStepTune
			}
		} else if proxyPending {
			info.Status = Starting
			if info.SetupStep == "" {
				info.SetupStep = contract.ReadyStepTune
			}
		}
	}
	startVisible := obs.StartHeld && !obs.OwnCompletedStart
	stopping, bridging := read.Locks()
	info.Busy = BusyOf(stopping, startVisible, bridging)
	if task, ok := read.Bridge(); !obs.KnownBoot && ok && (task.SetUp || task.Restarting) {
		info.Status, info.Busy = Starting, "starting"
		info.SetupStep, info.SetupProgress, info.SetupUnfinished = task.Step, task.Done*100/contract.ProgressTotal, ""
		if task.Restarting && !obs.Booted {
			info.SetupStep = "bridge-restart"
		}
	}
	if info.Busy == "" && obs.Closing {
		info.Busy, info.ClosingItself = "stopping", true
	}
	if info.Status != Online {
		info.BootProgress = min(read.Progress(), contract.ProgressTotal-1)
	}
	switch obs.Creation {
	case provision.Creating:
		info.Status, info.Busy, info.ClosingItself = Creating, "creating", false
		info.SetupStep, info.SetupProgress, info.SetupUnfinished, info.BootProgress = "", 0, "", 0
	case provision.Failed:
		info.Status = CreateFailed
		info.SetupStep, info.SetupProgress, info.SetupUnfinished, info.BootProgress = "", 0, "", 0
	}
	return info
}

// statusOf maps the two observations to a Status (AUTO-MAS _status_of without the freeze marker, which only lives in
// AUTO-MAS's watchdog).
func statusOf(running, booted bool) Status {
	switch {
	case !running:
		return Offline
	case booted:
		return Online
	default:
		return Starting
	}
}

// BusyOf: a stop that runs wins over a start (a stop does not wait for a start, and ends it). The bridge install
// wins over both: it stops and starts the instance itself, a cold boot or two, while holding the bridge lock.
func BusyOf(stopping, starting, bridging bool) string {
	switch {
	case bridging:
		return "bridging"
	case stopping:
		return "stopping"
	case starting:
		return "starting"
	default:
		return ""
	}
}
