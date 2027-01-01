// 合并自：appproxy_facade.go、approot_facade.go、diag_facade.go、disk_facade.go、gameimport_facade.go、gles32_facade.go、overlay_facade.go、playstore_facade.go、precheck_facade.go、prefetch_facade.go、provision_facade.go、reclaim_facade.go、regional_facade.go、trace_facade.go、watch_facade.go、windowctl_facade.go、kernelsu_facade.go、installerx_facade.go、guestfix.go、emubridge.go、bridge_backing.go、guestfix.go、guestfix.go、ime.go、next_services.go、next_service_boot.go、bridge_next_lists.go、guestsetup.go、apps.go

package emu

import (
	"context"
	"fmt"
	"io"
	"modavd/internal/adb"
	"modavd/internal/appproxy"
	"modavd/internal/avd"
	"modavd/internal/components"
	"modavd/internal/diagnostics"
	"modavd/internal/emu/appctl"
	emuappproxy "modavd/internal/emu/appproxy"
	"modavd/internal/emu/approot"
	emuboot "modavd/internal/emu/boot"
	emubridge "modavd/internal/emu/bridge"
	"modavd/internal/emu/contract"
	emudiag "modavd/internal/emu/diag"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/emu/gameimport"
	"modavd/internal/emu/guestfix"
	"modavd/internal/emu/guesthome"
	"modavd/internal/emu/guestime"
	"modavd/internal/emu/guesttune"
	emuinstallerx "modavd/internal/emu/installerx"
	"modavd/internal/emu/ksu"
	"modavd/internal/emu/nextbridge"
	emuoverlay "modavd/internal/emu/overlay"
	emuplaystore "modavd/internal/emu/playstore"
	"modavd/internal/emu/precheck"
	"modavd/internal/emu/prefetch"
	"modavd/internal/emu/provision"
	emureclaim "modavd/internal/emu/reclaim"
	emuregional "modavd/internal/emu/regional"
	"modavd/internal/emu/sharedisk"
	emuwatch "modavd/internal/emu/watch"
	emuwindow "modavd/internal/emu/window"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/guest"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/kernelsu"
	"modavd/internal/logx"
	"modavd/internal/regional"
	"modavd/internal/root"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ==================== appproxy_facade.go ====================
// Thin facade forwarding per-app proxy APIs to internal/emu/appproxy.
const proxyExe = emuappproxy.ProxyExe

type (
	AppProxyResult     = emuappproxy.Result
	AppProxySummary    = emuappproxy.Summary
	AppProxyTestResult = emuappproxy.TestResult
	AppProxyProbe      = emuappproxy.Probe
	AppProxySuggestion = emuappproxy.Suggestion
	carried            = emuappproxy.Carried
)

var (
	daemonFile     = emuappproxy.DefaultDaemonFile
	errOtherDaemon = emuappproxy.ErrOtherDaemon
)

func settingOf(meta *jsonord.Obj) (appproxy.Setting, error) { return emuappproxy.SettingOf(meta) }

func settingValue(old *jsonord.Value, s appproxy.Setting) *jsonord.Value {
	return emuappproxy.SettingValue(old, s)
}

func appProxySummary(meta *jsonord.Obj) *AppProxySummary { return emuappproxy.SummaryOf(meta) }

func nextProxyPending(s appproxy.Setting, g *appproxy.Status) bool {
	return emuappproxy.NextProxyPending(s, g)
}

func proxyABI(inst *avd.Instance) string { return emuappproxy.ProxyABI(inst) }

func sumOf(out string) string { return emuappproxy.SumOf(out) }

func ProbeAppProxy(ctx context.Context, server string, withUDP bool) (*AppProxyProbe, error) {
	return emuappproxy.ProbeAppProxy(ctx, server, withUDP)
}

func SuggestAppProxy(ctx context.Context) (*AppProxySuggestion, error) {
	return emuappproxy.SuggestAppProxy(ctx)
}

func (m *Manager) appProxyService() *emuappproxy.Service {
	return &emuappproxy.Service{
		Root:                 m.Root,
		Log:                  m.Log,
		RequireLifecycle:     requireLifecycle,
		Instance:             m.instance,
		StrictEngineAt:       func(i int, action string) (engine.Spec, error) { return strictEngineAt(m, i, action) },
		StrictEngineMeta:     strictEngineMeta,
		RequireEngineFeature: requireEngineFeature,
		RequireNextServices:  requireNextServices,
		NotCreated:           m.creationAttempt().RequireReady,
		QemuOf:               m.qemuOf,
		BootCompleted:        m.bootCompleted,
		Lock:                 m.lock,
		Push:                 m.push,
		Shell:                m.shell,
		Su:                   m.su,
		DaemonFile:           func(abi string) (carried, error) { return daemonFile(abi) },
		NextProxyExe:         nextModuleDir + "/" + nextProxyFile,
	}
}

func (m *Manager) AppProxy(ctx context.Context, i int) (*AppProxyResult, error) {
	return m.appProxyService().Get(ctx, i)
}

func (m *Manager) SetAppProxy(ctx context.Context, i int, c appproxy.Change) (*AppProxyResult, error) {
	return m.appProxyService().Set(ctx, i, c)
}

func (m *Manager) TestAppProxy(ctx context.Context, i int) (*AppProxyTestResult, error) {
	return m.appProxyService().Test(ctx, i)
}

func (m *Manager) applyAppProxy(ctx context.Context, i int) (appproxy.Setting, *appproxy.Status, error) {
	return m.appProxyService().Apply(ctx, i)
}

func (m *Manager) guestStatus(ctx context.Context, i int, notes *[]string) (*appproxy.Status, string) {
	return m.appProxyService().GuestStatus(ctx, i, notes)
}

func (m *Manager) setupAppProxy(ctx context.Context, i int) {
	m.appProxyService().Setup(ctx, i)
}

// ==================== approot_facade.go ====================
// Thin facade forwarding Next app-root APIs to internal/emu/approot.
const (
	appRootActive    = approot.StateActive
	appRootPending   = approot.StatePending
	appRootCleared   = approot.StateCleared
	managerPackage   = approot.ManagerPackage
	managerVersion   = approot.ManagerVersion
	managerList      = approot.ManagerList
	managerHash      = approot.ManagerHash
	managerUninstall = approot.ManagerUninstall
	clearAppGrants   = approot.ClearAppGrants
)

type (
	AppRootStatus       = approot.Status
	appRootInstallError = approot.InstallError
)

var appRootRestart = (*Manager).coldRestart

func appRootPath(in *avd.Instance) string { return approot.Path(in) }

func readAppRoot(in *avd.Instance) (string, error) { return approot.Read(in) }

func markAppRoot(in *avd.Instance, state string) error { return approot.Mark(in, state) }

func (m *Manager) appRootService() *approot.Service {
	return &approot.Service{
		Root:             m.Root,
		Log:              m.Log,
		RequireLifecycle: requireLifecycle,
		Instance:         m.instance,
		ReadStatusInfo: func(ctx context.Context, i int) (*AppRootStatus, bool, error) {
			info, err := m.Info(ctx, i)
			if err != nil {
				return nil, false, err
			}
			return info.NextAppRoot, info.AdbReady(), nil
		},
		LockBridgeOperation: m.lockBridgeOperation,
		WatchStartLock:      m.watchStartLock,
		NotCreated:          m.creationAttempt().RequireReady,
		QemuOf:              m.qemuOf,
		BootCompleted:       m.bootCompleted,
		BootRecordRootOff: func(i int, p *host.Process) bool {
			if p == nil {
				return false
			}
			rec, _ := m.readBootRecord(i)
			return rec.Names(*p) && rec.NextRootOff
		},
		GuestIOOf: func(ctx context.Context, i int) approot.GuestIO {
			g := m.guestIO(ctx, i)
			return approot.GuestIO{Shell: g.shell, ADB: g.adb}
		},
		QemuWindowedOf: m.qemuWindowedOf,
		ColdRestart: func(ctx context.Context, i int, window bool, expect *host.Process) error {
			_, err := appRootRestart(m, ctx, i, StartOptions{Window: window, nextRestarted: true, bridgeLocked: true}, expect)
			return err
		},
	}
}

func (m *Manager) appRootStatus(ctx context.Context, in *avd.Instance, p *host.Process, probeManager bool) *AppRootStatus {
	return m.appRootService().StatusOf(ctx, in, p, probeManager)
}

func (m *Manager) syncAppRoot(ctx context.Context, in *avd.Instance, p host.Process, on, mayRestart bool) (bool, error) {
	return m.appRootService().Sync(ctx, in, p, on, mayRestart)
}

func (m *Manager) AppRoot(ctx context.Context, i int, action string) (*AppRootStatus, error) {
	return m.appRootService().Run(ctx, i, action)
}

// ==================== diag_facade.go ====================
// Thin facade forwarding diagnostics, logcat capture, log retention, crash
// archiving, boot failure capture, pre-shutdown recording, and clocksource
// diagnostics to internal/emu/diag.
const (
	LogcatCaptureArg         = emudiag.LogcatCaptureArg
	DiagnosticArchiveArg     = emudiag.DiagnosticArchiveArg
	logcatSegmentBytes       = emudiag.LogcatSegmentBytes
	capturePollInterval      = emudiag.CapturePollInterval
	bootDiagSuffix           = emudiag.BootDiagSuffix
	bootDiagTotal            = emudiag.BootDiagTotal
	bootDiagKeep             = emudiag.BootDiagKeep
	hgDownloadCommand        = emudiag.HGDownloadCommand
	hgDownloadService        = emudiag.HGDownloadService
	hgDownloadTimeout        = emudiag.HGDownloadTimeout
	shutdownKernelLogMax     = emudiag.ShutdownKernelLogMax
	shutdownKernelLogKeep    = emudiag.ShutdownKernelLogKeep
	shutdownKernelSuffix     = emudiag.ShutdownKernelSuffix
	shutdownKernelMinTime    = emudiag.ShutdownKernelMinTime
	gracefulWindowMin        = emudiag.GracefulWindowMin
	beforeShutdownMin        = emudiag.BeforeShutdownMin
	clocksourceScript        = emudiag.ClocksourceScript
	clocksourceTimeout       = emudiag.ClocksourceTimeout
	clocksourceKernelCommand = emudiag.ClocksourceKernelCommand
	clocksourceKernelTimeout = emudiag.ClocksourceKernelTimeout
	clocksourceKernelMax     = emudiag.ClocksourceKernelMax
	clocksourceMatchMax      = emudiag.ClocksourceMatchMax
	clocksourceKernelKeep    = emudiag.ClocksourceKernelKeep
	clocksourceSuffix        = emudiag.ClocksourceSuffix

	unlinkRemoved = emudiag.UnlinkRemoved
	unlinkFailed  = emudiag.UnlinkFailed
	unlinkGone    = emudiag.UnlinkGone

	emulatorLog = emudiag.EmulatorLog
	guestLog    = emudiag.GuestLog
	bridgeLog   = emudiag.BridgeLog
	failedBoot  = emudiag.FailedBoot
	crashDump   = emudiag.CrashDump
)

type (
	DiagnosticsCleanup     = emudiag.DiagnosticsCleanup
	DiagnosticsPreview     = emudiag.DiagnosticsPreview
	operationalDiagnostics = emudiag.OperationalReader
	captureState           = emudiag.CaptureState
	logcatWriter           = emudiag.LogcatWriter
	logFile                = emudiag.LogFile
	unlinkResult           = emudiag.UnlinkResult
	logKind                = emudiag.LogKind
	retainedLog            = emudiag.RetainedLog
	cleanupPlan            = emudiag.CleanupPlan
	crashScanState         = emudiag.CrashScanState
	crashSource            = emudiag.CrashSource
	crashParent            = emudiag.CrashParent
	bootDiagItem           = emudiag.BootDiagItem
	bootDiagRun            = emudiag.BootDiagRun
	hgDownload             = emudiag.HGDownload
)

// Test hooks kept in package emu and bridged live into internal/emu/diag.
var (
	errLogcatPresent           = emudiag.ErrLogcatPresent
	readOperationalDiagnostics = diagnostics.Read
	captureServerProcess       = (*Manager).privateServerProcess
	copyDiagnosticDump         = emudiag.CopyDiagnosticDump
	logcatListProcesses        = host.ListProcessesMatching
	removeRetainedLog          = removeLog
	diagnosticDiskFree         = host.DiskFree
	bootDiagSelfProcess        = emudiag.BootDiagSelfProcess
	bootDiagNow                = time.Now
)

func init() {
	defaultCopy := copyDiagnosticDump
	defaultSelf := bootDiagSelfProcess
	emudiag.ReadOperationalDiagnostics = func(r *root.Root) (map[int]diagnostics.State, error) {
		return readOperationalDiagnostics(r)
	}
	emudiag.CopyDiagnosticDump = func(ctx context.Context, out io.Writer, in io.Reader, size int64) (int64, error) {
		if copyDiagnosticDump == nil {
			return defaultCopy(ctx, out, in, size)
		}
		return copyDiagnosticDump(ctx, out, in, size)
	}
	emudiag.LogcatListProcesses = func(match func(string) bool) ([]host.Process, error) { return logcatListProcesses(match) }
	emudiag.RemoveRetainedLog = func(f logFile, log *logx.Logger) unlinkResult { return removeRetainedLog(f, log) }
	emudiag.DiagnosticDiskFree = func(path string) (uint64, error) { return diagnosticDiskFree(path) }
	emudiag.BootDiagSelfProcess = func() (host.Process, bool) {
		if bootDiagSelfProcess == nil {
			return defaultSelf()
		}
		return bootDiagSelfProcess()
	}
	emudiag.BootDiagNow = func() time.Time { return bootDiagNow() }
}

func (m *Manager) diagService() *emudiag.Service {
	return &emudiag.Service{
		Root:             m.Root,
		Log:              m.Log,
		ADB:              m.ADB,
		Reader:           m.diagnosticReader,
		WithRuntime:      func(r *root.Root) *emudiag.Service { return m.withRuntime(r).diagService() },
		RequireWindows:   requireWindows,
		Instance:         m.instance,
		StrictEngine:     strictEngine,
		RequireFeature:   requireEngineFeature,
		RequireNextSvcs:  requireNextServices,
		NextSvcsAvail:    nextServicesAvailable,
		NextBufferScript: nextBufferScript,
		LockPath:         m.lockPath,
		LockHeld:         m.lockHeld,
		Stopping:         m.stopping,
		QemuOf:           m.qemuOf,
		FindQemu:         m.findQemu,
		ReadBootRecord:   m.readBootRecord,
		Shell:            m.shell,
		Su:               m.su,
		ServerProcess:    func() host.Process { return captureServerProcess(m) },
	}
}

func newDiagService(r *root.Root, log *logx.Logger) *emudiag.Service {
	return New(r, log).diagService()
}

func RunLogcatCapture(args []string, stderr io.Writer) int {
	return emudiag.RunLogcatCapture(args, stderr, newDiagService)
}

func runLogcatCapture(args []string, stderr io.Writer, limit int64) int {
	return emudiag.RunLogcatCaptureWithLimit(args, stderr, limit, newDiagService)
}

func RunDiagnosticArchive(args []string, stderr io.Writer) int {
	return emudiag.RunDiagnosticArchive(args, stderr, newDiagService)
}

func newLogcatWriter(dir string, i int, limit int64, prune func()) (*logcatWriter, error) {
	return emudiag.NewLogcatWriter(dir, i, limit, prune)
}

func captureLogcat(ctx context.Context, exe string, args, env []string, output io.Writer) error {
	return emudiag.CaptureLogcat(ctx, exe, args, env, output)
}

func captureLogcatStarted(ctx context.Context, exe string, args, env []string, output io.Writer, beforeStart func() error, started func(int) error) error {
	return emudiag.CaptureLogcatStarted(ctx, exe, args, env, output, beforeStart, started)
}

func captureRuntimeToken(r *root.Root) (string, error) { return emudiag.CaptureRuntimeToken(r) }
func captureRuntimeFromToken(r *root.Root, token string) (*root.Root, error) {
	return emudiag.CaptureRuntimeFromToken(r, token)
}
func capturePathMatches(a, b string) bool             { return emudiag.CapturePathMatches(a, b) }
func captureChildOf(client, helper host.Process) bool { return emudiag.CaptureChildOf(client, helper) }
func captureServerChanged(obs *host.Process, next host.Process) bool {
	return emudiag.CaptureServerChanged(obs, next)
}
func diagnosticLogcatArgs(server int, serial string, enabled bool) []string {
	return emudiag.DiagnosticLogcatArgs(server, serial, enabled)
}
func diagnosticBufferScript(enabled bool) string { return emudiag.DiagnosticBufferScript(enabled) }
func pruneLogDir(dir string, i, keep int, maxBytes int64, log *logx.Logger) (int, int64, error) {
	return emudiag.PruneLogDir(dir, i, keep, maxBytes, log)
}
func managedLogFiles(dir string) ([]logFile, error)      { return emudiag.ManagedLogFiles(dir) }
func isManagedLog(name string) bool                      { return emudiag.IsManagedLog(name) }
func sortLogFiles(files []logFile, desc bool)            { emudiag.SortLogFiles(files, desc) }
func removeLog(f logFile, log *logx.Logger) unlinkResult { return emudiag.RemoveLog(f, log) }
func fileInUse(path string) (busy, vanished bool)        { return emudiag.FileInUse(path) }
func logcatArgs(serverPort int, serial string) []string {
	return emudiag.LogcatArgs(serverPort, serial)
}
func logcatCmdlineMatches(cmdline []string, port, serial string) bool {
	return emudiag.LogcatCmdlineMatches(cmdline, port, serial)
}
func openLogFile(dir, prefix, suffix string) string { return emudiag.OpenLogFile(dir, prefix, suffix) }
func planCleanup(files []retainedLog, i, keep int, normalCap int64, states map[int]diagnostics.State, lowDisk bool, now time.Time) cleanupPlan {
	return emudiag.PlanCleanup(files, i, keep, normalCap, states, lowDisk, now)
}
func applyCleanup(plan cleanupPlan, log *logx.Logger) (int, int64, error) {
	return emudiag.ApplyCleanup(plan, log)
}
func diagnosticCrashSources(since, through time.Time) ([]crashSource, error) {
	return emudiag.DiagnosticCrashSources(since, through)
}
func bootFailed(ctx context.Context, err error) bool { return emudiag.BootFailed(ctx, err) }
func beforeShutdownBudget(elapsed time.Duration) time.Duration {
	return emudiag.BeforeShutdownBudget(elapsed)
}
func beforeShutdown(ctx context.Context, log *logx.Logger, i int, elapsed time.Duration, step func(budget time.Duration)) error {
	return emudiag.BeforeShutdown(ctx, log, i, elapsed, step)
}
func parseHGDownloads(out string) ([]hgDownload, bool) { return emudiag.ParseHGDownloads(out) }
func parseClocksource(out string) (string, string, string, bool) {
	return emudiag.ParseClocksource(out)
}

func (m *Manager) diagnosticPolicy(i int) diagnostics.State {
	return m.diagService().DiagnosticPolicy(i)
}
func (m *Manager) readDiagnosticPolicy(i int) (diagnostics.State, error) {
	return m.diagService().ReadDiagnosticPolicy(i)
}
func (m *Manager) PreviewDiagnostics(ctx context.Context, i int) (*DiagnosticsPreview, error) {
	return m.diagService().PreviewDiagnostics(ctx, i)
}
func (m *Manager) SetDiagnostics(ctx context.Context, i int, enabled bool) (*DiagnosticsCleanup, error) {
	return m.diagService().SetDiagnostics(ctx, i, enabled)
}
func (m *Manager) persistDiagnostics(ctx context.Context, i int, enabled bool) (*DiagnosticsCleanup, error) {
	return m.diagService().PersistDiagnostics(ctx, i, enabled)
}
func (m *Manager) applyDiagnosticGuest(ctx context.Context, i int) (bool, error) {
	return m.diagService().ApplyDiagnosticGuest(ctx, i)
}
func (m *Manager) nextDiagnosticsAvailable(in *avd.Instance, q *host.Process) bool {
	return m.diagService().NextDiagnosticsAvailable(in, q)
}
func (m *Manager) captureStatePath(i int) string { return m.diagService().CaptureStatePath(i) }
func (m *Manager) readCaptureState(i int) (captureState, error) {
	return m.diagService().ReadCaptureState(i)
}
func (m *Manager) writeCaptureState(i int, state captureState) error {
	return m.diagService().WriteCaptureState(i, state)
}
func (m *Manager) ownsCaptureHelper(i int, state captureState) bool {
	return m.diagService().OwnsCaptureHelper(i, state)
}
func (m *Manager) ownedCapture(i int, state captureState) (host.Process, bool) {
	return m.diagService().OwnedCapture(i, state)
}
func (m *Manager) findOwnedLogcatProcesses(serial string) ([]host.Process, error) {
	return m.diagService().FindOwnedLogcatProcesses(serial)
}
func (m *Manager) waitDiagnosticCapture(ctx context.Context, i int, timeout time.Duration) error {
	return m.diagService().WaitDiagnosticCapture(ctx, i, timeout)
}
func (m *Manager) pruneLogs(i int) { m.diagService().PruneLogs(i) }
func (m *Manager) findLogcatProcesses(serial string) ([]host.Process, error) {
	return m.diagService().FindLogcatProcesses(serial)
}
func (m *Manager) logcatStartGuard(i int) error { return m.diagService().LogcatStartGuard(i) }
func (m *Manager) ensureLogcat(ctx context.Context, i int) string {
	return m.diagService().EnsureLogcat(ctx, i)
}
func (m *Manager) logcatAfterReregister(serial string) {
	m.diagService().LogcatAfterReregister(serial)
}
func (m *Manager) privateServerProcess() host.Process { return emudiag.PrivateServerProcess(m.Root) }
func (m *Manager) retentionLock() (*host.FileLock, error) {
	return m.diagService().RetentionLock()
}
func (m *Manager) diagnosticCleanup(i int, previewOff bool) (cleanupPlan, error) {
	return m.diagService().DiagnosticCleanup(i, previewOff)
}
func (m *Manager) cleanupDiagnostics(ctx context.Context, i int) (int, int64, error) {
	return m.diagService().CleanupDiagnostics(ctx, i)
}
func (m *Manager) waitCrashArchiveStopped(ctx context.Context, i int) error {
	return m.diagService().WaitCrashArchiveStopped(ctx, i)
}
func (m *Manager) startDiagnosticArchive(i int) { m.diagService().StartDiagnosticArchive(i) }
func (m *Manager) crashScanPath(i int) string   { return m.diagService().CrashScanPath(i) }
func (m *Manager) archiveDiagnosticCrashes(ctx context.Context, i int, expected diagnostics.State, through time.Time) error {
	return m.diagService().ArchiveDiagnosticCrashes(ctx, i, expected, through)
}
func (m *Manager) copyAndPublishCrash(ctx context.Context, i int, expected diagnostics.State, source crashSource) error {
	return m.diagService().CopyAndPublishCrash(ctx, i, expected, source)
}
func (m *Manager) saveBootFailure(ctx context.Context, i int, err error, running bool) error {
	return m.diagService().SaveBootFailure(ctx, i, err, running)
}
func (m *Manager) collectBootFailure(i int, cause error) string {
	return m.diagService().CollectBootFailure(i, cause)
}
func (m *Manager) recordBeforeShutdown(i int, budget time.Duration, run func(command string, timeout time.Duration) adb.Result, now func() time.Time) {
	m.diagService().RecordBeforeShutdown(i, budget, run, now)
}

// ClocksourceRecord is the boot sample read by the diagnostic report.
type ClocksourceRecord emudiag.ClocksourceRecord

func (r ClocksourceRecord) Fallback() bool {
	return emudiag.ClocksourceRecord(r).Fallback()
}

func (m *Manager) recordClocksource(ctx context.Context, inst *avd.Instance) {
	m.diagService().RecordClocksource(ctx, inst)
}
func (m *Manager) recordNextClocksource(ctx context.Context, inst *avd.Instance, rooted bool, emulatorLog string) {
	m.diagService().RecordNextClocksource(ctx, inst, rooted, emulatorLog)
}
func (m *Manager) clocksourcePath(i int) string { return m.diagService().ClocksourcePath(i) }

func logTail(path string, n int) string { return emudiag.LogTail(path, n) }

func logTailFrom(path string, from int64, n int) string { return emudiag.LogTailFrom(path, from, n) }

func logSize(path string) int64 { return emudiag.LogSize(path) }

func fileContains(path, needle string) bool { return emudiag.FileContains(path, needle) }

func bootTimeoutError(i int, timeout time.Duration, logsDir, logPath string) error {
	return emudiag.BootTimeoutError(i, timeout, logsDir, logPath)
}

func emulatorExitedError(i int, code, logPath string) error {
	return emudiag.EmulatorExitedError(i, code, logPath)
}

func (m *Manager) newestEmulatorLog(i int, since time.Time) string {
	return emudiag.NewestEmulatorLog(m.Root.LogsDir(), i, since)
}

// ==================== disk_facade.go ====================
// Thin facade forwarding data-disk, compact, auto-grow, data-grow, auto-trim,
// and download-disk APIs to internal/emu/disk.
const (
	userdataOverlay            = emudisk.UserdataOverlay
	userdataBacking            = emudisk.UserdataBacking
	userdataCompactTmp         = emudisk.UserdataCompactTmp
	diskInfoTimeout            = emudisk.DiskInfoTimeout
	compactSpaceSlack          = emudisk.CompactSpaceSlack
	compactConverted           = emudisk.CompactConverted
	vdcDiscardMaxPath          = emudisk.VDCDiscardMaxPath
	nextDiscardProbe           = emudisk.NextDiscardProbe
	damagedDiskAdvice          = emudisk.DamagedDiskAdvice
	dataLowBytes               = emudisk.DataLowBytes
	dataLowPercent             = emudisk.DataLowPercent
	hostLowBytes               = emudisk.HostLowBytes
	dataSizeSlack              = emudisk.DataSizeSlack
	dataSpaceKey               = emudisk.DataSpaceKey
	dataStateLow               = emudisk.DataStateLow
	dataStateHostLow           = emudisk.DataStateHostLow
	dataSizeScript             = emudisk.DataSizeScript
	nextDataSizeRead           = emudisk.NextDataSizeRead
	nextDataMount              = emudisk.NextDataMount
	dataGrowMin                = emudisk.DataGrowMin
	guestPending               = emudisk.GuestPending
	guestPartial               = emudisk.GuestPartial
	guestFailed                = emudisk.GuestFailed
	guestLimited               = emudisk.GuestLimited
	nextBackupBytes            = emudisk.NextBackupBytes
	nextGrowthKey              = emudisk.NextGrowthKey
	nextGrowthUnsafe           = emudisk.NextGrowthUnsafe
	autoTrimInterval           = emudisk.AutoTrimInterval
	autoTrimTimeout            = emudisk.AutoTrimTimeout
	diskTrimAtKey              = emudisk.DiskTrimAtKey
	downloadDiskProbe          = emudisk.DownloadDiskProbe
	downloadDiskReleaseTimeout = emudisk.DownloadDiskReleaseTimeout
)

type (
	DiskTrimResult    = emudisk.TrimResult
	DiskInfoResult    = emudisk.InfoResult
	DiskFileInfo      = emudisk.FileInfo
	DiskDetailsResult = emudisk.DetailsResult
	DiskCompactResult = emudisk.CompactOutcome
	DataSpace         = emudisk.DataSpace
	dataSpaceRecord   = emudisk.DataSpaceRecord
	DataGrowth        = emudisk.DataGrowth
	dataSize          = emudisk.DataSize
	qcow2Header       = emudisk.Qcow2Header
	qemuImgCheck      = emudisk.QemuImgCheck
	qemuImgInfoResult = emudisk.QemuImgInfoResult
)

// Test hooks kept in package emu and bridged live into internal/emu/disk.
var (
	hostDiskFree        = host.DiskFree
	hostAllocated       = host.AllocatedFileBytes
	autoDiskPreviewMeta = (*root.Root).InstanceMeta
	volumeFileSystem    = host.VolumeFileSystem
	compactFileSystems  = emudisk.CompactFileSystems
)

func init() {
	emudisk.HostDiskFree = func(path string) (uint64, error) { return hostDiskFree(path) }
	emudisk.HostAllocated = func(path string) (uint64, error) { return hostAllocated(path) }
	emudisk.AutoDiskPreviewMeta = func(r *root.Root, i int) *jsonord.Obj { return autoDiskPreviewMeta(r, i) }
	emudisk.VolumeFileSystem = func(path string) (string, error) { return volumeFileSystem(path) }
}

func gib(b int64) string                                      { return emudisk.GiB(b) }
func dirHasEntries(path string) bool                          { return emudisk.DirHasEntries(path) }
func diskToolRefusal(i int, k engine.Kind, what string) error { return emudisk.ToolRefusal(i, k, what) }
func checkCompactOverlayLinks(path string, st os.FileInfo) error {
	return emudisk.CheckCompactOverlayLinks(path, st)
}
func qemuImgFail(stdout, stderr []byte) string                { return emudisk.QemuImgFail(stdout, stderr) }
func syncFile(path string) error                              { return emudisk.SyncFile(path) }
func requireCompactFS(overlay string) error                   { return emudisk.RequireCompactFS(overlay) }
func readQcow2Header(path string) (qcow2Header, error)        { return emudisk.ReadQcow2Header(path) }
func parseQcow2Header(b []byte) (qcow2Header, error)          { return emudisk.ParseQcow2Header(b) }
func parseQemuImgCheck(out []byte) (qemuImgCheck, error)      { return emudisk.ParseQemuImgCheck(out) }
func decodeQemuImgInfo(so []byte) (*qemuImgInfoResult, error) { return emudisk.DecodeQemuImgInfo(so) }
func reclaimable(onDisk, allocated int64) int64               { return emudisk.Reclaimable(onDisk, allocated) }
func compactHostBytes(path string) (int64, error)             { return emudisk.CompactHostBytes(path) }
func compactRequiredSpace(allocated int64) (int64, error) {
	return emudisk.CompactRequiredSpace(allocated)
}
func compactWritten(tmp string, total int64) int { return emudisk.CompactWritten(tmp, total) }
func compactTempPath(in *avd.Instance, spec engine.Spec) string {
	return emudisk.CompactTempPath(in, spec)
}
func trustedNextGrowthDir(dir, want string) bool          { return emudisk.TrustedNextGrowthDir(dir, want) }
func nextDiskHeader(in *avd.Instance) (qcow2Header, bool) { return emudisk.NextDiskHeader(in) }
func nextGrowthStatus(in *avd.Instance, meta *jsonord.Obj, startHeld bool, actual int64) *DataGrowth {
	return emudisk.NextGrowthStatus(in, meta, startHeld, actual)
}
func setNextGrowth(meta *jsonord.Obj, gb int, actual int64, state, detail string, guest dataSize) {
	emudisk.SetNextGrowth(meta, gb, actual, state, detail, guest)
}
func readDataSpace(meta *jsonord.Obj) (dataSpaceRecord, bool) { return emudisk.ReadDataSpace(meta) }
func dataSpaceInfo(i int, meta *jsonord.Obj, current int, hostFree int64, shared bool) DataSpace {
	return emudisk.DataSpaceInfo(i, meta, current, hostFree, shared)
}
func hostDataBytes(dir string, kind engine.Kind) int64 { return emudisk.HostDataBytes(dir, kind) }
func withoutAutoTrim(ctx context.Context) context.Context {
	return emudisk.WithoutAutoTrim(ctx)
}
func downloadDiskReleaseCommand() string { return emudisk.DownloadDiskReleaseCommand() }

func (m *Manager) diskService() *emudisk.Service {
	return &emudisk.Service{
		Root:                  m.Root,
		Log:                   m.Log,
		RequireLifecycle:      requireLifecycle,
		Instance:              m.instance,
		StrictEngine:          strictEngine,
		RequireDiskEngine:     requireDiskEngine,
		RequireDiskInfoEngine: requireDiskInfoEngine,
		SharedBacking: func(overlay string) (string, error) {
			id, err := sharedisk.Current(overlay)
			if err != nil || id == "" {
				return "", err
			}
			return sharedisk.Backing(id), nil
		},
		LockPath:         m.lockPath,
		CompactBusy:      m.compactBusy,
		TryOperationLock: m.tryOperationLock,
		QemuRunning: func(i int) (bool, error) {
			_, running, err := m.qemuOf(i)
			return running, err
		},
		Initialized:     m.initialized,
		BootCompleted:   m.bootCompleted,
		Shell:           m.shell,
		Su:              m.su,
		PushGuestScript: m.pushGuestScript,
		CreateBoot:      m.creationAttempt().IsCreating,
		BridgeWanted:    m.bridgeWanted,
	}
}

func (m *Manager) runQemuImg(ctx context.Context, timeout time.Duration, args ...string) (stdout, stderr []byte, code int, err error) {
	return m.diskService().RunQemuImg(ctx, timeout, args...)
}

func (m *Manager) qemuImgInfo(ctx context.Context, image string) (*qemuImgInfoResult, error) {
	return m.diskService().QemuImgInfo(ctx, image)
}

func (m *Manager) runQemuImgCheck(ctx context.Context, image string) (out []byte, failure string, err error) {
	return m.diskService().RunQemuImgCheck(ctx, image)
}

func (m *Manager) lockInstanceForCompact(i int) (func(), error) {
	return m.diskService().LockInstanceForCompact(i)
}

func (m *Manager) compareEqual(ctx context.Context, a, b string) (bool, error) {
	return m.diskService().CompareEqual(ctx, a, b)
}

func (m *Manager) writeDiskTrimAt(ctx context.Context, i int, unix int64) error {
	return m.diskService().WriteDiskTrimAt(ctx, i, unix)
}

func (m *Manager) skipDiskStep(in *avd.Instance, op func(engine.DiskOps) bool, what string) bool {
	return m.diskService().SkipStep(in, op, what)
}

func (m *Manager) DiskTrim(ctx context.Context, i int) (*DiskTrimResult, error) {
	return m.diskService().Trim(ctx, i)
}

func (m *Manager) DiskInfo(ctx context.Context, i int) (*DiskInfoResult, error) {
	return m.diskService().Info(ctx, i)
}

func (m *Manager) DiskDetails(ctx context.Context, i int) (*DiskDetailsResult, error) {
	return m.diskService().Details(ctx, i)
}

func (m *Manager) DiskCompact(ctx context.Context, i int) (*DiskCompactResult, error) {
	return m.diskService().Compact(ctx, i, nil)
}

func (m *Manager) diskCompact(ctx context.Context, i int, progress func(Progress)) (*DiskCompactResult, error) {
	return m.diskService().Compact(ctx, i, progress)
}

func (m *Manager) applyAutoDisk(i int) { m.diskService().ApplyAutoDisk(i) }

func (m *Manager) checkDataSpace(ctx context.Context, i int) {
	m.diskService().CheckDataSpace(ctx, i)
}

func (m *Manager) growData(ctx context.Context, i int) (dataSize, bool, bool) {
	return m.diskService().GrowData(ctx, i)
}

func (m *Manager) recordDataSpace(i int, size dataSize, behind bool) {
	m.diskService().RecordDataSpace(i, size, behind)
}

func (m *Manager) updateNextGrowth(ctx context.Context, i int, spec engine.Spec, opt avd.UpdateOptions) (map[string]any, error) {
	return m.diskService().UpdateNextGrowth(ctx, i, spec, opt)
}

func (m *Manager) clearInterruptedNextGrow(in *avd.Instance, spec engine.Spec) error {
	return m.diskService().ClearInterruptedNextGrow(in, spec)
}

func (m *Manager) prepareNextDataDisk(ctx context.Context, i int, spec engine.Spec) error {
	return m.diskService().PrepareNextDataDisk(ctx, i, spec)
}

func (m *Manager) autoTrim(ctx context.Context, i int, mode bootSetup) {
	m.diskService().AutoTrim(ctx, i, mode == setupAdopted)
}

func (m *Manager) autoTrimSkipped(i int, firstBoot bool) bool {
	return m.diskService().AutoTrimSkipped(i, firstBoot)
}

func (m *Manager) tryAutoTrim(ctx context.Context, i int, afterBridge bool) {
	m.diskService().TryAutoTrim(ctx, i, afterBridge)
}

func (m *Manager) setupDownloadDisk(ctx context.Context, i int, settings instsettings.Settings) error {
	return m.diskService().SetupDownloadDisk(ctx, i, settings)
}

// ==================== gameimport_facade.go ====================
// Thin facade forwarding game import APIs to internal/emu/gameimport.
type (
	ImportGame          = gameimport.ImportGame
	GameImportResult    = gameimport.GameImportResult
	ResourceEntry       = gameimport.ResourceEntry
	ImportApp           = gameimport.ImportApp
	ImportEstimateInput = gameimport.ImportEstimateInput
	ImportEstimate      = gameimport.ImportEstimate
	ImportEstimateGame  = gameimport.ImportEstimateGame
)

func CheckLocalImportData(source gamesource.Source, games []ImportGame) error {
	return gameimport.CheckLocalImportData(source, games)
}

func EstimateImportTime(in ImportEstimateInput) ImportEstimate {
	return gameimport.EstimateImportTime(in)
}

func ImportDurationText(seconds float64) string { return contract.ImportDurationText(seconds) }

func ImportEstimateText(seconds float64) string { return contract.ImportEstimateText(seconds) }

func (m *Manager) gameImporter() *gameimport.Service {
	return &gameimport.Service{
		Root: m.Root,
		Log:  m.Log,
		ADB:  m.ADB,
		WithRuntime: func(r *root.Root) *gameimport.Service {
			return m.withRuntime(r).gameImporter()
		},
		Instance: m.instance,
		ListInstances: func(ctx context.Context) ([]gameimport.InstanceSummary, error) {
			list, err := m.List(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]gameimport.InstanceSummary, 0, len(list.Instances))
			for _, in := range list.Instances {
				out = append(out, gameimport.InstanceSummary{
					Index:   in.Index,
					Engine:  in.Engine,
					Title:   in.Title,
					Running: in.Running,
					Booted:  in.Booted,
					AdbPort: in.Ports.Adb,
				})
			}
			return out, nil
		},
		QemuOf:              m.qemuOf,
		LockGuestForInstall: m.lockGuestForInstall,
		Start: func(ctx context.Context, i int, opt gameimport.BootOptions) (gameimport.StartOutcome, error) {
			res, err := m.Start(ctx, i, StartOptions{Headless: opt.Headless, NoBridge: opt.NoBridge})
			if res == nil {
				return gameimport.StartOutcome{}, err
			}
			return gameimport.StartOutcome{Launched: res.Launched, Qemu: res.qemu, Launcher: res.launcher}, err
		},
		StopExpect: func(ctx context.Context, i int, expect host.Process) error {
			_, err := m.Stop(ctx, i, StopOptions{expect: &expect})
			return err
		},
		ReadInstanceEngine: func(i int, action string) (engine.Kind, error) {
			return readInstanceEngine(m, i, action)
		},
		RequireBootableEngine: requireBootableEngine,
		ReadDataSpace: func(i int) (gameimport.DataSpaceRecord, bool) {
			rec, ok := readDataSpace(m.Root.InstanceMeta(i))
			if !ok {
				return gameimport.DataSpaceRecord{}, false
			}
			return gameimport.DataSpaceRecord{SizeGB: rec.SizeGB, FreeBytes: rec.FreeBytes, At: rec.At}, true
		},
		HostDataBytes: hostDataBytes,
		HostDiskFree:  func(path string) (uint64, error) { return hostDiskFree(path) },
	}
}

