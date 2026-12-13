//go:build windows

package emu

import (
	"context"
	"slices"

	"modavd/internal/engine"
	"modavd/internal/win"
)

func (m *Manager) ArrangeWindows(ctx context.Context) (int, error) {
	targets, err := m.BossKeyTargets(ctx)
	if err != nil {
		return 0, err
	}
	slices.SortFunc(targets, func(a, b BossKeyTarget) int { return a.Index - b.Index })
	var classic, next []uint32
	for _, target := range targets {
		if !target.Windowed || target.PID == 0 {
			continue
		}
		if k, ok := instanceEngine(m.Root, target.Index); ok && k == engine.Next {
			next = append(next, target.PID)
		} else {
			classic = append(classic, target.PID)
		}
	}
	count := 0
	if len(classic) > 0 {
		n, err := win.ArrangeEmulatorWindows(classic)
		if err != nil {
			return count, err
		}
		count += n
	}
	if len(next) > 0 {
		n, err := win.ArrangeWindowPrograms(next)
		if err != nil {
			return count, err
		}
		count += n
	}
	return count, nil
}
