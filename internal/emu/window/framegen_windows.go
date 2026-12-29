//go:build windows

package window

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"

	"modavd/internal/framegen"
	"modavd/internal/host"
)

func askWindowProgram(ctx context.Context, exe string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, exe, "--host-fg-capabilities-json")
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = framegen.Environment(os.Environ(), framegen.Settings{Backend: framegen.Off, Upscale: framegen.Off})
	host.HideConsoleCmd(cmd)
	return cmd.Output()
}