func (m *Manager) SourcePlayers(ctx context.Context, target int) ([]gamesource.Player, error) {
	return m.gameImporter().SourcePlayers(ctx, target)
}

func (m *Manager) ADBSource(ctx context.Context, port int) (gamesource.Player, error) {
	return m.gameImporter().ADBSource(ctx, port)
}

func (m *Manager) SourcePackages(ctx context.Context, source gamesource.Source) ([]string, error) {
	return m.gameImporter().SourcePackages(ctx, source)
}

func (m *Manager) SourceApps(ctx context.Context, source gamesource.Source, target int) ([]ImportApp, error) {
	return m.gameImporter().SourceApps(ctx, source, target)
}

func (m *Manager) BrowseSourceApps(ctx context.Context, source gamesource.Source, target int) ([]ImportApp, error) {
	return m.gameImporter().BrowseSourceApps(ctx, source, target)
}

func (m *Manager) SourceFiles(ctx context.Context, source gamesource.Source, pkg, sub string, target int) ([]ResourceEntry, error) {
	return m.gameImporter().SourceFiles(ctx, source, pkg, sub, target)
}

func (m *Manager) EndSourceBrowse(ctx context.Context, source gamesource.Source) {
	m.gameImporter().EndSourceBrowse(ctx, source)
}

