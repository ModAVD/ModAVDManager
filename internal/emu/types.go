package emu

import (
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
)

// The result types below are the machine-readable contract (CLI --json "data", MCP structuredContent). Field names
// are snake_case. Add fields freely; renaming or removing one needs buildinfo.Protocol bumped.

type Status string

const (
	StatusOffline      Status = "offline"       // no qemu process for this instance
	StatusStarting     Status = "starting"      // qemu runs, Android has not finished booting (sys.boot_completed != 1), or its after-boot setup is not done
	StatusOnline       Status = "online"        // booted and set up (or 60 s after a start began setting it up)
	StatusCreating     Status = "creating"      // create is running its first headless boot
	StatusCreateFailed Status = "create_failed" // create stopped with an error; resume or delete is allowed
)

type Ports struct {
	Console int `json:"console"`
	Adb     int `json:"adb"`
	Grpc    int `json:"grpc"`
}

// Screencap is the shared-memory screenshot channel (MaaFramework AVDExtras, the fake-MuMu DLL for MAA).
type Screencap struct {
	Shm      string `json:"shm"`       // "SHM_videmulator<console>"
	ShmReady bool   `json:"shm_ready"` // the mapping exists right now
}

type InstanceConfig struct {
	MemoryMB        int  `json:"memory_mb"` // what the next boot passes as -memory
	CPU             int  `json:"cpu"`
	FPS             int  `json:"fps"`
	FPSInvalid      bool `json:"fps_invalid,omitempty"` // a saved Next value must be repaired before boot
	Resolution      int  `json:"resolution"`
	DataPartitionGB int  `json:"data_partition_gb"`
	// DataDiskMode: "auto" (自动扩盘: the data partition is avd.AutoDataPartitionGB and the host pays only for what is
	// written; also an instance whose mas-avd.json says nothing) or "manual" (DataPartitionGB as the user set it).
	DataDiskMode string `json:"data_disk_mode"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	DPI          int    `json:"dpi"` // the density the next boot uses
	// DPISetting is the density chosen for the instance (mas-avd.json instances.<i>.dpi), 0 when it follows the
	// resolution (720p 240, 1080p 280).
	DPISetting int `json:"dpi_setting"`
	// Orientation: "landscape" or "portrait" (config.ini hw.initialOrientation; the same wide canvas turned).
	Orientation string `json:"orientation"`
	// Sound: when boots get host sound and a guest sound card (mas-avd.json instances.<i>.sound; ModAVD/ModAVD#373):
	// "always", "window" (only a boot with the emulator window) or "off" (the default).
	Sound avd.SoundMode `json:"sound"`
	// AppKeepalive leaves third-party apps running in the background from the next boot.
	AppKeepalive bool `json:"app_keepalive"`
}

type InstanceInfo struct {
	Regional *RegionalConfig `json:"regional,omitempty"`
	Index    int             `json:"index"`
	Name     string          `json:"name"`  // mas_<i>
	Title    string          `json:"title"` // display name (avd.ini.displayname)
	// Engine: "next" for a new-engine instance; omitted for the classic engine, so
	// classic JSON output stays byte for byte the same. An unknown value is shown
	// as it is in mas-avd.json; a value that is there but not a string is
	// engine.Unknown ("unknown"), never omitted (that would read as classic).
	Engine string `json:"engine,omitempty"`
	// EngineCaps: what that engine can do, so the page hides what cannot work
	// instead of offering it and failing. Omitted for classic on established
	// platforms; the stock Linux emulator has a more limited set of features.
	EngineCaps      *EngineCaps `json:"engine_caps,omitempty"`
	LegacyNextImage bool        `json:"legacy_next_image,omitempty"`
	Status          Status      `json:"status"`
	Running         bool        `json:"running"` // qemu process exists (MuMuManager is_process_started)
	Booted          bool        `json:"booted"`  // Android finished booting (MuMuManager is_android_started)
	// Window: it runs with a window (started with --window or attached later); false when headless or not running.
	// For the new engine the window belongs to the manager's window program (WindowPID), not to qemu. The way it
	// runs cannot change until it is shut down (StartOptions.Window).
	Window bool `json:"window"`
	// WindowPID: the PID of the new engine's window program while it has a window; 0 otherwise (always 0 for the
	// classic engine, whose window is qemu's own). Omitted when 0.
	WindowPID int `json:"window_pid,omitempty"`
	// Busy: "starting" / "stopping" / "bridging" while some modavd process holds that lock of the instance (AUTO-MAS's
	// updater must not swap sdk\emulator then); "" otherwise. "bridging" covers the whole bridge install, including the
	// stops and cold boots in it; callers that do not know a value treat it as busy. "stopping" also when no lock is
	// held but the instance is going down by itself (window closed, Android powered off; see closingItself).
	Busy string `json:"busy"`
	// ClosingItself: Busy is "stopping" only because the instance looks like it is going down by itself (closingItself:
	// adb no longer reaches the guest, and no modavd process holds its stop lock or is booting it). An emulator that
	// hangs and is not ended for it (ModAVD/ModAVD#352) looks the same and may stay so, so the manager still offers a
	// force stop then. Never set while a modavd stop runs (stop lock held). Omitted when false.
	ClosingItself bool `json:"closing_itself,omitempty"`
	// Bridge (the arm64 execution bridge): "off" (instances.<i>.bridge is false), "pending" (the next start modavd
	// launches installs it), "installed" (the booted guest runs it) or "unknown". Only a booted guest is asked; an
	// instance that is off or still booting and has the bridge's boot marker after its first boot reads unknown, since
	// the marker stays while the bridge is installed and also after a failed install.
	Bridge         string `json:"bridge"`
	BridgeRecovery bool   `json:"bridge_recovery,omitempty"`
	BridgeRetry    bool   `json:"bridge_retry,omitempty"`
	// PlayStore: built in on a Play image or installed separately (mas-avd.json instances.<i>.playStore, set by `playstore <i>
	// install`, cleared by uninstall; playstore.go). Native status also works offline.
	PlayStore bool `json:"play_store"`
	// PlayStorePartial: an install failed and could not take back all it put in (the record is "partial"); uninstall
	// removes what is there, another install completes it.
	PlayStorePartial bool           `json:"play_store_partial"`
	NextAppRoot      *AppRootStatus `json:"next_app_root,omitempty"`
	// KernelSU: KernelSU was enabled on this instance (mas-avd.json instances.<i>.kernelsu, set by `ksu <i> install`,
	// cleared by uninstall; kernelsu.go). Read from that record only; `ksu <i> status` asks the guest.
	KernelSU        bool `json:"kernelsu"`
	KernelSUPartial bool `json:"kernelsu_partial,omitempty"`
	// GLES32: the guest is told to report OpenGL ES 3.2 (instances.<i>.gles32, set by `gles32 <i> on`; gles32.go).
	// Read from that record only; `gles32 <i> status` asks the guest.
	GLES32 bool `json:"gles32"`
	// Creation is "creating" while create sets the instance up (its headless first boot), "failed" when that stopped
	// (CreationError says why, CreationLog is that boot's log); "" for a ready instance. See crud.go.
	Creation      string `json:"creation"`
	CreationError string `json:"creation_error"`
	CreationLog   string `json:"creation_log"`
	// CreationProgress is how much of create's setup is done while Creation is "creating", 0–100, based on completed stages
	// and elapsed time (createinit.go, create_eta.go); 0 otherwise.
	CreationProgress int       `json:"creation_progress"`
	CreateETA        CreateETA `json:"create_eta,omitzero"`
	// SetupStep and SetupProgress: while status is "starting" only because the after-boot setup of the booted guest
	// is not done (status is online once it is, or once 60 s have passed since a start began it; see bootready.go).
	// SetupStep is the step it is at: "boot" (just started), "vulkan_fix", "tune", "ime", "first_boot" or "sdcard";
	// SetupProgress is 0–100, counted by the steps done, not by time. "" and 0 otherwise.
	// Also while a start's execution bridge task goes on after its first boot is set up (bridgeboot.go): status stays
	// "starting" until the task ends, SetupStep is "boot" (finishing), "bridge" (installing or updating the bridge),
	// "bridge-restart" (shut down and booting again for it, with or without qemu) or a step of the boot after that,
	// and SetupProgress is the task's one bar (0–99, never going back) instead of the setup's steps.
	SetupStep     string `json:"setup_step"`
	SetupProgress int    `json:"setup_progress"`
	// SetupUnfinished: status is online only because the 60 s passed while a start was still setting the boot up; it
	// names the step that is still running (as SetupStep). "" otherwise.
	SetupUnfinished string `json:"setup_unfinished"`
	// BootProgress: while a start boots or sets up the instance (or its execution bridge task goes on) and status is not
	// online, the bar of that start, per mille (0–999, never going back): the very Done of its Progress, from the launch
	// to the end of the setup, the same the boot screen on the emulator's window shows. 0 otherwise.
	BootProgress int `json:"boot_progress"`
	PID          int `json:"pid"`
	// StartedAt is the qemu process start, local time RFC 3339 ("2026-10-28T15:04:05+01:00").
	StartedAt string `json:"started_at"`
	// StartedAtMS is the same moment in Unix milliseconds; 0 when not running.
	StartedAtMS int64 `json:"started_at_ms"`
	// Serial is the device on the private adb server (adb -P <adb_server_port> -s <serial>). Scripts that use their own
	// adb server connect to AdbAddress instead.
	Serial      string         `json:"serial"`
	AdbAddress  string         `json:"adb_address"` // "127.0.0.1:<adb port>"
	Ports       Ports          `json:"ports"`
	Screencap   Screencap      `json:"screencap"`
	Config      InstanceConfig `json:"config"`
	Initialized bool           `json:"initialized"` // first-boot setup done (mas-avd.json instances.<i>.initialized)
	Launcher    string         `json:"launcher"`
	Renderer    string         `json:"renderer"`
	// SoftwareRenderer: the renderer detection found a software implementation (SwiftShader, lavapipe / llvmpipe).
	// Whether the setting asked for it or a driver problem caused it is GpuMode's to say (ModAVD/ModAVD#612).
	SoftwareRenderer bool `json:"software_renderer"`
	// GpuMode is config.ini's hw.gpu.mode as this query read it: the render setting the instance starts with
	// ("host" hardware rendering, "software" software rendering); "" for classic or when the key is absent.
	GpuMode string `json:"gpu_mode"`
	// RendererStale: Renderer is the last detection, made with another render setting than GpuMode has now (the user
	// changed it, or the re-detection after a boot gave no renderer). It may not describe this boot, so it is never
	// reported as the driver having sent the guest back to software; the next launched boot reads it again
	// (ModAVD/ModAVD#612). Omitted when false.
	RendererStale    bool   `json:"renderer_stale,omitempty"`
	Diagnostics      bool   `json:"diagnostics"`
	DiagnosticsSince string `json:"diagnostics_since,omitempty"`
	// BossKey is the instance's boss key as the manager uses it ("Ctrl+Alt+Shift+1"; instances.<i>.bossKey, or the
	// default for 0–9 when never set); "" = none. Windows only, "" elsewhere (bosskey.go).
	BossKey string `json:"boss_key"`
	Path    string `json:"path"` // <root>\avd\mas_<i>.avd
	// AppProxy is the per-app proxy as set (mas-avd.json only; `modavd proxy <i>` asks the guest); null when never set.
	AppProxy *AppProxySummary `json:"app_proxy"`
	// DataSpace is the data disk's host side and /data's free space after the last boot (autogrow.go; the guest is not
	// asked).
	DataSpace DataSpace `json:"data_space"`
	// DataGrowth describes pending Next disk or guest growth. Omitted on
	// classic and after confirmed growth.
	DataGrowth *DataGrowth `json:"data_growth,omitempty"`
}

