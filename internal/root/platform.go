package root

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func platformKeyFiles() map[string][]string {
	p := CurrentPlatform()
	if p.SDKEngine() == NextEngineName {
		// The stable SDK supplies disk utilities. Only the dedicated
		// preview package supplies the QEMU that Linux starts.
		return map[string][]string{"emulator": {p.Emulator, "qemu-img"}}
	}
	qemu := p.QEMU
	if p.QemuDir != "" {
		qemu = "qemu/" + p.QemuDir + "/" + p.QEMU
	}
	if p.QemuDir == "" {
		qemu = "qemu/" + p.QEMU
	}
	return map[string][]string{
		"emulator": {p.Emulator, qemu},
	}
}

// Platform describes host executable names, guest images and update identifiers.
// Callers use this table instead of embedding Windows or x86_64 values in shared logic.
type Platform struct {
	Emulator        string
	ADB             string
	QEMU            string
	QEMUHeadless    string
	QemuDir         string
	PackageSuffix   string
	MirrorOS        string
	MirrorArch      string
	GuestABI        string
	GuestArch       string
	TargetAPI       string
	SystemImageDir  string
	SystemImageName string
}

// Supported reports whether the host matches one of the package's platform rows.
// An empty platform is returned for targets that are not listed (for example
// windows/arm64), and must not inherit the Windows implementation.
func (p Platform) Supported() bool { return p.Emulator != "" }

// Windows reports whether the host is Windows. It looks only at the host
// properties: the engine fields move out of Platform, so this must not depend
// on them (a macOS row would otherwise be taken for Windows).
func (p Platform) Windows() bool { return p.MirrorOS == "win" }

// Linux reports whether the supported Linux x64 row is selected.
func (p Platform) Linux() bool { return p.MirrorOS == "linux" }

// Headless reports whether the Linux host has neither an X11 nor a Wayland display.
func (p Platform) Headless() bool {
	return p.Linux() && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == ""
}

// X11Display reports whether the Linux host has the X11 or XWayland display that the window program needs.
func (p Platform) X11Display() bool {
	return p.Linux() && strings.TrimSpace(os.Getenv("DISPLAY")) != ""
}

// HomepageSupported reports whether the desktop can open a folder or a web page for the manager.
func (p Platform) HomepageSupported() bool {
	if !p.Linux() {
		return p.Windows() || p.AppleSilicon()
	}
	if p.Headless() {
		return false
	}
	_, err := exec.LookPath("xdg-open")
	return err == nil
}

// AppleSilicon identifies the supported ARM64 macOS SDK, independent of cgo.
func (p Platform) AppleSilicon() bool { return p.MirrorOS == "macos" && p.MirrorArch == "arm64" }

// SDKEngine identifies the engine offered by the host SDK layout.
// A separate packaged engine, when available, has its own subdirectory.
func (p Platform) SDKEngine() string {
	if p.Linux() || p.AppleSilicon() {
		return NextEngineName
	}
	if p.MirrorOS == "macos" {
		return ""
	}
	return ClassicEngineName
}

// ManualSDKAdvice is empty on hosts that can install their own components.
func (p Platform) ManualSDKAdvice() string {
	if p.Linux() {
		return LinuxSDKAdvice
	}
	return ""
}

// CLI is the root-local console executable used by background workers.
func (p Platform) CLI() string {
	if !p.Supported() {
		return ""
	}
	if p.Windows() {
		return "modavd.exe"
	}
	return "modavd"
}

func CurrentPlatform() Platform {
	switch {
	case runtime.GOOS == "darwin" && runtime.GOARCH == "arm64":
		return DarwinPlatform()
	case runtime.GOOS == "linux" && runtime.GOARCH == "amd64":
		return LinuxPlatform()
	case runtime.GOOS == "windows" && runtime.GOARCH == "amd64":
		return WindowsPlatform()
	default:
		// An unlisted host must not inherit Windows names or MirrorChyan ids.
		return Platform{}
	}
}

// WindowsPlatform and LinuxPlatform are the x64 rows, like DarwinPlatform also for tests on another host.
func WindowsPlatform() Platform {
	return Platform{
		Emulator: "emulator.exe", ADB: "adb.exe", QEMU: "qemu-system-x86_64.exe", QEMUHeadless: "qemu-system-x86_64-headless.exe", QemuDir: "windows-x86_64",
		PackageSuffix: "win-x64", MirrorOS: "win", MirrorArch: "x64",
		GuestABI: "x86_64", GuestArch: "x86_64", TargetAPI: "android-34", SystemImageDir: SystemImageDir, SystemImageName: SystemImageName,
	}
}

func LinuxPlatform() Platform {
	return Platform{
		Emulator: "emulator", ADB: "adb", QEMU: "qemu-system-x86_64", QEMUHeadless: "qemu-system-x86_64-headless", QemuDir: "linux-x86_64",
		PackageSuffix: "linux-x64", MirrorOS: "linux", MirrorArch: "x64",
		GuestABI: "x86_64", GuestArch: "x86_64", TargetAPI: "android-37.0",
		SystemImageDir: NextSystemImageTarget(), SystemImageName: NextSystemImageName,
	}
}
