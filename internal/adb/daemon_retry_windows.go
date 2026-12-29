// SPDX-License-Identifier: AGPL-3.0-or-later
package adb

import (
	"context"
	"strconv"
	"strings"
	"time"
)

func (c *Client) canRetryDaemon(ctx context.Context, opt RunOptions, args []string, res Result, port int, deadline time.Time) bool {
	if res.Code != 1 || opt.Stdout != nil || len(res.Stdout) != 0 || !daemonStartFailed(res.Out, port, opt, args) {
		return false
	}
	_, ok := consolePortOf(c.Root.Ports(), opt.Serial)
	return ok && c.Root.AdbServerPort() == port && c.Root.CheckAdbPorts() == nil && daemonAnswers(ctx, port, deadline)
}

// Match the complete adb.exe 37.0.1 diagnostic for this port and command.
// A lone "cannot connect to daemon" may be output from the guest.
func daemonStartFailed(out string, port int, opt RunOptions, args []string) bool {
	if len(args) == 0 || !strings.HasPrefix(out, "* daemon not running;") {
		return false
	}
	lines := strings.SplitN(out, "\n", 5)
	if len(lines) != 4 || strings.TrimRight(lines[0], "\r") != "* daemon not running; starting now at tcp:"+strconv.Itoa(port) ||
		strings.TrimRight(lines[1], "\r") != "could not read ok from ADB Server" ||
		strings.TrimRight(lines[2], "\r") != "* failed to start daemon" {
		return false
	}
	switch args[0] {
	case "shell":
		return opt.managedShell && lines[3] == "adb.exe: cannot connect to daemon"
	case "push":
		return lines[3] == "adb: error: failed to get feature set: cannot connect to daemon"
	case "get-state":
		return lines[3] == "error: cannot connect to daemon"
	}
	return false
}

// A listening socket alone is not enough. Ask the private server for a
// complete host:version response without invoking another adb client.
func daemonAnswers(parent context.Context, port int, deadline time.Time) bool {
	if time.Until(deadline) <= 0 {
		return false
	}
	if probeDeadline := time.Now().Add(adbProbeTimeout); probeDeadline.Before(deadline) {
		deadline = probeDeadline
	}
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	conn, err := dialPrivateADB(ctx, port)
	if err != nil {
		return false
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	status, err := adbRequestStatus(conn, "host:version")
	if err != nil || status != "OKAY" {
		return false
	}
	version, err := readHexPrefixed(conn)
	if err != nil || len(version) != 4 {
		return false
	}
	_, err = strconv.ParseUint(version, 16, 16)
	return err == nil && ctx.Err() == nil
}
