// SPDX-License-Identifier: AGPL-3.0-or-later
package adb

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
)

type setupShellKey struct{}

// WithSetupShell opts internal boot and app launch Shell calls into the private
// shell-v2 transport. File transfers and arbitrary Run calls are unchanged.
func WithSetupShell(ctx context.Context) context.Context {
	return context.WithValue(ctx, setupShellKey{}, true)
}

func (c *Client) setupShell(ctx context.Context, serial, command string, timeout time.Duration) Result {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	port := c.Root.AdbServerPort()
	up, err := c.EnsureServer(ctx, serverStartTimeout)
	if err != nil {
		return failed(false, err.Error())
	}
	if !up {
		return failed(false, fmt.Sprintf("私有 adb server（端口 %d）%.0f 秒内没起来", port, serverStartTimeout.Seconds()))
	}
	// Like Shell, start the command budget after starting the private server.
	// A fallback (including registration) must stay within the same deadline.
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline, _ := cmdCtx.Deadline()
	if res, handled := runSetupShell(cmdCtx, port, serial, command, timeout); handled {
		return res
	}
	// The regular client retains its device re-registration path. Don't
	// interpret any output of an accepted shell as a missing transport.
	if ctx.Err() != nil {
		return failed(false, fmt.Sprintf("adb shell %s 已取消", command))
	}
	left := time.Until(deadline)
	if left <= 0 {
		return failed(false, fmt.Sprintf("adb shell %s 超时（%.0f 秒）", command, timeout.Seconds()))
	}
	return c.Run(cmdCtx, RunOptions{Serial: serial, Timeout: left, TotalTimeout: true, Reregister: true, managedShell: true}, "shell", command)
}

// Setup commands can have side effects. Fall back to adb.exe only before
// sending the command or on an explicit service refusal, never on a lost
// response, a partial reply, or a remote failure.
func runSetupShell(ctx context.Context, port int, serial, command string, limit time.Duration) (Result, bool) {
	const prefix = "shell,v2,raw:"
	if limit <= 0 || ctx.Err() != nil || command == "" || len(command) > 65535-len(prefix) {
		return Result{}, false
	}
	s, err := selectTransport(ctx, port, serial)
	if err != nil {
		return Result{}, false
	}
	defer s.Close()
	return exchangeSetupShell(ctx, s, command, limit)
}

func exchangeSetupShell(ctx context.Context, s *BinaryShell, command string, limit time.Duration) (Result, bool) {
	// Replace the transport handshake deadline before sending the command.
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(limit)
	}
	if ctx.Err() != nil || time.Until(deadline) <= 0 || s.conn.SetDeadline(deadline) != nil {
		return Result{}, false
	}
	s.merged = true
	status, err := adbRequestStatus(s.conn, "shell,v2,raw:"+command)
	if err == nil && status == "FAIL" {
		return Result{}, false
	}
	if err == nil && status != "OKAY" {
		err = fmt.Errorf("adb: %q", status)
	}
	if err == nil {
		// Match adb.exe with NUL stdin. A command that has already
		// exited may have closed its input before receiving this frame.
		_ = s.CloseInput()
		var out []byte
		out, err = io.ReadAll(s)
		if err == nil {
			return Result{Code: int(s.exitCode), Out: strings.TrimSpace(decodeOutput(out))}, true
		}
	}
	if ctx.Err() == context.Canceled {
		return failed(false, fmt.Sprintf("adb shell %s 已取消", command)), true
	}
	if ctx.Err() == context.DeadlineExceeded || time.Until(deadline) <= 0 {
		return failed(false, fmt.Sprintf("adb shell %s 超时（%.0f 秒）", command, limit.Seconds())), true
	}
	return failed(false, "adb shell: "+err.Error()), true
}