func (m *Manager) ImportGames(ctx context.Context, target int, source gamesource.Source, games []ImportGame, progress func(Progress)) ([]GameImportResult, error) {
	return m.gameImporter().ImportGames(ctx, target, source, games, progress)
}

func (m *Manager) EstimateImportGames(ctx context.Context, target int, source gamesource.Source, games []ImportEstimateGame) (ImportEstimate, error) {
	return m.gameImporter().EstimateImportGames(ctx, target, source, games)
}

// ==================== gles32_facade.go ====================
// Thin facade forwarding GLES 3.2 switch APIs to internal/emu/guesttune.
const (
	gles32MetaKey          = guesttune.MetaKey
	gles32ResultOn         = guesttune.ResultOn
	gles32ResultOff        = guesttune.ResultOff
	gles32ResultPendingOn  = guesttune.ResultPendingOn
	gles32ResultPendingOff = guesttune.ResultPendingOff
	gles32ResultReboot     = guesttune.ResultReboot
	gles32ResultAlready    = guesttune.ResultAlready
	gles32ResultNotWriting = guesttune.ResultNotWriting
	GLES32ReasonNoBridge   = guesttune.GLES32ReasonNoBridge
	GLES32PlayStoreNote    = guesttune.GLES32PlayStoreNote
)

type GLES32Result = guesttune.GLES32Result

// gles32Script is one run of the guest script (a hook for the tests).
var gles32Script = (*Manager).runGLES32Script

func gles32Record(meta *jsonord.Obj) bool { return guesttune.GLES32Record(meta) }

func (m *Manager) gles32Wanted(i int) bool { return m.gles32Service().Wanted(i) }

func (m *Manager) setGLES32Wanted(i int, on bool) error { return m.gles32Service().SetWanted(i, on) }

func (m *Manager) gles32BridgeError(i int, cfg *avd.Ini) error {
	if !bridgeGuestSupported(cfg) {
		return errs.WithDetail(errs.New(errs.Unsupported, "arm64 客体没有「报告 GLES 3.2」这一项"),
			errs.Reason, PlayStoreReasonUnsupported)
	}
	if err := m.overlayPendingError(i); err != nil {
		return err
	}
	if !m.bridgeWanted(i, cfg) || !regularFile(bridgeMarker(m.Root, i)) {
		e := errs.Newf(errs.NotReady, "实例 %d 未启用执行桥，不能更改对应用报告的 GLES 版本", i).
			WithAdvice("请先安装执行桥，再开启此选项")
		return errs.WithDetail(e, errs.Reason, GLES32ReasonNoBridge)
	}
	return nil
}

func (m *Manager) runGLES32Script(ctx context.Context, i int, action string) (playStoreRun, error) {
	run, err := m.gles32BaseService().RunScript(ctx, i, action)
	return playStoreRun{Ran: run.Ran, Result: run.Result, Lines: run.Lines}, err
}

func (m *Manager) gles32BaseService() *guesttune.GLES32Service {
	return &guesttune.GLES32Service{
		Root:                m.Root,
		Log:                 m.Log,
		ADB:                 m.ADB,
		Shell:               m.shell,
		Instance:            m.instance,
		NotCreated:          m.creationAttempt().RequireReady,
		StrictEngine:        strictEngine,
		BridgeCheck:         m.gles32BridgeError,
		LockBridgeOperation: m.lockBridgeOperation,
		OverlayPendingError: m.overlayPendingError,
		FindQemu:            func(i int) (host.Process, bool, error) { return playStoreFindQemu(m, i) },
		QemuWindowed:        qemuWindowed,
		NotRunningErr:       playStoreNotRunning,
		StartBridgeLocked: func(ctx context.Context, i int, window bool) ([]string, error) {
			sr, err := playStoreStart(m, ctx, i, StartOptions{Window: window, bridgeLocked: true})
			if sr == nil {
				return nil, err
			}
			return sr.Warnings, err
		},
		StopInstance:            func(ctx context.Context, i int) ([]string, error) { return playStoreStop(m, ctx, i) },
		InstallerXNeedsRecovery: installerXNeedsRecovery,
		PlayStoreWanted:         m.playStoreWanted,
		ParseRun: func(out string) guesttune.GLES32ScriptRun {
			r := parsePlayStoreRun(out)
			return guesttune.GLES32ScriptRun{Ran: r.Ran, Result: r.Result, Lines: r.Lines}
		},
	}
}

func (m *Manager) gles32Service() *guesttune.GLES32Service {
	s := m.gles32BaseService()
	s.RunScriptOverride = func(ctx context.Context, i int, action string) (guesttune.GLES32ScriptRun, error) {
		r, err := gles32Script(m, ctx, i, action)
		return guesttune.GLES32ScriptRun{Ran: r.Ran, Result: r.Result, Lines: r.Lines}, err
	}
	return s
}

func (m *Manager) GLES32Check(i int, action string) error {
	return m.gles32Service().Check(i, action)
}

func (m *Manager) GLES32(ctx context.Context, i int, action string) (*GLES32Result, error) {
	return m.gles32Service().Run(ctx, i, action)
}

// ==================== overlay_facade.go ====================
// Thin facade forwarding boot-overlay APIs to internal/emu/overlay.
const (
	BootOverlayArg   = emuoverlay.BootOverlayArg
	overlayLogName   = emuoverlay.LogName
	overlayDoneCap   = emuoverlay.DoneCap
	overlayQemuGrace = emuoverlay.QemuGrace
)

type (
	overlayWindows = emuoverlay.Windows
	overlayWin     = emuoverlay.Win
	overlayMark    = emuoverlay.Mark
	windowKeeper   = emuoverlay.Keeper
	overlayHandle  = emuoverlay.Handle
	overlayIn      = emuoverlay.In
	overlayOut     = emuoverlay.Out
	overlayMachine = emuoverlay.Machine
	qemuID         = emuoverlay.QemuID
)

func init() {
	emuoverlay.HardCap = func() time.Duration { return DefaultBootTimeout + bootSetupCap }
	emuoverlay.BridgeScriptTimeout = func() time.Duration { return bridgeScriptTimeout }
}

// Hooks for tests in package emu (forwarded through overlayService).
var (
	overlayMarkWrite = func(m *Manager, i int, k overlayMark) error {
		return m.overlayBaseService().DefaultWriteMark(i, k)
	}
	spawnBootOverlay = func(m *Manager, i int, round string) (host.Process, error) {
		return m.overlayBaseService().DefaultSpawn(i, round)
	}
)

func newRound() string { return emuoverlay.NewRound() }

func setEnabledChecked(ops overlayWindows, w overlayWin, on bool, d time.Duration) (ok, timedOut, skipped bool) {
	return emuoverlay.SetEnabledChecked(ops, w, on, d)
}

func newWindowKeeper(m *Manager, i int, ops overlayWindows, log *logx.Logger, round string, self host.Process,
	guardian func(q host.Process) bool) *windowKeeper {
	return emuoverlay.NewKeeper(m.overlayService(), i, ops, log, round, self, guardian)
}

func (m *Manager) overlayBaseService() *emuoverlay.Service {
	return &emuoverlay.Service{
		Root:             m.Root,
		Log:              m.Log,
		LockPath:         m.lockPath,
		LockHeld:         m.lockHeld,
		WriteFileReplace: writeFileReplace,
		RotateLog:        rotateLog,
		ReadSetupMarker: func(i int) (emuoverlay.SetupMarkerView, bool) {
			mk, ok := m.readSetupMarker(i)
			return emuoverlay.SetupMarkerView{Round: mk.Round, Orientation: mk.Orientation}, ok
		},
		ReadReadyRound: func(i int) (string, bool) {
			rec, ok := m.readiness().Read(i)
			return rec.Round, ok
		},
		ReadBridgeBoot: m.readBridgeBoot,
		ReadBootProgress: func(i int) (contract.BootProgressSnapshot, bool) {
			return m.bootProgressStore().Read(i)
		},
		BootSetupOf:     m.readiness().State,
		WatchRunningFor: m.watchRunningFor,
		FindQemu:        m.findQemu,
		BootProbe:       m.bootProbe,
		GuestBootID: func(ctx context.Context, i int) string {
			_, id, _ := m.guestBoot(ctx, i, false)
			return id
		},
		WindowProgramOf: m.windowProgramOf,
		ManagedWindow:   m.managedWindow,
		WindowTitle: func(i int) string {
			if in, err := m.instance(i); err == nil {
				return orText(in.Title, in.Name)
			}
			return ""
		},
	}
}

func (m *Manager) overlayService() *emuoverlay.Service {
	s := m.overlayBaseService()
	s.MarkWrite = func(i int, k overlayMark) error { return overlayMarkWrite(m, i, k) }
	s.Spawn = func(i int, round string) (host.Process, error) { return spawnBootOverlay(m, i, round) }
	return s
}

func (m *Manager) overlayMarkPath(i int) string { return m.overlayBaseService().MarkPath(i) }

func (m *Manager) readOverlayMark(i int) (overlayMark, bool) {
	return m.overlayBaseService().ReadMark(i)
}

func (m *Manager) writeOverlayMark(i int, k overlayMark) error {
	return m.overlayService().WriteMark(i, k)
}

func (m *Manager) removeOverlayMark(i int) error {
	return m.overlayBaseService().RemoveMark(i)
}

func (m *Manager) overlayMarkLock(i int) (*host.FileLock, bool) {
	return m.overlayBaseService().MarkLock(i)
}

func (m *Manager) recoverOverlayMark(i int, round string, ops overlayWindows) (int, bool) {
	return m.overlayService().RecoverMark(i, round, ops)
}

func (m *Manager) RecoverOverlay(i int) bool { return m.overlayService().Recover(i) }

func (m *Manager) startBootOverlay(i int, round string) *overlayHandle {
	return m.overlayService().Start(i, round)
}

// RunBootOverlay is `<exe> __bootoverlay <root> <i> <start pid> <start created> <round>` (Windows only).
func RunBootOverlay(args []string, w io.Writer) int {
	return emuoverlay.RunBootOverlay(args, w, func(r *root.Root, log *logx.Logger) *emuoverlay.Service {
		return New(r, log).overlayService()
	})
}

// ==================== playstore_facade.go ====================
// Thin facade forwarding Google Play Store APIs to internal/emu/playstore.
const (
	playStoreMetaKey           = emuplaystore.MetaKey
	playStoreInstalled         = emuplaystore.ResultInstalled
	playStorePartial           = emuplaystore.ResultPartial
	playStoreAbsent            = emuplaystore.ResultAbsent
	playStoreReboot            = emuplaystore.ResultReboot
	playStoreGone              = emuplaystore.ResultGone
	playStoreNotWritable       = emuplaystore.ResultNotWritable
	playStoreFailure           = emuplaystore.ResultFailure
	playStoreOK                = emuplaystore.ResultOK
	playStoreNoID              = emuplaystore.ResultNoID
	playStoreUndoneAtBoot      = emuplaystore.UndoneAtBoot
	PlayStoreUncertifiedURL    = emuplaystore.UncertifiedURL
	PlayStoreReasonFiles       = emuplaystore.ReasonFiles
	PlayStoreReasonNoBridge    = emuplaystore.ReasonNoBridge
	PlayStoreReasonUnsupported = emuplaystore.ReasonUnsupported
	PlayStoreReasonNoGSFID     = emuplaystore.ReasonNoGSFID
)

type (
	PlayStoreResult      = emuplaystore.Result
	PlayStoreGSFIDResult = emuplaystore.GSFIDResult
	playStoreRun         = emuplaystore.ScriptRun
)

// Hooks for the tests (PlayStore without an emulator).
var (
	playStoreFindQemu = (*Manager).findQemu
	playStoreStart    = (*Manager).Start
	playStoreStop     = func(m *Manager, ctx context.Context, i int) ([]string, error) {
		sr, err := m.Stop(ctx, i, StopOptions{})
		if err != nil {
			return nil, err
		}
		return sr.Warnings, m.waitQemuGone(ctx, i)
	}
	playStoreScript     = (*Manager).runPlayStoreScript
	playStoreFilesReady = func(dir string) bool { return root.PlayStoreComponent().Complete(dir) }
)

func playStoreRecord(meta *jsonord.Obj) string { return emuplaystore.Record(meta) }

func parsePlayStoreRun(out string) playStoreRun { return emuplaystore.ParseRun(out) }

func playStoreNotRunning(i int) error { return emuplaystore.NotRunning(i) }

func (m *Manager) playStoreWanted(i int) bool { return m.playStoreBaseService().Wanted(i) }

func (m *Manager) setPlayStoreWanted(i int, on bool) error {
	return m.playStoreBaseService().SetWanted(i, on)
}

func (m *Manager) playStoreBridgeError(i int, cfg *avd.Ini) error {
	if !bridgeGuestSupported(cfg) {
		return errs.WithDetail(errs.New(errs.Unsupported, "arm64 客体没有 Google Play 商店这一项"),
			errs.Reason, PlayStoreReasonUnsupported)
	}
	if err := m.overlayPendingError(i); err != nil {
		return err
	}
	if !m.bridgeWanted(i, cfg) || !regularFile(bridgeMarker(m.Root, i)) {
		e := errs.Newf(errs.NotReady, "实例 %d 未启用执行桥，不能安装 Google Play 商店", i).
			WithAdvice("请先安装执行桥，再安装 Google Play 商店")
		return errs.WithDetail(e, errs.Reason, PlayStoreReasonNoBridge)
	}
	return nil
}

func (m *Manager) runPlayStoreScript(ctx context.Context, i int, action string) (playStoreRun, error) {
	return m.playStoreBaseService().RunScript(ctx, i, action)
}

func (m *Manager) playStoreBaseService() *emuplaystore.Service {
	return &emuplaystore.Service{
		Root:                  m.Root,
		Log:                   m.Log,
		ADB:                   m.ADB,
		Shell:                 m.shell,
		RequireWindows:        requireWindows,
		Instance:              m.instance,
		StrictEngineAt:        func(i int, action string) (engine.Spec, error) { return strictEngineAt(m, i, action) },
		RequireBootableEngine: requireBootableEngine,
		RequireEngineFeature:  requireEngineFeature,
		NotCreated:            m.creationAttempt().RequireReady,
		BridgeError:           m.playStoreBridgeError,
		FilesReady:            func(dir string) bool { return playStoreFilesReady(dir) },
		LockBridgeOperation:   m.lockBridgeOperation,
		OverlayPendingError:   m.overlayPendingError,
		FindQemu:              func(i int) (host.Process, bool, error) { return playStoreFindQemu(m, i) },
		QemuWindowed:          qemuWindowed,
		StartBridgeLocked: func(ctx context.Context, i int, window bool) ([]string, error) {
			sr, err := playStoreStart(m, ctx, i, StartOptions{Window: window, bridgeLocked: true})
			if sr == nil {
				return nil, err
			}
			return sr.Warnings, err
		},
		StopInstance:            func(ctx context.Context, i int) ([]string, error) { return playStoreStop(m, ctx, i) },
		InstallerXNeedsRecovery: installerXNeedsRecovery,
	}
}

func (m *Manager) playStoreService() *emuplaystore.Service {
	s := m.playStoreBaseService()
	s.RunScriptOverride = func(ctx context.Context, i int, action string) (playStoreRun, error) {
		return playStoreScript(m, ctx, i, action)
	}
	return s
}

func (m *Manager) PlayStoreCheck(i int, action string) error {
	return m.playStoreService().Check(i, action)
}

func (m *Manager) PlayStore(ctx context.Context, i int, action string) (*PlayStoreResult, error) {
	return m.playStoreService().Run(ctx, i, action)
}

func (m *Manager) PlayStoreGSFID(ctx context.Context, i int) (*PlayStoreGSFIDResult, error) {
	return m.playStoreService().GSFID(ctx, i)
}

// ==================== precheck_facade.go ====================
// Thin facade forwarding host precheck and Vulkan probe APIs to internal/emu/precheck.
type (
	CheckItem        = precheck.CheckItem
	CheckOptions     = precheck.CheckOptions
	CheckResult      = precheck.CheckResult
	SystemImageInfo  = precheck.SystemImageInfo
	SystemImageState = precheck.SystemImageState
	EngineCheck      = precheck.EngineCheck
	ComponentStatus  = precheck.ComponentStatus
)

