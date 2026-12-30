package shutdown

import (
	"time"

	"modavd/internal/emu/contract"
)

const (
	Budget       = 28 * time.Second
	ProbeEnd     = "modavd-probe-end"
	ProbeTimeout = 2 * time.Second
	// Shutdown (the caller in AUTO-MAS gives close 30 s in all, so the worst case stays under Budget, 28 s), counted
	// from the first look for qemu:
	// graceful: 4 (the private server, registering the instance, bringing an offline one back) + HOME 2 (+ homeWait 2
	// when an app was in front) + sync 2, and Android shuts down until GracefulDeadline (24 s; at least 14 s after the
	// shutdown command, usually about 21 s after HOME and 23 s without; the look at the guest after a command that
	// came back with 0, at most ProbeTimeout 2 s, is part of it), falling back to sync 2 + console kill (what
	// the sync leaves of the 4 s, at least 1 s) + terminate wait 1 => 4 + 2 + 2 + 2 + 14 + 2 + 1 + 1 = 28
	// (fallbackKillTimeout);
	// private adb unusable: 4 + console kill 3 + exit wait 12 + terminate wait 5 = 24; Force: 4 + sync 3 + 5 = 12.
	// Between prepare and HOME the graceful path records what it needs for ModAVD/ModAVD#89 (stop_record.go), within
	// what prepare left of those 4 s minus 1 s (beforeShutdownBudget), so the 14 s for Android and these sums stand.
	AdbServerStartOnClose = 4 * time.Second
	HomeTimeout           = contract.HomeTimeout
	ShutdownSyncTimeout   = contract.ShutdownSyncTimeout
	GracefulDeadline      = contract.GracefulDeadline
	SyncTimeout           = 3 * time.Second
	ConsoleKillTimeout    = 3 * time.Second
	CloseTimeout          = 12 * time.Second
	ForceKillWait         = 5 * time.Second
	FallbackSyncTimeout   = 2 * time.Second
	FallbackKillMin       = 1 * time.Second
	FallbackKillMax       = 5 * time.Second
	FallbackForceKillWait = 1 * time.Second
	// DirectShutdownTimeout is how long the guest may take to begin a shutdown it was asked for without adb: its sync, its
	// framework, then init (internal/guestctl). It is part of the graceful window.
	DirectShutdownTimeout = 11 * time.Second
)

type Policy struct {
	HomeWait                 time.Duration
	Resends                  int
	ResendGap, ResendMinLeft time.Duration
	// EndRefused ends a guest that refuses adb even when nothing could be saved: one still being created has no data.
	EndRefused bool
}

func DefaultPolicy() Policy {
	return Policy{HomeWait: contract.HomeWait, Resends: 2, ResendGap: 3 * time.Second, ResendMinLeft: time.Second}
}

// ProbeCommand emits the shutdown properties and terminator consumed by ShutdownSign.
const ProbeCommand = `echo "req=$(getprop sys.shutdown.requested)"; echo "ctl=$(getprop sys.powerctl)"; echo ` +
	ProbeEnd
