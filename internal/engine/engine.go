// Package engine describes a ModAVD engine: the parts that differ between the
// classic engine and another one. Host properties (adb name, package suffix,
// mirror OS/arch) stay in root.Platform, and root does not depend on this
// package. Behavior that needs avd, host or emu types lives in those packages and
// dispatches on Kind (see emu.engineOps).
package engine

import (
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// Kind is instances.<i>.engine (root.InstanceEngineKey). The zero value ("") is
// the classic engine: instances made before the key existed have none.
type Kind string

const (
	// Classic is the engine every instance without the key uses. It is also
	// what an explicit "classic" value means, but it is never written.
	Classic Kind = "classic"
	// Next is the new engine. Only written as "next" (ENGINE-DESIGN §7.1).
	Next Kind = "next"
	// Unknown is what Of returns for a value that is there but not a string.
	// It is not an engine: For refuses it like any other unknown value, and
	// entry points must refuse it rather than read it as Classic, which is
	// what no key at all means.
	Unknown Kind = "unknown"
)

// PreviewEnv turns the entry points of engines marked PreviewOnly on when it is
// set to anything but empty, "0", "false", "off" or "no" (ENGINE-DESIGN §7.8).
// The server checks it on every entry (CLI, HTTP, MCP), not only the UI. No
// engine is behind it in this version (the new engine is open); it stays for
// the ones that will be.
const PreviewEnv = "MODAVD_PREVIEW_ENGINES"

// PreviewEnabled reports whether the preview switch is on.
func PreviewEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(PreviewEnv))) {
	case "", "0", "false", "off", "no":
		return false
	}
	return true
}

// Offered reports whether an engine's entry points are open: every engine
// except one still marked PreviewOnly, whose entry points need the preview
// switch. The host check (For's ok) is separate.
func Offered(spec Spec) bool {
	return !spec.Features.PreviewOnly || PreviewEnabled()
}

// Parse reads an engine name from a user (a command-line flag, an HTTP body or
// an MCP argument). "" is the classic engine, the default.
func Parse(s string) (Kind, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(Classic):
		return Classic, true
	case string(Next):
		return Next, true
	}
	return "", false
}

// DefaultForHost chooses an engine for an entry point when the caller did
// not specify one. It does not interpret missing instance metadata (Of) or
// choose a different engine when its components are missing.
func DefaultForHost() Kind {
	return defaultForHost(For(Next))
}

func defaultForHost(next Spec, supported bool) Kind {
	if supported && Offered(next) {
		return Next
	}
	return Classic
}

// Of reads an instance's engine kind from its mas-avd.json entry (nil is an
// instance without metadata). A missing or empty key is Classic. A key that is
// there but not a string is Unknown, not Classic. ok=false is an unknown
// engine: it must not boot, create, change settings or touch disks, while
// list/info/delete still work and report it. A string value is returned even
// then, so callers can name it.
func Of(meta *jsonord.Obj) (Kind, bool) {
	v := meta.Get(root.InstanceEngineKey)
	if v == nil {
		return Classic, true
	}
	s, ok := v.Str()
	if !ok {
		return Unknown, false
	}
	switch s {
	case "", string(Classic):
		return Classic, true
	case string(Next):
		return Next, true
	default:
		return Kind(s), false
	}
}

// Spec is what differs between engines. Host properties (adb name, package
// suffix, mirror OS/arch) remain in root.Platform.
type Spec struct {
	Kind Kind
	Name string // for people: "经典引擎" / "新引擎"

	// Executables, all under <sdk>\emulator\<Dir>.
	Dir          string // "" = <sdk>\emulator
	Launcher     string // emulator.exe
	Qemu         string // qemu-system-x86_64.exe
	QemuDir      string // classic "windows-x86_64" (under qemu\); the new engine's "bin" (qemu is not beside the launcher)
	QemuHeadless string // SDK launcher: qemu-system-x86_64-headless.exe

	// AccelCheck is the hardware virtualization probe: the classic launcher's
	// -accel-check, or the new engine's own emulator-check.exe accel.
	AccelCheck AccelCheck

	// Guest image.
	TargetAPI   string
	ImageSysdir string // image.sysdir.1, with the trailing separator
	ImageName   string
	GuestABI    string
	GuestArch   string

	// Instance files.
	DataDisk   []string // backing image first, writable qcow2 overlay last
	RunLockDir string   // SDK launcher: hardware-qemu.ini.lock
	ConfigKeys map[string]string
	// SharedOverlays are the instance's qcow2 overlays whose backing is the
	// root's read-only system image under ImageSysdir. A copy keeps them whole,
	// with their backing, instead of flattening them.
	SharedOverlays []SharedOverlay

	// Process environment (directories relative to <root>; empty = inherit the
	// user's environment).
	LocalAppDataRel string
	AndroidTmpRel   string

	// Options.
	MemoryChoices   []int
	DefaultMemoryMB int
	LowRAMBelow     int // below this memory the boot gets -lowram; 0 = never

	// Capabilities.
	Runtime
	Screenshot ScreenshotMode
	Disk       DiskOps
	Features   Features
}

