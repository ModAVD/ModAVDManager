//go:build darwin && arm64 && cgo

package emu

import (
	"context"
	"os"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// Seed existing metadata directly. No new Next installation, real process,
// guest or private ADB server is involved in these management operations.
func TestStoredNextWithoutPreview(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "0")
	m := bootTestManager(t)
	const i = 3
	if err := os.MkdirAll(avd.Dir(m.Root, i), 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{avd.IniPath(m.Root, i), avd.ConfigPath(m.Root, i)} {
		cfg := []byte("target=android-37.0\nimage.sysdir.1=" + root.MacOSSystemImageDir + "/\nabi.type=arm64-v8a\nhw.cpu.arch=arm64\n")
		if err := os.WriteFile(path, cfg, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
		root.InstanceEngineKey: jsonord.NewString(string(engine.Next)),
		"diagnostics":          jsonord.NewBool(true),
	}); err != nil {
		t.Fatal(err)
	}
	setTestVar(t, &qemuScan, func([]int) map[int]host.Process { return nil })
	list, err := m.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Engines) != 1 || list.Engines[0].Kind != string(engine.Next) || len(list.Instances) != 1 || list.Instances[0].Engine != string(engine.Next) {
		t.Fatalf("creation options %v, instances %+v", list.Engines, list.Instances)
	}
	if d, err := m.readDiagnosticPolicy(i); err != nil || !d.Enabled {
		t.Fatalf("diagnostic policy %+v, %v", d, err)
	}

	// Inject a process only for Stop. The test exercises admission and ordering,
	// without claiming that Darwin can launch or discover a Next guest yet.
	q := host.Process{PID: 42, Created: 100}
	setTestVar(t, &qemuScan, func([]int) map[int]host.Process { return map[int]host.Process{i: q} })
	synced := false
	setTestVar(t, &stopOpsOf, func(_ *Manager, _ context.Context, index int, proc host.Process) stopOps {
		if index != i || proc != q {
			t.Fatalf("stop targeted %d/%+v", index, proc)
		}
		return stopOps{
			Prepare: func() (string, string) { return "", "" },
			Home:    func(time.Duration) (bool, string) { return false, "" },
			Sync:    func(time.Duration) (bool, string) { synced = true; return true, "" },
			Graceful: func(time.Duration) string {
				if !synced {
					t.Fatal("shutdown before sync")
				}
				return ""
			},
		}
	})
	stop, err := m.Stop(t.Context(), i, StopOptions{})
	if err != nil || !synced || stop.Method != "graceful" {
		t.Fatalf("stop: %+v, %v", stop, err)
	}
}
