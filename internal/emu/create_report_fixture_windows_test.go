package emu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/root"
)

// FakeCLICreate supplies only the boot and shutdown substitutes for the external CLI test.
func FakeCLICreate(t *testing.T) *root.Root {
	t.Helper()
	// the CLI creates a Next instance (the only engine a new instance can have), so the root needs its files
	m := imageChoiceManager(t, false, true, true)
	h := createHooks{start: func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		if err := os.MkdirAll(m.Root.LogsDir(), 0755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(m.Root.LogsDir(), fmt.Sprintf("mas_%d-20261217-120000.log", i))
		if err := os.WriteFile(path, []byte("emulator output\n"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, ev := range oneBoot(true) {
			if ev.Step == "launch" {
				ev.Message = "launched (pid 34348)"
			}
			opt.Progress(ev)
		}
		return &StartResult{LogFile: path, HostIME: true}, nil
	}}
	h.install(t)
	return m.Root
}
