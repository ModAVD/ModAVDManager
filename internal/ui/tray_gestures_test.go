// Copyright 2026 beichen24a1
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"context"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// trayGestureBackend simulates a hidden instance without creating a real emulator window.
type trayGestureBackend struct {
	backend
	hidden int
}

func (*trayGestureBackend) BossKeyTargets(context.Context) ([]emu.BossKeyTarget, error) {
	return nil, nil
}

func (b *trayGestureBackend) ShowHiddenWindows(context.Context) ([]int, error) {
	shown := b.hidden
	b.hidden = 0
	return []int{shown}, nil
}

func TestTraySingleClickOpensOnlyManager(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const base, token = "http://127.0.0.1:33400/", "test-token"
	instance := &trayGestureBackend{hidden: 1}
	s := &server{
		root: &root.Root{Dir: t.TempDir()}, log: logx.Nop(), mgr: instance, poll: instance,
		ctx: ctx, pollEvery: time.Hour, base: base, token: token,
	}
	var tray trayEvents
	s.startTray(func(_ string, ev trayEvents) (trayHost, error) {
		tray = ev
		return nil, nil // no native icon or keys; callbacks are captured instead
	})

	exists, visible := false, false
	launches := 0
	var modes []bool
	s.managerWindows = func(toggle bool) (bool, error) {
		modes = append(modes, toggle)
		if exists {
			visible = !toggle || !visible
		}
		return exists, nil
	}
	s.launch = func(url string) (*Window, error) {
		if url != base+"?t="+token {
			t.Fatalf("wrong manager URL: %q", url)
		}
		launches++
		exists, visible = true, true
		return &Window{}, nil
	}

	for _, step := range []struct {
		name         string
		run          func()
		toggle, show bool
	}{
		{"single click opens closed manager", tray.click, false, true},
		{"single click keeps manager visible", tray.click, false, true},
		{"double click hides manager", tray.doubleClick, true, false},
		{"single click shows hidden manager", tray.click, false, true},
		{"double click hides manager again", tray.doubleClick, true, false},
		{"double click restores manager", tray.doubleClick, true, true},
		{"double click hides manager for menu test", tray.doubleClick, true, false},
		{"Open Manager menu still shows it", tray.open, false, true},
	} {
		previous := len(modes)
		step.run()
		if instance.hidden != 1 {
			t.Fatalf("%s: changed the hidden instance window", step.name)
		}
		if launches != 1 || len(modes) != previous+1 || modes[previous] != step.toggle || visible != step.show {
			t.Fatalf("%s: launches=%d, modes=%v, visible=%v", step.name, launches, modes, visible)
		}
	}
}
