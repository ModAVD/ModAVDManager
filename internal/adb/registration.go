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
)

// RegistrationHint closes when a freshly launched emulator appears on this
// root's private server, or tracking fails. Neither event proves it booted.
// The caller must cancel ctx when it stops waiting.
func (c *Client) RegistrationHint(ctx context.Context, serial string) <-chan struct{} {
	if c == nil || c.Exec != nil || c.Root == nil || c.Root.CheckAdbPorts() != nil {
		return nil
	}
	port := c.Root.AdbServerPort()
	if _, ok := consolePortOf(c.Root.Ports(), serial); !ok || port <= 0 || port > 65535 || port == 5037 {
		return nil
	}
	done := make(chan struct{})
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
		trackRegistration(conn, serial)
	}()
	return done
}

// host:track-devices sends a complete list immediately, then one on each
// change. Wait through offline, but let the normal probes handle unauthorized.
func trackRegistration(conn net.Conn, serial string) {
	const service = "host:track-devices"
	conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := fmt.Fprintf(conn, "%04x%s", len(service), service); err != nil {
		return
	}
	var status [4]byte
	if _, err := io.ReadFull(conn, status[:]); err != nil || string(status[:]) != "OKAY" {
		return
	}
	for {
		body, err := readHexPrefixed(conn)
		if err != nil {
			return
		}
		for line := range strings.SplitSeq(body, "\n") {
			if line == "" {
				continue
			}
			id, state, ok := strings.Cut(line, "\t")
			if !ok || id == "" || state == "" || (id == serial && state != "offline") {
				return
			}
		}
		conn.SetDeadline(time.Time{})
	}
}
