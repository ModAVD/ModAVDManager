package boot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// NextLeaseBusy reports a macOS Next launch whose owner cannot yet be ruled out.
func NextLeaseBusy(i int) error {
	return errs.Newf(errs.Busy, "实例 %d 的新引擎仍在交接或身份不明，已保留启动租约", i).WithAdvice("请检查此根目录的 pid_*.ini 注册记录、端口和实例锁。其他实例的注册记录不完整也会阻止操作。确认全部进程已退出后才可隔离残留记录，请勿直接删除租约。")
}

// NextProcess captures both parts of the process identity recorded in a lease.
func NextProcess(p host.Process) root.NextProcess {
	return root.NextProcess{PID: p.PID, Created: p.Created}
}

// LockNextLease serializes updates to the launch journal. Take any required
// instance operation locks before it.
func LockNextLease(r *root.Root, i int) (*host.FileLock, error) {
	lock, ok, err := host.Lock(r.NextLeasePath(i)+".lock", 2*time.Second)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, NextLeaseBusy(i)
	}
	return lock, nil
}

// NextReleased requires more than a missing process. An interrupted launch
// without a bound QEMU needs a live, verified successor first.
func NextReleased(r *root.Root, l root.NextLease) bool {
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

// CheckNextLaunch verifies the program and the reserved instance before
// the manager starts the private ADB servers.
func CheckNextLaunch(r *root.Root, l root.NextLease, exe string) error {
	i := l.Instance
	if !r.StockPreviewReady() || exe != filepath.Join(l.Program, "emulator") ||
		!adb.NextRegistrationClear(r, i) || !nextPortsAndLockFree(l.AVD, l.Console) {
		return NextLeaseBusy(i)
	}
	return nil
}

// NextVacantUnderStop requires the stop lock. Recheck under the lease lock
// before retiring a fully released boot, including an abandoned drain.
func NextVacantUnderStop(r *root.Root, i int) error {
	l, err := r.ReadNextLease(i)
	if errors.Is(err, os.ErrNotExist) {
		if !adb.NextRegistrationClear(r, i) || !nextPortsAndLockFree(filepath.Join(r.AvdHome(), root.AvdName(i)+".avd"), r.Ports().Console(i)) {
			return NextLeaseBusy(i)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !NextReleased(r, l) {
		return NextLeaseBusy(i)
	}
	lock, err := LockNextLease(r, i)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	current, err := r.ReadNextLease(i)
	if err != nil || current != l || !NextReleased(r, current) {
		return NextLeaseBusy(i)
	}
	return r.ReleaseNextLease(i)
}

// NextSpawn starts the selected launcher with the reserved launch ID.
type NextSpawn func(string, []string, host.StartOptions) (host.Process, error)

// WithNextLease wraps the selected launcher in a macOS Next reservation.
// The reservation pins the complete program tree and frozen SDK/port selection.
func WithNextLease(ctx context.Context, r *root.Root, i int,
	admit func(context.Context, root.NextLease, string) error, spawn NextSpawn) NextSpawn {
	return func(exe string, args []string, opt host.StartOptions) (host.Process, error) {
		var none host.Process
		lock, err := LockNextLease(r, i)
		if err != nil {
			return none, err
		}
		defer lock.Unlock()
		if _, err := r.ReadNextLease(i); !errors.Is(err, os.ErrNotExist) {
			return none, NextLeaseBusy(i)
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
		l.Launcher, l.Phase = NextProcess(p), "launching"
		if err := r.WriteNextLease(l); err != nil {
			return p, err
		}
		return p, nil
	}
}

// Called under LockNextLease. Never remove a replacement reservation or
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
		return errors.Join(cause, NextLeaseBusy(l.Instance))
	}
	return errors.Join(cause, r.ReleaseNextLease(l.Instance))
}

// BindNext recovers an intent surviving a crash only through a launcher
// carrying its exact launch ID and all independent registration checks.
func BindNext(r *root.Root, i int, q host.Process, bootID string) error {
	lock, err := LockNextLease(r, i)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	l, err := r.ReadNextLease(i)
	if err != nil || l.Phase == "draining" {
		return NextLeaseBusy(i)
	}
	if _, ok := adb.NextRuntimeOf(r, q, i); !ok {
		return NextLeaseBusy(i)
	}
	current, ok := host.FindProcess(q.PID)
	if !ok || current.Created != q.Created {
		return NextLeaseBusy(i)
	}
	p, ok := host.FindProcess(current.PPID)
	if !ok || p.Created == 0 || l.Launcher.PID != 0 && l.Launcher != NextProcess(p) {
		return NextLeaseBusy(i)
	}
	if l.QEMU.PID != 0 && l.QEMU != NextProcess(q) {
		return NextLeaseBusy(i)
	}
	if bootID == "" && l.Phase == "ready" {
		return nil
	}
	l.Launcher, l.QEMU, l.Phase = NextProcess(p), NextProcess(q), "bound"
	if bootID != "" {
		if !contract.IsBootID(bootID) {
			return NextLeaseBusy(i)
		}
		l.BootID, l.Phase = bootID, "ready"
	}
	return r.WriteNextLease(l)
}