const VulkanProbeArg = precheck.VulkanProbeArg

func RunVulkanProbe(w io.Writer) int { return precheck.RunVulkanProbe(w) }

// VulkanMemory returns the hardware graphics cards with their Vulkan memory heaps.
func VulkanMemory(ctx context.Context) ([]precheck.VulkanDevice, error) {
	return precheck.VulkanMemory(ctx)
}

func AccelerationProbeOK(code int, output string, checkCode bool) bool {
	return precheck.AccelerationProbeOK(code, output, checkCode)
}

func ComponentStatuses(comps []root.ComponentStatus) []ComponentStatus {
	return precheck.ComponentStatuses(comps)
}

func SystemImageInfoFor(c root.ImageChoice) *SystemImageInfo { return precheck.SystemImageInfoFor(c) }

func ImageChoiceOf(r *root.Root) root.ImageChoice { return precheck.ImageChoiceOf(r) }

func (m *Manager) prechecker() *precheck.Checker {
	var envFn func() []string
	if m.ADB != nil {
		envFn = m.ADB.Env
	}
	return &precheck.Checker{
		Root:          m.Root,
		Log:           m.Log,
		Env:           envFn,
		RootInfo:      m.RootInfo,
		EngineOptions: m.engineOptions,
		DiskFree:      func(path string) (uint64, error) { return hostDiskFree(path) },
	}
}

// Check runs all host checks (path, components, emulator, acceleration, vulkan, disk).
func (m *Manager) Check(ctx context.Context, opt CheckOptions) (*CheckResult, error) {
	return m.prechecker().Check(ctx, opt)
}

func (m *Manager) precheckBeforeLaunch(ctx context.Context, k engine.Kind, launchDisk func() CheckItem) error {
	return m.prechecker().BeforeLaunch(ctx, k, launchDisk)
}

// launchDiskItem is called only on a cold launch with the instance's start
// lock held. Reclaim a verified interrupted Next copy before testing the
// unchanged host-space floor; standalone health checks remain read-only.
// A verified abandoned host copy can consume launch space even when KernelSU
// is disabled for this boot. The actual resize still has its own KernelSU gate.
func (m *Manager) launchDiskItem(in *avd.Instance, spec engine.Spec) CheckItem {
	if spec.Kind == engine.Next && spec.Disk.Grow && in.NextPlay() {
		if err := m.clearInterruptedNextGrow(in, spec); err != nil {
			m.Log.Warnf("实例 %d 开机前无法清理扩容临时副本，未动原盘: %v", in.Index, err)
		}
	}
	if in.Dir != m.Root.DefaultInstanceDir(in.Index) {
		return m.prechecker().ExternalDiskItem(in.Dir)
	}
	return m.diskItemNow()
}

func (m *Manager) diskItemNow() CheckItem {
	return m.prechecker().DiskItemNow()
}

// ==================== prefetch_facade.go ====================
func (m *Manager) prefetcher() *prefetch.Service {
	return &prefetch.Service{
		Log:              m.Log,
		SkipDiskStep:     m.skipDiskStep,
		BridgePayloadDir: m.bridgePayloadDir,
		PushGuestScript:  m.pushGuestScript,
		Push:             m.push,
		Shell:            m.shell,
		SystemMemory:     func() (host.SystemMemory, error) { return systemMemory() },
	}
}

func (m *Manager) setupLaunchPrefetch(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, pkg string) {
	m.prefetcher().SetupLaunchPrefetch(ctx, inst, settings, pkg)
}

func (m *Manager) startDataPrefetch(ctx context.Context, inst *avd.Instance, settings instsettings.Settings) context.CancelFunc {
	return m.prefetcher().StartDataPrefetch(ctx, inst, settings)
}

// ==================== provision_facade.go ====================
func (m *Manager) creationAttempt() provision.Attempt {
	return provision.Attempt{Root: m.Root,
		Held: func(i int) bool { return m.lockHeld(i, "create") },
		LockStop: func(ctx context.Context, i int) (*host.FileLock, error) {
			return m.lock(ctx, i, "stop", stopLockWait, "正在关机")
		},
		TryCreate: m.takeCreateLock,
	}
}
func (m *Manager) allocator() provision.Allocator {
	return provision.Allocator{Root: m.Root, Checker: m.prechecker(), CreateLockHeld: func(i int) bool {
		// The Windows probe can create its lock file. Do not materialize locks
		// for unused slots merely by looking for an available index.
		return fileOrDirExists(m.lockPath(i, "create")) && m.creationAttempt().Held(i)
	}}
}
func (m *Manager) FreeIndex() (int, error)          { return m.allocator().FreeIndex() }
func (m *Manager) FreeIndexes(n int) ([]int, error) { return m.FreeIndexesAt(n, "") }
func (m *Manager) FreeIndexesAt(n int, storageDir string) ([]int, error) {
	return m.allocator().FreeIndexesAt(n, storageDir)
}
func (m *Manager) CreateSpaceError(storageDir string) error {
	return m.allocator().CreateSpaceError(storageDir)
}

// ==================== reclaim_facade.go ====================
// Thin facade forwarding DiskReclaim APIs to internal/emu/reclaim.
const (
	reclaimTrimWait       = emureclaim.TrimWait
	reclaimTrimPoll       = emureclaim.TrimPoll
	reclaimCommandTimeout = emureclaim.CommandTimeout
	trimLogPending        = emureclaim.TrimLogPending
	trimLogDone           = emureclaim.TrimLogDone
	trimLogFailed         = emureclaim.TrimLogFailed
)

type (
	DiskReclaimOptions = emureclaim.Options
	DiskReclaimResult  = emureclaim.Result
	voldLine           = emureclaim.VoldLine
	trimLogState       = emureclaim.TrimLogState
	trimWaitResult     = emureclaim.TrimWaitResult
	reclaimHistory     = emureclaim.History
	reclaimStage       = emureclaim.Stage
	reclaimBar         = emureclaim.Bar
)

// Hooks for the tests in package emu (DiskReclaim without an emulator).
var (
	reclaimFindQemu = (*Manager).findQemu
	reclaimStart    = (*Manager).Start
	reclaimStop     = func(m *Manager, ctx context.Context, i int, expect *host.Process) ([]string, error) {
		sr, err := m.Stop(ctx, i, StopOptions{expect: expect})
		if err != nil {
			return nil, err
		}
		if sr.Method == "kept" {
			return sr.Warnings, errs.WithDetails(errs.Newf(errs.Busy,
				"ModAVD 实例 %d 在整理期间换了新的模拟器进程，没有关掉它", i),
				map[string]string{errs.Reason: "running"})
		}
		return sr.Warnings, m.waitQemuGone(ctx, i)
	}
	reclaimTrim      = (*Manager).DiskTrim
	reclaimWaitTrim  = (*Manager).waitTrimDone
	reclaimCompact   = (*Manager).diskCompact
	reclaimWindowed  = (*Manager).qemuWindowedOf
	reclaimMarker    = (*Manager).guestMarker
	reclaimPreflight = (*Manager).reclaimPreflight
	reclaimHasRoot   = func(m *Manager, ctx context.Context, i int) bool {
		res := m.su(ctx, i, "id -u", reclaimCommandTimeout)
		return res.Code == 0 && strings.TrimSpace(res.Out) == "0"
	}
	reclaimGuest = func(m *Manager, ctx context.Context, i int, command string) adb.Result {
		return m.shell(ctx, i, command, reclaimCommandTimeout)
	}
)

func parseVoldTrimLog(text string) []voldLine { return emureclaim.ParseVoldTrimLog(text) }

func trimLogStateOf(lines []voldLine, marker float64) (trimLogState, string) {
	return emureclaim.TrimLogStateOf(lines, marker)
}

func (m *Manager) reclaimHistoryPath(i int) string {
	return emureclaim.HistoryPath(m.Root, i)
}

func (m *Manager) reclaimBaseService() *emureclaim.Service {
	return &emureclaim.Service{
		Root:              m.Root,
		Log:               m.Log,
		RequireLifecycle:  requireLifecycle,
		Instance:          m.instance,
		NotCreated:        m.creationAttempt().RequireReady,
		RequireDiskEngine: requireDiskEngine,
		BootSettings:      m.bootSettings,
		BootEstimate:      func(i int) time.Duration { return m.bootProgressStore().Estimate(i) },
		WriteFileReplace:  writeFileReplace,
		NewRound:          newRound,
		FindQemu:          func(i int) (host.Process, bool, error) { return reclaimFindQemu(m, i) },
		Windowed:          func(i int, p host.Process) (bool, bool) { return reclaimWindowed(m, i, p) },
		HasRoot:           func(ctx context.Context, i int) bool { return reclaimHasRoot(m, ctx, i) },
		Start: func(ctx context.Context, i int, window, headless, noAutoTrim bool, progress func(Progress)) (*emureclaim.StartOutcome, error) {
			sr, err := reclaimStart(m, ctx, i, StartOptions{Window: window, Headless: headless, noAutoTrim: noAutoTrim, Progress: progress})
			if sr == nil {
				return nil, err
			}
			return &emureclaim.StartOutcome{Launched: sr.Launched, Qemu: sr.qemu, Launcher: sr.launcher, Warnings: sr.Warnings}, err
		},
		Stop: func(ctx context.Context, i int, expect *host.Process) ([]string, error) {
			return reclaimStop(m, ctx, i, expect)
		},
		WaitLauncherQemu: func(ctx context.Context, i int, launcher host.Process, onQemu func(context.Context, host.Process)) error {
			return m.waitLauncherQemu(ctx, startedBoot{index: i, launcher: launcher}, onQemu)
		},
		Trim: func(ctx context.Context, i int) (*emudisk.TrimResult, error) { return reclaimTrim(m, ctx, i) },
		Compact: func(ctx context.Context, i int, progress func(Progress)) (*emudisk.CompactOutcome, error) {
			return reclaimCompact(m, ctx, i, progress)
		},
		GuestShell:              func(ctx context.Context, i int, command string) adb.Result { return reclaimGuest(m, ctx, i, command) },
		InstallerXNeedsRecovery: installerXNeedsRecovery,
	}
}

func (m *Manager) reclaimService() *emureclaim.Service {
	s := m.reclaimBaseService()
	s.PreflightOverride = func(ctx context.Context, i int, willBoot bool) error { return reclaimPreflight(m, ctx, i, willBoot) }
	s.MarkerOverride = func(ctx context.Context, i int) (float64, bool) { return reclaimMarker(m, ctx, i) }
	s.WaitTrimOverride = func(ctx context.Context, i int, marker float64) trimWaitResult {
		return reclaimWaitTrim(m, ctx, i, marker)
	}
	return s
}

func (m *Manager) reclaimPreflight(ctx context.Context, i int, willBoot bool) error {
	return m.reclaimBaseService().Preflight(ctx, i, willBoot)
}

func (m *Manager) guestMarker(ctx context.Context, i int) (float64, bool) {
	return m.reclaimBaseService().GuestMarker(ctx, i)
}

func (m *Manager) waitTrimDone(ctx context.Context, i int, marker float64) trimWaitResult {
	return m.reclaimBaseService().WaitTrimDone(ctx, i, marker)
}

func (m *Manager) newReclaimBar(i int, running, noRoot bool, send func(Progress)) *reclaimBar {
	return m.reclaimBaseService().NewBar(i, running, noRoot, send)
}

func (m *Manager) DiskReclaim(ctx context.Context, i int, opt DiskReclaimOptions) (*DiskReclaimResult, error) {
	return m.reclaimService().Run(ctx, i, opt)
}

// ==================== regional_facade.go ====================
// Thin facade forwarding regional settings APIs to internal/emu/regional.
const KeepGuestTimeZoneEnv = emuregional.KeepGuestTimeZoneEnv

type (
	RegionalConfig = emuregional.Config
	RegionalGuest  = emuregional.Guest
	RegionalResult = emuregional.Result
)

func regionalConfig(meta *jsonord.Obj) *RegionalConfig { return emuregional.ConfigOf(meta) }

func propertyValue(v string) string { return emuregional.PropertyValue(v) }

func parseGuestRegional(out string) (*RegionalGuest, string) { return emuregional.ParseGuest(out) }

func (m *Manager) regionalService() *emuregional.Service {
	return &emuregional.Service{
		Root:           m.Root,
		Log:            m.Log,
		RequireWindows: requireWindows,
		HostLanguage:   m.hostLanguage,
		HostTimeZone:   m.hostTimeZone,
		CheckInstance: func(i int) error {
			_, err := m.instance(i)
			return err
		},
		ReadLiveInfo: func(ctx context.Context, i int) (emuregional.LiveInfo, error) {
			in, err := m.Info(ctx, i)
			if err != nil {
				return emuregional.LiveInfo{}, err
			}
			return emuregional.LiveInfo{Config: in.Regional, Booted: in.AdbReady(), Busy: in.Busy}, nil
		},
		WriteFileReplace: writeFileReplace,
		Push:             m.push,
		Shell:            m.shell,
		Su:               m.su,
	}
}

func (m *Manager) readRegional(i int) (*regional.Settings, error) {
	return m.regionalService().ReadSettings(i)
}

func (m *Manager) regionalChoices(language, zone *string) (l, z *string, request *regional.LocaleRequest, err error) {
	return m.regionalService().Choices(language, zone)
}

func (m *Manager) newRegional(language, zone *string) (*regional.Settings, error) {
	return m.regionalService().NewSettings(language, zone)
}

func (m *Manager) saveRegional(i int, language, zone *string, request *regional.LocaleRequest) error {
	return m.regionalService().Save(i, language, zone, request)
}

func (m *Manager) localeBootPath(i int) string {
	return m.regionalService().LocaleBootPath(i)
}

func (m *Manager) zoneBootPath(i int) string {
	return m.regionalService().ZoneBootPath(i)
}

func (m *Manager) regionalLaunch(i int) (args, env []string, err error) {
	return m.regionalService().Launch(i)
}

func (m *Manager) applyZoneOnce(i int, mode bootSetup) error {
	return m.regionalService().ApplyZoneOnce(i, mode == setupAdopted)
}

func (m *Manager) regionalCommand(ctx context.Context, i int, request *regional.LocaleRequest) (map[string]string, error) {
	return m.regionalService().RunCommand(ctx, i, request)
}

func (m *Manager) applyRegional(ctx context.Context, i int, mode bootSetup) error {
	return m.regionalService().Apply(ctx, i, mode == setupAdopted)
}

func (m *Manager) Regional(ctx context.Context, i int) (*RegionalResult, error) {
	return m.regionalService().Read(ctx, i)
}

// ==================== trace_facade.go ====================
type (
	bootTrace     = emudiag.BootTrace
	bootSpan      = emudiag.BootSpan
	shutdownTrace = emudiag.ShutdownTrace
)

func newBootTrace(start time.Time, request string, instance int) *bootTrace {
	return emudiag.NewBootTrace(start, request, instance)
}

func newShutdownTrace(started time.Time, origin string) *shutdownTrace {
	return emudiag.NewShutdownTrace(started, origin)
}

type bootTraceKey struct{}

func bootTiming(ctx context.Context) *bootTrace {
	t, _ := ctx.Value(bootTraceKey{}).(*bootTrace)
	return t
}

type shutdownTraceKey struct{}
type stopOriginKey struct{}

func stopOriginFrom(ctx context.Context) string {
	origin, _ := ctx.Value(stopOriginKey{}).(string)
	return origin
}

func shutdownOrigin(opt StopOptions, interruptedCreate bool) string {
	if opt.traceOrigin != "" {
		return opt.traceOrigin
	}
	if interruptedCreate {
		return "cancel-create"
	}
	if opt.creating {
		return "create-other"
	}
	return "ordinary"
}

// ==================== watch_facade.go ====================
// Thin facade forwarding boot watch, host sample watch, and resource file watch
// APIs to internal/emu/watch.
const (
	BootWatchArg                  = emuwatch.BootWatchArg
	overlayOnlyArg                = emuwatch.OverlayOnlyArg
	bootWatchLogName              = emuwatch.LogName
	bootWatchLogMax               = emuwatch.LogMax
	guestBootTimeout              = emuwatch.GuestBootTimeout
	bootWatchReregisterAfter      = emuwatch.ReregisterAfter
	guestBootScript               = emuwatch.GuestBootScript
	bootWatchMemorySampleInterval = emuwatch.MemorySampleInterval
	bootWatchMemoryInterval       = emuwatch.MemoryInterval
	bootWatchMemoryChange         = emuwatch.MemoryChange
	resWatchTimeout               = emuwatch.ResWatchTimeout
)

type (
	bootRecord = contract.BootRecord
	watchInfo  = emuwatch.WatchInfo
)

// Test hooks kept in package emu and bridged live into internal/emu/watch.
var (
	guestBootRead         func(i int, reregister bool) (booted bool, bootID string, missing bool)
	bootWatchArgv         = emuwatch.Argv
	processMemory         = host.GetProcessMemory
	systemMemory          = host.GetSystemMemory
	shareDefaultAdbServer = adb.ShareWithDefaultServer
	privateServerIdentity = func(m *Manager) (starts uint64, pid uint32) {
		if m.ADB == nil {
			return 0, 0
		}
		return m.ADB.ServerStarts(), m.ADB.ServerPID()
	}
	scriptServerUp     = func(m *Manager) (bool, error) { return m.ADB.ScriptServerUp() }
	ensureScriptServer = func(ctx context.Context, m *Manager) (bool, error) {
		return m.ADB.EnsureScriptServer(ctx, scriptServerWait)
	}
	shareScriptServer = func(ctx context.Context, m *Manager, console int) (bool, error) {
		return m.ADB.ShareWithScriptServer(ctx, console)
	}
)

func init() {
	watchStartHook = func(m *Manager, ctx context.Context, i int, q host.Process) (float64, int, error) {
		res, err := m.Start(ctx, i, StartOptions{watchQemu: &q})
		if err != nil {
			return 0, 0, err
		}
		return res.TotalSeconds, len(res.Warnings), nil
	}
	watchRecoverHook = func(m *Manager, i int) { m.RecoverOverlay(i) }
	watchMarkHook = func(m *Manager, i int) (emuoverlay.Mark, bool) { return m.readOverlayMark(i) }
	defaultArgv := bootWatchArgv
	emuwatch.Argv = func(rootDir string, i int, q host.Process) ([]string, error) {
		if bootWatchArgv == nil {
			return defaultArgv(rootDir, i, q)
		}
		return bootWatchArgv(rootDir, i, q)
	}
	emuwatch.ProcessMemory = func(p host.Process) (host.ProcessMemory, error) { return processMemory(p) }
	emuwatch.SystemMemory = func() (host.SystemMemory, error) { return systemMemory() }
	emuwatch.ShareDefaultAdbServer = func(ctx context.Context, console int) (bool, error) {
		return shareDefaultAdbServer(ctx, console)
	}
}

