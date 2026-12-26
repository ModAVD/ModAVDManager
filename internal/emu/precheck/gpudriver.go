package precheck

import "fmt"

// The new engine refuses to start with hardware rendering below these versions (goldfish emulator/launcher
// gpu_selection.cc, EvaluateDriverAndApiFloors). Keep them in step when the engine is rebuilt.
const (
	vendorNVIDIA = 0x10de
	vendorAMD    = 0x1002
	vendorIntel  = 0x8086
)

var (
	minNVIDIADriver    = [2]uint32{553, 35}
	minWindowsAMDAPI   = [3]uint32{1, 3, 0}
	minWindowsIntelAPI = [3]uint32{1, 3, 240}
)

const driverTooOldAdvice = "请前往显卡厂商官网下载最新驱动，安装后重启电脑再试。无法更新时可以改用软件渲染，但游戏会很卡"

// driverTooOld says why the graphics card the new engine picks cannot run it, "" when it can or cannot be judged.
func driverTooOld(devices []vkProbeDevice, goos string) string {
	d, ok := engineDevice(devices)
	if !ok || d.Type != nil && *d.Type == vkDeviceTypeCPU {
		return ""
	}
	if d.VendorID == vendorNVIDIA {
		have := [2]uint32{d.DriverVersion >> 22, d.DriverVersion >> 14 & 0xff}
		if d.DriverVersion == 0 || !less(have[:], minNVIDIADriver[:]) {
			return ""
		}
		return fmt.Sprintf("%s 的显卡驱动过旧（当前 %d.%02d），需要更新到 %d.%02d 或以上",
			d.Name, have[0], have[1], minNVIDIADriver[0], minNVIDIADriver[1])
	}
	if goos != "windows" {
		return ""
	}
	var need [3]uint32
	switch d.VendorID {
	case vendorAMD:
		need = minWindowsAMDAPI
	case vendorIntel:
		need = minWindowsIntelAPI
	default:
		return ""
	}
	have, ok := apiVersion(d.APIVersion)
	if !ok || !less(have[:], need[:]) {
		return ""
	}
	return fmt.Sprintf("%s 的显卡驱动过旧（只支持 Vulkan %s），需要更新到支持 Vulkan %d.%d.%d 或以上的版本",
		d.Name, d.APIVersion, need[0], need[1], need[2])
}

// engineDevice is the device the engine renders with: the highest score, the first of equals
// (SelectVulkanGpuDeviceIndex in gpu_selection.cc).
func engineDevice(devices []vkProbeDevice) (best vkProbeDevice, ok bool) {
	typeScore := map[int]uint32{0: 100, 1: 1000, 2: 2000, 3: 500, 4: 600}
	var top uint32
	for _, d := range devices {
		var score uint32
		if d.Type != nil {
			score = typeScore[*d.Type]
		}
		if v, parsed := apiVersion(d.APIVersion); parsed {
			score += v[0]*5000 + min(v[1], 10)*500 + min(v[2], 400)
		}
		if score > top {
			best, top, ok = d, score, true
		}
	}
	return best, ok
}

func apiVersion(s string) (v [3]uint32, ok bool) {
	n, err := fmt.Sscanf(s, "%d.%d.%d", &v[0], &v[1], &v[2])
	return v, err == nil && n == 3
}

func less(a, b []uint32) bool {
	for k := range a {
		if a[k] != b[k] {
			return a[k] < b[k]
		}
	}
	return false
}
