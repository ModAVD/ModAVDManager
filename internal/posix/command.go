//go:build darwin || linux

package posix

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// BindCommand gives a fresh exec.CommandContext its own process group.
// The host adapter retains ownership of creating and running the command.
func BindCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
}
