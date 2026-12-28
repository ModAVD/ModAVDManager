// SPDX-License-Identifier: AGPL-3.0-or-later
package adb

import (
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestSetupShell(t *testing.T) {
	const serial = "emulator-21000"
	const stdout = "\x01\x02\x00\x00\x00a\n"
	const stderr = "\x02\x01\x00\x00\x00b"
	const exit = "\x03\x01\x00\x00\x00"
	for _, tc := range []struct {
		name, reply, want string
		code              int
	}{
		{"stdout", stdout + exit + "\x00", "a", 0},
		{"merged", stdout + stderr + stdout + exit + "\x07", "a\nba", 7},
		{"no exit", stdout, "", -1},
		{"truncated exit", exit, "", -1},
		{"oversized", "\x01\xff\xff\xff\xff", "", -1},
		{"canceled", "", "", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			ln.SetDeadline(time.Now().Add(3 * time.Second))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					done <- err
					return
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(3 * time.Second))
				for _, want := range []string{"host:transport:" + serial, "shell,v2,raw:setup"} {
					if got, err := readHexPrefixed(conn); err != nil || got != want {
						done <- fmt.Errorf("service %q, want %q: %v", got, want, err)
						return
					}
					if _, err = io.WriteString(conn, "OKAY"); err != nil {
						done <- err
						return
					}
				}
				if id, n, err := shellHeader(conn); err != nil || id != 4 || n != 0 {
					done <- fmt.Errorf("missing stdin EOF: %d %d %v", id, n, err)
					return
				}
				if tc.reply == "" {
					cancel()
				} else {
					_, err = io.WriteString(conn, tc.reply)
				}
				done <- err
			}()
			res, handled := runSetupShell(ctx, ln.Addr().(*net.TCPAddr).Port, serial, "setup", 5*time.Second)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if !handled || res.Code != tc.code || tc.code >= 0 && res.Out != tc.want {
				t.Fatalf("result %+v, handled=%v", res, handled)
			}
		})
	}
}

func TestSetupShellFallbackOnlyBeforeExecution(t *testing.T) {
	const serial = "emulator-21000"
	const refuse = "FAIL0004nope"
	for _, tc := range []struct {
		name, transport, shell string
		handled                bool
	}{
		{"transport refused", refuse, "", false},
		{"shell refused", "OKAY", refuse, false},
		{"lost acknowledgment", "OKAY", "OK", true},
		{"invalid acknowledgment", "OKAY", "what", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, port := bootReplyServer(t, false, bootReply{"host:transport:" + serial, tc.transport},
				bootReply{"shell,v2,raw:setup", tc.shell})
			got, handled := runSetupShell(ctx, port, serial, "setup", 5*time.Second)
			if handled != tc.handled || handled && got.OK() {
				t.Fatalf("got %+v, handled=%v", got, handled)
			}
		})
	}
}
