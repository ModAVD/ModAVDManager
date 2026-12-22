//go:build darwin || linux

package posix

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// BoundCommand keeps the child and any tool helpers in a process group.
// Callers still choose the executable, environment and output limits.
func BoundCommand(ctx context.Context, exe string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}