// EngineCaps is what an instance's engine can do, as the page needs it
// (InstanceInfo.EngineCaps, RootInfo.Engines). It comes from engine.Spec, the
// back end's description of the engine, never from a table of engine names.
type EngineCaps struct {
	// Known: this version knows the engine and its value is an engine name.
	// False for a value it does not know (engine.Unknown included): the page
	// then offers nothing that would change the instance.
	Known bool `json:"known"`
	// Clone: an instance of this engine can be copied (ENGINE-DESIGN §7.13).
	Clone bool `json:"clone"`
	// Boot: this version can boot an instance of the engine (start.go's
	// requireBootableEngine). False while the new engine's boot is still being
	// connected: the page then shows 开机 as unavailable instead of sending a
	// request the back end would refuse.
	Boot bool `json:"boot"`
	// Resume: this version can run a failed setup again (重试初始化,
	// crud.go's resumeCreate).
	Resume          bool `json:"resume"`
	Bridge          bool `json:"bridge"`
	PlayStore       bool `json:"play_store"`
	KernelSU        bool `json:"kernelsu"`
	GuestLibPatches bool `json:"guest_lib_patches"`
	// Next Play applies the per-app proxy at cold boot, not at save time.
	AppProxy      bool `json:"app_proxy"`
	ProxyNextBoot bool `json:"proxy_next_boot,omitempty"`
	AppKeepalive  bool `json:"app_keepalive"`
	Diagnostics   bool `json:"diagnostics"`
	// GLES32: the reported OpenGL ES 3.2 switch (it needs the execution
	// bridge's writable system image).
	GLES32 bool `json:"gles32"`
	// Disk says which data disk tools the engine supports.
	Disk EngineDiskCaps `json:"disk"`
	// Keymap: this version's key mapping works with the engine (it targets the
	// emulator's own window). False for the new engine, whose window is the
	// manager's window program: it stays false until that program supports key
	// mapping (E20), then open it by what the window program reports.
	Keymap bool `json:"keymap"`
	// Resource ranges are inclusive; choices are optional suggestions.
	MinCPU          int   `json:"min_cpu,omitempty"`
	MaxCPU          int   `json:"max_cpu,omitempty"`
	DefaultCPU      int   `json:"default_cpu,omitempty"`
	CPUChoices      []int `json:"cpu_choices,omitempty"`
	FPSChoices      []int `json:"fps_choices,omitempty"`
	MinFPS          int   `json:"min_fps,omitempty"`
	MaxFPS          int   `json:"max_fps,omitempty"`
	DefaultFPS      int   `json:"default_fps,omitempty"`
	MinMemoryMB     int   `json:"min_memory_mb,omitempty"`
	MaxMemoryMB     int   `json:"max_memory_mb,omitempty"`
	MemoryChoices   []int `json:"memory_choices,omitempty"`
	DefaultMemoryMB int   `json:"default_memory_mb,omitempty"`
}

