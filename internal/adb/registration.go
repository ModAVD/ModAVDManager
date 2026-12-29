// SPDX-License-Identifier: AGPL-3.0-or-later
package adb

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"modavd/internal/host"
)

type bootTransportKey struct{}

// The tracker runs asynchronously and can outlive the wait. It never writes
// to a boot trace itself. Keep only fixed labels for this wait's device.
type bootTransportHistory struct {
	serial                       string
	mu                           sync.Mutex
	first, last, tracked         string
	offline, missingAfterOffline bool
	trackInterrupted             bool
}

// ObserveBootTransport collects existing observations without changing the
// registration hint. The boot waiter takes one snapshot on its own goroutine.
func ObserveBootTransport(ctx context.Context, serial string) (context.Context, func() string) {
	h := &bootTransportHistory{serial: serial, first: "unknown", last: "unknown", tracked: "unknown"}
	return context.WithValue(ctx, bootTransportKey{}, h), func() string {
		h.mu.Lock()
		defer h.mu.Unlock()
		return fmt.Sprintf("observed first=%s last=%s track_last=%s saw_offline=%t missing_after_offline=%t track_interrupted=%t",
			h.first, h.last, h.tracked, h.offline, h.missingAfterOffline, h.trackInterrupted)
	}
}

func observeBootTransport(ctx context.Context, serial, state string, tracked bool) {
	h, _ := ctx.Value(bootTransportKey{}).(*bootTransportHistory)
	if h == nil || h.serial != serial {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.first == "unknown" {
		h.first = state
	}
	if tracked {
		h.tracked = state
	}
	h.last = state
	h.offline = h.offline || state == "offline"
	h.missingAfterOffline = h.missingAfterOffline || h.offline && state == "missing"
}

// The waiter closes the connection on cancellation. Only an unexpected
// interruption casts doubt on the last complete list.
func observeTrackInterruption(ctx context.Context, serial string) {
	h, _ := ctx.Value(bootTransportKey{}).(*bootTransportHistory)
	if h == nil || h.serial != serial || ctx.Err() != nil {
		return
	}
	h.mu.Lock()
	h.trackInterrupted = true
	h.mu.Unlock()
}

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
			observeTrackInterruption(ctx, serial)
			return
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		done <- trackRegistration(ctx, conn, serial)
	}()
	return done
}

// host:track-devices sends a complete list immediately, then one on each
// change. Wait through offline, but let the normal probes handle unauthorized.
func trackRegistration(ctx context.Context, conn net.Conn, serial string) bool {
	const service = "host:track-devices"
	conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := fmt.Fprintf(conn, "%04x%s", len(service), service); err != nil {
		observeTrackInterruption(ctx, serial)
		return false
	}
	var status [4]byte
	if _, err := io.ReadFull(conn, status[:]); err != nil || string(status[:]) != "OKAY" {
		observeTrackInterruption(ctx, serial)
		return false
	}
	initial := true
	for {
		body, err := readHexPrefixed(conn)
		if err != nil {
			observeTrackInterruption(ctx, serial)
			return false
		}
		var target string
		for line := range strings.SplitSeq(body, "\n") {
			if line == "" {
				continue
			}
			id, state, ok := strings.Cut(line, "\t")
			if !ok || id == "" || state == "" || strings.Contains(state, "\t") {
				observeTrackInterruption(ctx, serial)
				return false
			}
			if id == serial {
				if target != "" {
					observeTrackInterruption(ctx, serial)
					return false
				}
				target = state
			}
		}
		// Only a complete, valid list can establish absence. Never report an
		// arbitrary device state or anything from another row of the list.
		switch target {
		case "":
			observeBootTransport(ctx, serial, "missing", true)
		case "offline", "authorizing", "device", "unauthorized":
			observeBootTransport(ctx, serial, target, true)
		default:
			observeBootTransport(ctx, serial, "other", true)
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
// attempted is false only when preflight refused the request; sent means
// Register completed, not that Android is ready.
func (c *Client) RestoreBootTransport(ctx context.Context, serial string, expected host.Process) (attempted, sent bool) {
	if c == nil || c.Root == nil || c.Exec != nil || ctx.Err() != nil || expected.PID == 0 || expected.Created == 0 || c.Root.CheckAdbPorts() != nil {
		return false, false
	}
	console, ok := consolePortOf(c.Root.Ports(), serial)
	port := c.Root.AdbServerPort()
	if !ok || !privateADBPort(port) {
		return false, false
	}
	lock := serialLock(serial)
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	default:
		return false, false
	}
	if up, err := c.serverListening(privateServer, port); err != nil || !up || !bootDeviceMissing(ctx, port, serial, time.Second) {
		return false, false
	}
	// Recheck the listener, root and boot identity after querying the server.
	q, ok := qemuOnAdbPort(c.Root, console)
	if !ok || q.PID != expected.PID || q.Created != expected.Created || ctx.Err() != nil {
		return false, false
	}
	// Register has no acknowledgement: once entered, failure can no longer
	// be assumed to mean that the request was not sent.
	return true, Register(ctx, port, console+1, time.Second) == nil
}
