// SPDX-License-Identifier: AGPL-3.0-or-later
package adb

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/root"
)

func TestRegistrationUpdates(t *testing.T) {
	const serial = "emulator-21000"
	for _, event := range []string{"device", "authorizing", "unauthorized", "private-unknown", "initial", "malformed", "bad-row", "duplicate", "disconnect", "rejected", "offline", "offline-canceled", "missing"} {
		t.Run(event, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			server.SetDeadline(time.Now().Add(3 * time.Second))
			watch, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, summary := ObserveBootTransport(watch, serial)
			done := make(chan bool, 1)
			go func() {
				defer close(done)
				defer client.Close()
				done <- trackRegistration(ctx, client, serial)
			}()
			if got, err := readHexPrefixed(server); err != nil || got != "host:track-devices" {
				t.Fatalf("request %q, %v", got, err)
			}
			send := func(s string) {
				t.Helper()
				if _, err := io.WriteString(server, s); err != nil {
					t.Fatal(err)
				}
			}
			frame := func(s string) { send(fmt.Sprintf("%04x%s", len(s), s)) }
			want := "first=missing last=missing track_last=missing saw_offline=true missing_after_offline=true"
			switch event {
			case "rejected":
				send("FAIL")
				want = "first=unknown last=unknown track_last=unknown saw_offline=false missing_after_offline=false"
			case "initial":
				send("OKAY")
				frame(serial + "\tdevice\n")
				want = "first=device last=device track_last=device saw_offline=false missing_after_offline=false"
			case "missing", "offline", "offline-canceled":
				send("OKAY0000")
				held := ""
				want = "first=missing last=missing track_last=missing saw_offline=false missing_after_offline=false"
				if event != "missing" {
					held = serial + "\toffline\n"
					want = "first=missing last=offline track_last=offline saw_offline=true missing_after_offline=false"
				}
				for n := range 100 {
					frame(fmt.Sprintf("other-%d\tdevice\n%s", n, held))
				}
				if got := summary(); got != "observed "+want+" track_interrupted=false" {
					t.Fatalf("active stream: %q", got)
				}
				if event == "offline-canceled" {
					cancel()
				}
				server.Close()
			default:
				send("OKAY0000")
				frame("emulator-210001\tdevice\n" + serial + "\toffline\n")
				frame("emulator-21010\tdevice\n")
				switch event {
				case "disconnect":
					server.Close()
				case "duplicate":
					frame(serial + "\tdevice\n" + serial + "\toffline\n")
				case "malformed":
					send("zzzz")
				case "bad-row":
					frame(serial + "\toffline\nbad-row\n")
				default:
					frame(serial + "\t" + event + "\n")
					state := event
					if event == "private-unknown" {
						state = "other"
					}
					want = "first=missing last=" + state + " track_last=" + state + " saw_offline=true missing_after_offline=true"
				}
			}
			select {
			case seen := <-done:
				if seen != (event == "device" || event == "authorizing") {
					t.Errorf("eligible for recovery: %v", seen)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("registration did not wake")
			}
			interrupted := false
			switch event {
			case "malformed", "bad-row", "duplicate", "disconnect", "rejected", "offline", "missing":
				interrupted = true
			}
			if got := summary(); got != fmt.Sprintf("observed %s track_interrupted=%t", want, interrupted) {
				t.Fatalf("summary: %q", got)
			}
		})
	}
}

func TestBootTransportRefusals(t *testing.T) {
	const serial = "emulator-21000"
	ctx, summary := ObserveBootTransport(t.Context(), serial)
	observeBootTransport(ctx, serial, "authorizing", true)
	observeBootRefusal(ctx, serial, "device offline")
	observeBootRefusal(ctx, serial, "device 'other' not found")
	observeBootRefusal(ctx, "other", "device 'other' not found")
	observeBootRefusal(ctx, serial, "device 'emulator-21000' not found\nprivate")
	if got := summary(); got != "observed first=authorizing last=offline track_last=authorizing saw_offline=true missing_after_offline=false track_interrupted=false" {
		t.Fatal(got)
	}
	observeBootRefusal(ctx, serial, "device 'emulator-21000' not found")
	if got := summary(); got != "observed first=authorizing last=missing track_last=authorizing saw_offline=true missing_after_offline=true track_interrupted=false" {
		t.Fatal(got)
	}
}

func TestRegistrationCancellation(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	dir := t.TempDir()
	meta := fmt.Sprintf(`{"adbServerPort":%d}`, port)
	if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(meta), 0600); err != nil {
		t.Fatal(err)
	}
	c := New(&root.Root{Dir: dir}, nil)
	if c.Root.AdbServerPort() != port {
		t.Fatal("test port not accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if c.RegistrationHint(ctx, "emulator-21000") != nil {
		t.Fatal("accepted foreign serial")
	}
	done := c.RegistrationHint(ctx, c.Root.Ports().Serial(0))
	if done == nil {
		t.Fatal("tracking disabled")
	}
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := readHexPrefixed(conn); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "OKAY0000"); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("leaked device tracker")
	}
	if _, err := conn.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Fatalf("tracker connection not closed: %v", err)
	}
}