// EngineDiskCaps mirrors engine.DiskOps in the JSON contract.
type EngineDiskCaps struct {
	Info         bool `json:"info"`
	Compact      bool `json:"compact"`
	Trim         bool `json:"trim"`
	DownloadDisk bool `json:"download_disk"`
	Grow         bool `json:"grow"`
}

// EngineOption is one engine a new instance can be made with (RootInfo.Engines):
// the page's create form offers it and its options.
type EngineOption struct {
	Kind string `json:"kind"`
	EngineCaps
}

// RootInfo describes the root a command worked on.
type RootInfo struct {
	KeymapSupported         bool `json:"keymap_supported,omitempty"`
	RegionalSupported       bool `json:"regional_supported,omitempty"`
	GameImportSupported     bool `json:"game_import_supported,omitempty"`
	HomepageSupported       bool `json:"homepage_supported,omitempty"`
	ArrangeWindowsSupported bool `json:"arrange_windows_supported,omitempty"`
	// PreviewEngines: the page has an engine beyond the classic one to show
	// (RootInfo.Engines; the preview mechanism can still hold one back). Omitted
	// when none, so the classic-only host's output does not change.
	PreviewEngines bool `json:"preview_engines,omitempty"`
	// Engines: the engines the create form may offer beyond the classic one,
	// with their options. Empty on a host that cannot run any of them.
	Engines             []EngineOption `json:"engines,omitempty"`
	Root                string         `json:"root"`
	SDK                 string         `json:"sdk"`       // the SDK actually used (sdkRoot or <root>\sdk)
	LocalSDK            bool           `json:"local_sdk"` // mas-avd.json sets sdkRoot
	AdbExe              string         `json:"adb_exe"`
	AdbServerPort       int            `json:"adb_server_port"`        // the private server modavd and the emulator use
	ScriptAdbServerPort int            `json:"script_adb_server_port"` // the server scripts should use for these instances
	PortBase            int            `json:"port_base"`              // console port of instance i = PortBase + 10*i (portBase)
	Version             string         `json:"version"`                // "0.35.0"; "" when the emulator's build is unknown
	// BuildID is the emulator's build ID (Pkg.BuildId): "mas-41" (legacy, up to 0.41) or the version it was built
	// for, "0.42.0"; omitted when unknown.
	BuildID string `json:"build_id,omitempty"`
	// Build is N of a legacy mas-N build, kept for older readers; 0 when unknown or when the build is a version
	// (read BuildID instead).
	Build int `json:"build"`
	// NextVersion and NextBuildID are the new engine's version and build when its directory is installed. They are
	// omitted otherwise, so the classic root's JSON does not change.
	NextVersion string `json:"next_version,omitempty"`
	NextBuildID string `json:"next_build_id,omitempty"`
}