// DataDiskBacking is the raw image under the data disk's qcow2 layer: the
// first file in DataDisk. "" when the spec names none.
func (s Spec) DataDiskBacking() string {
	if len(s.DataDisk) > 0 {
		return s.DataDisk[0]
	}
	return ""
}

// DataDiskOverlay is the data disk's qcow2 layer: the last file in DataDisk
// (the backing image comes first). "" when the spec names none.
func (s Spec) DataDiskOverlay() string {
	if n := len(s.DataDisk); n > 0 {
		return s.DataDisk[n-1]
	}
	return ""
}

// SharedOverlay is a qcow2 overlay whose backing is the root's read-only
// system image (a file under ImageSysdir).
type SharedOverlay struct {
	Name string
	// CheckBacking: before a copy keeps the overlay, its backing must be
	// exactly <ImageSysdir>\<image> and that image must exist; otherwise the
	// copy is refused. The classic engine keeps its historical behavior and
	// does not check; the new engine's key disk is checked because a copy
	// without its backing does not boot.
	CheckBacking bool
}

// Shared returns the engine's shared overlay named rel (any case).
func (s Spec) Shared(rel string) (SharedOverlay, bool) {
	for _, o := range s.SharedOverlays {
		if strings.EqualFold(rel, o.Name) {
			return o, true
		}
	}
	return SharedOverlay{}, false
}

// AccelCheck is an engine's hardware virtualization probe.
type AccelCheck struct {
	Exe  string   // program, relative to the engine directory
	Args []string // arguments
	// Code: the output is framed (`accel:`, a return code, the explanation,
	// `accel`) and a non-zero return code is a failure even when the text says
	// usable. The classic engine keeps its old reading (exit code + "usable").
	Code bool
}

// WindowMode is where the emulator's window comes from.
type WindowMode string

const (
	WindowEmulator WindowMode = "emulator" // SDK launcher: qemu brings its own window
	WindowManager  WindowMode = "manager"  // the manager starts its own window program
)

// ScreenshotMode is how a screenshot is taken. Every engine uses the same
// shared memory (ModAVD/ModAVD#576 A8); the type stays so a future engine can
// say otherwise.
type ScreenshotMode string

const (
	ScreenshotSharedMemory ScreenshotMode = "shm" // SHM_videmulator<console>
)

// DiskOps lists supported disk tools. Prefetch covers host disk read-ahead and guest app replay.
type DiskOps struct{ Info, Compact, Trim, DownloadDisk, Grow, Prefetch bool }

// Features are the optional integrations an engine supports.
type Features struct {
	Bridge, PlayStore, KernelSU, Keymap bool
	// ModuleBridge is NOT the classic writable-system feature. The manager
	// exposes it per eligible instance, never as a default installation.
	ModuleBridge bool
	// Clone: an instance of this engine can be copied into a new one
	// (ENGINE-DESIGN §7.13).
	Clone           bool
	GuestLibPatches bool
	// AppProxy, AppKeepalive and Diagnostics: the per-app proxy, app
	// keepalive and diagnostic logs, via the module on Next Play images.
	AppProxy     bool
	AppKeepalive bool
	Diagnostics  bool
	// GLES32: the reported OpenGL ES version can be switched (it needs the
	// execution bridge's writable system image).
	GLES32      bool
	PreviewOnly bool // the entry is hidden behind the preview switch (none in this version)
}

