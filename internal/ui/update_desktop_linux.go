//go:build linux && amd64

package ui

import (
	"context"
	"io"
	"net/http"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/update"
)

const linuxDesktop = true

func (s *server) linuxDesktopStatus(u *update.Updater, st *update.Status) {
	var exe string
	if s.reopen != nil {
		exe = s.reopen.Exe
	}
	u.LinuxDesktopStatus(st, exe)
}

func (s *server) checkForUpdates(ctx context.Context) (*update.Status, error) {
	u := s.updater()
	st, err := u.CheckLinuxDesktop(ctx)
	if err == nil {
		s.linuxDesktopStatus(u, st)
	}
	return st, err
}

func (s *server) applyLinuxDesktop(w http.ResponseWriter, confirmed *[]int, version string) bool {
	s.upd.mu.Lock()
	checked, checking := s.upd.checked, s.upd.checking
	s.upd.mu.Unlock()
	if s.reopen == nil || confirmed == nil || checking || checked == nil || !checked.UpdateAvailable || !checked.Updatable ||
		version == "" || version != checked.LatestVersion {
		writeError(w, errs.New(errs.NotReady, "请重新检查 Linux 更新并确认要安装的版本"))
		return true
	}
	s.respondJob(w)(s.startRootJob(kindUpdate, func(ctx context.Context, j *job, b backend) (any, error) {
		return s.linuxUpdateJob(ctx, j, b, checked, confirmed)
	}))
	return true
}

func (s *server) linuxUpdateJob(ctx context.Context, j *job, b backend, checked *update.Status, confirmed *[]int) (any, error) {
	u := update.New(s.root, s.log, update.Options{Progress: func(p update.Progress) {
		s.setDiagProgress(j, updateProgress(p))
	}})
	version := strings.TrimPrefix(checked.LatestVersion, "v")
	pipe, err := u.PrepareLinuxDesktop(ctx, checked, s.reopen.Exe, s.reopen.Args)
	if err != nil {
		return nil, err
	}
	defer pipe.Close() // EOF without commit aborts the installer.
	if err := s.enterUpdateExclusive(ctx, j, version); err != nil {
		return nil, linuxShutdownError(err)
	}
	stopped, err := s.stopForUpdate(ctx, j, b, version, confirmed)
	if err != nil {
		return nil, linuxShutdownError(err)
	}
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := io.WriteString(pipe, "commit\n"); err != nil {
		return nil, err
	}
	s.handingOff.Store(true)
	go s.handoffExit(j)
	return &updateResult{Handoff: true, Version: checked.LatestVersion, Stopped: stopped,
		Message: "管理器会关闭，换上 " + version + " 后自动重新打开"}, nil
}

func linuxShutdownError(err error) error {
	if errs.CodeOf(err) == errs.Busy {
		e := *errs.As(err)
		return e.WithAdvice("请等其他任务完成，重新确认要关的实例后再下载更新")
	}
	return err
}