// SetBuild fills BuildID and Build from the emulator's build (zero = unknown).
func (i *RootInfo) SetBuild(b root.EmuBuild) {
	i.BuildID = b.String()
	i.Build, _ = b.LegacyNumber()
}

type ListResult struct {
	RootInfo
	Instances []InstanceInfo `json:"instances"` // never null
}

type CreateRequest struct {
	// Engine: "" / classic is the classic engine, next the new one (fixed for the
	// instance's life; see engine.PreviewEnv for engines still behind the preview
	// mechanism).
	Engine   engine.Kind
	Language *string // Windows: host (default), preserve, or a BCP 47 tag. Applied once.
	TimeZone *string // Windows: host (default), preserve, or an IANA name. Set once, at the first boot (regionalLaunch).
	Index    *int    // nil = the first free index after the highest whose ports are free; a gap before it only when none is left
	Title    string
	MemoryMB *int
	CPU      *int
	// DataPartitionGB is a data partition size the user chose (manual); nil: the engine's default
	// (自动扩盘 on the classic engine, the fixed avd.AutoDataPartitionGB on the new one).
	DataPartitionGB *int
	FPS             *int
	Resolution      *int
	DPI             *int    // nil / 0 = the resolution's density; else one of avd.DPIChoices
	Orientation     *string // nil = landscape; "landscape" / "portrait"
	// NoBridge: no execution bridge (bridge.go), recorded for good. By default a new instance gets the bridge's boot
	// marker and create's setup installs it.
	NoBridge bool
	// StockInstaller keeps the stock package installer while allowing the execution bridge.
	StockInstaller bool
	// Timeout bounds create's whole setup (createinit.go); 0 = DefaultCreateTimeout.
	Timeout time.Duration
	// Progress, when set, is told about each step of the setup (same events as StartOptions.Progress, one 0–1000 bar).
	Progress func(Progress)
	// LogToInstance keeps the CLI trace in the emulator log for later problem reports.
	LogToInstance bool `json:"-"`
	// Resume runs the setup again on instance *Index, whose setup failed; the other options are not used.
	Resume bool
	// filesOnly: only the files, no setup (the first start sets the instance up, as before 0.2.0). Tests.
	filesOnly bool
}

