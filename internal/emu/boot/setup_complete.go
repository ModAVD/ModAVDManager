package boot

import (
	"modavd/internal/host"
)

type Completion struct {
	Pending                                          bool
	StorageNotRequired, StorageChecked, StorageReady bool
}

// CompletionEffects are bound to the original boot and its existing locks.
// Receipt verification and guest effects occur before readiness is published.
type CompletionEffects struct {
	Find               func() (host.Process, bool, error)
	Gone               func(host.Process) error
	Pinned             func(host.Process, bool)
	RemoveMarker       func()
	WaitStorage        func() bool
	CheckStillRunning  func() error
	StorageUnavailable func() error
	VerifyServices     func() error
	PublishReady       func(host.Process)
}

func Complete(original host.Process, options Completion, fx CompletionEffects) error {
	current, found, err := fx.Find()
	if err != nil {
		return err
	}
	q, gone := qemuAfterSetup(original, current, found)
	if gone {
		return fx.Gone(q)
	}
	fx.Pinned(q, original.PID == 0 || original.Created == 0)
	if !options.Pending {
		fx.RemoveMarker()
	}
	ready := options.StorageReady
	if options.StorageNotRequired {
		ready = true
	} else if !options.StorageChecked {
		ready = fx.WaitStorage()
	}
	if err := fx.CheckStillRunning(); err != nil {
		return err
	}
	if !ready {
		if err := fx.StorageUnavailable(); err != nil {
			return err
		}
	}
	if err := fx.VerifyServices(); err != nil {
		return err
	}
	fx.PublishReady(q)
	return nil
}

// A scan can supply a missing identity, but a replacement process cannot
// finish setup on behalf of the one that booted.
func qemuAfterSetup(old, now host.Process, found bool) (host.Process, bool) {
	if found {
		if DifferentProcess(old, now) {
			return old, true
		}
		if old.Created == 0 {
			return now, false
		}
	}
	return old, !old.Alive()
}
