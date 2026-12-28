package emu

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"time"

	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

func (m *Manager) readStoppedQemu(i int) bootRecord {
	f, err := root.OpenShared(m.stoppedQemuPath(i))
	if err != nil {
		return bootRecord{}
	}
	defer f.Close()
	const maxBytes = 1024
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	var r bootRecord
	if err != nil || len(b) > maxBytes || json.Unmarshal(b, &r) != nil {
		return bootRecord{}
	}
	return r
}

func (m *Manager) recordStoppedQemu(i int, q host.Process) bool {
	r := bootRecord{QemuPID: q.PID, QemuCreated: q.Created}
	if !r.Names(q) {
		return false
	}
	b, err := json.Marshal(r)
	return err == nil && writeFileReplace(m.stoppedQemuPath(i), b, "stop") == nil
}

func (m *Manager) bootStopped(i int, q host.Process) bool {
	return q.PID != 0 && q.Created != 0 && m.readStoppedQemu(i).Names(q) && (m.stopping(i) || !q.Alive())
}

// unregisteredLauncherOf: no qemu is registered for i, but the setup marker of this round names a launcher
// (emulator.exe: PID and creation time) that is still alive. Only that recorded identity is looked at, never a
// process name; a launcher that is gone (or whose PID now names another process) is none. Stop and StopTargets share
// this one judgement of "it may still be running".
func (m *Manager) unregisteredLauncherOf(i int) (host.Process, bool) {
	mk, ok := m.readSetupMarker(i)
	if !ok || mk.EmulatorPID == 0 || mk.EmulatorCreated == 0 {
		return host.Process{}, false
	}
	p := host.Process{PID: mk.EmulatorPID, Created: mk.EmulatorCreated}
	if !p.Alive() {
		return host.Process{}, false
	}
	return p, true
}

// unregisteredLauncher: no qemu is registered for i, but the launcher recorded by this round's setup marker is still
// alive. Its qemu may register yet, so the shutdown state is unknown and already_offline would be a lie (this is the
// case the create cleanup runs into when it is canceled between the launcher starting and qemu registering).
func (m *Manager) unregisteredLauncher(i int) error {
	p, ok := m.unregisteredLauncherOf(i)
	if !ok && engine.Next.Runtime().Process == engine.DarwinNextProcess {
		return emuboot.NextVacantUnderStop(m.Root, i)
	}
	if !ok {
		return nil
	}
	return errs.Newf(errs.Timeout, "实例 %d 的启动程序仍在运行，未能确认是否已关机", i).WithOutput(fmt.Sprintf("launcher pid %d; qemu not registered", p.PID)).
		WithAdvice("请稍等再试，启动程序退出后实例会自己关机")
}

// StopTargets is a sorted snapshot of this root's running instances and instances
// busy with creation, a bridge task's restart or a launcher that is still alive
// without a registered qemu, including gaps without qemu. The process scan,
// metadata, locks and the launcher identity need no adb: List would start the
// private server and ask each instance, up to 5 s out of a 30 s shutdown budget.
func (m *Manager) StopTargets(ctx context.Context) ([]int, error) {
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	insts, err := avd.List(m.Root)
	if err != nil {
		return nil, err
	}
	indexes := make([]int, len(insts))
	for k, in := range insts {
		indexes[k] = in.Index
	}
	procs, err := m.qemus(indexes)
	if err != nil {
		return nil, err
	}
	targets := make([]int, 0, len(indexes))
	for _, i := range indexes {
		if _, ok := procs[i]; !ok {
			if state, _, _ := m.creationAttempt().State(i); state != creationCreating && !m.lockHeld(i, bridgeBootLock) {
				// Same judgement as Stop's unregisteredLauncher: a launcher that is still alive may register its
				// qemu yet, so the instance is a target and Stop reports the real (uncertain) result.
				_, alive := m.unregisteredLauncherOf(i)
				// A window program left running without its engine is stopped too.
				_, windowed := m.windowProgramOf(i, nil)
				if !alive && !windowed && !(engine.Next.Runtime().Process == engine.DarwinNextProcess && m.nextLeasePresent(i)) {
					continue
				}
			}
		}
		targets = append(targets, i)
	}
	slices.Sort(targets)
	return slices.Compact(targets), nil
}

func (m *Manager) stoppedQemuPath(i int) string {
	return filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+".last-stop")
}

// A successful stop stays successful even if adb cannot be retired. Keep
// this optional step inside the remaining stop budget, including lock wait.
func (m *Manager) cleanupIdleAdb(ctx context.Context, left time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, min(left, adbCleanupTimeout))
	defer cancel()
	if err := m.stopIdleAdb(ctx); err != nil {
		m.Log.Warnf("未能清理空闲的私有 adb server（kill-server）：%v", err)
	}
}

func (m *Manager) stopIdleAdb(ctx context.Context) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	gate, err := m.adbIdleLock(ctx)
	if err != nil {
		return err
	}
	defer gate.Unlock()
	var indexes []int
	for i := 0; i <= root.MaxIndex; i++ {
		if !root.ValidIndex(i) {
			continue
		}
		// A creation can already own a slot without any AVD files.
		// The task lock spans bridge restarts. The restart lock alone
		// would also count other ordinary stops as pending starts.
		for _, kind := range []string{"create", "start", "boot", bridgeTaskLock} {
			if held, err := host.ExclusiveLockHeld(m.lockPath(i, kind)); held || err != nil {
				return err
			}
		}
		if _, alive := m.unregisteredLauncherOf(i); alive ||
			(engine.Next.Runtime().Process == engine.DarwinNextProcess && m.nextLeasePresent(i)) {
			return nil
		}
		indexes = append(indexes, i)
	}
	// Ordinary status tolerates a failed snapshot. Here it must never be
	// taken for proof that the last instance has exited.
	procs, err := listQemuProcesses()
	if err != nil {
		return err
	}
	r, err := m.Root.SnapshotRuntime()
	if err != nil {
		return err
	}
	running, err := emuboot.Scan([]*root.Root{r}, indexes, func() ([]host.Process, error) { return procs, nil })
	if err != nil || len(running) != 0 {
		return err
	}
	// A running guest can lose its registration file. Check the last
	// known process identity and the instance listeners independently.
	plan := r.Ports()
	var ports []int
	for _, i := range indexes {
		if rec, ok := m.readBootRecord(i); ok {
			for _, p := range procs {
				if rec.Names(p) {
					return nil
				}
			}
		}
		ports = append(ports, plan.Console(i), plan.Adb(i), plan.Grpc(i))
	}
	if busy, err := host.BusyPorts(ports); err != nil || len(busy) > 0 {
		return err
	}
	return m.withRuntime(r).ADB.StopPrivateServer(ctx)
}