type UpdateRequest struct {
	Language    *string // An explicit one-time change on the next cold launch; preserve cancels a pending request.
	TimeZone    *string // Likewise set once, at the next cold launch. Command line only; the UI does not offer it.
	Diagnostics *bool
	// BossKey: the instance's boss key ("Ctrl+Alt+Shift+1"; "" or "none" = no boss key). Takes effect at once in a
	// running manager. Windows only.
	BossKey    *string
	Title      *string
	MemoryMB   *int
	CPU        *int
	FPS        *int
	Resolution *int
	// DPI (0 = follow the resolution) and Orientation ("landscape" / "portrait") from the next boot; see
	// avd.UpdateOptions.
	DPI         *int
	Orientation *string
	// DataPartitionGB raises the data partition (never lowers it) and makes it manual; see avd.UpdateOptions.
	DataPartitionGB *int
	// DataDiskAuto switches the data disk to 自动扩盘 (raised to avd.AutoDataPartitionGB at the next boot); not together
	// with DataPartitionGB.
	DataDiskAuto bool
	// Sound sets the sound mode from the next boot (avd.SoundKey; ModAVD/ModAVD#373).
	Sound        *avd.SoundMode
	AppKeepalive *bool
}

type UpdateResult struct {
	Warnings           []string            `json:"warnings,omitempty"`
	DiagnosticsCleanup *DiagnosticsCleanup `json:"diagnostics_cleanup,omitempty"`
	Instance           InstanceInfo        `json:"instance"`
	Applied            map[string]any      `json:"applied"` // option name -> new value
	// AppliesNextBoot: the instance is running; the changes take effect when it boots next.
	AppliesNextBoot bool `json:"applies_next_boot"`
}

type DiagnosticsCleanup struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

type DiagnosticsPreview struct {
	Index int `json:"index"`
	DiagnosticsCleanup
}

type DeleteResult struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Path  string `json:"path"`
}

