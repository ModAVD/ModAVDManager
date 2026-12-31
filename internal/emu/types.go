package emu

import (
	"time"

	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/game"
	"modavd/internal/emu/hostsched"
	emuinstallerx "modavd/internal/emu/installerx"
	"modavd/internal/emu/ksu"
	"modavd/internal/engine"
	"modavd/internal/framegen"
	"modavd/internal/host"
)

// The result types below are the machine-readable contract (CLI --json "data", MCP structuredContent). Field names
// are snake_case. Add fields freely; renaming or removing one needs buildinfo.Protocol bumped.

// TranslatorStatus keeps the public result and its methods on the emu boundary.
type TranslatorStatus ksu.TranslatorStatus

func (s TranslatorStatus) Text() string { return ksu.TranslatorStatus(s).Text() }

// InstallerStatus is the same for the system package installer.
type InstallerStatus emuinstallerx.NextStatus

func (s InstallerStatus) Text() string { return emuinstallerx.NextStatus(s).Text() }

type Status string

const (
	StatusOffline      Status = Status(emuboot.Offline)      // no qemu process for this instance
	StatusStarting     Status = Status(emuboot.Starting)     // qemu runs, Android has not finished booting (sys.boot_completed != 1), or its after-boot setup is not done
	StatusOnline       Status = Status(emuboot.Online)       // booted and set up (or 60 s after a start began setting it up)
	StatusCreating     Status = Status(emuboot.Creating)     // create is running its first headless boot
	StatusCreateFailed Status = Status(emuboot.CreateFailed) // create stopped with an error; resume or delete is allowed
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
	avd.DeviceNames
	// NextTranslator is the ARM64 translator chosen in modavd.toml (auto, google or digitalis), Windows Next Play only.
	NextTranslator string `json:"next_translator,omitempty"`
	// GraphicsBackend is the guest's OpenGL ES driver from the next cold boot (vulkan or opengl), omitted for an
	// instance without a choice: only Linux Next with a Play image and hardware rendering has one.
	GraphicsBackend string                `json:"graphics_backend,omitempty"`
	CCDAffinity     string                `json:"ccd_affinity,omitempty"`
	CCDGroups       *[]hostsched.CCDGroup `json:"ccd_groups,omitempty"`
	// NextInstaller is the package installer chosen in modavd.toml (auto, installerx or stock), Windows Next Play only.
	NextInstaller string `json:"next_installer,omitempty"`
	// HostGPU is the saved stable host GPU key, or auto. It is independent of the graphics renderer mode.
	HostGPU       string `json:"host_gpu,omitempty"`
	ShowWindowFPS bool   `json:"show_window_fps"`
	// FrameGeneration (off, fsr, xess, dlss) with FrameMultiplier, and SuperResolution (off, 1080p, 1440p, 2160p) are
	// what the window program does to the picture on this computer. Next on Windows only; tests of a new feature.
	FrameGeneration string `json:"frame_generation,omitempty"`
	FrameMultiplier int    `json:"frame_multiplier,omitempty"`
	SuperResolution string `json:"super_resolution,omitempty"`
	DeviceProfile   string `json:"device_profile,omitempty"`
	MemoryMB        int    `json:"memory_mb"` // what the next boot passes as -memory
	CPU             int    `json:"cpu"`
	FPS             int    `json:"fps"`
	FPSInvalid      bool   `json:"fps_invalid,omitempty"` // a saved Next value must be repaired before boot
	Resolution      int    `json:"resolution"`
	DataPartitionGB int    `json:"data_partition_gb"`
	// DataEncryption is "none" for a newly created plaintext Next userdata instance, otherwise "encrypted" (including legacy missing metadata).
	DataEncryption string `json:"data_encryption,omitempty"`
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
	// "always", "window" (only a boot with the emulator window; new instances) or "off".
	Sound avd.SoundMode `json:"sound"`
	// AppKeepalive leaves third-party apps running in the background from the next boot.
	AppKeepalive            bool `json:"app_keepalive"`
	SmartMemoryOptimization bool `json:"smart_memory_optimization,omitempty"`
}