// HostMemory is the physical memory of this computer in bytes and how much of it is available now; zeros where the system
// does not say. For the page: what decides about commit charge asks host.GetSystemMemory (Windows only).
func HostMemory() (total, available uint64) {
	total, available, err := host.PhysicalMemory()
	if err != nil {
		return 0, 0
	}
	return total, available
}

// Hooks set in init so watchService does not statically reference Start/overlay (avoids init cycles).
var (
	watchStartHook   func(m *Manager, ctx context.Context, i int, q host.Process) (float64, int, error)
	watchRecoverHook func(m *Manager, i int)
	watchMarkHook    func(m *Manager, i int) (emuoverlay.Mark, bool)
)

func (m *Manager) watchService() *emuwatch.Service {
	var guestRead func(int, bool) (bool, string, bool)
	if guestBootRead != nil {
		guestRead = func(i int, reregister bool) (bool, string, bool) {
			return guestBootRead(i, reregister)
		}
	}
	return &emuwatch.Service{
		Root:              m.Root,
		Log:               m.Log,
		ADB:               m.ADB,
		LockPath:          m.lockPath,
		LockHeld:          m.lockHeld,
		Stopping:          m.stopping,
		Wait:              m.Wait,
		SpawnBootProcess:  spawnBootProcess,
		ReadOverlayMark:   func(i int) (emuoverlay.Mark, bool) { return watchMarkHook(m, i) },
		RecoverOverlay:    func(i int) { watchRecoverHook(m, i) },
		ReadStoppedQemu:   m.readStoppedQemu,
		OpenLogFile:       openLogFile,
		NewestEmulatorLog: m.newestEmulatorLog,
		StartForWatch: func(ctx context.Context, i int, q host.Process) (float64, int, error) {
			return watchStartHook(m, ctx, i, q)
		},
		PushGuestScript: m.pushGuestScript,
		Shell:           m.shell,
		GuestBootRead:   guestRead,
		ServerIdentity:  func() (uint64, uint32) { return privateServerIdentity(m) },
		ScriptServerUp:  func() (bool, error) { return scriptServerUp(m) },
		EnsureScriptSrv: func(ctx context.Context) (bool, error) { return ensureScriptServer(ctx, m) },
		ShareScriptSrv:  func(ctx context.Context, console int) (bool, error) { return shareScriptServer(ctx, m, console) },
		WatchSmartMemory: func(ctx context.Context, i int, q host.Process) {
			(&bootWatch{m: m, i: i, q: q}).watchSmartMemory(ctx)
		},
	}
}

func rotateLog(path string, max int64)         { contract.RotateLog(path, max) }
func parseGuestBoot(out string) (bool, string) { return emuwatch.ParseGuestBoot(out) }
func isUUID(s string) bool                     { return contract.IsBootID(s) }
func shortBootID(id string) string             { return emuwatch.ShortBootID(id) }
func resWatchReport(i int, started, status string) (bool, string) {
	return emuwatch.ResWatchReport(i, started, status)
}

func RunBootWatch(args []string, w io.Writer) int {
	return emuwatch.RunBootWatch(args, w, func(r *root.Root, log *logx.Logger) *emuwatch.Service {
		return New(r, log).watchService()
	})
}

func (m *Manager) guestBoot(ctx context.Context, i int, reregister bool) (bool, string, bool) {
	return m.watchService().GuestBoot(ctx, i, reregister)
}
func (m *Manager) bootRecordPath(i int) string { return m.watchService().BootRecordPath(i) }
func (m *Manager) readBootRecord(i int) (bootRecord, bool) {
	return m.watchService().ReadBootRecord(i)
}
func (m *Manager) writeBootRecord(i int, r bootRecord) { m.watchService().WriteBootRecord(i, r) }
func (m *Manager) removeBootRecord(i int)              { m.watchService().RemoveBootRecord(i) }
func (m *Manager) startBootWatch(i int, q host.Process, kind engine.Kind) {
	m.watchService().StartBootWatch(i, q, kind)
}
func (m *Manager) watchInfoPath(i int) string             { return m.watchService().WatchInfoPath(i) }
func (m *Manager) writeWatchInfo(i int, w watchInfo)      { m.watchService().WriteWatchInfo(i, w) }
func (m *Manager) removeWatchInfo(i int, me host.Process) { m.watchService().RemoveWatchInfo(i, me) }
func (m *Manager) readWatchInfo(i int) (watchInfo, bool)  { return m.watchService().ReadWatchInfo(i) }
func (m *Manager) watchRunningFor(i int, q host.Process) bool {
	return m.watchService().WatchRunningFor(i, q)
}
func (m *Manager) watchStartLock(i int) (*host.FileLock, error) {
	return m.watchService().WatchStartLock(i)
}
func (m *Manager) setupResWatch(ctx context.Context, i int, settings instsettings.Settings) {
	m.watchService().SetupResWatch(ctx, i, settings)
}

// bootWatch wraps emuwatch.BootWatch for existing package-emu tests that build &bootWatch{m: m, i: i, q: q}.
type bootWatch struct {
	m     *Manager
	i     int
	q     host.Process
	inner *emuwatch.BootWatch
}

func (w *bootWatch) ensure() *emuwatch.BootWatch {
	if w.inner == nil {
		w.inner = &emuwatch.BootWatch{S: w.m.watchService(), I: w.i, Q: w.q}
	} else {
		w.inner.S = w.m.watchService()
		w.inner.I = w.i
		w.inner.Q = w.q
	}
	return w.inner
}

func (w *bootWatch) watchOverlayMarks(ctx context.Context, every time.Duration) {
	w.ensure().WatchOverlayMarks(ctx, every)
}
func (w *bootWatch) shareDefaultAdb(ctx context.Context, ticks <-chan time.Time) {
	w.ensure().ShareDefaultAdb(ctx, ticks)
}
func (w *bootWatch) shareDefaultAdbOnce(ctx context.Context) bool {
	return w.ensure().ShareDefaultAdbOnce(ctx)
}
func (w *bootWatch) scriptServerOnce(ctx context.Context) { w.ensure().ScriptServerOnce(ctx) }
func (w *bootWatch) tick(ctx context.Context, now time.Time) {
	w.ensure().Tick(ctx, now)
}

// ==================== windowctl_facade.go ====================
// Thin facade forwarding boss key and window arrangement APIs to internal/emu/emuwindow.
type (
	BossKeyTarget = emuwindow.BossKeyTarget
	BossKeyToggle = emuwindow.BossKeyToggle
)

func (m *Manager) windowController() *emuwindow.ControlService {
	return &emuwindow.ControlService{
		Root:  m.Root,
		Log:   m.Log,
		Qemus: m.qemus,
		WindowTargetOf: func(i int, p host.Process) (uint32, bool, bool) {
			return windowTargetOf(m, i, p)
		},
		WindowsShownOf: m.windowsShownOf,
		SetWindowVisible: func(ctx context.Context, i int, visible bool) error {
			_, err := m.SetWindowVisible(ctx, i, visible)
			return err
		},
	}
}

func (m *Manager) bossKeyOf(i int, meta *jsonord.Obj) string {
	return m.windowController().BossKeyOf(i, meta)
}

func (m *Manager) setBossKey(i int, key string) error { return m.windowController().SetBossKey(i, key) }

func (m *Manager) BossKeyTargets(ctx context.Context) ([]BossKeyTarget, error) {
	return m.windowController().BossKeyTargets(ctx)
}

func (m *Manager) ToggleBossKey(ctx context.Context, key string) (*BossKeyToggle, error) {
	return m.windowController().ToggleBossKey(ctx, key)
}

func (m *Manager) ShowHiddenWindows(ctx context.Context) ([]int, error) {
	return m.windowController().ShowHiddenWindows(ctx)
}

func (m *Manager) ArrangeWindows(ctx context.Context) (int, error) {
	return m.windowController().ArrangeWindows(ctx)
}

// ==================== kernelsu_facade.go ====================
// Public KernelSU results and module types stay available in the root package.
type (
	KernelSUModule              = ksu.KernelSUModule
	KernelSUResult              = ksu.KernelSUResult
	KernelSUModuleInstallResult = ksu.KernelSUModuleInstallResult
	KernelSUModuleRemoveResult  = ksu.KernelSUModuleRemoveResult
	KernelSUInstallResult       = ksu.KernelSUModuleInstallResult
)

const (
	KernelSUReasonFiles        = ksu.KernelSUReasonFiles
	KernelSUReasonNotInstalled = ksu.KernelSUReasonNotInstalled
	KernelSUReasonUnsupported  = ksu.KernelSUReasonUnsupported
	kernelSURamdiskName        = ksu.RamdiskName
	kernelSUGuestPurgeScript   = ksu.GuestPurgeScript
)

const (
	nextPackageAdvice       = ksu.NextPackageAdvice
	nextModuleID            = ksu.NextModuleID
	nextModuleVersion       = ksu.NextModuleVersion
	nextUpdateDir           = ksu.NextUpdateDir
	nextInstallTimeout      = ksu.NextInstallTimeout
	nextPostFS              = ksu.NextPostFS
	nextCPUInfoSHA          = ksu.NextCPUInfoSHA
	nextCPUInfo             = ksu.NextCPUInfo
	nextBalloon             = ksu.NextBalloon
	nextSEPolicyFile        = ksu.NextSEPolicyFile
	nextSEPolicyRule        = ksu.NextSEPolicyRule
	nextPrintkWrite         = ksu.NextPrintkWrite
	nextConsoleProbe        = ksu.NextConsoleProbe
	nextPendingMarker       = ksu.NextPendingMarker
	nextModuleProbe         = ksu.NextModuleProbe
	nextProbe               = ksu.NextProbe
	nextBindLibrary         = ksu.NextBindLibrary
	nextShimName            = ksu.NextShimName
	nextGateName            = ksu.NextGateName
	nextShimPath            = ksu.NextShimPath
	nextGatePath            = ksu.NextGatePath
	nextBridgeMarker        = ksu.NextBridgeMarker
	nextBridgeDirCheck      = ksu.NextBridgeDirCheck
	nextBridgeProbe         = ksu.NextBridgeProbe
	nextBridgeBootCompleted = ksu.NextBridgeBootCompleted
)

var (
	nextBridgePostFS   = ksu.NextBridgePostFS
	nextSEPolicySHA256 = ksu.NextSEPolicySHA256
)

// The released build carries the ELF; tests substitute inert bytes.
var nextDaemonBytes = guest.ProxyDaemonForABI

// Hooks for tests (KernelSU operations without an emulator).
var (
	ksuFindQemu       func(*Manager, int) (host.Process, bool, error)
	ksuStart          func(*Manager, context.Context, int, StartOptions) (*StartResult, error)
	ksuStop           func(*Manager, context.Context, int) ([]string, error)
	ksuFilesReady     func(dir, kernel string) error
	ksuPatchRamdisk   func(stock, ksuinit, ko, out string) error
	ksuGuestInstall   func(*Manager, context.Context, int, string) error
	ksuGuestDataCheck func(*Manager, context.Context, int) error
	ksuGuestStatus    func(*Manager, context.Context, int) (string, []KernelSUModule, error)
	ksuGuestPurge     func(*Manager, context.Context, int, bool) (bool, error)
	ksuGuestModInst   func(*Manager, context.Context, int, string) error
	ksuGuestModRem    func(*Manager, context.Context, int, string) error
)

func init() {
	ksuFindQemu = (*Manager).findQemu
	ksuStart = (*Manager).Start
	ksuStop = func(m *Manager, ctx context.Context, i int) ([]string, error) {
		sr, err := m.Stop(ctx, i, StopOptions{})
		if err != nil {
			return nil, err
		}
		return sr.Warnings, m.waitQemuGone(ctx, i)
	}
	ksuFilesReady = func(dir, kernel string) error {
		profile := kernelsu.CurrentProfile()
		if fileSHA256(kernel) != profile.KernelSHA256 {
			return fmt.Errorf("目标镜像内核 SHA-256 与固定清单不匹配")
		}
		return components.KernelSUComplete(dir, profile.KernelRelease)
	}
	ksuPatchRamdisk = kernelsu.PatchRamdiskFile
	ksuGuestInstall = (*Manager).runKernelSUGuestInstall
	ksuGuestDataCheck = (*Manager).runKernelSUGuestDataCheck
	ksuGuestStatus = (*Manager).runKernelSUGuestStatus
	ksuGuestPurge = (*Manager).runKernelSUGuestPurge
	ksuGuestModInst = (*Manager).runKernelSUGuestModuleInstall
	ksuGuestModRem = (*Manager).runKernelSUGuestModuleRemove
}

type rootKSUTrace struct{ t *bootTrace }

func (a rootKSUTrace) Begin(phase string) ksu.Span {
	return rootKSUSpan{span: a.t.Begin(phase)}
}

type rootKSUSpan struct{ span bootSpan }

func (s rootKSUSpan) Finish(err error)  { s.span.Finish(err) }
func (s rootKSUSpan) End(status string) { s.span.End(status) }

func ksuTraceOf(t *bootTrace) ksu.Trace {
	if t == nil {
		return nil
	}
	return rootKSUTrace{t}
}

type rootKSUProgress struct{ p *progressor }

func (a rootKSUProgress) NeedReady() {
	if a.p != nil {
		a.p.needReady()
	}
}

func (a rootKSUProgress) Emit(step, msg string, done int) {
	if a.p != nil {
		a.p.emit(step, msg, done)
	}
}

func (m *Manager) ksuService() ksu.Service {
	return ksu.Service{
		Root:  m.Root,
		Log:   m.Log,
		ADB:   m.ADB,
		Shell: m.shell,
		Su:    m.su,
		LockBridgeOperation: func(i int) (func(), error) {
			lock, err := m.lockBridgeOperation(i)
			if err != nil {
				return nil, err
			}
			return lock.Unlock, nil
		},
		OverlayPendingError: m.overlayPendingError,
		Instance:            m.instance,
		RequireWindows:      requireWindows,
		CheckEngine: func(in *avd.Instance) error {
			spec, err := strictEngine(in)
			if err != nil {
				return err
			}
			return requireEngineFeature(spec, spec.Features.KernelSU, "KernelSU")
		},
		RequireCreationReady: func(i int, what string) error {
			return m.creationAttempt().RequireReady(i, what)
		},
		BridgeGuestSupported: bridgeGuestSupported,
		FilesReady: func(dir, kernel string) error {
			return ksuFilesReady(dir, kernel)
		},
		PatchRamdisk: func(stock, ksuinit, ko, out string) error {
			return ksuPatchRamdisk(stock, ksuinit, ko, out)
		},
		FindQemu: func(i int) (host.Process, bool, error) {
			return ksuFindQemu(m, i)
		},
		QemuWindowed: func(p host.Process) bool {
			w, _ := qemuWindowed(p)
			return w
		},
		Start: func(ctx context.Context, i int, opt ksu.StartOptions) ([]string, error) {
			sr, err := ksuStart(m, ctx, i, StartOptions{
				Window:          opt.Window,
				bridgeLocked:    opt.BridgeLocked,
				NoBridge:        opt.NoBridge,
				kernelSURamdisk: opt.KernelSURamdisk,
			})
			if err != nil {
				return nil, err
			}
			if sr == nil {
				return nil, nil
			}
			return sr.Warnings, nil
		},
		Stop: func(ctx context.Context, i int) ([]string, error) {
			return ksuStop(m, ctx, i)
		},
		PlayStoreNotRunning:     playStoreNotRunning,
		InstallerXNeedsRecovery: installerXNeedsRecovery,
		GuestDataCheck: func(ctx context.Context, i int) error {
			return ksuGuestDataCheck(m, ctx, i)
		},
		GuestInstall: func(ctx context.Context, i int, dir string) error {
			return ksuGuestInstall(m, ctx, i, dir)
		},
		GuestStatus: func(ctx context.Context, i int) (string, []KernelSUModule, error) {
			return ksuGuestStatus(m, ctx, i)
		},
		GuestPurge: func(ctx context.Context, i int, metaOnly bool) (bool, error) {
			return ksuGuestPurge(m, ctx, i, metaOnly)
		},
		GuestModInst: func(ctx context.Context, i int, localZip string) error {
			return ksuGuestModInst(m, ctx, i, localZip)
		},
		GuestModRem: func(ctx context.Context, i int, id string) error {
			return ksuGuestModRem(m, ctx, i, id)
		},
		LinkerIO: func(ctx context.Context, inst *avd.Instance) *ksu.LinkerIO {
			fx := m.linkerIO(ctx, inst)
			var play *ksu.LinkerAliasRecord
			if fx.play != nil {
				play = &ksu.LinkerAliasRecord{OrigSHA256: fx.play.OrigSHA256, FixSHA256: fx.play.FixSHA256}
			}
			return &ksu.LinkerIO{
				GuestIO: ksu.GuestIO{Shell: fx.shell, ADB: fx.adb},
				Cache:   fx.cache,
				Record:  fx.record,
				Play:    play,
			}
		},
		BuildLinkerAlias: func(i int, fx *ksu.LinkerIO, orig string) (string, bool) {
			var play *linkerAliasRecord
			if fx.Play != nil {
				rec := linkerAliasRecord{OrigSHA256: fx.Play.OrigSHA256, FixSHA256: fx.Play.FixSHA256}
				play = &rec
			}
			rootFx := linkerAliasIO{
				guestIO: guestIO{shell: fx.Shell, adb: fx.ADB},
				cache:   fx.Cache,
				record:  fx.Record,
				play:    play,
			}
			return m.buildLinkerAlias(i, rootFx, orig)
		},
		LinkerStateScript:   linkerStateScript,
		NextBridgeSupported: nextBridgeSupported,
		NextBridgeID:        m.nextBridgeID,
		NextBridgePair: func() (*ksu.NextBridgePair, error) {
			pair, err := m.nextBridgePair()
			return toKSUBridgePair(pair), err
		},
		ReadServices: func(i int, inst *avd.Instance) (ksu.ServicePayload, error) {
			profile, err := m.readNextServices(i)
			if err != nil {
				return ksu.ServicePayload{}, err
			}
			payload, err := profile.payload(proxyABI(inst), nextDaemonBytes)
			if err != nil {
				return ksu.ServicePayload{}, err
			}
			return toKSUServicePayload(payload), nil
		},
		Trace: func(ctx context.Context) ksu.Trace {
			return ksuTraceOf(bootTiming(ctx))
		},
	}
}

// KernelSUCheck validates preconditions for KernelSU operations without locking or booting.
func (m *Manager) KernelSUCheck(i int, action string) error {
	return m.ksuService().KernelSUCheck(i, action)
}

// KernelSU installs, uninstalls or checks KernelSU on instance i.
func (m *Manager) KernelSU(ctx context.Context, i int, action string, purge bool) (*KernelSUResult, error) {
	return m.ksuService().KernelSU(ctx, i, action, purge)
}

// KernelSUModules lists installed KernelSU modules on a running instance.
func (m *Manager) KernelSUModules(ctx context.Context, i int) ([]KernelSUModule, error) {
	return m.ksuService().KernelSUModules(ctx, i)
}

