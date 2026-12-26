// Package ksu owns KernelSU activation, ramdisk proof and the ModAVD KernelSU module.
package ksu

import (
	"context"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// StartOptions is the subset of the manager's start options a KernelSU trial boot uses.
type StartOptions struct {
	Window          bool
	BridgeLocked    bool
	NoBridge        bool
	KernelSURamdisk string
}

// Expectation mirrors emuboot.ServiceExpectation without importing the root package.
type Expectation struct {
	Proxy   bool
	Cleanup bool
}

// ModuleFile is one file in a generated module payload.
type ModuleFile struct {
	Name string
	Data []byte
}

// ServicePayload is the Next service payload used for module matching and packaging.
type ServicePayload struct {
	Files  []ModuleFile
	Sums   map[string]string
	ID     string
	Expect Expectation
}

// ModuleFiles is what a guest probe parsed for one module directory.
type ModuleFiles struct {
	PayloadDigest                              string
	Version, Original, Alias, Actual, SEPolicy string
	Libraries, Services                        map[string]string
	BridgeFiles                                map[string]string
}

// ModuleState is the live and pending Next module state read from the guest.
type ModuleState struct {
	Installed, Disabled, Removed, ConsoleQuiet bool
	ModuleFiles
	Pending *ModuleFiles
}

// NextModuleBoot is the result of Next KernelSU setup for this boot.
type NextModuleBoot struct {
	Restart         bool
	ConsoleQuiet    bool
	BootTraceReason string
	Services        Expectation
}

// LinkerAliasRecord is the host note of the patched linker64 copy.
type LinkerAliasRecord struct {
	OrigSHA256 string `json:"orig_sha256"`
	FixSHA256  string `json:"fix_sha256"`
}

// GuestIO reaches one guest through shell and adb commands.
type GuestIO struct {
	Shell func(command string, timeout time.Duration) adb.Result
	ADB   func(timeout time.Duration, args ...string) adb.Result
}

// LinkerIO is the guest io plus host cache and record paths for linker64 aliasing.
type LinkerIO struct {
	GuestIO
	Cache  string
	Record string
	Play   *LinkerAliasRecord
}

// SetupMode distinguishes a boot this start launched from an adopted one.
type SetupMode int

const (
	SetupAdopted SetupMode = iota
	SetupLaunched
)

// ProgressSink receives the progress steps of Next module installation.
type ProgressSink interface {
	NeedReady()
	Emit(step, msg string, done int)
}

// Span is one phase of a boot trace.
type Span interface {
	Finish(error)
	End(string)
}

// Trace records the phases of a KernelSU setup.
type Trace interface {
	Begin(phase string) Span
}

type noopSpan struct{}

func (noopSpan) Finish(error) {}
func (noopSpan) End(string)   {}

type noopTrace struct{}

func (noopTrace) Begin(string) Span { return noopSpan{} }

func traceBegin(t Trace, phase string) Span {
	if t == nil {
		return noopSpan{}
	}
	return t.Begin(phase)
}

// Service is the environment and callbacks KernelSU needs from its host package.
type Service struct {
	Root *root.Root
	Log  *logx.Logger
	ADB  *adb.Client

	Shell func(context.Context, int, string, time.Duration) adb.Result
	Su    func(context.Context, int, string, time.Duration) adb.Result

	LockBridgeOperation  func(int) (func(), error)
	OverlayPendingError  func(int) error
	Instance             func(int) (*avd.Instance, error)
	RequireWindows       func() error
	CheckEngine          func(*avd.Instance) error
	RequireCreationReady func(int, string) error
	BridgeGuestSupported func(*avd.Ini) bool

	FilesReady   func(dir, kernel string) error
	PatchRamdisk func(stock, ksuinit, ko, out string) error

	FindQemu                func(int) (host.Process, bool, error)
	QemuWindowed            func(host.Process) bool
	Start                   func(context.Context, int, StartOptions) ([]string, error)
	Stop                    func(context.Context, int) ([]string, error)
	PlayStoreNotRunning     func(int) error
	InstallerXNeedsRecovery func(error) bool

	GuestDataCheck func(context.Context, int) error
	GuestInstall   func(context.Context, int, string) error
	GuestStatus    func(context.Context, int) (string, []KernelSUModule, error)
	GuestPurge     func(context.Context, int, bool) (bool, error)
	GuestModInst   func(context.Context, int, string) error
	GuestModRem    func(context.Context, int, string) error

	LinkerIO            func(context.Context, *avd.Instance) *LinkerIO
	BuildLinkerAlias    func(int, *LinkerIO, string) (string, bool)
	LinkerStateScript   string
	NextBridgeSupported func(*avd.Instance) bool
	NextBridgeID        func() string
	NextBridgePair      func() (*NextBridgePair, error)
	ReadServices        func(int, *avd.Instance) (ServicePayload, error)
	Trace               func(context.Context) Trace
}

func (s Service) lockBridgeOperation(i int) (func(), error) {
	if s.LockBridgeOperation == nil {
		return func() {}, nil
	}
	return s.LockBridgeOperation(i)
}

func (s Service) traceOf(ctx context.Context) Trace {
	if s.Trace == nil {
		return nil
	}
	return s.Trace(ctx)
}