type StartOptions struct {
	// Window: boot with the emulator window (default headless, like AUTO-MAS silent mode). Headless: the caller wants
	// it headless. An instance already running the other way is not adopted: errs.Busy, shut it down first (switching
	// would take a restart); the new engine's window is a separate program, so --window attaches it to a running
	// headless instance instead. With neither, a running instance is adopted as it runs and a launch is headless.
	// Window is how the instance comes back at the end: the boots that only prepare it (the execution bridge's install
	// and its cold boots, bridge.go) are headless, and the last one, a cold boot after a normal shutdown, has the
	// window.
	Window   bool
	Headless bool
	// Timeout for Android to finish booting; 0 = DefaultBootTimeout.
	Timeout time.Duration
	// Progress, when set, is told about each step (CLI shows nothing extra; MCP sends notifications/progress).
	Progress func(Progress)

	// watchQemu is set by the boot watch (bootwatch.go) after a guest-only reboot of that qemu process: the start adopts
	// exactly it (never launches), waits for no other start or stop, and leaves no further watch.
	watchQemu *host.Process
	// NoBridge: do not install the execution bridge on this boot even when its marker is there and the bridge is not
	// (bridge.go), the way AUTO-MAS boots. Bridge starts with it to uninstall.
	NoBridge bool
	// bridgeLocked: the caller (Bridge) holds the instance's bridge lock, so the install step runs under it instead of
	// taking it (the lock is per handle: a second TryLock in the same process fails).
	bridgeLocked   bool
	retrySnapshot  *bridgeSnapshot // retry an interrupted script on a restored offline snapshot
	bridgeRecovery bool            // internal cold boot while an execution bridge update is pending
	// installerXStockRecovery allows Bridge to boot once from the original system after the old overlays were archived.
	installerXStockRecovery bool
	// kernelSURamdisk is a private trial boot override used during KernelSU installation.
	kernelSURamdisk string
	nextRestarted   bool   // one cold restart for Play setup or app root revocation
	stopTraceOrigin string // label only the immediate cold restart, not subsequent boots
	// creating: create's own first boot (crud.go), which may boot an instance whose metadata says creating.
	creating bool
	// noAutoTrim: the caller trims itself after this boot (disk reclaim, reclaim.go), so the boot's
	// automatic trim is left out (autotrim.go).
	noAutoTrim bool
	// bridgeMarker: Start wants the execution bridge on this instance, so a launch places its boot marker first.
	bridgeMarker bool
	// Next never sets bridgeMarker. Only an explicit bridge command may
	// try a new pair; it owns the instance bridge lock across cold boots.
	nextBridgeAction string
	nextBridgeWanted bool
	// bridgePrep: the caller (Bridge) knows this launch installs the execution bridge, so it is headless even with
	// Window (the install's last cold boot gets the window). Start also decides it by itself (bridgePrepLaunch).
	bridgePrep bool
	// bridgeBoot carries one startup task through the bridge's internal cold restarts.
	bridgeBoot *bridgeBoot
	// launchHeadless: set by Start for start: a launch is headless whatever Window says (a bridge prep boot).
	launchHeadless bool
	// Launch: open this app once the instance is booted and set up, and report it in StartResult.App (the instance
	// stays up when the app cannot be opened). nil: open nothing.
	Launch *AppTarget
	// prefetchPackage carries the validated package through the bridge's internal cold boots. They must not
	// inherit Launch itself: only the outer Start opens the app, after the last boot has been checked.
	prefetchPackage string
}

type Progress struct {
	CreateETA CreateETA `json:"create_eta,omitzero"`
	Step      string    // launch / boot / tune / first_boot / ime / vulkan_fix / done; a game import: precheck / start / estimate / copy / install
	Message   string    // Chinese, for people
	Done      int
	Total     int
	// StepPercent is the local percentage within a reclaim stage (CLI); Done/Total is the whole job.
	StepPercent int `json:"-"`
	// BootComplete distinguishes the end of an individual Android boot from a
	// waiting heartbeat after create has rescaled Done to the whole job.
	BootComplete bool `json:"-"`
	// A game import's copy step (importProgress): the bytes of the current app moved and in all, the bytes per second
	// now and the seconds left for the whole import. Speed and Remaining are 0 while they are not known: no
	// remaining time is made up for a stage that moves no bytes or the first seconds of a transfer.
	DoneBytes, TotalBytes int64
	Speed, Remaining      float64
	// Estimate is the seconds the import is expected to take, on the estimate step before it starts.
	Estimate int
}

// Percent is Done as a whole percentage of Total (0 without a Total).
func (p Progress) Percent() int {
	if p.Total <= 0 {
		return 0
	}
	return max(0, min(100, p.Done*100/p.Total))
}

