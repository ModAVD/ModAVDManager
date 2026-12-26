//go:build !windows && !darwin && !linux

package host

import (
	"os/exec"
	"time"
)

func bindCommand(cmd *exec.Cmd) { cmd.WaitDelay = 2 * time.Second }
