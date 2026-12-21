//go:build windows

package window

import (
	"context"
	"slices"

	"modavd/internal/engine"
	"modavd/internal/win"
)

func (s *ControlService) ArrangeWindows(ctx context.Context) (int, error) {
	targets, err := s.BossKeyTargets(ctx)
	if err != nil {
		return 0, err
	}
	slices.SortFunc(targets, func(a, b BossKeyTarget) int { return a.Index - b.Index })
	arrange := make([]win.ArrangeTarget, 0, len(targets))
	for _, target := range targets {
		if !target.Windowed || target.PID == 0 {
			continue
		}
		program := false
		if k, ok := engine.Of(s.Root.InstanceMeta(target.Index)); ok && k == engine.Next {
			program = true
		}
		arrange = append(arrange, win.ArrangeTarget{PID: target.PID, Program: program})
	}
	if len(arrange) == 0 {
		return 0, nil
	}
	// One list for both engines: the windows are grouped by screen and tiled together.
	return win.ArrangeWindows(arrange)
}