type InstanceInfo struct {
	CCD *hostsched.CCDStatus `json:"ccd,omitempty"`
	// CreatedAt is the stored instance creation marker, if known.
	// A client must not reuse a saved slot binding after this changes.
	CreatedAt          string `json:"created_at,omitempty"`
	StorageUnavailable bool   `json:"storage_unavailable,omitempty"`
	StorageRootMoved   bool   `json:"storage_root_moved,omitempty"`
	StorageRemoving    bool   `json:"storage_removing,omitempty"`
	// Translator is what the last cold boot ran ARM64 code with, Windows Next Play only.
	Translator *TranslatorStatus `json:"translator,omitempty"`
	// Installer is the system package installer of the last cold boot, Windows Next Play only.
	Installer *InstallerStatus `json:"installer,omitempty"`
	Regional  *RegionalConfig  `json:"regional,omitempty"`
	Index     int              `json:"index"`
	Name      string           `json:"name"`  // mas_<i>
	Title     string           `json:"title"` // display name (avd.ini.displayname)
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
	// AdbUnavailable: Android has booted and runs, but adb does not reach it (refused, offline or not registered), so
	// Booted comes from the guest's control channel. The picture is there and takes fingers (Touch); what needs adb
	// does not work, and the picture stays turned as it was last known. Omitted when false, and always false
	// for an instance without that channel.
	AdbUnavailable bool `json:"adb_unavailable,omitempty"`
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
	// KernelSUData: the guest has files that enabling KernelSU put there and uninstall --purge can delete; they stay when
	// KernelSU is turned off without it.
	KernelSUData bool `json:"kernelsu_data,omitempty"`
	// GLES32: the guest is told to report OpenGL ES 3.2 (instances.<i>.gles32, set by `gles32 <i> on`; guesttune.go).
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
	// is not done (status is online once it is, or once 60 s have passed since a start began it; see emuboot.go).
	// SetupStep is the step it is at: "boot" (just started), "vulkan_fix", "tune", "ime", "first_boot" or "sdcard";
	// SetupProgress is 0–100, counted by the steps done, not by time. "" and 0 otherwise.
	// Also while a start's execution bridge task goes on after its first boot is set up (emubridge.go): status stays
	// "starting" until the task ends, SetupStep is "boot" (finishing), "bridge" (installing or updating the bridge),
	// "bridge-restart" (shut down and booting again for it, with or without qemu) or a step of the boot after that,
	// and SetupProgress is the task's one bar (0–99, never going back) instead of the setup's steps.
	SetupStep     string `json:"setup_step"`
	SetupProgress int    `json:"setup_progress"`
	// SetupUnfinished: status is online only because the 60 s passed while a start was still setting the boot up; it
	// names the step that is still running (as SetupStep). "" otherwise. With AdbUnavailable it can also be the step that
	// confirms the per-app proxy, which has to wait for adb.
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
	// GpuMode is the render setting the instance starts with, next_render_mode of its modavd.toml or else config.ini's
	// hw.gpu.mode ("host" hardware rendering, "software" software rendering); "" for classic or when neither says it.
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

// AdbReady: Android has booted and adb reaches it.
func (in InstanceInfo) AdbReady() bool { return in.Booted && !in.AdbUnavailable }

// Shared pure DTOs live in internal/emu/contract and are aliased here so
// subpackages can reuse them without importing internal/emu.
type (
	EngineCaps     = contract.EngineCaps
	EngineDiskCaps = contract.EngineDiskCaps
	EngineOption   = contract.EngineOption
	RootInfo       = contract.RootInfo
	CreateETA      = contract.CreateETA
	Progress       = contract.Progress
)

type ListResult struct {
	RootInfo
	Instances []InstanceInfo `json:"instances"` // never null
}

type CreateRequest struct {
	StorageDir string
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
	// DataEncryption is the new-instance-only userdata mode. nil or empty = not given: plaintext
	// /data on Windows Next Play, encrypted on anything else (no error). "encrypted" is an explicit
	// choice; "none" errors on an unsupported combination.
	DataEncryption *string
	FPS            *int
	Resolution     *int
	Size           *avd.DisplaySize
	DPI            *int    // nil / 0 = the resolution's density; else one of avd.DPIChoices
	Orientation    *string // nil = landscape; "landscape" / "portrait"
	// NoBridge: no execution bridge (bridge.go), recorded for good. By default a new instance gets the bridge's boot
	// marker and create's setup installs it.
	NoBridge bool
	// StockInstaller keeps Android's own package installer: no InstallerX-Revived.
	StockInstaller bool
	// Timeout bounds create's whole setup (createinit.go); 0 = DefaultCreateTimeout.
	Timeout time.Duration
	// Progress, when set, is told about each step of the setup (same events as StartOptions.Progress, one 0–1000 bar).
	Progress func(Progress)
	// LogToInstance keeps the CLI trace in the emulator log for later problem reports.
	LogToInstance bool `json:"-"`
	// Resume runs the setup again on instance *Index, whose setup failed; the other options are not used.
	Resume bool
	// Reservation holds the slot selected when the manager admitted a batch. Not a wire option.
	Reservation *CreateReservation `json:"-"`
	// filesOnly: only the files, no setup (the first start sets the instance up, as before 0.2.0). Tests.
	filesOnly bool
}

type UpdateRequest struct {
	CCDAffinity *string // auto, off, balanced or a host group ID
	avd.DeviceNames
	NextTranslator  *string // auto, google or digitalis, from the next cold boot
	GraphicsBackend *string // vulkan or opengl, from the next cold boot
	NextInstaller   *string // auto, installerx or stock, from the next cold boot
	HostGPU         *string // saved stable Windows host GPU key, or auto
	ShowWindowFPS   *bool
	FrameGeneration framegen.Change // from the next time the window opens
	DeviceProfile   *string
	Language        *string // An explicit one-time change on the next cold launch; preserve cancels a pending request.
	TimeZone        *string // Likewise set once, at the next cold launch. Command line only; the UI does not offer it.
	Diagnostics     *bool
	// BossKey: the instance's boss key ("Ctrl+Alt+Shift+1"; "" or "none" = no boss key). Takes effect at once in a
	// running manager. Windows only.
	BossKey    *string
	Title      *string
	MemoryMB   *int
	CPU        *int
	FPS        *int
	Resolution *int
	Size       *avd.DisplaySize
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
	Sound                   *avd.SoundMode
	AppKeepalive            *bool
	SmartMemoryOptimization *bool
}

type UpdateResult struct {
	Warnings           []string            `json:"warnings,omitempty"`
	DiagnosticsCleanup *DiagnosticsCleanup `json:"diagnostics_cleanup,omitempty"`
	Instance           InstanceInfo        `json:"instance"`
	Applied            map[string]any      `json:"applied"` // option name -> new value
	// AppliesNextBoot: the instance is running; the changes take effect when it boots next.
	AppliesNextBoot bool `json:"applies_next_boot"`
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
	nextRestarted   bool // one cold restart for Play setup or app root revocation
	// translatorGoogle: this cold restart leaves a Digitalis boot that did not check out
	translatorGoogle bool
	bootTraceReason  string // diagnostic reason only for this immediate launch
	stopTraceOrigin  string // label only the immediate cold restart, not subsequent boots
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
	// A verified, operation-scoped binding. The Mac engine itself stays headless.
	display *nextDisplay
	// Launch: open this app once the instance is booted and set up, and report it in StartResult.App (the instance
	// stays up when the app cannot be opened). nil: open nothing.
	Launch *AppTarget
	// Game requests a windowed session for Launch. WaitGame keeps the
	// caller attached to the target after revealing the window.
	Game, WaitGame bool

	// prefetchPackage carries the validated package through the bridge's internal cold boots. They must not
	// inherit Launch itself: only the outer Start opens the app, after the last boot has been checked.
	prefetchPackage string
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
	App             *AppLaunch   `json:"app,omitempty"`
	Game            *game.Result `json:"game,omitempty"`
	gameBootID      string
	gameWindowReady bool

	// launchWindow: the qemu this call launched has the emulator window (false for a headless launch, and when it
	// launched nothing). A start asked for a window launches headless while the execution bridge is still to be
	// installed (bridgePrepLaunch); its last boot gets the window.
	launchWindow   bool
	bridgeSnapshot *bridgeSnapshot
	nextRestart    bool
	// translatorFallback: nextRestart goes back to the Google translator
	translatorFallback bool
	bootTraceReason    string
	nextBridgeChecked  bool
	qemu               host.Process // the boot this result belongs to, including across a bridge restart
	launcher           host.Process // the emulator.exe this call started, named until qemu registers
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
	// restarting: keep private adb for the next boot of a cold restart.
	restarting bool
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
	// SystemCrashed: Android's system process ended while it was shutting down. The disks were still closed properly,
	// but what the system wanted to save at the end may be missing (ModAVD/ModAVD#1043).
	SystemCrashed bool `json:"system_crashed,omitempty"`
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

type ShellResult struct {
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"` // stdout and stderr merged
}

type ServersResult struct {
	AdbServerPort       int  `json:"adb_server_port"`
	AdbServerUp         bool `json:"adb_server_up"`
	ScriptAdbServerPort int  `json:"script_adb_server_port"`
	ScriptAdbServerUp   bool `json:"script_adb_server_up"`
}

type WindowResult struct {
	Detached bool `json:"detached,omitempty"`
	Index    int  `json:"index"`
	Visible  bool `json:"visible"`
	Windows  int  `json:"windows"` // windows shown / hidden; 0 for a headless instance
}
