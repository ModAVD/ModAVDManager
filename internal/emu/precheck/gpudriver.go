package precheck

import (
	"fmt"

	"modavd/internal/gpudriver"
)

// driverTooOld is why the graphics card the new engine picks cannot run it, ok false when it can or cannot be judged.
// The minimums are the engine's (package gpudriver).
func driverTooOld(devices []vkProbeDevice) (r gpudriver.Refusal, ok bool) {
	d, found := engineDevice(devices)
	if !found || d.Type != nil && *d.Type == vkDeviceTypeCPU || d.DriverVersion == 0 {
		return r, false
	}
	api, parsed := apiVersion(d.APIVersion)
	var refused bool
	switch d.VendorID {
	case gpudriver.NVIDIA:
		refused = less([]uint32{d.DriverVersion >> 22, d.DriverVersion >> 14 & 0xff}, []uint32{553, 35})
	case gpudriver.AMD:
		refused = parsed && less(api[:], []uint32{1, 3, 0})
	case gpudriver.Intel:
		refused = parsed && less(api[:], []uint32{1, 3, 240})
	}
	if !refused {
		return r, false
	}
	return gpudriver.Refuse(d.VendorID, d.Name, d.DriverVersion), true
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
