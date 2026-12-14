//go:build windows

// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

import (
	"context"
	"testing"

	"modavd/internal/host"
)

// Stop with expect only ends that qemu: a restart of the same instance is left running.
func TestStopKeepsAnotherBoot(t *testing.T) {
	saved := qemuScan
	t.Cleanup(func() { qemuScan = saved })
	m := New(managerTestRoot(t, 3), nil)
	now := host.Process{PID: 30, Created: 300}
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: now} }
	other := host.Process{PID: 31, Created: 301}
	res, err := m.Stop(context.Background(), 3, StopOptions{expect: &other})
	if err != nil {
		t.Fatal(err)
	}
	if res.Method != "kept" || res.PID != 0 {
		t.Fatalf("stopped another boot: %+v", res)
	}
}