type StartResult struct {
	// LanguagePending: this boot's one-time language request failed; a later start can retry it.
	LanguagePending    bool         `json:"language_pending,omitempty"`
	NextBridgeRestored bool         `json:"next_bridge_restored,omitempty"`
	Instance           InstanceInfo `json:"instance"`
	// Launched: this call started qemu. false = it was already running; the per-boot setup ran again where safe.
	Launched     bool    `json:"launched"`
	BootSeconds  float64 `json:"boot_seconds"`  // from launch to sys.boot_completed (0 when already running)
	TotalSeconds float64 `json:"total_seconds"` // including the setup after boot
	FirstBoot    bool    `json:"first_boot"`    // the one-time setup ran in this call
	LogFile      string  `json:"log_file"`
	LogcatFile   string  `json:"logcat_file"`
	// ZygoteRestarted: guest library fixes (Vulkan driver, ARM translation layer) were mounted, which restarts zygote
	// (all apps start over).
	ZygoteRestarted bool `json:"zygote_restarted"`
	// GuestFixes: the guest library fixes this boot actually mounted, by their short names ("Vulkan 驱动",
	// "ARM 转译层", "图形库"); none mounted (a restart of its own, the direct chaining switch, restarts zygote
	// without any). The warnings say why a fix is missing.
	GuestFixes []string `json:"guest_fixes"`
	// SetupPending: this boot's one-time setup (mounting the guest library fixes) is still owed: an app was in the
	// foreground or a guest job ran, and mounting restarts zygote. A later start of the same boot (before the marker expires) finishes
	// it; otherwise the next boot does.
	SetupPending bool     `json:"setup_pending"`
	Warnings     []string `json:"warnings"` // never null; setup steps that failed (none of them stop the boot)
	HostIME      bool     `json:"host_ime"`
	// App is the outcome of StartOptions.Launch; absent without it. A failure to open the app is not a failure of the
	// start: the instance is up, and the exit code of `modavd start` (not the envelope) says so.
	App *AppLaunch `json:"app,omitempty"`

	// launchWindow: the qemu this call launched has the emulator window (false for a headless launch, and when it
	// launched nothing). A start asked for a window launches headless while the execution bridge is still to be
	// installed (bridgePrepLaunch); its last boot gets the window.
	launchWindow      bool
	bridgeSnapshot    *bridgeSnapshot
	nextRestart       bool
	nextBridgeChecked bool
	qemu              host.Process // the boot this result belongs to, including across a bridge restart
	launcher          host.Process // the emulator.exe this call started, named until qemu registers
}

type StopOptions struct {
	// Force: skip the Android shutdown; sync, then kill qemu (AUTO-MAS ForceKillOnClose).
	Force bool
	// CancelCreate: allow interrupting a creation. Independent of Force: normally shut Android down first.
	CancelCreate bool
	// BeforeShutdown lets the manager cancel its pending start and save
	// the package list only after this stop owns the restart lock.
	BeforeShutdown func()
	// creating: the setup's own shutdown or bridge restart, while it holds the create lock.
	creating bool
	// traceOrigin only labels shutdown timing; it never selects a lifecycle path.
	traceOrigin string
	// expect: stop only this qemu (PID and creation time). When the instance was restarted since, nothing is
	// shut down and the result's Method is "kept".
	expect *host.Process
	// exactExpect also rejects an incomplete observed process identity.
	// Used for owned headless Next bridge trials and their nested restart.
	exactExpect bool
}

type StopResult struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	// Method: already_offline / graceful (Android shut down, qemu exited by itself) / sync_kill (graceful failed:
	// sync, console kill) / console_kill (private adb unusable: console kill without sync) / launching_kill (qemu had
	// only just been launched by a concurrent start, Android not booted, nothing to sync) / force (Force) / kept (the
	// caller only expected another boot, which is gone: the running one was left alone) — with "+terminate"
	// appended when qemu had to be terminated in the end.
	Method string `json:"method"`
	// Synced: Android shut down gracefully or a sync succeeded before qemu was ended
	// (for sync_kill, the one before the shutdown command or the one before the kill).
	Synced bool `json:"synced"`
	// InterruptedCreate: this external stop requested cancellation of an active creation, including between boots.
	InterruptedCreate bool     `json:"interrupted_create"`
	Seconds           float64  `json:"seconds"`
	Warnings          []string `json:"warnings"`
	// PID of the qemu this stop ended; 0 when it was already offline.
	PID int `json:"pid"`
	// AdbState: what the private adb server had of the instance before the shutdown (ModAVD/ModAVD#292): device /
	// registered (it did not know the instance, a restarted server; registered then) / recovered (it was offline,
	// dropped and registered again) / offline (still, after that) / unknown (get-state answered neither, e.g. a
	// timeout) / not_found (unknown to it and not registered: console kill without sync) / server_down (the private
	// server could not be used: console kill without sync). Absent for already_offline and launching_kill. With
	// Method, it tells why a stop ended in sync_kill or console_kill.
	AdbState string `json:"adb_state,omitempty"`
	// Process is that qemu (PID + creation time), for callers in this process that must wait until it is really gone
	// before booting it again: a qemu that was terminated can take seconds to release its memory, and by then the
	// root-identity checks no longer recognise it (its runtime file and run lock are gone first).
	Process host.Process `json:"-"`
	// A kept QEMU had the expected PID, but at least one creation time was unavailable.
	unverifiedQemuPID uint32
}

