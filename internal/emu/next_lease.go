package emu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// Keep raw AVD lookup available to diagnostics. Only a Manager operation
// needs the host's engine and target-image policy.
func (m *Manager) macNextInstance(i int) (*avd.Instance, error) {
	in, err := avd.Get(m.Root, i)
	if err != nil {
		return nil, err
	}
	if _, err := strictEngine(in); err != nil {
		return nil, err
	}
	if !in.VisibleOnHost() {
		return nil, errs.New(errs.Unsupported, avd.NextOnlyAdvice())
	}
	return in, nil
}

func macNextConfig(in *avd.Instance) bool {
	return in != nil && in.Config != nil && in.VisibleOnHost() && in.Config.Value("abi.type") == "arm64-v8a" &&
		in.Config.Value("hw.cpu.arch") == "arm64" && in.Config.Value("tag.id") == "google_apis_playstore"
}

func nextLeaseBusy(i int) error {
	return errs.Newf(errs.Busy, "实例 %d 的新引擎仍在交接或身份不明，已保留启动租约", i).WithAdvice("请检查此根目录的 pid_*.ini 注册记录、端口和实例锁。其他实例的注册记录不完整也会阻止操作。确认全部进程已退出后才可隔离残留记录，请勿直接删除租约。")
}

func nextProcess(p host.Process) root.NextProcess {
	return root.NextProcess{PID: p.PID, Created: p.Created}
}

func (m *Manager) nextLeasePresent(i int) bool {
	_, err := os.Lstat(m.Root.NextLeasePath(i))
	return !errors.Is(err, os.ErrNotExist)
}

func nextLeaseLock(r *root.Root, i int) (*host.FileLock, error) {
	lock, ok, err := host.Lock(r.NextLeasePath(i)+".lock", 2*time.Second)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nextLeaseBusy(i)
	}
	return lock, nil
}

// A missing process alone is insufficient. An interrupted launch without
// a bound QEMU must be reconciled with a live, verified successor first.
func nextReleased(r *root.Root, l root.NextLease) bool {
	for _, p := range []root.NextProcess{l.Launcher, l.QEMU} {
		if p.PID == 0 || p.Created == 0 || (host.Process{PID: p.PID, Created: p.Created}).Alive() {
			return false
		}
	}
	return adb.NextRegistrationClear(r, l.Instance) && nextPortsAndLockFree(l.AVD, l.Console)
}

func nextPortsAndLockFree(avd string, port int) bool {
	if _, err := os.Lstat(filepath.Join(avd, "hardware-qemu.ini.lock")); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	busy, err := host.BusyPorts([]int{port, port + 1, port + 2})
	return err == nil && len(busy) == 0
}

// Start has already dropped its stop lock. Creation cleanup can race with
// stop --cancel-create too. Never wait here: Stop may be waiting for Start.
// Keep the stop lock through retirement, always before the lease lock.
func (m *Manager) nextVacant(i int) error {
	stop, ok, err := m.tryOperationLock(i, "stop")
	if err != nil {
		return err
	}
	if !ok {
		return nextLeaseBusy(i)
	}
	defer stop.Unlock()
	return nextVacantUnderStop(m.Root, i)
}

