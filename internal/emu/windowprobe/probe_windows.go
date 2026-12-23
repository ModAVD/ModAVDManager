//go:build windows

package windowprobe

import (
	"context"
	"io"
	"os/exec"
	"path/filepath"

	"modavd/internal/host"
)

// RunWindowCapabilityProbe executes the verified window program's one-shot capability query.
// The caller supplies a scrubbed environment, a bounded output writer and timeout context.
func RunWindowCapabilityProbe(ctx context.Context, exe string, env []string, output io.Writer) error {
	cmd := exec.CommandContext(ctx, exe, "--host-fg-capabilities-json")
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = env
	host.HideConsoleCmd(cmd)
	cmd.SysProcAttr.HideWindow = true
	cmd.Stdout = output
	cmd.Stderr = io.Discard
	return cmd.Run()
}
