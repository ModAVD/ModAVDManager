package emu

import (
	"context"
	"errors"
	"time"

	"modavd/internal/avd"
	"modavd/internal/bootcount"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
	emuoverlay "modavd/internal/emu/overlay"
	"modavd/internal/emu/precheck"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
)

type setupMarker = emuboot.SetupMarker

const (
	SetupMarkerGrace  = emuboot.SetupMarkerGrace
	SetupMarkerMaxAge = emuboot.SetupMarkerMaxAge
)

var setupMarkerWrite = writeFileReplace

func (m *Manager) bootSetupStore() emuboot.SetupStore {
	return emuboot.SetupStore{Root: m.Root, Log: m.Log, WriteAtomic: setupMarkerWrite}
}
func (m *Manager) setupMarkerPath(i int) string                { return m.bootSetupStore().Path(i) }
func (m *Manager) readSetupMarker(i int) (setupMarker, bool)   { return m.bootSetupStore().Read(i) }
func (m *Manager) writeSetupMarker(i int, s setupMarker) error { return m.bootSetupStore().Write(i, s) }
func (m *Manager) writeSetupMarkerLocked(i int, s setupMarker) error {
	return m.bootSetupStore().WriteLocked(i, s)
}
func (m *Manager) removeSetupMarker(i int) { m.bootSetupStore().Remove(i) }

func (m *Manager) bootProgressStore() emuboot.ProgressStore {
	return emuboot.ProgressStore{AvdHome: m.Root.AvdHome()}
}

func (m *Manager) recordBootSeconds(i int, seconds float64) {
	if err := m.bootProgressStore().RecordSeconds(i, seconds); err != nil {
		m.Log.Debugf("实例 %d 记不下这次开机用时: %v", i, err)
	}
}

func (m *Manager) publishBootProgress(i int, round, step string, done int) {
	if err := m.bootProgressStore().Publish(i, round, step, done); err != nil {
		m.Log.Debugf("实例 %d 记不下开机进度: %v", i, err)
	}
}

func (m *Manager) clearBootProgress(i int) {
	if err := m.bootProgressStore().Clear(i); err != nil {
		m.Log.Debugf("实例 %d 删不掉开机进度: %v", i, err)
	}
}

// startBar is the bar of the start that holds instance i now, per mille (0: none): the execution bridge's task when one
// runs, else the start's own (only while some start holds the start lock: what a killed start left is not believed).
func (m *Manager) startBar(i int, startHeld bool) int {
	if task, ok := m.readBridgeBoot(i); ok {
		return task.Done
	}
	if p, ok := m.bootProgressStore().Read(i); ok && startHeld {
		return p.Done
	}
	return 0
}

const (
	readyStepBoot     = contract.ReadyStepBoot
	readyStepTune     = contract.ReadyStepTune
	readyStepSDCard   = contract.ReadyStepSDCard
	readyAfterBootMax = emuboot.AfterBootMax
	readySDCardFrom   = emuboot.SDCardFrom
)

var bootSetupCap = emuboot.DefaultCap
var readyClockMS = host.MonotonicMS
var readyWrite = writeFileReplace

type readyTracker = emuboot.Tracker
type readyRecord = emuboot.Record
type bootSetupState = contract.BootSetupState

// The launch marker is owned by Start. Readiness only sees its matched round and heartbeat.
func (m *Manager) readiness() emuboot.ReadyStore {
	return emuboot.ReadyStore{
		AvdHome: m.Root.AvdHome(), Log: m.Log, Cap: bootSetupCap, ClockMS: readyClockMS,
		Write: func(p string, b []byte, t string) error { return readyWrite(p, b, t) },
		Marker: func(i int, q host.Process, now time.Time) (emuboot.ReadyMarker, bool) {
			mk, ok := m.readSetupMarker(i)
			use, _ := emuboot.Use(mk, ok, q, now)
			return emuboot.ReadyMarker{Round: mk.Round, AliveMS: mk.AliveMS}, use
		},
		ReleaseHeartbeat: m.bootSetupStore().ReleaseHeartbeat,
	}
}

// guestBootIDOf is the guest's boot_id for the readers (one adb shell; "" when it cannot be read).
func (m *Manager) guestBootIDOf(ctx context.Context, i int) func() string {
	return func() string {
		_, id, _ := m.guestBoot(ctx, i, false)
		return id
	}
}

// bootRound binds the visible progress and window keeper to one Start attempt.
// It is not the owner of the start/stop locks. A bridge task owns its own
// overlay across child boots and is the only party that releases that handle.
type bootRound struct {
	m         *Manager
	i         int
	kind      engine.Kind
	task      *bridgeBoot
	id        string
	overlay   *overlayHandle
	published bool
	watched   bool
	keepWatch bool // start the watch with the emulator, also without a boot screen (the new engine on Windows)
}

func (m *Manager) beginBootRound(i int, k engine.Kind, task *bridgeBoot, progress *progressor) *bootRound {
	r := &bootRound{m: m, i: i, kind: k, task: task, id: newRound(), published: true}
	if task != nil {
		r.id, r.overlay = task.State().Round, task.overlay
	} else {
		m.clearBootProgress(i)
		progress.pub = func(step string, done int) { m.publishBootProgress(i, r.id, step, done) }
	}
	return r
}

func (r *bootRound) close() {
	if r.task == nil {
		r.m.clearBootProgress(r.i)
		r.overlay.Release()
	}
}

func (r *bootRound) confirm() {
	if r.task == nil {
		r.overlay.Confirm(emuoverlay.ConfirmWait)
	}
}

func (r *bootRound) watch(q host.Process) {
	if (r.overlay != nil || r.keepWatch) && !r.watched && q.PID != 0 && q.Created != 0 {
		r.watched = true
		r.m.startBootWatch(r.i, q, r.kind)
	}
}

func (r *bootRound) cover(windowed bool, q host.Process) {
	if windowed && r.overlay == nil {
		if !r.published {
			r.m.Log.Warnf("实例 %d 这一轮的标记写不进去，这次不起开机遮罩（开机照常进行）", r.i)
			return
		}
		r.overlay = r.m.startBootOverlay(r.i, r.id)
		if r.task != nil {
			r.task.overlay = r.overlay
		}
	}
	r.watch(q)
}

// startCountBoot is a variable for tests.
var startCountBoot = bootcount.Go

// countBoot hands the outcome of a start to the daily boot count. A start that found the instance already running
// booted nothing.
func (m *Manager) countBoot(i int, res *StartResult, err error) {
	// A canceled wait or failed window attachment leaves the guest's boot
	// outcome unknown. In particular, an adoption has no launcher result.
	if errors.Is(err, errGameWindow) || errors.Is(err, context.Canceled) {
		return
	}
	result := bootcount.Result(err)
	if result == "" || (err == nil && (res == nil || !res.Launched)) {
		return
	}
	startCountBoot(func() (bootcount.Boot, bool) {
		in, err := avd.Get(m.Root, i)
		if err != nil {
			return bootcount.Boot{}, false
		}
		b, ok := emuboot.CountOf(in.Engine, m.Root.InstanceMeta(i), result)
		b.Version, b.GPU = m.Root.ReportVersionText(), bootcount.GPUVendor(precheck.CachedGPUVendorID())
		b.DevelopmentRoot = m.Root.Ports().Base != root.DefaultPortBase
		return b, ok
	})
}
