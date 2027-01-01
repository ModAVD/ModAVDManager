package ui

import (
	"context"
	"time"

	"modavd/internal/adb"
	"modavd/internal/appproxy"
	"modavd/internal/emu"
	"modavd/internal/gamesource"
	"modavd/internal/typing"
)

// backend is the part of emu.Manager the server uses; tests inject a fake. One backend is built per job (its
// logger carries the job's messages), plus one for plain requests and one for the instance poller.
type backend interface {
	SourcePlayers(context.Context, int) ([]gamesource.Player, error)
	ADBSource(context.Context, int) (gamesource.Player, error)
	BrowseSourceApps(context.Context, gamesource.Source, int) ([]emu.ImportApp, error)
	SourcePackages(context.Context, gamesource.Source) ([]string, error)
	SourceApps(context.Context, gamesource.Source, int) ([]emu.ImportApp, error)
	SourceFiles(context.Context, gamesource.Source, string, string, int) ([]emu.ResourceEntry, error)
	// EndSourceBrowse says the page stopped browsing a source: an instance started just for it is shut down.
	EndSourceBrowse(context.Context, gamesource.Source)
	ImportGames(context.Context, int, gamesource.Source, []emu.ImportGame, func(emu.Progress)) ([]emu.GameImportResult, error)
	// EstimateImportGames is the time of importing apps from a source, before the user confirms: from the sizes the
	// listing gave (a local source) or counted on the source (MuMu, LDPlayer).
	EstimateImportGames(context.Context, int, gamesource.Source, []emu.ImportEstimateGame) (emu.ImportEstimate, error)
	List(ctx context.Context) (*emu.ListResult, error)
	Info(ctx context.Context, i int) (*emu.InstanceInfo, error)
	Create(ctx context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error)
	// FreeIndexesAt selects the indexes before publishing create jobs.
	FreeIndexesAt(n int, storageDir string) ([]int, error)
	ReserveCreateIndexes(context.Context, []int) ([]*emu.CreateReservation, error)
	CreateSpaceError(storageDir string) error
	DeviceOptions(ctx context.Context, i int) (*emu.DeviceOptions, error)
	Update(ctx context.Context, i int, req emu.UpdateRequest) (*emu.UpdateResult, error)
	PreviewDiagnostics(ctx context.Context, i int) (*emu.DiagnosticsPreview, error)
	Delete(ctx context.Context, i int) (*emu.DeleteResult, error)
	ResumeStorageRemoval(ctx context.Context, i int) (*emu.DeleteResult, error)
	ResumeLocalRemoval(ctx context.Context, i int, id string) (*emu.DeleteResult, error)
	ResumePendingRemoval(ctx context.Context, i int, id string) (*emu.DeleteResult, error)
	ForgetStorage(ctx context.Context, i int) error
	// Clone copies a stopped instance into a new one (modavd clone): minutes for a large data disk, so a job.
	Clone(ctx context.Context, i int, req emu.CloneRequest) (*emu.CloneResult, error)
	ExportInstance(context.Context, int, string, func(emu.Progress)) (*emu.InstanceArchiveResult, error)
	ImportInstance(context.Context, string, string, func(emu.Progress)) (*emu.InstanceArchiveResult, error)
	Start(ctx context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error)
	// LaunchApp opens an app on an instance that runs (`modavd launch`) and changes nothing else about it.
	LaunchApp(ctx context.Context, i int, t emu.AppTarget) (*emu.LaunchResult, error)
	RestoreBridge(ctx context.Context, i int) (*emu.StartResult, error)
	Stop(ctx context.Context, i int, opt emu.StopOptions) (*emu.StopResult, error)
	CheckBridgeRestart(i int) error
	// StopTargets is what `stop --all` stops: the running or actively creating instances (设置 → 更新 stops them).
	StopTargets(ctx context.Context) ([]int, error)
	Check(ctx context.Context, opt emu.CheckOptions) (*emu.CheckResult, error)
	Shell(ctx context.Context, i int, command string, timeout time.Duration) (*emu.ShellResult, error)
	// Type puts text and keys into the focused field of a new engine's instance without a window; the error's
	// details[Reason] is emu.TypeNoField or emu.TypeInUse when that is why it could not. TypingDone ends the typing.
	Type(ctx context.Context, i int, ops []typing.Op) error
	TypingDone(i int)
	// Touch says which fingers of source are on the screen now, as the hardware has it; none lifts them all.
	Touch(ctx context.Context, i int, source string, fingers []emu.Finger) error
	InstallAPK(ctx context.Context, i int, apkPath string) (*emu.InstallResult, error)
	InstallNewAPK(ctx context.Context, i int, apkPath, pkg string) (*emu.InstallResult, error)
	// DiskDetails reports the data disk's sizes and sparse attribute of one instance (the overlay and the new
	// engine's backing), read on demand by the instance page; the list poll never calls it. It reads only the qcow2
	// header and the host file attributes: no start lock, no qemu-img check.
	DiskDetails(ctx context.Context, i int) (*emu.DiskDetailsResult, error)
	// DiskCompact rewrites the data disk of a stopped instance.
	DiskCompact(ctx context.Context, i int) (*emu.DiskCompactResult, error)
	// DiskReclaim boots if needed, trims and waits, shuts down, compacts, and
	// brings a running instance back the same way.
	DiskReclaim(ctx context.Context, i int, opt emu.DiskReclaimOptions) (*emu.DiskReclaimResult, error)
	// PlayStore is `modavd playstore <i> <action>`; PlayStoreCheck what it refuses before touching the instance (no
	// bridge, the root has not got the files ...), quick enough for a request.
	PlayStore(ctx context.Context, i int, action string) (*emu.PlayStoreResult, error)
	PlayStoreCheck(i int, action string) error
	AppRoot(ctx context.Context, i int, action string) (*emu.AppRootStatus, error)
	// PlayStoreGSFID is `modavd playstore <i> gsfid`: a few seconds on a running instance.
	PlayStoreGSFID(ctx context.Context, i int) (*emu.PlayStoreGSFIDResult, error)
	// KernelSU is `modavd ksu <i> install|uninstall|status` plus batch module install/list/remove.
	KernelSU(ctx context.Context, i int, action string, purge bool) (*emu.KernelSUResult, error)
	KernelSUCheck(i int, action string) error
	KernelSUModules(ctx context.Context, i int) ([]emu.KernelSUModule, error)
	KernelSUInstallModules(ctx context.Context, i int, zipPaths []string, restart bool) (*emu.KernelSUModuleInstallResult, error)
	KernelSURemoveModule(ctx context.Context, i int, id string, restart bool) (*emu.KernelSUModuleRemoveResult, error)
	// GLES32 is `modavd gles32 <i> on|off|status`; GLES32Check what it refuses before touching the instance (no bridge ...).
	GLES32(ctx context.Context, i int, action string) (*emu.GLES32Result, error)
	GLES32Check(i int, action string) error
	// AdbRun supports screenshot capture on hosts without ModAVDExtras, and live logs (logtail.go).
	AdbRun(ctx context.Context, opt adb.RunOptions, args ...string) adb.Result
	// Serial is instance i's adb serial in the root's port plan.
	Serial(i int) string
	// RootInfo describes the root without asking any instance (GET /api/info).
	RootInfo() emu.RootInfo
	// The per-app proxy (emu/appproxy.go). SuggestAppProxy and ProbeAppProxy are emu's functions of those names: they
	// ask the host, not an instance.
	AppProxy(ctx context.Context, i int) (*emu.AppProxyResult, error)
	SetAppProxy(ctx context.Context, i int, c appproxy.Change) (*emu.AppProxyResult, error)
	SuggestAppProxy(ctx context.Context) (*emu.AppProxySuggestion, error)
	ProbeAppProxy(ctx context.Context, server string, withUDP bool) (*emu.AppProxyProbe, error)
	// The boss keys (emu/bosskey.go, bosskey.go here): which keys the instances use and which run with a window (no
	// adb), a press of one key, and showing every hidden window (tray icon, exit).
	BossKeyTargets(ctx context.Context) ([]emu.BossKeyTarget, error)
	ToggleBossKey(ctx context.Context, key string) (*emu.BossKeyToggle, error)
	ShowHiddenWindows(ctx context.Context) ([]int, error)
	ArrangeWindows(ctx context.Context) (int, error)
	// RaiseWindow brings an instance's emulator window to the front; a running headless instance of the new engine gets one.
	RaiseWindow(ctx context.Context, i int) (*emu.WindowResult, error)
	SetWindowVisible(ctx context.Context, i int, visible bool) (*emu.WindowResult, error)
	// Detach closes the window of a running instance of the new engine, which runs on in the background.
	Detach(ctx context.Context, i int) (*emu.WindowResult, error)
}

// managerBackend adapts *emu.Manager.
type managerBackend struct{ *emu.Manager }

var _ backend = managerBackend{}

func (b managerBackend) AdbRun(ctx context.Context, opt adb.RunOptions, args ...string) adb.Result {
	return b.ADB.Run(ctx, opt, args...)
}

func (b managerBackend) Serial(i int) string { return b.Root.Ports().Serial(i) }

func (managerBackend) SuggestAppProxy(ctx context.Context) (*emu.AppProxySuggestion, error) {
	return emu.SuggestAppProxy(ctx)
}

func (managerBackend) ProbeAppProxy(ctx context.Context, server string, withUDP bool) (*emu.AppProxyProbe, error) {
	return emu.ProbeAppProxy(ctx, server, withUDP)
}