// RequireFeature refuses a feature the engine does not have, before any file,
// overlay or state is touched. The engine must already be known (Spec.Kind is
// not empty): callers check that first, so the message can name it.
func RequireFeature(spec Spec, have bool, feature string) error {
	if have {
		return nil
	}
	return errs.Newf(errs.Unsupported, "%s第一版不支持%s", spec.Name, feature)
}

// Runtime is the part of a Spec used by hot paths such as process polling.
// It has no maps or slices, so callers can read it without constructing a Spec.
type Runtime struct {
	Launch LaunchMode
	Window WindowMode
	Setup  SetupMode
}

type LaunchMode uint8

const (
	NoLauncher    LaunchMode = iota
	LaunchSDK                // SDK arguments, QEMU command line and run lock
	LaunchPackage            // dedicated launcher, process directories and registration file
)

type SetupMode uint8

const (
	SetupClassic SetupMode = iota + 1
	SetupStock             // official image, no privileged guest integration
	SetupModules           // packaged Next Play guest with optional KernelSU services
)

type definition struct {
	Runtime
	describe  func(root.Platform) Spec
	supported bool
}

// definitionFor is the single dispatch table shared by For and Runtime.
// Keep the packaged Next description available to offline tools on macOS.
func definitionFor(p root.Platform, k Kind) definition {
	switch k {
	case "", Classic:
		if p.SDKEngine() == root.ClassicEngineName {
			return definition{Runtime{LaunchSDK, WindowEmulator, SetupClassic}, classic, true}
		}
	case Next:
		if p.SDKEngine() == root.NextEngineName {
			return definition{Runtime{LaunchPackage, WindowManager, SetupStock}, linuxNext, true}
		}
		return definition{Runtime{LaunchPackage, WindowManager, SetupModules}, next, p.Windows()}
	}
	return definition{}
}

// All platform fields are build constants. Keep path construction out of the polling loop.
var hostPlatform = root.CurrentPlatform()

func (k Kind) Runtime() Runtime { return definitionFor(hostPlatform, k).Runtime }

// InstanceLauncher returns no launcher for an unknown engine or one this
// host cannot run. Neither case may fall through to SDK process matching.
func InstanceLauncher(meta *jsonord.Obj) LaunchMode {
	k, known := Of(meta)
	if !known {
		return NoLauncher
	}
	d := definitionFor(hostPlatform, k)
	if !d.supported {
		return NoLauncher
	}
	return d.Launch
}

// NextOnlyHost distinguishes host support from the content of an installed package.
func NextOnlyHost() bool {
	return definitionFor(hostPlatform, Next).supported && !definitionFor(hostPlatform, Classic).supported
}

// For returns the description and whether this host can launch the engine.
func For(k Kind) (Spec, bool) {
	return specFor(hostPlatform, k)
}

func specFor(p root.Platform, k Kind) (Spec, bool) {
	d := definitionFor(p, k)
	if d.describe == nil {
		return Spec{}, false
	}
	s := d.describe(p)
	s.Runtime = d.Runtime
	return s, d.supported
}

func classic(p root.Platform) Spec {
	s := sdkSpec(p)
	s.Kind, s.Name = Classic, "经典引擎"
	s.Disk = DiskOps{Info: true, Compact: true, Trim: true, DownloadDisk: true, Grow: true, Prefetch: true}
	s.Features = Features{Keymap: true, Bridge: true, PlayStore: true, KernelSU: true, Clone: true, GuestLibPatches: true,
		AppProxy: true, AppKeepalive: true, Diagnostics: true, GLES32: true}
	return s
}

// The Linux preview shares the dedicated Next launcher and disk format.
// It uses the stock Play image, with no Windows modules or offline tools.
func linuxNext(p root.Platform) Spec {
	s := next(p)
	s.Launcher, s.Qemu, s.AccelCheck.Exe = p.Emulator, p.QEMU, "emulator-check"
	s.LocalAppDataRel, s.AndroidTmpRel = "", ""
	s.Disk, s.Features = DiskOps{}, Features{}
	s.ConfigKeys = map[string]string{"PlayStore.enabled": "yes", "tag.id": "google_apis_playstore", "tag.display": "Google Play"}
	return s
}

