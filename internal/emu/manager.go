// Package emu is the instance lifecycle on one ModAVD root: list / info / create / update / delete, start (boot +
// the per-boot tuning + the one-time first-boot setup), stop (Android shutdown, falling back to sync + kill), host
// checks. The CLI and the MCP server are thin layers over Manager.
//
// Port of AUTO-MAS app/utils/common/emulator2/avd/{manager,precheck}.py, minus what belongs to AUTO-MAS itself
// (launching games, MAA / MaaFW wiring, the freeze watchdog of a long-running process, updates). Every step and
// timeout there was measured on real instances; the reasons are kept in the comments of the port.
//
// Concurrency: AUTO-MAS serializes open / close per instance in memory. modavd runs as separate processes, so the
// same rules use lock files in <root>\avd (see lockPath): a start waits for another start and for a stop to finish;
// a stop waits for another stop but not for a start (an instance can be stopped while it boots).
package emu

import (
	"context"
	"modavd/internal/emu/shutdown"
	"os"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/guestime"
	"modavd/internal/emu/livetouch"
	"modavd/internal/emu/precheck"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/regional"
	"modavd/internal/root"
)

// Timeouts, from AUTO-MAS constants.py where they exist there.
const (
	DefaultBootTimeout = contract.DefaultBootTimeout
	statusAdbTimeout   = contract.StatusAdbTimeout

	adbServerStartOnClose = shutdown.AdbServerStartOnClose
	homeTimeout           = shutdown.HomeTimeout
	shutdownSyncTimeout   = shutdown.ShutdownSyncTimeout
	gracefulDeadline      = shutdown.GracefulDeadline
	syncTimeout           = shutdown.SyncTimeout
	consoleKillTimeout    = shutdown.ConsoleKillTimeout
	closeTimeout          = shutdown.CloseTimeout
	forceKillWait         = shutdown.ForceKillWait
	fallbackSyncTimeout   = shutdown.FallbackSyncTimeout
	fallbackKillMin       = shutdown.FallbackKillMin
	fallbackKillMax       = shutdown.FallbackKillMax
	fallbackForceKillWait = shutdown.FallbackForceKillWait
	minFreeDiskGBToBoot   = precheck.MinFreeDiskGBToBoot
	guestTmpDir           = "/data/local/tmp"
	sdcardMountWait       = 60 * time.Second
)

// Manager works on one root. Log gets the progress messages.
type Manager struct {
	Root             *root.Root
	Log              *logx.Logger
	ADB              *adb.Client
	diagnosticReader *operationalDiagnostics
	typing           *guestime.Sessions
	touch            *livetouch.Screens
	guests           *emuboot.GuestStates
	hostLanguage     func() (string, error)
	hostTimeZone     func() (string, error)
}

func New(r *root.Root, log *logx.Logger) *Manager {
	if log == nil {
		log = logx.Nop()
	}
	m := &Manager{Root: r, Log: log, ADB: adb.New(r, log), diagnosticReader: &operationalDiagnostics{}, typing: &guestime.Sessions{}, touch: livetouch.New(r), guests: emuboot.GuestStatesOf(r.Dir),
		hostLanguage: regional.HostLanguage, hostTimeZone: regional.HostTimeZone}
	m.ADB.Booting = func(serial string) bool {
		port, ok := consolePortOfSerial(serial)
		if !ok {
			return false
		}
		i, ok := m.Root.Ports().IndexOfConsole(port)
		return ok && m.booting(i)
	}
	if root.NativeDarwin {
		m.typing.Verify = func(i, port int, serial string) bool { return adb.VerifyNextInput(r, i, port, serial) }
	}
	m.ADB.OnReregistered = m.logcatAfterReregister
	return m
}

// withLog returns a copy of m whose logger also feeds sink (used to collect warnings of one call). Its adb client
// shares m's hook tracking, so m.Wait also waits for the hooks the copy started.
func (m *Manager) withLog(sink logx.Sink) *Manager {
	c := *m
	c.Log = m.Log.Tee(sink)
	c.ADB = m.ADB.Derive(c.Log, c.logcatAfterReregister)
	return &c
}

func (m *Manager) withRuntime(r *root.Root) *Manager {
	c := *m
	c.Root = r
	c.ADB = m.ADB.Derive(c.Log, c.logcatAfterReregister)
	c.ADB.Root = r
	c.ADB.Booting = func(serial string) bool {
		port, ok := consolePortOfSerial(serial)
		if !ok {
			return false
		}
		i, ok := r.Ports().IndexOfConsole(port)
		return ok && c.booting(i)
	}
	return &c
}

