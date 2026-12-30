package boot

import (
	"testing"

	"modavd/internal/emu/contract"
	"modavd/internal/emu/provision"
)

func TestStatusOfAndBusyOf(t *testing.T) {
	if statusOf(false, false) != Offline || statusOf(false, true) != Offline {
		t.Fatal("no qemu = offline")
	}
	if statusOf(true, false) != Starting || statusOf(true, true) != Online {
		t.Fatal("qemu: starting until booted")
	}
	if BusyOf(false, false, false) != "" || BusyOf(false, true, false) != "starting" || BusyOf(true, false, false) != "stopping" ||
		BusyOf(true, true, false) != "stopping" || BusyOf(false, false, true) != "bridging" || BusyOf(true, true, true) != "bridging" {
		t.Fatal("BusyOf")
	}
}

// Without adb nobody can confirm the per-app proxy, so waiting for that would never end.
func TestProjectionOfAProxyWithoutADB(t *testing.T) {
	for _, c := range []struct {
		withoutADB       bool
		late             string
		status           Status
		step, unfinished string
	}{
		{false, "", Starting, contract.ReadyStepTune, ""},
		{true, "", Online, "", contract.ReadyStepTune},
		{true, "ime", Online, "", "ime"},
	} {
		got := Project(Observation{Running: true, Booted: true, WithoutADB: c.withoutADB}, Readers{
			Ready: func() (contract.BootSetupState, bool) {
				return contract.BootSetupState{Ready: true, Unfinished: c.late}, true
			},
			Locks:    func() (bool, bool) { return false, false },
			Bridge:   func() (contract.BridgeBootState, bool) { return contract.BridgeBootState{}, false },
			Progress: func() int { return 0 },
		})
		if got.Status != c.status || got.SetupStep != c.step || got.SetupUnfinished != c.unfinished {
			t.Errorf("%+v: %+v", c, got)
		}
	}
}

func TestProjectionTreatsStartupBridgeAndProvisionAsOneSnapshot(t *testing.T) {
	readyCalls, progressCalls := 0, 0
	read := Readers{
		Ready: func() (contract.BootSetupState, bool) {
			readyCalls++
			return contract.BootSetupState{Ready: true, Unfinished: "late"}, true
		},
		Locks: func() (bool, bool) { return false, true },
		Bridge: func() (contract.BridgeBootState, bool) {
			return contract.BridgeBootState{Restarting: true, Step: "old", Done: 750}, true
		},
		Progress: func() int { progressCalls++; return contract.ProgressTotal },
	}
	got := Project(Observation{Running: true, Booted: true}, read)
	if got.Status != Starting || got.Busy != "starting" || got.SetupStep != "old" ||
		got.SetupProgress != 75 || got.SetupUnfinished != "" || got.BootProgress != 999 {
		t.Fatal(got)
	}
	got = Project(Observation{Running: true, Creation: provision.Creating, Closing: true}, read)
	if got.Status != Creating || got.Busy != "creating" || got.SetupStep != "" || got.BootProgress != 0 || got.ClosingItself {
		t.Fatal(got)
	}
	got = Project(Observation{Running: true, Booted: true, KnownBoot: true, StartHeld: true, OwnCompletedStart: true}, read)
	if got.Status != Online || got.Busy != "bridging" || got.SetupStep != "" || readyCalls != 1 || progressCalls != 2 {
		t.Fatalf("completed start: %+v, ready=%d progress=%d", got, readyCalls, progressCalls)
	}
}
