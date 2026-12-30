package ui

// 设置 → 更新 where the full package is a Linux one (API.md "更新"). There is no command line to hand the swap to: the job
// prepares the new package next to the installed one, looks for programs in the way, stops the instances and ends the
// server. The launcher (cmd/modavd-gui) then puts the package in place and starts the new manager (update.LinuxUpdate).

import (
	"context"
	"net/http"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/update"
)

// PackageUpdater is update.LinuxUpdate, which the launcher owns.
type PackageUpdater interface {
	Status() *update.Status
	Check(context.Context) (*update.Status, error)
	Prepare(ctx context.Context, id string, report func(update.Progress)) (version string, finish func(install bool), err error)
	Blockers(stopping []int) ([]string, error)
}

// updateStatus is what is known without asking the source.
func (s *server) updateStatus(u *update.Updater) *update.Status {
	if s.pkg != nil {
		return s.pkg.Status()
	}
	return u.Status()
}

func (s *server) checkUpdate(ctx context.Context) (*update.Status, error) {
	if s.pkg != nil {
		return s.pkg.Check(ctx)
	}
	return s.updater().Check(ctx)
}

// packageInstallable: 更新 is offered for a Linux package. It is not when the root is none, or when this manager is not
// the one in it: the reason is then in st, and the page says that the update is up to the user.
func (s *server) packageInstallable(st *update.Status) bool {
	if st.CurrentVersion == "" {
		return false
	}
	if s.pkg == nil || s.reopen == nil {
		st.Updatable = false
		st.NotUpdatableReason, st.Advice = "正在运行的管理器不在这个整包里，不能更新它", "请运行根目录里的 modavd-gui"
		return false
	}
	return true
}

func (s *server) applyPackage(w http.ResponseWriter, v updateView, id string, confirmed *[]int) {
	switch {
	case !v.CanInstall || !v.Updatable:
		writeError(w, errs.New(errs.Unsupported, v.NotUpdatableReason).WithAdvice(v.Advice))
	case confirmed == nil || id == "" || v.Checking || id != v.PackageID:
		writeError(w, errs.New(errs.NotReady, "要安装的版本没有确认，或者已经不是最新的").WithAdvice("请重新检查更新"))
	default:
		s.startUpdateJob(w, func(ctx context.Context, j *job, b backend) (any, error) {
			return s.packageJob(ctx, j, b, id, *confirmed)
		})
	}
}

func (s *server) packageJob(ctx context.Context, j *job, b backend, id string, confirmed []int) (any, error) {
	version, finish, err := s.pkg.Prepare(ctx, id, func(p update.Progress) { s.setDiagProgress(j, updateProgress(p)) })
	if err != nil {
		if errs.CodeOf(err) == errs.NotReady {
			// what was checked cannot be installed any more: only a new check offers something again
			s.upd.mu.Lock()
			s.upd.checked = nil
			s.upd.mu.Unlock()
		}
		return nil, err
	}
	install := false
	defer func() { finish(install) }()
	shown := strings.TrimPrefix(version, "v")
	if err := s.enterUpdateExclusive(ctx, j, shown); err != nil {
		return nil, err
	}
	targets, err := b.StopTargets(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.packageFree(targets); err != nil {
		return nil, err
	}
	if err := noneCreating(ctx, b, "再点「更新」，不用重新下载"); err != nil {
		return nil, err
	}
	stopped, err := s.stopForUpdate(ctx, j, b, shown, &confirmed)
	if err != nil {
		return nil, err
	}
	if left, err := b.StopTargets(ctx); err != nil {
		return nil, err
	} else if len(left) > 0 {
		return nil, errs.New(errs.Busy, "还有实例在运行，新版没有换上").WithAdvice("请再点一次「更新」")
	}
	if err := s.packageFree(nil); err != nil {
		return nil, err
	}
	s.setProgress(j, jobProgress{Step: "handoff", Message: "正在换上 " + shown})
	// cancelJob uses the same mutex: a canceled update is never put in place
	s.jobs.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.jobs.mu.Unlock()
		return nil, errs.Wrap(errs.Canceled, err, "已取消")
	}
	s.handingOff.Store(true)
	install = true
	s.jobs.mu.Unlock()
	go s.handoffExit(j)
	return &updateResult{Handoff: true, Version: version, Stopped: stopped,
		Message: "管理器会关闭，换上 " + shown + " 后自动重新打开"}, nil
}

func (s *server) packageFree(stopping []int) error {
	names, err := s.pkg.Blockers(stopping)
	if err == nil && len(names) > 0 {
		err = update.LinuxBlocked(names)
	}
	return err
}
