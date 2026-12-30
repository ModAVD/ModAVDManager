// Package contract holds pure data types shared across internal/emu and its
// subpackages so subpackages never import internal/emu.
package contract

import "modavd/internal/root"

// EngineCaps is what an instance's engine can do, as the page needs it
// (InstanceInfo.EngineCaps, RootInfo.Engines). It comes from engine.Spec, the
// back end's description of the engine, never from a table of engine names.
type EngineCaps struct {
	// ForceStop: a stop may skip the Android shutdown.
	ForceStop bool `json:"force_stop"`
	// WindowShow: the window of a running instance can be shown, or opened when it has none.
	WindowShow bool `json:"window_show"`
	// WindowHide: an existing window can be hidden without ending its session.
	WindowHide bool `json:"window_hide"`
	// WindowDetach: the window can be closed while the instance runs on in the background.
	WindowDetach bool `json:"window_detach"`
	// WindowFPS: the window can draw the Android frame rate (show_window_fps).
	WindowFPS bool `json:"window_fps"`
	// AppRoot: apps can be granted superuser access. For an instance also its image counts.
	AppRoot bool `json:"app_root"`
	// DeviceProfile: the device model and the CPU and GPU names can be changed. Whether an instance is ready for it is
	// DeviceOptions.ProfileAvailable.
	DeviceProfile bool `json:"device_profile"`
	// RenderModes: what next_render_mode in modavd.toml can be: hardware, software.
	RenderModes []string `json:"render_modes,omitempty"`
	// GraphicsBackends: what graphics_backend can be: vulkan, opengl. Omitted where there is no choice. Whether an
	// instance has it is InstanceConfig.GraphicsBackend, whether it is ready for OpenGL DeviceOptions.OpenGLAvailable.
	GraphicsBackends []string `json:"graphics_backends,omitempty"`
	StorageDir       bool     `json:"storage_dir,omitempty"`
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
	AppProxy                bool `json:"app_proxy"`
	ProxyNextBoot           bool `json:"proxy_next_boot,omitempty"`
	AppKeepalive            bool `json:"app_keepalive"`
	SmartMemoryOptimization bool `json:"smart_memory_optimization,omitempty"`
	Diagnostics             bool `json:"diagnostics"`
	// GLES32: the reported OpenGL ES 3.2 switch (it needs the execution
	// bridge's writable system image).
	GLES32 bool `json:"gles32"`
	// Disk says which data disk tools the engine supports.
	Disk EngineDiskCaps `json:"disk"`
	// Keymap is the menu flag used by older managers. KeymapManage covers
	// local profiles, independent of what a running window can execute.
	Keymap       bool `json:"keymap"`
	KeymapManage bool `json:"keymap_manage"`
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
	// DataEncryptionOption: a new instance of this engine can have plaintext /data (the default), so the create
	// form shows the 数据盘加密 switch. True only on Windows Next Android 17 Google Play.
	DataEncryptionOption bool `json:"data_encryption_option,omitempty"`
	EngineCaps
}

// RootInfo describes the root a command worked on.
type RootInfo struct {
	// ManualSDKAdvice replaces package repair and downloads on SDK-only hosts.
	ManualSDKAdvice string `json:"manual_sdk_advice,omitempty"`

	// Capabilities is what this build can do on this computer.
	Capabilities root.HostCapabilities `json:"capabilities"`

	KeymapSupported         bool `json:"keymap_supported,omitempty"`
	RegionalSupported       bool `json:"regional_supported,omitempty"`
	GameImportSupported     bool `json:"game_import_supported,omitempty"`
	HomepageSupported       bool `json:"homepage_supported,omitempty"`
	ArrangeWindowsSupported bool `json:"arrange_windows_supported,omitempty"`
	// LiveLogcatSupported: the log endpoint reads the Android log and the crash records of a running instance on demand.
	LiveLogcatSupported bool `json:"live_logcat_supported,omitempty"`

	// InstanceArchiveSupported describes the Windows bundled Next archive implementation, not whether a particular archive is usable.
	InstanceArchiveSupported bool `json:"instance_archive_supported,omitempty"`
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