// Wait waits up to timeout for the background work of this Manager and of the copies it made for single calls: the
// hooks that restart the logcat capture after a re-registration (adb.Client.WaitHooks). A short-lived process (the
// CLI after a command, MCP once its client is gone) calls it before it exits; otherwise an exit between ending the
// old capture and starting the new one leaves the instance without a guest log until its next start.
func (m *Manager) Wait(timeout time.Duration) {
	if m.ADB != nil {
		m.ADB.WaitHooks(timeout)
	}
}

func consolePortOfSerial(serial string) (int, bool) { return contract.ConsolePortOfSerial(serial) }

// tail keeps the last n bytes of s (on a rune boundary), whitespace-trimmed.
func tail(s string, n int) string {
	return contract.Tail(s, n)
}

func (m *Manager) instance(i int) (*avd.Instance, error) {
	if !root.ValidIndex(i) {
		return nil, errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", i)
	}
	if engine.Next.Runtime().Process == engine.DarwinNextProcess {
		return m.macNextInstance(i)
	}
	in, err := avd.Get(m.Root, i)
	if err == nil && !in.VisibleOnHost() {
		return nil, errs.New(errs.Unsupported, avd.LinuxNextOnly)
	}
	return in, err
}

// engineOptions are the engines beyond the classic one that the create form may
// offer on this host, with their options: every engine For can run here that is
// not still behind the preview switch. Empty on a host that cannot run any of
// them, so the classic JSON stays as it was.
func (m *Manager) engineOptions() []EngineOption {
	var out []EngineOption
	for _, k := range []engine.Kind{engine.Next} {
		if spec, ok := engine.For(k); ok && engine.Offered(spec) {
			out = append(out, EngineOption{Kind: string(k), EngineCaps: engineCaps(k), DataEncryptionOption: avd.DataEncryptionConfigurable(root.CurrentPlatform(), k)})
		}
	}
	return out
}

// PlatformInfo is the part of RootInfo that platform p decides, the same for every root. The help of the command line
// and the MCP tools read it too, so they offer what the API declares.
func PlatformInfo(p root.Platform) RootInfo {
	caps := p.Capabilities()
	return RootInfo{
		Capabilities:             caps,
		RegionalSupported:        p.Windows(),
		GameImportSupported:      p.Windows(),
		KeymapSupported:          p.Windows(),
		HomepageSupported:        caps.OpenFolders, // the same desktop opener
		ArrangeWindowsSupported:  p.Windows(),
		LiveLogcatSupported:      p.Linux(), // the manager keeps no logcat file there
		ManualSDKAdvice:          p.ManualSDKAdvice(),
		InstanceArchiveSupported: instanceArchiveSupported(p),
	}
}

// RootInfo describes the root without asking any instance.
func (m *Manager) RootInfo() RootInfo {
	// Read the SDK and ports together for display. Invalid legacy plans
	// must still be reportable even if a launch would reject them.
	r, err := m.Root.LaunchRuntime()
	if err != nil {
		r = m.Root
	}
	info := PlatformInfo(root.CurrentPlatform())
	info.Root = r.Dir
	info.SDK = r.RuntimeSDK()
	info.LocalSDK = r.LocalSDKRoot() != ""
	info.AdbExe = r.AdbExe()
	info.AdbServerPort = r.AdbServerPort()
	info.ScriptAdbServerPort = r.ScriptAdbServerPort()
	info.PortBase = r.Ports().Base
	info.Version = r.VersionText()
	// The engines the create form may offer: the new engine is open, so this is
	// every engine this host can run (none on macOS).
	info.Engines = m.engineOptions()
	info.PreviewEngines = len(info.Engines) > 0
	b, _ := r.EmulatorBuild()
	info.SetBuild(b)
	// The new engine's version, only when it is installed: a classic root's JSON stays as it was.
	if fi, err := os.Stat(r.EngineEmulatorDir()); err == nil && fi.IsDir() {
		info.NextVersion = r.VersionTextFor(root.NextEngineName)
		nb, _ := r.EmulatorBuildFor(root.NextEngineName)
		info.NextBuildID = nb.String()
	}
	return info
}

func ctxErr(ctx context.Context) error { return contract.CtxErr(ctx) }