// KernelSUInstallModules installs one or more KernelSU module archives.
func (m *Manager) KernelSUInstallModules(ctx context.Context, i int, zipPaths []string, restart bool) (*KernelSUModuleInstallResult, error) {
	return m.ksuService().KernelSUInstallModules(ctx, i, zipPaths, restart)
}

// KernelSURemoveModule uninstalls one KernelSU module by its module ID.
func (m *Manager) KernelSURemoveModule(ctx context.Context, i int, id string, restart bool) (*KernelSUModuleRemoveResult, error) {
	return m.ksuService().KernelSURemoveModule(ctx, i, id, restart)
}

func (m *Manager) kernelSULaunchArgsFor(in *avd.Instance) []string {
	return m.ksuService().KernelSULaunchArgsFor(in)
}

func (m *Manager) kernelSUDir() string {
	return m.ksuService().KernelSUDir()
}

func (m *Manager) kernelSUImageDir(in *avd.Instance) string {
	return m.ksuService().KernelSUImageDir(in)
}

func (m *Manager) runKernelSUGuestDataCheck(ctx context.Context, i int) error {
	return m.ksuService().RunKernelSUGuestDataCheck(ctx, i)
}

func (m *Manager) runKernelSUGuestInstall(ctx context.Context, i int, ksuDir string) error {
	return m.ksuService().RunKernelSUGuestInstall(ctx, i, ksuDir)
}

func (m *Manager) runKernelSUGuestStatus(ctx context.Context, i int) (string, []KernelSUModule, error) {
	return m.ksuService().RunKernelSUGuestStatus(ctx, i)
}

func (m *Manager) runKernelSUGuestPurge(ctx context.Context, i int, metaOnly bool) (bool, error) {
	return m.ksuService().RunKernelSUGuestPurge(ctx, i, metaOnly)
}

func (m *Manager) runKernelSUGuestModuleInstall(ctx context.Context, i int, localZip string) error {
	return m.ksuService().RunKernelSUGuestModuleInstall(ctx, i, localZip)
}

func (m *Manager) runKernelSUGuestModuleRemove(ctx context.Context, i int, id string) error {
	return m.ksuService().RunKernelSUGuestModuleRemove(ctx, i, id)
}

func kernelSURamdiskPath(r *root.Root, i int) string {
	return ksu.RamdiskPath(r, i)
}

func kernelSURecord(meta *jsonord.Obj) bool {
	return ksu.Record(meta)
}

func kernelSUOwnsData(meta *jsonord.Obj) bool {
	return ksu.OwnsData(meta)
}

func kernelSUMetaPurgePending(meta *jsonord.Obj) bool {
	return ksu.MetaPurgePending(meta)
}

func kernelSUHasGuestData(meta *jsonord.Obj) bool {
	return ksu.HasGuestData(meta)
}

func kernelSUProbeVersion(out string) (string, bool) {
	return ksu.ProbeVersion(out)
}

func parseKernelSUModuleList(raw string) ([]KernelSUModule, error) {
	return ksu.ParseModuleList(raw)
}

func ksuRecoveryError(original, recovery error) error {
	return ksu.RecoveryError(original, recovery)
}

// ---- Next module compatibility ---------------------------------------------------------------

type nextModuleBoot struct {
	restart, consoleQuiet bool
	bootTraceReason       string
	services              nextServiceExpect
}

type nextModuleFiles struct {
	version, original, alias, actual, sepolicy string
	libraries, services                        map[string]string
	bridgeFiles                                map[string]string
}

type nextModuleState struct {
	installed, disabled, removed, consoleQuiet bool
	nextModuleFiles
	pending *nextModuleFiles
}

type nextLibrary struct {
	guestpatch.PlayLibrary
	data []byte
}

type nextBridgePair struct {
	shim, gate       []byte
	shimSHA, gateSHA string
}

func toKSURecord(r linkerAliasRecord) ksu.LinkerAliasRecord {
	return ksu.LinkerAliasRecord{OrigSHA256: r.OrigSHA256, FixSHA256: r.FixSHA256}
}

func fromKSURecord(r ksu.LinkerAliasRecord) linkerAliasRecord {
	return linkerAliasRecord{OrigSHA256: r.OrigSHA256, FixSHA256: r.FixSHA256}
}

func cloneStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func toKSUFiles(s nextModuleFiles) ksu.ModuleFiles {
	return ksu.ModuleFiles{
		Version:     s.version,
		Original:    s.original,
		Alias:       s.alias,
		Actual:      s.actual,
		SEPolicy:    s.sepolicy,
		Libraries:   cloneStringMap(s.libraries),
		Services:    cloneStringMap(s.services),
		BridgeFiles: cloneStringMap(s.bridgeFiles),
	}
}

func fromKSUFiles(s ksu.ModuleFiles) nextModuleFiles {
	return nextModuleFiles{
		version:     s.Version,
		original:    s.Original,
		alias:       s.Alias,
		actual:      s.Actual,
		sepolicy:    s.SEPolicy,
		libraries:   cloneStringMap(s.Libraries),
		services:    cloneStringMap(s.Services),
		bridgeFiles: cloneStringMap(s.BridgeFiles),
	}
}

func toKSUState(s nextModuleState) ksu.ModuleState {
	out := ksu.ModuleState{
		Installed:    s.installed,
		Disabled:     s.disabled,
		Removed:      s.removed,
		ConsoleQuiet: s.consoleQuiet,
		ModuleFiles:  toKSUFiles(s.nextModuleFiles),
	}
	if s.pending != nil {
		files := toKSUFiles(*s.pending)
		out.Pending = &files
	}
	return out
}

func fromKSUState(s ksu.ModuleState) nextModuleState {
	out := nextModuleState{
		installed:       s.Installed,
		disabled:        s.Disabled,
		removed:         s.Removed,
		consoleQuiet:    s.ConsoleQuiet,
		nextModuleFiles: fromKSUFiles(s.ModuleFiles),
	}
	if s.Pending != nil {
		files := fromKSUFiles(*s.Pending)
		out.pending = &files
	}
	return out
}

func toKSUServicePayload(p nextServicePayload) ksu.ServicePayload {
	files := make([]ksu.ModuleFile, len(p.files))
	for i, f := range p.files {
		files[i] = ksu.ModuleFile{Name: f.name, Data: f.data}
	}
	return ksu.ServicePayload{
		Files: files,
		Sums:  cloneStringMap(p.sums),
		ID:    p.id,
		Expect: ksu.Expectation{
			Proxy:   p.expect.Proxy,
			Cleanup: p.expect.Cleanup,
		},
	}
}

func fromKSUServicePayload(p ksu.ServicePayload) nextServicePayload {
	files := make([]nextModuleFile, len(p.Files))
	for i, f := range p.Files {
		files[i] = nextModuleFile{name: f.Name, data: f.Data}
	}
	return nextServicePayload{
		files: files,
		sums:  cloneStringMap(p.Sums),
		id:    p.ID,
		expect: nextServiceExpect{
			Proxy:   p.Expect.Proxy,
			Cleanup: p.Expect.Cleanup,
		},
	}
}

func (s nextModuleFiles) verifiedLinker(r linkerAliasRecord) bool {
	return toKSUFiles(s).VerifiedLinker(toKSURecord(r))
}

func (s nextModuleFiles) matches(r linkerAliasRecord) bool {
	return toKSUFiles(s).Matches(toKSURecord(r))
}

func (s nextModuleFiles) hasLibraries(libs []nextLibrary) bool {
	return toKSUFiles(s).HasLibraries(toKSURootLibraries(libs))
}

func (s nextModuleState) nextBootMatches(r linkerAliasRecord, libs []nextLibrary, services nextServicePayload, bridge *nextBridgePair, supportsBalloon func() bool, wantMinitouch bool) bool {
	return toKSUState(s).NextBootMatches(toKSURecord(r), toKSURootLibraries(libs), toKSUServicePayload(services), toKSUBridgePair(bridge), supportsBalloon, wantMinitouch)
}

func (s nextModuleState) pendingBridgeSwitch(mode bootSetup, rec linkerAliasRecord, libs []nextLibrary, bridge *nextBridgePair, services nextServicePayload) bool {
	ksuMode := ksu.SetupAdopted
	if mode == setupLaunched {
		ksuMode = ksu.SetupLaunched
	}
	return toKSUState(s).PendingBridgeSwitch(ksuMode, toKSURecord(rec), toKSURootLibraries(libs), toKSUBridgePair(bridge), toKSUServicePayload(services))
}

func (s nextModuleState) canDeferUpgrade(r linkerAliasRecord, libs []nextLibrary) bool {
	return toKSUState(s).CanDeferUpgrade(toKSURecord(r), toKSURootLibraries(libs))
}

func (lib nextLibrary) bindCommand() string {
	return (ksu.Library{PlayLibrary: lib.PlayLibrary, Data: lib.data}).BindCommand()
}

func (b *nextBridgePair) valid() bool {
	if b == nil {
		return false
	}
	return toKSUBridgePair(b).Valid()
}

func (b *nextBridgePair) postFS() string {
	if b == nil {
		return ""
	}
	return toKSUBridgePair(b).PostFS()
}

func toKSURootLibraries(libs []nextLibrary) []ksu.Library {
	if libs == nil {
		return nil
	}
	out := make([]ksu.Library, len(libs))
	for i, lib := range libs {
		out[i] = ksu.Library{PlayLibrary: lib.PlayLibrary, Data: lib.data}
	}
	return out
}

func fromKSURootLibraries(libs []ksu.Library) []nextLibrary {
	if libs == nil {
		return nil
	}
	out := make([]nextLibrary, len(libs))
	for i, lib := range libs {
		out[i] = nextLibrary{PlayLibrary: lib.PlayLibrary, data: lib.Data}
	}
	return out
}

func toKSUBridgePair(b *nextBridgePair) *ksu.NextBridgePair {
	if b == nil {
		return nil
	}
	return &ksu.NextBridgePair{Shim: b.shim, Gate: b.gate, ShimSHA: b.shimSHA, GateSHA: b.gateSHA}
}

func fromKSUBridgePair(b *ksu.NextBridgePair) *nextBridgePair {
	if b == nil {
		return nil
	}
	return &nextBridgePair{shim: b.Shim, gate: b.Gate, shimSHA: b.ShimSHA, gateSHA: b.GateSHA}
}

func nextLibraryPlan() []nextLibrary {
	return fromKSURootLibraries(ksu.NextLibraryPlan())
}

func buildNextLibrary(img string, lib guestpatch.PlayLibrary) ([]byte, error) {
	return ksu.BuildNextLibrary(img, lib)
}

func readNextBridge(dir string, profile kernelsu.Profile) (*nextBridgePair, error) {
	pair, err := ksu.ReadNextBridge(dir, profile)
	if err != nil || pair == nil {
		return nil, err
	}
	return fromKSUBridgePair(pair), nil
}

func nextModuleScripts(rec linkerAliasRecord, libs []nextLibrary, bridge *nextBridgePair) (prop, script string) {
	return ksu.NextModuleScripts(toKSURecord(rec), toKSURootLibraries(libs), toKSUBridgePair(bridge))
}

func nextModuleZip(rec linkerAliasRecord, alias []byte, libs []nextLibrary, services nextServicePayload, bridge *nextBridgePair) ([]byte, error) {
	return ksu.NextModuleZip(toKSURecord(rec), alias, toKSURootLibraries(libs), toKSUServicePayload(services), toKSUBridgePair(bridge))
}

func (p nextServicePayload) withBridge() (nextServicePayload, error) {
	out, err := toKSUServicePayload(p).WithBridge()
	if err != nil {
		return nextServicePayload{}, err
	}
	result := fromKSUServicePayload(out)
	result.id = p.id
	result.expect = p.expect
	return result, nil
}

func playAliasCache(cache, orig string) string {
	return ksu.PlayAliasCache(cache, orig)
}

func playAliasMounted(fx linkerAliasIO, fix string) bool {
	return ksu.PlayAliasMounted(ksu.GuestIO{Shell: fx.shell, ADB: fx.adb}, fix)
}

func readNextModule(g guestIO) (nextModuleState, error) {
	state, err := ksu.ReadNextModule(ksu.GuestIO{Shell: g.shell, ADB: g.adb})
	if err != nil {
		return fromKSUState(state), err
	}
	return fromKSUState(state), nil
}

func installNextModule(g guestIO, daemon, module []byte, trace *bootTrace) (started bool, err error) {
	return ksu.InstallNextModule(ksu.GuestIO{Shell: g.shell, ADB: g.adb}, daemon, module, ksuTraceOf(trace))
}

func (m *Manager) nextKernelSU() (kernelsu.Profile, string, error) {
	return m.ksuService().NextKernelSU()
}

func (m *Manager) nextRamdisk(adbKey string) (string, error) {
	return m.ksuService().NextRamdisk(adbKey)
}

func (m *Manager) ensureNextKernelSU(ctx context.Context, inst *avd.Instance, mode bootSetup, prog *progressor, balloon, minitouch bool) (nextModuleBoot, error) {
	ksuMode := ksu.SetupAdopted
	if mode == setupLaunched {
		ksuMode = ksu.SetupLaunched
	}
	boot, err := m.ksuService().EnsureNextKernelSU(ctx, inst, ksuMode, balloon, minitouch, rootKSUProgress{prog})
	return nextModuleBoot{
		restart:         boot.Restart,
		consoleQuiet:    boot.ConsoleQuiet,
		bootTraceReason: boot.BootTraceReason,
		services: nextServiceExpect{
			Proxy:   boot.Services.Proxy,
			Cleanup: boot.Services.Cleanup,
		},
	}, err
}

// ==================== installerx_facade.go ====================
// Thin facade forwarding InstallerX-Revived deployment and recovery APIs to internal/emu/installerx.

const (
	installerXPackage        = emuinstallerx.Package
	installerXPinnedSHA256   = emuinstallerx.PinnedSHA256
	installerXGuestDir       = emuinstallerx.GuestDir
	installerXPendingName    = emuinstallerx.PendingName
	installerXParkedMarker   = emuinstallerx.ParkedMarker
	installerXBackupDir      = emuinstallerx.BackupDir
	installerXBackupRef      = emuinstallerx.BackupRef
	installerXApkTarget      = emuinstallerx.ApkTarget
	installerXXmlTarget      = emuinstallerx.XmlTarget
	installerXPushTimeout    = emuinstallerx.PushTimeout
	installerXScriptTimeout  = emuinstallerx.ScriptTimeout
	installerXPermissionsXML = emuinstallerx.PermissionsXML
	installerXProbeScript    = emuinstallerx.ProbeScript
	installerXUnsafeReason   = emuinstallerx.UnsafeReason
	keepStockInstallerAction = emuinstallerx.KeepStockAction
)

var (
	errInstallerXUnsafe = emuinstallerx.ErrUnsafe
	systemOverlayFiles  = contract.SystemOverlayFiles()
)

type (
	installerXPayloadInfo  = emuinstallerx.PayloadInfo
	installerXManifestFile = emuinstallerx.ManifestFile
	installerXProbe        = emuinstallerx.Probe
)

// Hooks for tests (without a running emulator).
var (
	installerXInstallHook    = (*Manager).installGuestInstaller
	installerXOutdatedHook   = (*Manager).installerXOutdated
	installerXFallbackSHA256 = emuinstallerx.PinnedSHA256
	// installerXRecoveryHook is set in init: runInstallerXRecovery reaches installerXService, which invokes this hook.
	installerXRecoveryHook func(*Manager, context.Context, int, string, string) error
)

func init() { installerXRecoveryHook = (*Manager).runInstallerXRecovery }

func installerXXMLSHA() string { return emuinstallerx.XMLSHA() }

func parseInstallerXProbe(out string) (installerXProbe, bool) {
	return emuinstallerx.ParseProbe(out)
}

func installerXNeedsInstall(want installerXPayloadInfo, got installerXProbe) bool {
	return emuinstallerx.NeedsInstall(want, got)
}

func parseInstallerXResult(out string) string { return emuinstallerx.ParseResult(out) }

func installerXNeedsRecovery(err error) bool { return emuinstallerx.NeedsRecovery(err) }

func installerXRecoveryError(i int, running string, cause error) *errs.Error {
	return emuinstallerx.RecoveryError(i, running, cause)
}

func installerXOfflineAfterStop(i int) string { return emuinstallerx.OfflineAfterStop(i) }

func installerXManualRecovery(i int) string { return emuinstallerx.ManualRecovery(i) }

func installerXResultDetail(res adb.Result) string { return emuinstallerx.ResultDetail(res) }

func (m *Manager) warnInstallerX(format string, args ...any) {
	if m.Log != nil {
		m.Log.Warnf(format, args...)
	}
}

func (m *Manager) installerXService() *emuinstallerx.Service {
	return &emuinstallerx.Service{
		Root:            m.Root,
		Log:             m.Log,
		ADB:             m.ADB,
		Shell:           m.shell,
		Su:              m.su,
		PushGuestScript: m.pushGuestScript,
		GuestBoot:       func(ctx context.Context, i int) (bool, string, bool) { return m.guestBoot(ctx, i, true) },
		GuestBridge:     func(ctx context.Context, i int) string { return bridgeGuest(m, ctx, i) },
		FindQemu: func(i int) (bool, error) {
			_, active, err := m.findQemu(i)
			return active, err
		},
		BridgeFindQemu: func(i int) (bool, error) {
			_, running, err := bridgeFindQemu(m, i)
			return running, err
		},
		LockHeld: m.lockHeld,
		TryOperationLock: func(i int, kind string) (func(), bool, error) {
			lock, ok, err := m.tryOperationLock(i, kind)
			if err != nil || !ok {
				return nil, ok, err
			}
			return lock.Unlock, true, nil
		},
		StartStockRecovery: func(ctx context.Context, i int) (bool, []string, error) {
			sr, err := bridgeStart(m, ctx, i, StartOptions{NoBridge: true, installerXStockRecovery: true})
			if err != nil {
				return false, nil, err
			}
			if sr == nil {
				return false, nil, nil
			}
			return sr.Launched, sr.Warnings, nil
		},
		StopBridge: func(ctx context.Context, i int, res *emuinstallerx.RecoveryResult) error {
			br := &BridgeResult{
				Index: res.Index, Action: res.Action, ExitCode: res.ExitCode, Installed: res.Installed,
				Message: res.Message, LogFile: res.LogFile, Restarted: res.Restarted, Stopped: res.Stopped,
				Warnings: cloneStrings(res.Warnings), OverlayBackupDir: res.OverlayBackupDir,
			}
			err := m.bridgeStop(ctx, i, br)
			res.Warnings = br.Warnings
			return err
		},
		RecoverHook: func(ctx context.Context, i int, action, bootID string) error {
			return installerXRecoveryHook(m, ctx, i, action, bootID)
		},
		FallbackSHA256: func() string { return installerXFallbackSHA256 },
		GuestAt: func(ctx context.Context, in *avd.Instance) ksu.GuestIO {
			fx := m.linkerIO(ctx, in)
			return ksu.GuestIO{Shell: fx.shell, ADB: fx.adb}
		},
		InstallModule: m.ksuService().InstallModule,
	}
}

