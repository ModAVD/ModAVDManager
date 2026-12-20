// SPDX-License-Identifier: AGPL-3.0-or-later
package adb

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestReadBootStatus(t *testing.T) {
	const serial = "emulator-21000"
	const ok = "\x03\x01\x00\x00\x00\x00"
	const one = "\x01\x02\x00\x00\x001\n"
	for _, tc := range []struct {
		name, reply, want string
		valid             bool
	}{
		{"booted", one + ok, "1", true},
		{"starting", "\x01\x02\x00\x00\x000\n" + ok, "0", true},
		{"unset", "\x01\x01\x00\x00\x00\n" + ok, "", true},
		{"nonzero", one + "\x03\x01\x00\x00\x00\x01", "", false},
		{"disconnected", one, "", false},
		{"stderr", one + "\x02\x01\x00\x00\x00!" + ok, "", false},
		{"unexpected", one + one + ok, "", false},
		{"tooLong", "\x01\x20\x00\x00\x001" + strings.Repeat(" ", 31) + ok, "", false},
		{"cancel", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			ln.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			server := make(chan error, 1)
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					server <- err
					return
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(2 * time.Second))
				for _, want := range []string{"host:transport:" + serial, "shell,v2,raw:getprop sys.boot_completed"} {
					got, err := readHexPrefixed(conn)
					if err != nil || got != want {
						server <- fmt.Errorf("service %q, want %q: %v", got, want, err)
						return
					}
					if _, err := io.WriteString(conn, "OKAY"); err != nil {
						server <- err
						return
					}
				}
				if tc.name == "cancel" {
					cancel()
				} else {
					_, err = io.WriteString(conn, tc.reply)
				}
				server <- err
			}()
			value, valid := readBootStatus(ctx, ln.Addr().(*net.TCPAddr).Port, serial, 5*time.Second)
			if valid != tc.valid || valid && value != tc.want {
				t.Fatalf("got %q,%v; want %q,%v", value, valid, tc.want, tc.valid)
			}
			if err := <-server; err != nil {
				t.Fatal(err)
			}
		})
	}
}
