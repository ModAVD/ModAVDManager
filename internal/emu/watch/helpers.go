package watch

import (
	"context"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	emuoverlay "modavd/internal/emu/overlay"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// Service wires Manager primitives into the boot watcher, host sample watcher,
// and guest resource watcher.
type Service struct {
	Root              *root.Root
	Log               *logx.Logger
	ADB               *adb.Client
	LockPath          func(int, string) string
	LockHeld          func(int, string) bool
	Stopping          func(int) bool
	Wait              func(time.Duration)
	SpawnBootProcess  func(exe string, args []string, opt host.StartOptions) (host.Process, error)
	ReadOverlayMark   func(int) (emuoverlay.Mark, bool)
	RecoverOverlay    func(int)
	ReadStoppedQemu   func(int) contract.BootRecord
	OpenLogFile       func(dir, prefix, suffix string) string
	NewestEmulatorLog func(i int, since time.Time) string
	StartForWatch     func(ctx context.Context, i int, q host.Process) (totalSeconds float64, warnings int, err error)
	PushGuestScript   func(context.Context, int, string) (string, bool)
	Shell             func(context.Context, int, string, time.Duration) adb.Result
	GuestBootRead     func(i int, reregister bool) (booted bool, bootID string, missing bool)
	ServerIdentity    func() (starts uint64, pid uint32)
	ScriptServerUp    func() (bool, error)
	EnsureScriptSrv   func(context.Context) (bool, error)
	ShareScriptSrv    func(context.Context, int) (bool, error)
	WatchSmartMemory  func(context.Context, int, host.Process)
}

func (s *Service) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

func (s *Service) lockHeld(i int, kind string) bool {
	if s == nil || s.LockHeld == nil {
		return false
	}
	return s.LockHeld(i, kind)
}

func (s *Service) stopping(i int) bool {
	if s == nil || s.Stopping == nil {
		return false
	}
	return s.Stopping(i)
}

func (s *Service) serverIdentity() (uint64, uint32) {
	if s != nil && s.ServerIdentity != nil {
		return s.ServerIdentity()
	}
	if s == nil || s.ADB == nil {
		return 0, 0
	}
	return s.ADB.ServerStarts(), s.ADB.ServerPID()
}

func (s *Service) scriptServerUp() (bool, error) {
	if s != nil && s.ScriptServerUp != nil {
		return s.ScriptServerUp()
	}
	return s.ADB.ScriptServerUp()
}

func (s *Service) ensureScriptServer(ctx context.Context) (bool, error) {
	if s != nil && s.EnsureScriptSrv != nil {
		return s.EnsureScriptSrv(ctx)
	}
	return s.ADB.EnsureScriptServer(ctx, 10*time.Second)
}

func (s *Service) shareScriptServer(ctx context.Context, console int) (bool, error) {
	if s != nil && s.ShareScriptSrv != nil {
		return s.ShareScriptSrv(ctx, console)
	}
	return s.ADB.ShareWithScriptServer(ctx, console)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func withStatus(cmd, remote string) string {
	return contract.WithGuestStatus(cmd, remote)
}

func cutStatus(out string) (before, status string) {
	return contract.CutGuestStatus(out)
}

func parseStatusLines(s string) map[string]string {
	return contract.ParseGuestStatusLines(s)
}
