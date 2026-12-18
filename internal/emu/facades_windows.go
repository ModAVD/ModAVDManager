//go:build windows

// 合并自：overlay_facade_windows.go、watch_facade_windows.go

package emu

import (
	emuoverlay "modavd/internal/emu/overlay"
	"modavd/internal/host"
	"modavd/internal/logx"
)

// ==================== overlay_facade_windows.go ====================
const placeSteady = emuoverlay.PlaceSteady

type overlayRun = emuoverlay.Runner

func newOverlayRun(m *Manager, i int, log *logx.Logger, watch host.Process, round string) *overlayRun {
	return emuoverlay.NewRunner(m.overlayService(), i, log, watch, round)
}

// ==================== watch_facade_windows.go ====================
func (w *bootWatch) unexpectedQemuExit() bool {
	return w.ensure().UnexpectedQemuExit()
}
