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
			res, valid := probeReplies(t, serial, false, "OKAY", "OKAY"+tc.reply)
			if valid != tc.valid || valid && (!res.OK() || res.Out != tc.want) {
				t.Fatalf("got %+v,%v; want %q,%v", res, valid, tc.want, tc.valid)
			}
		})
	}
}

func TestBootStatusTransportRefusal(t *testing.T) {
	const serial = "emulator-21000"
	fail := func(reason string) string { return fmt.Sprintf("FAIL%04x%s", len(reason), reason) }
	missing := fail("device 'emulator-21000' not found")
	for _, tc := range []struct {
		name, transport, shell string
		reregister, handled    bool
	}{
		{"launch", missing, "", false, true},
		{"offline", fail("device offline"), "", false, true},
		{"adopt", missing, "", true, false},
		{"adopt-offline", fail("device offline"), "", true, false},
		{"other-device", fail("device 'emulator-21010' not found"), "", false, false},
		{"unauthorized", fail("device unauthorized"), "", false, false},
		{"shell", "OKAY", missing, false, false},
		{"truncated", missing[:len(missing)-1], "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, handled := probeReplies(t, serial, tc.reregister, tc.transport, tc.shell)
			if handled != tc.handled || handled && got.OK() {
				t.Fatalf("got %+v, handled %v", got, handled)
			}
		})
	}
}

func TestBootDeviceMissing(t *testing.T) {
	const serial = "emulator-21000"
	fail := func(s string) string { return fmt.Sprintf("FAIL%04x%s", len(s), s) }
	missing := fail("device '" + serial + "' not found")
	for _, tc := range []struct {
		name, reply string
		missing     bool
	}{
		{"missing", missing, true},
		{"other", fail("device 'emulator-21010' not found"), false},
		{"offline", fail("device offline"), false},
		{"unauthorized", fail("device unauthorized"), false},
		{"truncated", missing[:len(missing)-1], false},
		{"malformed", "FAILxx20", false},
		{"unsupported", fail("unknown host service"), false},
		{"online", "OKAY0006device", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, port := bootReplyServer(t, false, bootReply{"host-serial:" + serial + ":get-state", tc.reply})
			if got := bootDeviceMissing(ctx, port, serial, 5*time.Second); got != tc.missing {
				t.Fatalf("missing=%v, want %v", got, tc.missing)
			}
		})
	}
}

func probeReplies(t *testing.T, serial string, reregister bool, transport, shell string) (Result, bool) {
	t.Helper()
	ctx, port := bootReplyServer(t, shell == "OKAY",
		bootReply{"host:transport:" + serial, transport},
		bootReply{"shell,v2,raw:getprop sys.boot_completed", shell})
	return readBootStatus(ctx, port, serial, 5*time.Second, reregister)
}

type bootReply struct{ service, reply string }

func bootReplyServer(t *testing.T, cancelAfterReply bool, steps ...bootReply) (context.Context, int) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	server := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			server <- err
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		for _, step := range steps {
			got, e := readHexPrefixed(conn)
			if e != nil || got != step.service {
				server <- fmt.Errorf("service %q, want %q: %v", got, step.service, e)
				return
			}
			if _, err = io.WriteString(conn, step.reply); err != nil || step.reply != "OKAY" {
				break
			}
		}
		// The server accepted the shell but never returned an exit frame.
		if cancelAfterReply {
			cancel()
		}
		server <- err
	}()
	t.Cleanup(func() {
		if err := <-server; err != nil {
			t.Error(err)
		}
	})
	return ctx, ln.Addr().(*net.TCPAddr).Port
}
