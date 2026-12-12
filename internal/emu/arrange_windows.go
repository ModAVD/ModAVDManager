//go:build windows

package emu

import (
	"context"
	"slices"

	"modavd/internal/win"
)

func (m *Manager) ArrangeWindows(ctx context.Context) (int, error) {
	targets, err := m.BossKeyTargets(ctx)
	if err != nil {
		return 0, err
	}
	slices.SortFunc(targets, func(a, b BossKeyTarget) int { return a.Index - b.Index })
	var pids []uint32
	for _, target := range targets {
		if target.Windowed {
			pids = append(pids, target.PID)
		}
	}
	return win.ArrangeEmulatorWindows(pids)
}
