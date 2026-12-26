package bootcount

import (
	"runtime"

	"golang.org/x/sys/windows"
)

// hostSystem tells Windows 10 from 11 (build 22000 on), and the computer's processor from this program's: modavd is
// an x64 program on ARM64 computers too.
func hostSystem() (system, arch string) {
	system, arch = "windows10", runtime.GOARCH
	if windows.RtlGetVersion().BuildNumber >= 22000 {
		system = "windows11"
	}
	const machineARM64 = 0xAA64
	var process, native uint16
	if windows.IsWow64Process2(windows.CurrentProcess(), &process, &native) == nil && native == machineARM64 {
		arch = "arm64"
	}
	return system, arch
}
