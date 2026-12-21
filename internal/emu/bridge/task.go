// Package bridgeboot owns the status and restart lock of one multi-boot task.
package bridge

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// TaskLock is owned by the outer start; RestartLock from the first restart.
const (
	TaskLock    = "bridge-task"
	RestartLock = "bridge-boot"
	PrepShare   = 500
)

type BootStore struct {
	Root        *root.Root
	Log         *logx.Logger
	TaskHeld    func(int) bool
	WriteAtomic func(string, []byte, string) error
}

// Task is only called by the outer start and its synchronous child boots.
type Task struct {
	i              int
	store          BootStore
	state          contract.BridgeBootState
	from           int
	lock           *host.FileLock
	prep           bool
	forward        func(contract.Progress)
	tryRestartLock func() (*host.FileLock, bool, error)
	running        func() (bool, error)
}

func NewTask(i int, store BootStore, state contract.BridgeBootState, forward func(contract.Progress),
	tryRestartLock func() (*host.FileLock, bool, error), running func() (bool, error)) *Task {
	return &Task{i: i, store: store, state: state, forward: forward, tryRestartLock: tryRestartLock, running: running}
}

func (b *Task) State() contract.BridgeBootState    { return b.state }
func (b *Task) Prepare(next bool)                  { b.prep = next }
func (b *Task) Forward(fn func(contract.Progress)) { b.forward = fn }

// ReleaseRestart must run after the owner has released its overlay.
func (b *Task) ReleaseRestart() {
	if b.lock != nil {
		b.lock.Unlock()
		b.lock = nil
	}
}

// Complete reports success after the owner has confirmed its overlay.
func (b *Task) Complete(seconds float64) {
	if b.forward != nil {
		b.forward(contract.Progress{Step: "done", Message: fmt.Sprintf("实例 %d 已就绪（共 %.1f 秒）", b.i, seconds), Done: contract.ProgressTotal, Total: contract.ProgressTotal})
	}
}

func (s BootStore) Path(i int) string {
	return filepath.Join(s.Root.AvdHome(), "."+root.AvdName(i)+".bridge-boot.json")
}

// readBridgeBoot is the task of instance i; ok only while the start that owns it holds bridgeTaskLock.
func (s BootStore) Read(i int) (contract.BridgeBootState, bool) {
	var state contract.BridgeBootState
	data, err := os.ReadFile(s.Path(i))
	if err != nil || json.Unmarshal(data, &state) != nil || state.Round == "" {
		return contract.BridgeBootState{}, false
	}
	return state, s.TaskHeld(i)
}

func (s BootStore) Clear(i int) {
	if err := os.Remove(s.Path(i)); err != nil && !os.IsNotExist(err) {
		s.Log.Debugf("实例 %d 删不掉执行桥开机进度: %v", i, err)
	}
}

func (b *Task) Publish() {
	data, err := json.Marshal(b.state)
	if err == nil {
		err = b.store.WriteAtomic(b.store.Path(b.i), data, b.state.Round)
	}
	if err != nil {
		b.store.Log.Debugf("实例 %d 记不下执行桥开机进度: %v", b.i, err)
	}
}

// progress is the Progress of the task's boots, put on one bar for the whole task (the boot screen, status and the
// caller read it; ModAVD/ModAVD#383). The first boot keeps its own values, or spreads over the first PrepShare
// when it is known to be followed by a restart (prep). The bridge's step holds the bar where it is (the script says
// nothing about how far it is). A boot after a restart spreads over the rest of the bar from where the restart put it.
// A boot's "done" is not the task's: the bar stays below 100 % until finish.
func (b *Task) Progress(p contract.Progress) {
	step, msg, done := p.Step, p.Message, min(max(p.Done, 0), contract.ProgressTotal)
	switch {
	case b.state.Restarting:
		done = b.from + (contract.ProgressTotal-1-b.from)*done/contract.ProgressTotal
	case b.prep:
		done = done * PrepShare / contract.ProgressTotal
	}
	switch {
	case step == "bridge":
		done = b.state.Done
	case step == "done":
		step, msg, done = contract.ReadyStepBoot, "正在完成开机设置", b.state.Done
		b.state.SetUp = true
	case b.state.Restarting && (step == "launch" || step == "boot"):
		step = "bridge-restart"
	}
	b.emit(step, msg, min(done, contract.ProgressTotal-1))
}

// setUp is called right before a boot of the task is recorded as set up (from then on status reads that boot as online):
// the task speaks for the instance from here, so status goes on saying starting, with no online between the setup's
// end and the task's own "done". A nil task has nothing to do.
func (b *Task) SetUp() {
	if b == nil || b.state.SetUp {
		return
	}
	b.state.SetUp = true
	b.Publish()
}

// restart is called right before each bridgeRestart of the task. From the first one until the task ends, a stop that is
// not the task's own is errs.Busy. errs.Canceled when a stop got there first: one under way holds bridgeBootLock, one
// that is over has left no qemu. Either way the instance was shut down on purpose (modavd stop, AUTO-MAS stopping its
// task, the window's ×) and is not booted again. A nil task (a create's setup, `modavd bridge`) has nothing to do.
func (b *Task) Restart() error {
	if b == nil {
		return nil
	}
	l := b.lock
	if l == nil {
		var ok bool
		var err error
		if l, ok, err = b.tryRestartLock(); err != nil {
			return err
		} else if !ok {
			return b.stopped()
		}
	}
	if running, err := b.running(); err != nil || !running {
		if b.lock == nil {
			l.Unlock() // taken just now: a task that does not restart does not keep it (a stop is not busy meanwhile)
		}
		if err != nil {
			return err
		}
		return b.stopped()
	}
	b.lock = l
	b.state.SetUp, b.state.Restarting = true, true
	// the first quarter of what is left is the bridge's (its script and the shutdown), the rest the next boot's
	b.from = b.state.Done + (contract.ProgressTotal-1-b.state.Done)/4
	b.emit("bridge-restart", "正在为执行桥重新开机…", b.from)
	return nil
}

func (b *Task) stopped() error {
	return errs.WithDetail(errs.Newf(errs.Canceled, "实例 %d 开机途中被关机，不再为执行桥重启", b.i), errs.Reason, "stopped")
}

func (b *Task) emit(step, message string, done int) {
	b.state.Step = step
	b.state.Done = max(b.state.Done, done)
	b.Publish()
	if b.forward != nil {
		b.forward(contract.Progress{Step: step, Message: message, Done: b.state.Done, Total: contract.ProgressTotal})
	}
}
