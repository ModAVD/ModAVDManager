//go:build darwin || linux

package posix

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"
)

func TestBindCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "sleep 30 & wait")
	BindCommand(cmd)
	if !cmd.SysProcAttr.Setpgid || cmd.WaitDelay != 2*time.Second {
		t.Fatal("expected a dedicated group and a bounded wait")
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := cmd.Wait(); err == nil || (!errors.Is(err, context.Canceled) && cmd.ProcessState.Success()) {
		t.Fatalf("expected canceled command, got %v", err)
	}
}
