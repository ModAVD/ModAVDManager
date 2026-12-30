package main

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/ui"
	"modavd/internal/update"
)

// rootManager is the manager of a Linux package.
func rootManager(r *root.Root) string { return filepath.Join(r.Dir, "modavd-gui") }

// fromRoot: this process is the root's own manager, not one from another folder that was given the root. Only the answer
// at the start of the process counts, see run.
func fromRoot(r *root.Root) bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	own, err := filepath.EvalSymlinks(filepath.Dir(exe))
	if err != nil {
		return false
	}
	dir, err := filepath.EvalSymlinks(r.Dir)
	return err == nil && own == dir && filepath.Base(exe) == filepath.Base(rootManager(r))
}

// lockForStart is lockInstance. The manager that an update has started tries for a moment longer: one that was opened by
// hand meanwhile holds the lock until it has seen that the update is not its own.
func lockForStart(r *root.Root, id update.HandoffID) (*instance, error) {
	inst, err := lockInstance(r)
	for end := time.Now().Add(5 * time.Second); err == nil && inst == nil && update.LinuxSuccessor(r, id) && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
		inst, err = lockInstance(r)
	}
	return inst, err
}

// startPackage deals with an update of the Linux package that is under way or was cut off, under the manager's lock.
// own: fromRoot, asked before. done: this process ends with code. A nil pkg: the computer has no Linux packages.
func startPackage(r *root.Root, inst *instance, args []string, id update.HandoffID, own bool, log *logx.Logger) (pkg *update.LinuxUpdate, code int, done bool) {
	pkg = update.NewLinuxUpdate(r, log)
	if pkg == nil {
		return nil, 0, false
	}
	action, err := pkg.Start(id)
	switch {
	case err != nil:
		log.Errorf("%v", err)
		inst.release()
		fatalErr("管理器启动失败", err)
		return nil, 1, true
	case action == update.LinuxWait:
		log.Infof("%s", update.UpdatingMessage)
		notice(update.UpdatingMessage)
		return nil, 0, true
	case action == update.LinuxRestart && own:
		return nil, runRootManager(r, inst, args, log), true
	}
	return pkg, 0, false
}

// runRootManager replaces this process by the manager that is now in the root. It returns only when that failed.
func runRootManager(r *root.Root, inst *instance, args []string, log *logx.Logger) int {
	inst.release()
	exe := rootManager(r)
	err := syscall.Exec(exe, append([]string{exe}, args...), os.Environ())
	log.Errorf("%s: %v", exe, err)
	fatal("原来的版本已经恢复，但没能自动打开，请再打开一次管理器。")
	return 1
}

// finishPackage puts the prepared package in place after the server has closed, and starts the manager in it. The lock of
// this one is held until then.
func finishPackage(r *root.Root, pkg *update.LinuxUpdate, inst *instance, reopen *ui.Reopen, log *logx.Logger) int {
	inst.clearState() // a launch meanwhile waits for the new manager instead of asking a closed one
	err := pkg.Finish(inst.release, func(id update.HandoffID) (update.ManagerProcess, error) {
		return host.StartDetached(rootManager(r), append(slices.Clone(reopen.Args), update.HandoffArg, string(id)),
			host.StartOptions{Dir: r.Dir, OutputPath: filepath.Join(r.LogsDir(), update.ManagerUpdateLog)})
	})
	if err != nil {
		log.Errorf("%v", err)
		fatalErr("更新没有完成", err)
		return 1
	}
	return 0
}
