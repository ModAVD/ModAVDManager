package ui

import (
	"errors"
	"fmt"
	"modavd/internal/emu"
	"modavd/internal/host"
	"net/http"
)

// HostGPUList is GET /api/host-gpus. Supported means this build has the Windows
// selector. Error is why the probe failed; without it an empty Devices means that no card was found.
type HostGPUList struct {
	Supported bool             `json:"supported"`
	Devices   []host.GPUDevice `json:"devices"`
	Error     string           `json:"error,omitempty"`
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
			view.Error = fmt.Sprintf("无法枚举显卡：%v", err)
		}
	} else {
		view.Devices = append(view.Devices, devices...)
	}
	writeJSON(w, http.StatusOK, view)
}