func (m *Manager) verifyInstallerXManifest(apkSize int64, apkSHA string) error {
	return m.installerXService().VerifyManifest(apkSize, apkSHA)
}

func (m *Manager) installerXPayload() (installerXPayloadInfo, bool) {
	return m.installerXService().Payload()
}

func (m *Manager) keepsStockInstaller(i int) bool {
	return m.installerXService().KeepsStock(i)
}

func (m *Manager) installerXOutdated(ctx context.Context, i int) bool {
	return m.installerXService().Outdated(ctx, i)
}

func (m *Manager) installerXPendingPath(i int) string { return m.installerXService().PendingPath(i) }

func (m *Manager) installerXParkedPath(i int) string { return m.installerXService().ParkedPath(i) }

func (m *Manager) parkInstallerXMarker(i int) error { return m.installerXService().ParkMarker(i) }

func (m *Manager) installerXPending(i int) bool { return m.installerXService().Pending(i) }

func (m *Manager) installerXStockRecoveryReady(i int) bool {
	return m.installerXService().StockRecoveryReady(i)
}

func (m *Manager) installerXBackupRefPath(i int) string {
	return m.installerXService().BackupRefPath(i)
}

func (m *Manager) archiveInstallerXOverlays(ctx context.Context, i int) (string, error) {
	return m.installerXService().ArchiveOverlays(ctx, i)
}

func (m *Manager) beginInstallerX(i int, bootID string) error {
	return m.installerXService().Begin(i, bootID)
}

func (m *Manager) finishInstallerX(i int, restoreWritable bool) error {
	return m.installerXService().Finish(i, restoreWritable)
}

func (m *Manager) installerXPendingError(i int) error {
	return m.installerXService().PendingError(i)
}

func (m *Manager) installGuestInstaller(ctx context.Context, i int) (bool, error) {
	return m.installerXService().Install(ctx, i)
}

func (m *Manager) finishInstallerXAttempt(i int, res adb.Result, check func() adb.Result) (bool, error) {
	return m.installerXService().FinishAttempt(i, res, check)
}

func (m *Manager) recoverGuestInstaller(ctx context.Context, i int, res *BridgeResult, running bool) (*BridgeResult, error) {
	in := bridgeToInstallerXRecoveryResult(res)
	out, err := m.installerXService().RecoverGuest(ctx, i, in, running)
	if out == nil {
		return nil, err
	}
	applyInstallerXRecoveryResult(res, out)
	return res, err
}

func (m *Manager) recoverInstallerFromStock(ctx context.Context, i int, res *BridgeResult) (*BridgeResult, error) {
	in := bridgeToInstallerXRecoveryResult(res)
	out, err := m.installerXService().RecoverFromStock(ctx, i, &in)
	if out == nil {
		return nil, err
	}
	applyInstallerXRecoveryResult(res, out)
	return res, err
}

func (m *Manager) runInstallerXRecovery(ctx context.Context, i int, action, bootID string) error {
	return m.installerXService().RunRecovery(ctx, i, action, bootID)
}

func (m *Manager) setupGuestInstaller(ctx context.Context, i int) {
	m.installerXService().Setup(ctx, i)
}

func bridgeToInstallerXRecoveryResult(res *BridgeResult) emuinstallerx.RecoveryResult {
	return emuinstallerx.RecoveryResult{
		Index: res.Index, Action: res.Action, ExitCode: res.ExitCode, Installed: res.Installed,
		Message: res.Message, LogFile: res.LogFile, Restarted: res.Restarted, Stopped: res.Stopped,
		Warnings: cloneStrings(res.Warnings), OverlayBackupDir: res.OverlayBackupDir,
	}
}

