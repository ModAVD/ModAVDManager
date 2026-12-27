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
	for _, event := range []string{"device", "authorizing", "unauthorized", "unknown", "initial", "malformed", "duplicate", "disconnect", "rejected"} {
		t.Run(event, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			server.SetDeadline(time.Now().Add(3 * time.Second))
			done := make(chan bool, 1)
			go func() {
				defer close(done)
				defer client.Close()
				done <- trackRegistration(client, serial)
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
			if event == "rejected" {
				send("FAIL")
			} else if event == "initial" {
				send("OKAY")
				frame(serial + "\tdevice\n")
			} else {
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
				default:
					frame(serial + "\t" + event + "\n")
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
		})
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