// Stop and Delete already hold the stop lock. Recheck under the lease lock
// before retiring a fully released boot, including an abandoned drain.
func nextVacantUnderStop(r *root.Root, i int) error {
	l, err := r.ReadNextLease(i)
	if errors.Is(err, os.ErrNotExist) {
		if !adb.NextRegistrationClear(r, i) || !nextPortsAndLockFree(filepath.Join(r.AvdHome(), root.AvdName(i)+".avd"), r.Ports().Console(i)) {
			return nextLeaseBusy(i)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !nextReleased(r, l) {
		return nextLeaseBusy(i)
	}
	lock, err := nextLeaseLock(r, i)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	current, err := r.ReadNextLease(i)
	if err != nil || current != l || !nextReleased(r, current) {
		return nextLeaseBusy(i)
	}
	return r.ReleaseNextLease(i)
}

type nextSpawn func(string, []string, host.StartOptions) (host.Process, error)

type nextAdmission func(context.Context, root.NextLease, string) error

func (m *Manager) admitMacNext(ctx context.Context, l root.NextLease, exe string) error {
	r, i := m.Root, l.Instance
	if !r.StockPreviewReady() || exe != filepath.Join(l.Program, "emulator") ||
		!adb.NextRegistrationClear(r, i) || !nextPortsAndLockFree(l.AVD, l.Console) {
		return nextLeaseBusy(i)
	}
	for _, ensure := range []func(context.Context, time.Duration) (bool, error){m.ADB.EnsureServer, m.ADB.EnsureScriptServer} {
		up, err := ensure(ctx, adbServerStartTimeout)
		if err != nil {
			return err
		}
		if !up {
			return errs.New(errs.NotReady, "工作区私有 adb 服务尚未就绪")
		}
	}
	return nil
}

// The isolated package has no automatic program garbage collection. The
// reservation pins the complete program tree and frozen SDK/port selection.
func (m *Manager) macNextSpawn(ctx context.Context, i int, admit nextAdmission, spawn nextSpawn) nextSpawn {
	return func(exe string, args []string, opt host.StartOptions) (host.Process, error) {
		r := m.Root
		var none host.Process
		lock, err := nextLeaseLock(r, i)
		if err != nil {
			return none, err
		}
		defer lock.Unlock()
		if _, err := r.ReadNextLease(i); !errors.Is(err, os.ErrNotExist) {
			return none, nextLeaseBusy(i)
		}
		l, err := r.NewNextLease(i)
		if err != nil {
			return none, err
		}
		if err := admit(ctx, l, exe); err != nil {
			return none, err
		}
		if err := ctx.Err(); err != nil {
			return none, err
		}
		if err := r.WriteNextLease(l); err != nil {
			return none, err
		}
		opt.Env = append(opt.Env, root.LaunchIDEnv+"="+l.LaunchID)
		p, err := spawn(exe, args, opt)
		if err != nil {
			return none, rollbackUnstarted(r, l, err)
		}
		l.Launcher, l.Phase = nextProcess(p), "launching"
		if err := r.WriteNextLease(l); err != nil {
			return p, err
		}
		return p, nil
	}
}

// Called under nextLeaseLock. Never remove a replacement reservation or
// infer a failed exec from a timeout, missing PID or malformed helper reply.
func rollbackUnstarted(r *root.Root, l root.NextLease, cause error) error {
	if !errs.DidNotStart(cause) || l.Phase != "intent" {
		return cause
	}
	current, err := r.ReadNextLease(l.Instance)
	if err != nil {
		return errors.Join(cause, err)
	}
	if current != l {
		return errors.Join(cause, nextLeaseBusy(l.Instance))
	}
	return errors.Join(cause, r.ReleaseNextLease(l.Instance))
}

// An intent surviving a crash is recoverable only through a launcher
// carrying its exact launch ID and all independent registration checks.
func bindNext(r *root.Root, i int, q host.Process, bootID string) error {
	lock, err := nextLeaseLock(r, i)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	l, err := r.ReadNextLease(i)
	if err != nil || l.Phase == "draining" {
		return nextLeaseBusy(i)
	}
	if _, ok := adb.NextRuntimeOf(r, q, i); !ok {
		return nextLeaseBusy(i)
	}
	current, ok := host.FindProcess(q.PID)
	if !ok || current.Created != q.Created {
		return nextLeaseBusy(i)
	}
	p, ok := host.FindProcess(current.PPID)
	if !ok || p.Created == 0 || l.Launcher.PID != 0 && l.Launcher != nextProcess(p) {
		return nextLeaseBusy(i)
	}
	if l.QEMU.PID != 0 && l.QEMU != nextProcess(q) {
		return nextLeaseBusy(i)
	}
	if bootID == "" && l.Phase == "ready" {
		return nil
	}
	l.Launcher, l.QEMU, l.Phase = nextProcess(p), nextProcess(q), "bound"
	if bootID != "" {
		if !contract.IsBootID(bootID) {
			return nextLeaseBusy(i)
		}
		l.BootID, l.Phase = bootID, "ready"
	}
	return r.WriteNextLease(l)
}

func (m *Manager) readyMacNext(ctx context.Context, i int, q host.Process, bootID string) error {
	if !contract.IsBootID(bootID) {
		return nextLeaseBusy(i)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	session, err := m.ADB.NextSession(ctx, i, q)
	if err != nil {
		return err
	}
	for {
		id, err := session.GuestID(ctx)
		if err == nil && id == bootID && session.Ready(ctx, id) {
			return bindNext(m.Root, i, q, id)
		}
		if !sleepOrDone(ctx, 250*time.Millisecond) {
			return nextLeaseBusy(i)
		}
	}
}