func sdkSpec(p root.Platform) Spec {
	return Spec{
		Dir:          "",
		Launcher:     p.Emulator,
		Qemu:         p.QEMU,
		QemuDir:      p.QemuDir,
		QemuHeadless: p.QEMUHeadless,
		AccelCheck:   AccelCheck{Exe: p.Emulator, Args: []string{"-accel-check"}},
		TargetAPI:    p.TargetAPI,
		ImageSysdir:  p.SystemImageDir + string(filepath.Separator),
		ImageName:    p.SystemImageName,
		GuestABI:     p.GuestABI,
		GuestArch:    p.GuestArch,
		DataDisk:     []string{"userdata-qemu.img", "userdata-qemu.img.qcow2"},
		RunLockDir:   "hardware-qemu.ini.lock",
		SharedOverlays: []SharedOverlay{
			{Name: "system.img.qcow2"},
			{Name: "vendor.img.qcow2"},
		},
		MemoryChoices: []int{
			3072, 4096, 5120, 6144, 8192,
		},
		DefaultMemoryMB: 6144,
		Screenshot:      ScreenshotSharedMemory,
	}
}

// Next resource limits are inclusive. The x86 emulator clamps SMP at six
// cores; the refresh rate is a request, not a guarantee of delivered frames.
const (
	NextMinMemoryMB  = 1024
	NextMaxMemoryMB  = 6144
	NextMinCPU       = 1
	NextMaxCPU       = 6
	NextLegacyMaxFPS = 1000 // Existing exact targets remain valid until explicitly changed.
)

// NextFPSChoices is the ordered set of target refresh rates for new writes.
var NextFPSChoices = []int{15, 30, 60, 75, 90, 100, 120, 144, 165, 180, 200, 240, 280, 300, 360, 480, 500}

// next is the new engine (ENGINE-DESIGN §2.4). Its entry points are open on
// hosts that can run it (Windows). Only the optional Play module bridge
// is supported, never the classic bridge or the classic KernelSU controls.
func next(p root.Platform) Spec {
	return Spec{
		Kind:     Next,
		Name:     "新引擎",
		Dir:      root.NextEngineDir,
		Launcher: root.NextEngineLauncher,
		Qemu:     root.NextEngineQemu,
		// The real package keeps qemu under bin\, not beside the launcher
		// (ENGINE-DESIGN §2.4).
		QemuDir: root.NextEngineQemuDir,
		// The launcher has no -accel-check: the package ships a separate
		// emulator-check.exe, whose framed output names a return code.
		AccelCheck:  AccelCheck{Exe: root.NextEngineCheck, Args: []string{"accel"}, Code: true},
		TargetAPI:   "android-37.0",
		ImageSysdir: root.NextSystemImageTarget() + string(filepath.Separator),
		ImageName:   root.NextSystemImageName,
		GuestABI:    "x86_64",
		GuestArch:   "x86_64",
		// The engine builds the raw data disk itself (sparse) and keeps a qcow2 layer over it; encryptionkey.img.qcow2
		// sits next to them but is not part of the data disk's host usage.
		DataDisk:   []string{"userdata.img", "userdata.img.qcow2"},
		ConfigKeys: map[string]string{"trampoline.force_version": "10"},
		// The key disk sits on the root's read-only encryptionkey.img like the
		// classic system and vendor overlays: a copy keeps it whole. It is checked
		// first: a flattened key disk does not boot.
		SharedOverlays: []SharedOverlay{{Name: "encryptionkey.img.qcow2", CheckBacking: true}},
		// Per-root process directories (ENGINE-DESIGN §2.6): the new engine's
		// exit wipes the shared discovery directory, and its launcher checks
		// that ANDROID_TMP belongs to the current user.
		LocalAppDataRel: filepath.Join("runtime", "next", "localappdata"),
		AndroidTmpRel:   filepath.Join("runtime", "next", "tmp"),
		MemoryChoices: []int{
			NextMinMemoryMB, 1536, 2048, 3072, 4096, NextMaxMemoryMB,
		},
		DefaultMemoryMB: 6144,
		LowRAMBelow:     4096,
		Screenshot:      ScreenshotSharedMemory,
		// Next creates the sparse base. The manager grows the writable layer offline.
		Disk:     DiskOps{Info: true, Compact: true, Trim: true, DownloadDisk: true, Grow: true, Prefetch: true},
		Features: Features{Clone: true, PlayStore: true, AppProxy: true, AppKeepalive: true, Diagnostics: true, ModuleBridge: p.Windows()},
	}
}
