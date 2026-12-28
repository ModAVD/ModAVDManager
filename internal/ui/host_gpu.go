package ui

import (
	"errors"
	"fmt"
	"modavd/internal/emu"
	"modavd/internal/host"
	"net/http"
)

// HostGPUList is GET /api/host-gpus. Supported means this build has the Windows
// selector; Devices is empty with a readable warning when the probe failed.
type HostGPUList struct {
	Supported bool             `json:"supported"`
	Devices   []host.GPUDevice `json:"devices"`
	Warning   string           `json:"warning,omitempty"`
}

func (s *server) handleHostGPUs(w http.ResponseWriter, r *http.Request) {
	view := HostGPUList{Devices: []host.GPUDevice{}}
	if !emu.HostGPUSupported() {
		writeJSON(w, http.StatusOK, view)
		return
	}
	view.Supported = true
	devices, err := emu.HostGPUDevices(r.Context())
	if err != nil {
		if !errors.Is(err, r.Context().Err()) {
			view.Warning = fmt.Sprintf("无法枚举显卡：%v", err)
		}
	} else {
		view.Devices = append(view.Devices, devices...)
		if len(devices) == 0 {
			view.Warning = "没有找到符合条件的物理显卡"
		}
	}
	writeJSON(w, http.StatusOK, view)
}