// CheckItem is one host check (AUTO-MAS precheck.PrecheckItem). ID: path / components / emulator / acceleration /
// vulkan / disk. Root checks can add scoped host checks for the other engine
// and a new-instance hint. Ports is only for a root with portBase set.
type CheckItem struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	OK       *bool  `json:"ok"` // null = could not be checked now
	Blocking bool   `json:"blocking"`
	Reason   string `json:"reason"`
	Advice   string `json:"advice"`
}

type CheckOptions struct {
	// MemoryMB is not used: host memory is not checked (check --memory and MCP memory_mb are still accepted).
	MemoryMB int
	// Refresh: run the acceleration check and the Vulkan probe again instead of using their cached results
	// (AUTO-MAS run_prechecks(refresh=True), the "重新检查" button). Only long-running processes (MCP, the manager)
	// have a cache at all.
	Refresh bool
}

type CheckResult struct {
	RootInfo
	// Ready is the root-level boot summary. In a mixed root, either existing
	// engine can make it true; common failures still block both. EngineChecks
	// contains the authoritative readiness for a specific instance's engine.
	Ready      bool              `json:"ready"`
	Items      []CheckItem       `json:"items"`
	Components []ComponentStatus `json:"components"`
	// EngineChecks: each engine's own boot gate. Omitted when no engine beyond
	// classic is offered, so the classic-only output does not change.
	EngineChecks []EngineCheck `json:"engine_checks,omitempty"`
	// SystemImage lists the image rows of Components by engine. Choice is false
	// now (the rows are required directly); the field is also what components
	// status has always returned for the image choice.
	SystemImage *SystemImageInfo `json:"system_image,omitempty"`
}

// SystemImageInfo reports how the system image requirement is met. Choice
// lists both images where either may be used. A Next-only package lists only
// its Android 17 image, with Choice false. SatisfiedBy lists installed kinds.
type SystemImageInfo struct {
	Choice      bool               `json:"choice"`
	SatisfiedBy []string           `json:"satisfied_by"`
	Images      []SystemImageState `json:"images"`
}

// SystemImageState is one of the two system images: Kind is "classic" (Android 14) or "next" (Android 17).
type SystemImageState struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
}

// SystemImageInfoFor is the system_image field for c, nil when c is the classic-only check (see root.ImageChoice.Differs).
func SystemImageInfoFor(c root.ImageChoice) *SystemImageInfo {
	if !c.Differs() {
		return nil
	}
	return &SystemImageInfo{
		Choice:      true,
		SatisfiedBy: c.SatisfiedBy(),
		Images: []SystemImageState{
			{Kind: root.ClassicEngineName, Name: root.SystemImageName, Installed: c.Classic},
			{Kind: root.NextEngineName, Name: root.NextSystemImageName, Installed: c.Next},
		},
	}
}

// EngineCheck is one engine's boot gate: the common items (path, ports,
// acceleration, disk …) plus that engine's components and emulator. Ready is
// false when a blocking one failed; Missing names the required components that
// are not installed (ids: system-image, emulator, platform-tools …), which tells
// the page where a blocked boot should lead.
type EngineCheck struct {
	Kind    string   `json:"kind"`
	Ready   bool     `json:"ready"`
	Missing []string `json:"missing,omitempty"`
}

// ComponentStatus mirrors root.ComponentStatus for the JSON contract.
type ComponentStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	Build     string `json:"build"`
	Installed bool   `json:"installed"`
	Optional  bool   `json:"optional"`
	LocalSDK  bool   `json:"local_sdk"`
}

type ShellResult struct {
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"` // stdout and stderr merged
}

type InstallResult struct {
	Index   int    `json:"index"`
	APK     string `json:"apk"`
	Package string `json:"package"` // from the APK manifest when readable
	Output  string `json:"output"`  // adb install output ("Success")
}

type ServersResult struct {
	AdbServerPort       int  `json:"adb_server_port"`
	AdbServerUp         bool `json:"adb_server_up"`
	ScriptAdbServerPort int  `json:"script_adb_server_port"`
	ScriptAdbServerUp   bool `json:"script_adb_server_up"`
}

type WindowResult struct {
	Index   int  `json:"index"`
	Visible bool `json:"visible"`
	Windows int  `json:"windows"` // windows shown / hidden; 0 for a headless instance
}
