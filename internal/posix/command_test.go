//go:build darwin || linux

package posix

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestBindCommand(t *testing.T) {
	// The grandchild signals readiness and keeps fd 3 open while sleeping.
	// Killing the shell alone leaves the reader blocked, even after Wait.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "(printf R >&3; exec sleep 30) & wait")
	cmd.ExtraFiles = []*os.File{w}
	BindCommand(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid || cmd.WaitDelay != 2*time.Second {
		t.Fatal("expected a dedicated group and a bounded wait")
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	read := func() (byte, error) {
		if err := r.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return 0, err
		}
		var b [1]byte
		_, err := io.ReadFull(r, b[:])
		return b[0], err
	}
	ready, readyErr := read()
	cancel()
	err = cmd.Wait()
	if readyErr != nil || ready != 'R' {
		t.Fatalf("grandchild not ready: %q, %v", ready, readyErr)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || cmd.ProcessState == nil {
		t.Fatalf("expected killed command, got %v", err)
	}
	status := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("unexpected process state: %v", cmd.ProcessState)
	}
	if b, err := read(); err != io.EOF {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		t.Fatalf("grandchild kept pipe open after cancellation: %q, %v", b, err)
	}
}