func applyInstallerXRecoveryResult(res *BridgeResult, out *emuinstallerx.RecoveryResult) {
	res.Index = out.Index
	res.Action = out.Action
	res.ExitCode = out.ExitCode
	res.Installed = out.Installed
	res.Message = out.Message
	res.LogFile = out.LogFile
	res.Restarted = out.Restarted
	res.Stopped = out.Stopped
	res.Warnings = cloneStrings(out.Warnings)
	res.OverlayBackupDir = out.OverlayBackupDir
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// ==================== guestfix.go ====================
// Thin facade forwarding the linker64 alias step to internal/emu/guestfix.
const (
	linkerImagePath       = guestfix.ImagePath
	linkerAliasPath       = guestfix.AliasPath
	linkerAliasCacheName  = guestfix.CacheName
	linkerAliasRecordName = guestfix.RecordName
	linkerAliasTimeout    = guestfix.Timeout
	linkerProbeScript     = guestfix.LinkerProbeScript
	linkerStateScript     = guestfix.LinkerStateScript
	linkerLabelCommand    = guestfix.LinkerLabelCommand
)

type (
	linkerAliasRecord = guestfix.LinkerRecord
	linkerProbe       = guestfix.LinkerProbe
	linkerAliasState  = guestfix.LinkerState
)

const (
	linkerAliasNotMounted = guestfix.NotMounted
	linkerAliasMounted    = guestfix.Mounted
	linkerAliasUnknown    = guestfix.Unknown
)

// linkerAliasIO is what mountLinkerAlias works through: the instance's adb in Manager, a fake guest in tests. cache is
// the host's copy of the patched linker, record the host's original-to-copy note.
type linkerAliasIO struct {
	guestIO
	cache  string
	record string
	play   *linkerAliasRecord // verified host alias for the Play namespace fallback
}

func (fx linkerAliasIO) guestlinkerIO() guestfix.AliasIO {
	return guestfix.AliasIO{
		LinkerIO: guestfix.LinkerIO{Shell: fx.shell, ADB: fx.adb},
		Cache:    fx.cache,
		Record:   fx.record,
		Play:     fx.play,
	}
}

func (m *Manager) linkerService() guestfix.LinkerService {
	return guestfix.LinkerService{
		Root: m.Root,
		Log:  m.Log,
		GuestAt: func(ctx context.Context, i int) guestfix.LinkerIO {
			g := m.guestIO(ctx, i)
			return guestfix.LinkerIO{Shell: g.shell, ADB: g.adb}
		},
	}
}

// EnsureLinkerAlias mounts the linker64 symbol-name alias on an API 37 x86_64 instance (ModAVD/ModAVD#580), next to
// the guest library fixes after boot. It does nothing on any other image. Every failure is only logged: the boot goes
// on without the alias. The returned state is linkerAliasUnknown when the mount was sent but could not be checked:
// the guest may have it, and a start must not report ready then.
func (m *Manager) EnsureLinkerAlias(ctx context.Context, inst *avd.Instance) linkerAliasState {
	return m.linkerService().Ensure(ctx, inst)
}

func (m *Manager) linkerIO(ctx context.Context, inst *avd.Instance) linkerAliasIO {
	return linkerAliasIO{
		guestIO: m.guestIO(ctx, inst.Index),
		cache:   filepath.Join(m.Root.GuestPatchDir(), linkerAliasCacheName),
		record:  filepath.Join(inst.Dir, linkerAliasRecordName),
	}
}

// linkerAliasApplies: the API 37 x86_64 image, the only one whose linker has the renamed solist names.
func linkerAliasApplies(inst *avd.Instance) bool {
	return guestfix.LinkerApplies(inst)
}

// readLinkerAliasRecord reads path; ok=false when it is missing or not a complete record.
func readLinkerAliasRecord(path string) (r linkerAliasRecord, ok bool) {
	return guestfix.ReadRecord(path)
}

// writeLinkerAliasRecord writes r to path (the next boot's reuse).
func writeLinkerAliasRecord(path string, r linkerAliasRecord) error {
	return guestfix.WriteRecord(path, r)
}

// parseLinkerProbe reads linkerProbeScript's tagged lines.
func parseLinkerProbe(out string) linkerProbe {
	return guestfix.ParseProbe(out)
}

// parseLinkerState reads linkerStateScript's two hashes ("" for a missing copy).
func parseLinkerState(out string) (orig, alias string) {
	return guestfix.ParseState(out)
}

func (m *Manager) mountLinkerAlias(ctx context.Context, i int, fx linkerAliasIO) linkerAliasState {
	return m.linkerService().Mount(ctx, i, fx.guestlinkerIO())
}

func (m *Manager) makeLinkerAlias(i int, fx linkerAliasIO, orig string) (fix string, ok bool) {
	return m.linkerService().Make(i, fx.guestlinkerIO(), orig)
}

// buildLinkerAlias is also used before the first Play boot has a working su.
func (m *Manager) buildLinkerAlias(i int, fx linkerAliasIO, orig string) (fix string, ok bool) {
	return m.linkerService().Build(i, fx.guestlinkerIO(), orig)
}

// ==================== guestfix.go ====================
// Thin facade forwarding direct chaining rules and guest wiring to internal/emu/guestfix.
const (
	directChainProp       = guestfix.Prop
	directChainStageProp  = guestfix.StageProp
	directChainTargetProp = guestfix.TargetProp
	directChainZygoteProp = guestfix.ZygoteProp
	directChainStage      = guestfix.Stage
	directChainTargetMax  = guestfix.TargetMax
	directChainProbe      = guestfix.DirectChainProbe
)

// directChainState is what directChainProbe read.
type directChainState struct {
	on            bool   // modavd.chain is 1
	stage, target string // modavd.chain.stage, modavd.chain.target as set
	marker        string // directChainZygoteProp
	zygote        string // zygote64's pid, "" when not running
	bridge        string // ro.dalvik.vm.native.bridge
}

func (s directChainState) directchainState() guestfix.DirectChainState {
	return guestfix.DirectChainState{
		On:     s.on,
		Stage:  s.stage,
		Target: s.target,
		Marker: s.marker,
		Zygote: s.zygote,
		Bridge: s.bridge,
	}
}

func directChainStateFrom(s guestfix.DirectChainState) directChainState {
	return directChainState{
		on:     s.On,
		stage:  s.Stage,
		target: s.Target,
		marker: s.Marker,
		zygote: s.Zygote,
		bridge: s.Bridge,
	}
}

func readDirectChainState(out string) directChainState {
	return directChainStateFrom(guestfix.ReadDirectChainState(out))
}

func isDigits(s string) bool { return guestfix.IsDigits(s) }

func directChainTargets(want []string) (target string, kept, dropped []string) {
	return guestfix.DirectChainTargets(want)
}

func directChainScript(s directChainState, target string) string {
	return guestfix.DirectChainScript(s.directchainState(), target)
}

func (m *Manager) directChainService() guestfix.DirectChainService {
	return guestfix.DirectChainService{
		Log:        m.Log,
		Shell:      m.shell,
		Su:         m.su,
		BridgeProp: bridgeProp,
	}
}

// setDirectChain puts the properties in line with settings' ndk_direct_chain. Quiet: reportDirectChain reads them
// back and logs. before is what was set until this call (zero when it could not be read).
func (m *Manager) setDirectChain(ctx context.Context, inst *avd.Instance, settings instsettings.Settings) (before directChainState) {
	return directChainStateFrom(m.directChainService().Set(ctx, inst, settings))
}

// reportDirectChain reads the properties back after the guest library fixes (and their zygote restart) and logs what
// came of setDirectChain; before is what that call found.
func (m *Manager) reportDirectChain(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, before directChainState) {
	m.directChainService().ReportBack(ctx, inst, settings, before.directchainState())
}

// directChainReport judges the properties read back (now) against want; before is what was set until this start's
// setDirectChain. No message when nothing is wanted and nothing was on, nor for the auto list on an instance
// without the execution bridge (`start --no-bridge` chose that). The message says the list was written, never that
// the games run chained: only a bridge with the chainer does that, and its logcat lines are the proof.
func directChainReport(i int, want []string, before, now directChainState, userSet bool) (warn bool, msg string) {
	return guestfix.DirectChainReport(i, want, before.directchainState(), now.directchainState(), userSet, bridgeProp)
}

// boolText is "1" for on and "" for off, as a getprop of an unset or other value reads to us.
func boolText(on bool) string { return guestfix.DirectChainBoolText(on) }

// ==================== guestfix.go ====================
// Thin facade forwarding the accurate-sigsegv list to internal/emu/guestfix.
const noSigsegvPrefix = guestfix.NoSigsegvPrefix

// noSigsegvState reads `getprop`: the packages whose property is 1, sorted, and the native bridge library.
func noSigsegvState(out string) (on []string, bridge string) {
	return guestfix.ReadNoSigsegvState(out)
}

// getpropLine splits one line of `getprop`, "[name]: [value]".
func getpropLine(line string) (name, value string, ok bool) {
	return guestfix.NoSigsegvGetpropLine(line)
}

// noSigsegvScript sets the properties from what is on (noSigsegvState) to want: 0 for those on and not wanted, 1 for
// those wanted and not on. "" when nothing changes. want holds valid package names only (instsettings), so they go into
// the script as they are.
func noSigsegvScript(on, want []string) string {
	return guestfix.NoSigsegvScript(on, want)
}

func (m *Manager) noSigsegvService() guestfix.NoSigsegvService {
	return guestfix.NoSigsegvService{
		Log:        m.Log,
		Shell:      m.shell,
		Su:         m.su,
		BridgeProp: bridgeProp,
	}
}

// setupNoSigsegv puts the properties in line with settings' ndk_fast_sigsegv and logs what came of it. Nothing to log
// when the list is empty and no property was on; a guest whose properties cannot be read is a warning either way.
func (m *Manager) setupNoSigsegv(ctx context.Context, inst *avd.Instance, settings instsettings.Settings) {
	m.noSigsegvService().Setup(ctx, inst, settings)
}

// noSigsegvReport judges the properties read back (on, sorted) against want; before is what was on until this step.
// Where the list came from is in the start's line of pinned settings (bootSettings); userSet says it is pinned, not
// auto. No message when nothing is wanted and nothing was on, nor for the auto list on an instance
// without the execution bridge (`start --no-bridge` chose that; a warning at every start would be noise). The message
// says the list was written, never that the games run without the flag: only a shim that reads the properties does
// that, and its logcat line is the proof.
func noSigsegvReport(i int, want, before, on []string, bridge string, userSet bool) (warn bool, msg string) {
	return guestfix.NoSigsegvReport(i, want, before, on, bridge, userSet, bridgeProp)
}

func pkgsText(pkgs []string) string {
	return guestfix.NoSigsegvPkgsText(pkgs)
}

// ==================== ime.go ====================
// Thin facade forwarding host IME setup to internal/emu/guestime.
const hostImeChannelLine = guestime.HostChannelLine

var hostImeMinBuild = guestime.HostMinBuild

// fileSHA256 is the lower-case hex SHA-256 of a file, "" when it cannot be read.
func fileSHA256(path string) string {
	return guestime.FileSHA256(path)
}

func (m *Manager) hostImeService(prog *progressor) *guestime.Service {
	s := &guestime.Service{
		Root: m.Root,
		Log:  m.Log,
		GuestAt: func(ctx context.Context, i int) guestime.IO {
			g := m.guestIO(ctx, i)
			return guestime.IO{Shell: g.shell, ADB: g.adb}
		},
	}
	if prog != nil {
		s.EmitProgress = func(i int) {
			prog.emit("ime", fmt.Sprintf("实例 %d 宿主输入法", i), progressIme)
		}
		s.OnInstall = prog.needReady
	}
	return s
}

// hostImeChannel verifies the modavd_ime channel. Windows accepts the 0.35.0+
// build contract or the current boot's registration log. Other hosts require
// that registration in the verified current emulator boot's log. why says what
// is missing.
func (m *Manager) hostImeChannel(launched bool, logPath string) (ok bool, why string) {
	return m.hostImeService(nil).HostChannel(launched, logPath)
}

// setupHostIme installs the host IME when missing, upgrades it when older, installs it again when the version is the
// same but the bytes differ, enables it and makes it the default by the rules (planHostIme), every boot (user 10-28:
// typing in the window should just work). Skipped quietly when the package has no APK or the emulator has no
// modavd_ime channel. Returns whether the default is the host IME at the end of the step (AUTO-MAS _setup_host_ime).
func (m *Manager) setupHostIme(ctx context.Context, i int, launched bool, logPath string, prog *progressor) bool {
	return m.hostImeService(prog).SetupHost(ctx, i, launched, logPath)
}

// The new engine's socket belongs to the APK. Neither the classic emulator build
// nor a connected window is needed, including on a headless boot or a take-over.
func (m *Manager) setupNextHostIme(ctx context.Context, i int, prog *progressor) bool {
	return m.hostImeService(prog).SetupNextHostIme(ctx, i)
}

func (m *Manager) setupHostImeAPK(ctx context.Context, i int, apkPath string, minVersion int64, prog *progressor) bool {
	return m.hostImeService(prog).SetupAPK(ctx, i, apkPath, minVersion)
}

// ==================== next_services.go ====================
// Thin facade forwarding Next boot service profiles and payloads to
// internal/emu/nextbridge.

// Shared KernelSU module anchors still referenced by Next service rules and
// root tests; the implementation lives in internal/emu/ksu.
const (
	nextModuleDir     = ksu.NextModuleDir
	nextBootCompleted = ksu.NextBootCompleted
)

func nextKeepBackgroundApps(meta *jsonord.Obj) bool { return nextbridge.KeepBackgroundApps(meta) }

func nextServicesAvailable(inst *avd.Instance) bool { return nextbridge.ServicesAvailable(inst) }

func requireNextServices(inst *avd.Instance, enabling bool) error {
	return nextbridge.RequireServices(inst, enabling)
}

type nextServices struct {
	proxy []byte // JSON only, never interpolated into a shell script
	clean bool
}

func (p nextServices) profile() nextbridge.Profile {
	return nextbridge.Profile{Proxy: p.proxy, Clean: p.clean}
}

func nextServicesOf(meta *jsonord.Obj) (nextServices, error) {
	p, err := nextbridge.ServicesOf(meta)
	return nextServices{proxy: p.Proxy, clean: p.Clean}, err
}

func (m *Manager) readNextServices(i int) (nextServices, error) {
	p, err := m.nextBridgeService().ReadServices(i)
	return nextServices{proxy: p.Proxy, clean: p.Clean}, err
}

func (p nextServices) id() string { return p.profile().ID() }

const (
	nextProxyFile   = nextbridge.ProxyFile
	nextProxyConfig = nextbridge.ProxyConfig

	nextServiceFiles = nextbridge.ServiceFiles
)

func nextBufferScript(enabled bool) string { return nextbridge.BufferScript(enabled) }

type nextModuleFile struct {
	name string
	data []byte
}

type nextServicePayload struct {
	files  []nextModuleFile
	sums   map[string]string
	id     string
	expect nextServiceExpect
}

func payloadFromNextbridge(p nextbridge.Payload) nextServicePayload {
	out := nextServicePayload{
		files:  make([]nextModuleFile, len(p.Files)),
		sums:   p.Sums,
		id:     p.ID,
		expect: nextServiceExpect(p.Expect),
	}
	for i, f := range p.Files {
		out.files[i] = nextModuleFile{name: f.Name, data: f.Data}
	}
	return out
}

func (p nextServices) payload(abi string, load func(string) ([]byte, error)) (nextServicePayload, error) {
	out, err := p.profile().Payload(abi, load)
	if err != nil {
		return nextServicePayload{}, err
	}
	return payloadFromNextbridge(out), nil
}

const (
	nextServiceStart   = nextbridge.ServiceStart
	nextProxyStart     = nextbridge.ProxyStart
	nextCleanupStart   = nextbridge.CleanupStart
	nextProxyStartWait = nextbridge.ProxyStartWait
	nextServiceSlack   = nextbridge.ServiceSlack
	nextServicePoll    = nextbridge.ServicePoll
	nextServiceWait    = nextbridge.ServiceWait
)

type nextServiceExpect nextbridge.Expect

func (p nextServices) expect() nextServiceExpect {
	return nextServiceExpect(p.profile().Expect())
}

func nextProxyBootError() *errs.Error { return nextbridge.ProxyBootError() }

func (e nextServiceExpect) verify(g guestIO, warnCleanup func(), bootID ...string) error {
	return nextbridge.Expect(e).Verify(g.shell, nextModuleDir, warnCleanup, bootID...)
}

func (s nextModuleFiles) hasServices(p nextServicePayload) bool {
	return nextbridge.EqualServices(s.services, p.sums)
}

// ==================== next_service_boot.go ====================
// Thin facade forwarding Next per-boot service receipts to
// internal/emu/nextbridge.

type nextServiceBootKey struct{}

// Kept separately from the transient setup/ready markers and from .boot (a
// completed start). An interrupted or failed Start must not erase the proxy
// requirement. No settings from the next cold launch are part of this record.
type nextServiceBootRecord struct {
	QemuPID     uint32            `json:"qemu_pid"`
	QemuCreated uint64            `json:"qemu_created"`
	BootID      string            `json:"boot_id,omitempty"`
	Expect      nextServiceExpect `json:"expect"`
	Verified    bool              `json:"verified,omitempty"`
}

func (r nextServiceBootRecord) toNextbridge() nextbridge.BootRecord {
	return nextbridge.BootRecord{
		QemuPID: r.QemuPID, QemuCreated: r.QemuCreated, BootID: r.BootID,
		Expect: nextbridge.Expect(r.Expect), Verified: r.Verified,
	}
}

func nextServiceBootRecordFromNextbridge(r nextbridge.BootRecord) nextServiceBootRecord {
	return nextServiceBootRecord{
		QemuPID: r.QemuPID, QemuCreated: r.QemuCreated, BootID: r.BootID,
		Expect: nextServiceExpect(r.Expect), Verified: r.Verified,
	}
}

func (r nextServiceBootRecord) names(q host.Process) bool {
	return r.toNextbridge().Names(q)
}

func (m *Manager) nextBridgeService() nextbridge.Service {
	return nextbridge.Service{
		Root: m.Root, Log: m.Log,
		WriteAtomic:     writeFileReplace,
		ReadSetupMarker: m.readSetupMarker,
	}
}

func (m *Manager) nextServiceBootPath(i int) string {
	return m.nextBridgeService().BootPath(i)
}

func (m *Manager) readNextServiceBoot(i int) (nextServiceBootRecord, error) {
	r, err := m.nextBridgeService().ReadBoot(i)
	return nextServiceBootRecordFromNextbridge(r), err
}

func (m *Manager) writeNextServiceBoot(i int, r nextServiceBootRecord) error {
	return m.nextBridgeService().WriteBoot(i, r.toNextbridge())
}

// Start holds its lock throughout. A new QEMU uses the launch snapshot; a
// guest reboot inside the same QEMU still has the same kernel command line,
// but must produce a receipt for its new boot ID, not reuse its old success.
func (m *Manager) trackNextServiceBoot(i int, q host.Process, bootID string, launch *nextServiceExpect) (*nextServiceBootRecord, error) {
	var expect *nextbridge.Expect
	if launch != nil {
		e := nextbridge.Expect(*launch)
		expect = &e
	}
	rec, err := m.nextBridgeService().TrackBoot(i, q, bootID, expect)
	if rec == nil {
		return nil, err
	}
	out := nextServiceBootRecordFromNextbridge(*rec)
	return &out, err
}

func (m *Manager) nextBootProxyPending(i int, q host.Process, guestBootID func() string) bool {
	return m.nextBridgeService().ProxyPending(i, q, guestBootID)
}

// ==================== bridge_next_lists.go ====================
// Thin facade forwarding Next execution-bridge list rules to
// internal/emu/nextbridge.

const (
	nextBridgeBootPrefix  = nextbridge.BootPrefix
	defaultNextBridgeGame = nextbridge.DefaultGame
	// A manager budget, not the mutable Android property limit. Leave room
	// for the other bootconfig entries and for the Windows command line.
	nextBridgeListBytes = nextbridge.ListBytes

	nextLivePrefix = nextbridge.LivePrefix
	nextChunkBytes = nextbridge.ChunkBytes
)

type nextBridgeLists [3]string

var nextListNames = nextbridge.ListNames

func (lists nextBridgeLists) marker(bank byte) string {
	return nextbridge.Lists(lists).Marker(bank)
}

func (lists nextBridgeLists) script(bootID, old string) string {
	return nextbridge.Lists(lists).Script(bootID, old)
}

func encodeNextBridgeLists(s *instsettings.Settings) (nextBridgeLists, error) {
	lists, err := nextbridge.EncodeLists(s)
	return nextBridgeLists(lists), err
}

func nextBridgeBootArgs(s *instsettings.Settings) ([]string, error) {
	return nextbridge.BootArgs(s)
}

func (p *launchPlan) addNextBridgeBootArgs(inst *avd.Instance, wanted bool, s *instsettings.Settings) error {
	args, err := nextbridge.AddBootArgs(p.args, inst, wanted, s)
	if err != nil {
		return err
	}
	p.args = args
	return nil
}

// Only a deliberate adoption of an already running Next Play instance. The
// start lock serializes writers; a watch, a cold launch or a disabled feature
// must not send an extra guest command. The current boot ID is checked again
// before publishing, so a restarted guest keeps its own baseline.
func (m *Manager) setupNextBridgeLists(ctx context.Context, inst *avd.Instance, s *instsettings.Settings, mode bootSetup, opt StartOptions, bootID string) {
	if !inst.NextPlay() || s.NextKernelSU == "off" ||
		!opt.nextBridgeWanted || opt.NoBridge || opt.watchQemu != nil {
		return
	}
	if mode == setupLaunched {
		if opt.nextBridgeAction == "" {
			switch m.nextBridgeFallback(ctx, inst.Index, bootID, false) {
			case nextBridgeTrialMarked:
				if err := m.setNextBridge(ctx, inst.Index, inst.NextBridge, nextBridgeRecovery); err != nil {
					m.Log.Warnf("实例 %d 无法记录执行桥待恢复状态：%v", inst.Index, err)
				}
				m.Log.Warnf("实例 %d 本次未加载执行桥，请正常关机后停用执行桥或重新安装", inst.Index)
			case nextBridgeTrialUnmarked:
				// Without a trial marker, a transient failure can heal on the next boot.
				m.Log.Warnf("实例 %d 本次未加载执行桥，未更改设置；下次冷启动会重试", inst.Index)
			}
		}
		return
	}
	ok := m.syncNextLists(s, bootID, func(script string) adb.Result {
		return m.shell(ctx, inst.Index, script, 0)
	})
	if !ok && m.nextBridgeFallback(ctx, inst.Index, bootID, false) != nextBridgeTrialMarked {
		// Shell errors can contain the user's package names. A lost final
		// acknowledgement is not proof of either success or rollback.
		m.Log.Warnf("实例 %d 的执行桥名单未确认，请检查配置和桥版本后再运行 start", inst.Index)
	}
}

func (m *Manager) nextBridgePinnedPair() (nextbridge.PinnedPair, bool) {
	p, err := ksu.NextBridgeProfile(m.Root)
	if err != nil {
		return nextbridge.PinnedPair{}, false
	}
	return pinnedNextBridgeFiles(p), true
}

func pinnedNextBridgeFiles(p kernelsu.Profile) nextbridge.PinnedPair {
	files := p.Files
	return nextbridge.PinnedPair{
		Shim: nextbridge.PinnedFile{Name: files[0].Name, SHA256: files[0].SHA256},
		Gate: nextbridge.PinnedFile{Name: files[1].Name, SHA256: files[1].SHA256},
	}
}

// Probe only the pinned reader pair and a complete boot request. Properties
// use the existing r08 debug_prop label, never su, resetprop or persist.*.
func (m *Manager) nextListsProbe() string {
	pair, ok := m.nextBridgePinnedPair()
	if !ok {
		return ""
	}
	return nextbridge.ProbeScript(pair)
}

func validNextCSV(value string) bool {
	return nextbridge.ValidCSV(value)
}

func validNextMarker(s string) bool {
	return nextbridge.ValidMarker(s)
}

func (m *Manager) syncNextLists(settings *instsettings.Settings, bootID string, run func(string) adb.Result) bool {
	pair, ok := m.nextBridgePinnedPair()
	return ok && nextbridge.SyncLists(settings, bootID, run, pair)
}

// ==================== guestsetup.go ====================
const appKeepaliveKey = guesttune.AppKeepaliveKey

func keepBackgroundApps(meta *jsonord.Obj) bool { return guesttune.KeepBackgroundApps(meta) }

func (m *Manager) guestTune() guesttune.Service {
	return guesttune.Service{Root: m.Root, Log: m.Log, ADB: m.ADB, Shell: m.shell, Su: m.su, PushGuestScript: m.pushGuestScript}
}

const nextPlayFallbackHTTPSURL = guesttune.NextPlayFallbackHTTPSURL

func captivePortalFallback(windows, nextPlay bool, settings instsettings.Settings) bool {
	return guesttune.CaptivePortalFallback(windows, nextPlay, settings)
}

func (m *Manager) setupCaptivePortalHTTPSURL(ctx context.Context, i int, url string) {
	s := m.guestTune()
	s.SetupCaptivePortalHTTPSURL(ctx, i, url)
}

func (m *Manager) startCaptivePortalFallback(ctx context.Context, i int) {
	s := m.guestTune()
	s.StartCaptivePortalFallback(ctx, i)
}

func (m *Manager) setupAppKeepalive(ctx context.Context, i int) {
	s := m.guestTune()
	s.SetupAppKeepalive(ctx, i)
}

func (m *Manager) setupVulkanMode(ctx context.Context, i int) {
	s := m.guestTune()
	s.SetupVulkanMode(ctx, i)
}

func (m *Manager) setupNotificationSound(ctx context.Context, i int) {
	s := m.guestTune()
	s.SetupNotificationSound(ctx, i)
}

func (m *Manager) setupQuietNotifications(ctx context.Context, i int) {
	s := m.guestTune()
	s.SetupQuietNotifications(ctx, i)
}

// Resolve title-bar input within the configuration lock held by guesttune.
func (m *Manager) setupOrientation(ctx context.Context, inst *avd.Instance, orientation string) error {
	return m.guestTune().SetupOrientation(ctx, inst, orientation, func(i int) (string, int, bool) {
		marker, ok := m.readSetupMarker(i)
		if !ok || marker.ClickedRotation == nil {
			return "", 0, false
		}
		q, running, _ := startFindQemu(m, i)
		return marker.Orientation, *marker.ClickedRotation, running && marker.Matches(q)
	})
}

// firstBootInit binds the SDK initialization to the already selected guest.
func (m *Manager) firstBootInit(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, gpuMode, graphics string) {
	i := inst.Index
	emuboot.InitializeSDK(ctx, m.Root, i, gpuMode, graphics, m.Log, emuboot.ClassicInitialization{
		Basic: func() adb.Result {
			return m.shell(ctx, i, "svc bluetooth disable ; settings put secure immersive_mode_confirmations confirmed", 0)
		},
		DisablePreinstalled: func() string { return m.guestTune().DisableClassicPreinstalled(ctx, i) },
		Launcher:            func() string { return m.guestHome().Install(ctx, i, engine.Classic, true) },
		Renderer:            func(mode string) (string, bool, bool) { return m.guestTune().RendererState(ctx, inst, settings, mode) },
	})
}

// The Manager pins guest operations to the same instance as the current boot.
func (m *Manager) guestHome() guesthome.Service {
	return guesthome.Service{Root: m.Root, Log: m.Log, Su: m.su, GuestAt: func(ctx context.Context, i int) guesthome.IO {
		g := m.guestIO(ctx, i)
		return guesthome.IO{Shell: g.shell, ADB: g.adb}
	}}
}

// ==================== apps.go ====================
type InstallResult = appctl.InstallResult

var (
	installGuestLockWait = 30 * time.Second
	installGuestLockPoll = 200 * time.Millisecond
)

func (m *Manager) apkInstallService() *appctl.InstallService {
	return &appctl.InstallService{
		Root:   m.Root,
		Log:    m.Log,
		RunADB: m.ADB.Run,
		CheckInstance: func(i int) error {
			_, err := m.instance(i)
			return err
		},
		GuestLockPath: m.guestLockPath,
		QemuRunning: func(i int) (bool, error) {
			_, running, err := m.qemuOf(i)
			return running, err
		},
		BootCompleted: m.bootCompleted,
		GuestLockWait: installGuestLockWait,
		GuestLockPoll: installGuestLockPoll,
	}
}

func (m *Manager) InstallAPK(ctx context.Context, i int, apkPath string) (*InstallResult, error) {
	return m.apkInstallService().Install(ctx, i, apkPath)
}

// ValidateAppPackage checks an install target before streaming the APK.
func ValidateAppPackage(pkg string) error {
	return appctl.ValidateInstallPackage(pkg)
}

func (m *Manager) InstallNewAPK(ctx context.Context, i int, apkPath, pkg string) (*InstallResult, error) {
	return m.apkInstallService().InstallNew(ctx, i, apkPath, pkg)
}

func (m *Manager) lockGuestForInstall(ctx context.Context, i int) (*host.FileLock, error) {
	return m.apkInstallService().LockGuest(ctx, i)
}

// Thin facade forwarding app launch APIs to internal/emu/appctl.
const (
	AppLaunchTimeout    = appctl.AppLaunchTimeout
	AppLaunched         = appctl.AppLaunched
	AppResumed          = appctl.AppResumed
	AppAlreadyRunning   = appctl.AppAlreadyRunning
	foregroundTopScript = appctl.ForegroundTopScript
)

type (
	AppTarget    = appctl.AppTarget
	AppLaunch    = appctl.AppLaunch
	LaunchResult = appctl.LaunchResult
	appGuest     = appctl.Guest
)

func ParseAppTarget(s string) (AppTarget, error) { return appctl.ParseAppTarget(s) }

// FormatAppTarget preserves the optional activity when forwarding to the CLI.
func FormatAppTarget(t AppTarget) string { return t.String() }

// appGuestOf is how openApp reaches the guest; tests replace it with a fake guest.
var appGuestOf = (*Manager).appGuest

func (m *Manager) appGuest(i int) appGuest {
	k, known := instanceEngine(m.Root, i)
	direct := known && k.Runtime().Process == engine.WindowsNextProcess
	return appGuest{
		Shell: func(ctx context.Context, command string, timeout time.Duration) adb.Result {
			if direct {
				ctx = adb.WithSetupShell(ctx)
			}
			return m.shell(ctx, i, command, timeout)
		},
		Timeout: AppLaunchTimeout,
	}
}

func (m *Manager) appLauncher() *appctl.LaunchService {
	return &appctl.LaunchService{
		Log: m.Log,
		CheckTarget: func(i int) error {
			_, err := m.instance(i)
			return err
		},
		Stopping:     m.stopping,
		LockHeld:     m.lockHeld,
		BridgeTaskLk: bridgeTaskLock,
		Running: func(i int) (bool, error) {
			_, running, err := m.qemuOf(i)
			return running, err
		},
		NotCreated: m.creationAttempt().RequireReady,
		GuestOf:    func(i int) appctl.Guest { return appGuestOf(m, i) },
	}
}

func (m *Manager) openApp(ctx context.Context, i int, t AppTarget) *AppLaunch {
	return m.appLauncher().OpenApp(ctx, i, t)
}

func (m *Manager) LaunchApp(ctx context.Context, i int, t AppTarget) (*LaunchResult, error) {
	return m.appLauncher().LaunchApp(ctx, i, t)
}

// ==================== emubridge.go ====================
// Thin facade forwarding the execution bridge game gate list to internal/emu/emubridge.
const (
	gateManagedProp = emubridge.GateManagedProp
	gateOnPrefix    = emubridge.GateOnPrefix
	gateTargetProp  = emubridge.GateTargetProp
)

type bridgeGamesState = emubridge.GamesState

func readBridgeGamesState(out string) bridgeGamesState { return emubridge.ReadGamesState(out) }

func bridgeGamesScript(s bridgeGamesState, want []string) string {
	return emubridge.GamesScript(s, want)
}

func bridgeGamesOff(s bridgeGamesState, want []string) []string { return emubridge.GamesOff(s, want) }

func bridgeGamesOn(s bridgeGamesState, want []string) []string { return emubridge.GamesOn(s, want) }

func bridgeGamesReport(i int, want []string, desc string, now bridgeGamesState) (warn bool, msg string) {
	return emubridge.GamesReport(i, want, desc, now)
}

func (m *Manager) bridgeGamesService() emubridge.GamesService {
	return emubridge.GamesService{
		Log:        m.Log,
		Shell:      m.shell,
		Su:         m.su,
		BridgeProp: bridgeProp,
	}
}

func (m *Manager) switchBridgeGames(ctx context.Context, i int, s bridgeGamesState, want []string) (bridgeGamesState, bool) {
	return m.bridgeGamesService().Switch(ctx, i, s, want)
}

func (m *Manager) setupBridgeGames(ctx context.Context, inst *avd.Instance, settings instsettings.Settings) {
	m.bridgeGamesService().Setup(ctx, inst, settings)
}

// ==================== bridge_backing.go ====================
// Thin facade forwarding executable-bridge overlay backing checks to internal/emu/emubridge.
const bridgeBackingFile = emubridge.BackingFile

type (
	backingProof = emubridge.Proof
	backingDisk  = emubridge.Disk
)

func (m *Manager) bridgeBackingService() emubridge.BackingService {
	return emubridge.BackingService{
		Root:        m.Root,
		Log:         m.Log,
		QemuImgInfo: m.qemuImgInfo,
		RunQemuImg:  m.runQemuImg,
	}
}

func (m *Manager) prepareBridgeBackings(ctx context.Context, in *avd.Instance) error {
	return m.bridgeBackingService().Prepare(ctx, in)
}

func (m *Manager) inspectBridgeDisk(ctx context.Context, overlay, target string, standard bool) (*backingDisk, error) {
	return m.bridgeBackingService().Inspect(ctx, overlay, target, standard)
}

func (m *Manager) rebaseBridgeCopy(ctx context.Context, repair backingDisk) error {
	return m.bridgeBackingService().Rebase(ctx, repair)
}
