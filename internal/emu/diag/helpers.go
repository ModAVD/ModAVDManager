package diag

import (
	"context"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// Service wires Manager primitives into the diagnostics, logcat, retention,
// crash archive, boot failure, shutdown recording, and clocksource operations.
type Service struct {
	Root             *root.Root
	Log              *logx.Logger
	ADB              *adb.Client
	Reader           *OperationalReader
	WithRuntime      func(*root.Root) *Service
	RequireWindows   func() error
	Instance         func(int) (*avd.Instance, error)
	StrictEngine     func(*avd.Instance) (engine.Spec, error)
	RequireFeature   func(engine.Spec, bool, string) error
	RequireNextSvcs  func(*avd.Instance, bool) error
	NextSvcsAvail    func(*avd.Instance) bool
	NextBufferScript func(bool) string
	LockPath         func(int, string) string
	LockHeld         func(int, string) bool
	Stopping         func(int) bool
	QemuOf           func(int) (host.Process, bool, error)
	FindQemu         func(int) (host.Process, bool, error)
	ReadBootRecord   func(int) (contract.BootRecord, bool)
	Shell            func(context.Context, int, string, time.Duration) adb.Result
	Su               func(context.Context, int, string, time.Duration) adb.Result
	ServerProcess    func() host.Process
}

func (s *Service) log() *logx.Logger {
	if s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

func (s *Service) serverProcess() host.Process {
	if s.ServerProcess != nil {
		return s.ServerProcess()
	}
	return PrivateServerProcess(s.Root)
}

func (s *Service) withRuntime(r *root.Root) *Service {
	if s.WithRuntime != nil {
		return s.WithRuntime(r)
	}
	c := *s
	c.Root = r
	return &c
}

func (s *Service) instanceOf(i int) (*avd.Instance, error) {
	if s.Instance == nil {
		return nil, nil
	}
	return s.Instance(i)
}

func (s *Service) qemuOf(i int) (host.Process, bool, error) {
	if s.QemuOf == nil {
		return host.Process{}, false, nil
	}
	return s.QemuOf(i)
}
