//go:build windows

package emu

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/engine"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/win"
)

// TestAfterBootNextInit: the new engine's after-boot setup only disables
// Bluetooth on the first boot and records the instance initialized; a later
// boot does nothing. A failed step leaves it uninitialized for the next boot.
func TestAfterBootNextInit(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(r.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, r, spec)
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next, Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	failBluetooth := false
	var commands []string
	m.ADB.Exec = func(_ context.Context, args []string, _, _ io.Writer) int {
		cmd := strings.Join(args, " ")
		commands = append(commands, cmd)
		if failBluetooth && strings.Contains(cmd, "svc bluetooth disable") {
			return 1
		}
		return 0
	}
	q := win.Process{PID: 4242, Created: 1234}
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return q, true, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if meta := m.Root.InstanceMeta(i); meta == nil || !jsonTruthy(meta.Get("initialized")) {
		t.Fatalf("not initialized after the first boot: %v", m.Root.InstanceMeta(i))
	}
	if len(commands) != 1 || !strings.Contains(commands[0], "svc bluetooth disable") {
		t.Fatalf("guest commands = %q, want only the Bluetooth disable", commands)
	}

	// A later boot does nothing.
	run()
	if len(commands) != 1 {
		t.Errorf("the second boot ran more commands: %q", commands)
	}

	// A failed Bluetooth disable leaves it uninitialized, for the next boot.
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(false)}); err != nil {
		t.Fatal(err)
	}
	failBluetooth = true
	run()
	if meta := m.Root.InstanceMeta(i); jsonTruthy(meta.Get("initialized")) {
		t.Error("initialized although the Bluetooth disable failed")
	}
}
