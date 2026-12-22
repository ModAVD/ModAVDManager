//go:build !windows && (!darwin || !arm64 || !cgo)

package host

import (
	"bytes"
	"context"
	"os"
	"os/exec"
)

// RunBound captures helper output and bounds cancellation on non-Windows hosts.
func RunBound(ctx context.Context, exe string, args ...string) ([]byte, []byte, *os.ProcessState, error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	bindCommand(cmd)
	err := cmd.Run()
	return so.Bytes(), se.Bytes(), cmd.ProcessState, err
}
