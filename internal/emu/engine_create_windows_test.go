//go:build windows

package emu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
)

// TestCreateNextStopsAtFiles: a next create writes the files and returns a
// stopped, uninitialized instance: B2 does no setup boot (B4/B5 do). The
// preview switch gates it before anything is written, and the API 37 image
// has to be there.
func TestCreateNextStopsAtFiles(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()

	t.Setenv(engine.PreviewEnv, "")
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("preview off: %v", err)
	}

	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("image missing: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}

	info, err := m.Create(ctx, CreateRequest{Engine: engine.Next})
	if err != nil {
		t.Fatal(err)
	}
	if info.Engine != "next" || info.Status != StatusOffline || info.Creation != "" || info.Initialized {
		t.Fatalf("info = %+v, want a stopped, uninitialized next instance", info)
	}
	if info.Config.MemoryMB != 6144 {
		t.Errorf("memory = %d", info.Config.MemoryMB)
	}
	entries, err := os.ReadDir(info.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "userdata") {
			t.Errorf("create made a data disk file %s; the engine makes it at its first boot", e.Name())
		}
	}
	meta := m.Root.InstanceMeta(info.Index)
	if v, _ := meta.Get("creationState").Str(); v != "" {
		t.Errorf("creationState = %q, want none", v)
	}
	if v, _ := meta.Get("engine").Str(); v != "next" {
		t.Errorf("engine key = %q", v)
	}
}
