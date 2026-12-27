// SPDX-License-Identifier: AGPL-3.0-or-later
package adb

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"modavd/internal/host"
)

// RegistrationHint wakes the boot probe on registration or a tracking failure.
// Only a new transport seen entering authorization or coming online sends true.
// This does not prove the device is authorized or Android has finished booting.
// The caller must cancel ctx when it stops waiting.
func (c *Client) RegistrationHint(ctx context.Context, serial string) <-chan bool {
	if c == nil || c.Exec != nil || c.Root == nil || c.Root.CheckAdbPorts() != nil {
		return nil
	}
	port := c.Root.AdbServerPort()
	if _, ok := consolePortOf(c.Root.Ports(), serial); !ok || port <= 0 || port > 65535 || port == 5037 {
		return nil
	}
	done := make(chan bool, 1)
	go func() {
		defer close(done)
		d := net.Dialer{Timeout: time.Second}
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		done <- trackRegistration(conn, serial)
	}()
	return done
}

// host:track-devices sends a complete list immediately, then one on each
// change. Wait through offline, but let the normal probes handle unauthorized.
func trackRegistration(conn net.Conn, serial string) bool {
	const service = "host:track-devices"
	conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := fmt.Fprintf(conn, "%04x%s", len(service), service); err != nil {
		return false
	}
	var status [4]byte
	if _, err := io.ReadFull(conn, status[:]); err != nil || string(status[:]) != "OKAY" {
		return false
	}
	initial := true
	for {
		body, err := readHexPrefixed(conn)
		if err != nil {
			return false
		}
		var target string
		for line := range strings.SplitSeq(body, "\n") {
			if line == "" {
				continue
			}
			id, state, ok := strings.Cut(line, "\t")
			if !ok || id == "" || state == "" || strings.Contains(state, "\t") {
				return false
			}
			if id == serial {
				if target != "" {
					return false
				}
				target = state
			}
		}
		if target != "" && target != "offline" {
			return !initial && (target == "authorizing" || target == "device")
		}
		initial = false
		conn.SetDeadline(time.Time{})
	}
}

// RestoreBootTransport sends at most one registration request for a newly
// launched emulator whose transport disappeared. Never disconnect a device,
// start a server or run post-boot hooks here. The next boot probe decides.
func (c *Client) RestoreBootTransport(ctx context.Context, serial string, expected host.Process) bool {
	if c == nil || c.Root == nil || c.Exec != nil || ctx.Err() != nil || expected.PID == 0 || expected.Created == 0 || c.Root.CheckAdbPorts() != nil {
		return false
	}
	console, ok := consolePortOf(c.Root.Ports(), serial)
	port := c.Root.AdbServerPort()
	if !ok || !privateADBPort(port) {
		return false
	}
	lock := serialLock(serial)
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	default:
		return false
	}
	if up, err := c.serverListening(privateServer, port); err != nil || !up || !bootDeviceMissing(ctx, port, serial, time.Second) {
		return false
	}
	// Recheck the listener, root and boot identity after querying the server.
	q, ok := qemuOnAdbPort(c.Root, console)
	if !ok || q.PID != expected.PID || q.Created != expected.Created || ctx.Err() != nil {
		return false
	}
	return Register(ctx, port, console+1, time.Second) == nil
}
