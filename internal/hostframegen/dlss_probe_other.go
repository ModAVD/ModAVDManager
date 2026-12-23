//go:build !windows

package hostframegen

import "os/exec"

func hideProbeWindow(cmd *exec.Cmd) {}
