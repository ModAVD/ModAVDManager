// SPDX-License-Identifier: AGPL-3.0-or-later
package adb

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"modavd/internal/root"
)

func TestRunDaemonRetry(t *testing.T) {
	// adb 37.0.1 writes different diagnostics for shell, push and get-state.
	const shellFailure = "adb.exe: cannot connect to daemon"
	const start = "* daemon not running; starting now at tcp:%d\r\ncould not read ok from ADB Server\r\n* failed to start daemon\r\n"
	for _, tc := range []struct {
		name, command, failure string
		retry, failAgain       bool
	}{
		{"shell", "shell", shellFailure, true, false},
		{"push", "push", "adb: error: failed to get feature set: cannot connect to daemon", true, false},
		{"state", "get-state", "error: cannot connect to daemon", true, false},
		{"once", "shell", shellFailure, true, true},
		{"guest output", "shell", shellFailure, false, false},
		{"user shell", "shell", shellFailure, false, false},
		{"extra output", "shell", shellFailure, false, false},
		{"started", "shell", shellFailure, false, false},
		{"wrong client", "shell", "other: cannot connect to daemon", false, false},
		{"wrong command", "push", shellFailure, false, false},
		{"other port", "shell", shellFailure, false, false},
		{"partial reply", "shell", shellFailure, false, false},
		{"other failure", "shell", "error: device offline", false, false},
		{"stream", "shell", shellFailure, false, false},
		{"raw output", "shell", shellFailure, false, false},
		{"cancel", "shell", shellFailure, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := "OKAY00040029"
			if tc.name == "partial reply" {
				reply = "OKAY000400"
			}
			port := fakeServer(t, reply)
			for tries := 0; port == 5037 || port >= 20000 && port <= 20099; tries++ {
				if tries == 5 {
					t.Skip("no free test port outside the reserved range")
				}
				port = fakeServer(t, reply)
			}
			c, _ := hookClient(t)
			meta := fmt.Sprintf("{\"adbServerPort\":%d}", port)
			if err := os.WriteFile(filepath.Join(c.Root.Dir, root.MetadataFile), []byte(meta), 0600); err != nil {
				t.Fatal(err)
			}
			if c.Root.AdbServerPort() != port {
				t.Fatalf("unsafe test port %d", port)
			}
			opt := RunOptions{Serial: c.Root.Ports().Serial(0), Timeout: 5 * time.Second, Reregister: true}
			args := []string{tc.command}
			switch tc.command {
			case "shell":
				args = append(args, "getprop sys.boot_completed")
			case "push":
				args = append(args, "local file", "/data/local/tmp/test")
			}
			failure := fmt.Sprintf(start, port) + tc.failure
			switch tc.name {
			case "push":
				failure = strings.ReplaceAll(failure, "\r\n", "\r\r\n")
			case "guest output":
				failure = tc.failure
			case "extra output":
				failure = strings.Replace(failure, "* failed", "command output\n* failed", 1)
			case "started":
				failure = strings.Replace(failure, "could not read ok from ADB Server", "* daemon started successfully", 1)
			case "other port":
				failure = fmt.Sprintf(start, port+1) + tc.failure
			case "stream":
				opt.Stdout = io.Discard
				opt.managedShell = true
			case "raw output":
				opt.Raw = true
				opt.managedShell = true
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			var firstDeadline time.Time
			expected := append([]string{"-P", strconv.Itoa(port), "-s", opt.Serial}, args...)
			c.Exec = func(attempt context.Context, argv []string, stdout, stderr io.Writer) int {
				calls++
				if !slices.Equal(argv, expected) {
					t.Fatalf("unexpected command %q", argv)
				}
				deadline, ok := attempt.Deadline()
				if !ok || calls > 1 && !deadline.Equal(firstDeadline) {
					t.Fatalf("deadline changed from %v to %v", firstDeadline, deadline)
				}
				firstDeadline = deadline
				if calls > 1 && !tc.failAgain {
					fmt.Fprint(stdout, "ok")
					return 0
				}
				if opt.Raw {
					fmt.Fprint(stdout, "payload")
				}
				fmt.Fprintln(stderr, failure)
				if tc.name == "cancel" {
					cancel()
				}
				return 1
			}
			var got Result
			if tc.command == "shell" && tc.name != "user shell" && !opt.Raw && opt.Stdout == nil {
				got = c.Shell(ctx, opt.Serial, args[1], opt.Timeout)
			} else {
				got = c.Run(ctx, opt, args...)
			}
			wantCalls := 1
			if tc.retry {
				wantCalls++
			}
			if calls != wantCalls || got.OK() != (tc.retry && !tc.failAgain) || got.OK() && got.Out != "ok" {
				t.Fatalf("calls=%d result=%+v", calls, got)
			}
			if !got.OK() && tc.name != "cancel" && (got.Code != 1 || got.Out != failure) {
				t.Fatalf("lost failure: %+v", got)
			}
		})
	}
}

func TestDaemonAnswers(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		ok          bool
	}{
		{"healthy", "OKAY00040029", true},
		{"protocol error", "FAIL0004oops", false},
		{"non-hex version", "OKAY0004oops", false},
		{"canceled during reply", "OKAY", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, port := bootReplyServer(t, tc.reply == "OKAY", bootReply{"host:version", tc.reply})
			if got := daemonAnswers(ctx, port, time.Now().Add(time.Second)); got != tc.ok {
				t.Fatalf("daemonAnswers = %v, want %v", got, tc.ok)
			}
		})
	}
}
