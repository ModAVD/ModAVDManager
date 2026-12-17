package emu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
)

func TestNextCreatePrivateADB(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	q, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok || !q.Alive() {
		t.Fatal("cannot pin test process")
	}
	withVar(t, &bootPollInterval, time.Millisecond)
	const i = 3
	serial := r.Ports().Serial(i)
	want := []string{"-P", strconv.Itoa(r.AdbServerPort()), "-s", serial, "shell", nextCreateADBProbe}
	registers := 0
	withVar(t, &registerBooted, func(_ context.Context, got *Manager, index int) bool {
		if got != m || index != i {
			t.Fatal("registered another instance")
		}
		registers++
		return true
	})
	for _, tc := range []struct {
		name    string
		replies []string
		code    string
		budget  time.Duration
	}{
		{"boot then disconnect", []string{"mtp/mtp", "offline", "missing", "adb/adb"}, "", time.Minute},
		{"stable", []string{"adb/adb"}, "", time.Minute},
		{"new boot", []string{"mtp/mtp", "reboot"}, errs.LaunchFailed, time.Minute},
		{"canceled", []string{"cancel"}, errs.Canceled, time.Minute},
		{"helper error preserves same-boot identity", []string{"mtp/mtp", "helper error", "reboot"}, errs.LaunchFailed, time.Minute},
		{"one probe at zero budget", []string{"adb/adb"}, "", 0},
		{"one probe at negative budget", []string{"adb/adb"}, "", -time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			count := 0
			m.ADB.Exec = func(_ context.Context, args []string, out, stderr io.Writer) int {
				if !slices.Equal(args, want) || count >= len(tc.replies) {
					t.Fatalf("unexpected operation %q after %d replies", args, count)
				}
				reply := tc.replies[count]
				count++
				switch reply {
				case "offline":
					fmt.Fprintln(stderr, "error: device offline")
					return 1
				case "missing":
					fmt.Fprintf(stderr, "error: device '%s' not found", serial)
					return 1
				case "reboot":
					fmt.Fprint(out, strings.Replace(createProbeBoot, "12345678", "87654321", 1)+"adb/adb")
				case "helper error":
					fmt.Fprintln(stderr, "getprop failed")
					return 1
				case "cancel":
					cancel()
					fmt.Fprint(out, createProbeBoot+"adb/adb")
				default:
					fmt.Fprint(out, createProbeBoot+reply)
				}
				return 0
			}
			beats := 0
			err := m.waitNextCreateADB(ctx, i, q, tc.budget, func(p host.Process) {
				if p.PID != q.PID || p.Created != q.Created {
					t.Fatal("heartbeat named a different process")
				}
				beats++
			})
			if (err == nil) != (tc.code == "") || (err != nil && errs.CodeOf(err) != tc.code) ||
				count != len(tc.replies) || beats != count {
				t.Fatalf("got err=%v after %d probes (%d heartbeats)", err, count, beats)
			}
		})
	}
	if registers != 1 {
		t.Fatalf("register attempts = %d", registers)
	}
	q.Created++ // The same PID no longer identifies the process we launched.
	if err := m.waitNextCreateADB(t.Context(), i, q, time.Second, nil); errs.CodeOf(err) != errs.LaunchFailed {
		t.Fatalf("unrequested exit: %v", err)
	}
	if err := os.MkdirAll(r.AvdHome(), 0700); err != nil {
		t.Fatal(err)
	}
	if !m.recordStoppedQemu(i, q) {
		t.Fatal("could not write a stop record")
	}
	if err := m.waitNextCreateADB(t.Context(), i, q, time.Second, nil); !errors.Is(err, errBootStopped) {
		t.Fatalf("requested stop: %v", err)
	}
	q.Created++
	if err := m.waitNextCreateADB(t.Context(), i, q, time.Second, nil); errs.CodeOf(err) != errs.LaunchFailed {
		t.Fatalf("stop for a different process: %v", err)
	}
}

// The probe's timeout is only a warning; an image need not actually use USB
// ADB. A canceled create is different even if its USB wait ends at once.
func TestNextCreateADBTimeout(t *testing.T) {
	r, _ := portPlanRoot(t)
	q, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok || !q.Alive() {
		t.Fatal("cannot pin test process")
	}
	// Shorten the same cap the production wait uses; no real guests or USB.
	withVar(t, &adbAfterBootWait, 500*time.Millisecond)
	for _, tc := range []struct {
		name, reply string
		canceled    bool
	}{
		{"persistent MTP", createProbeBoot + "mtp/mtp", false},
		{"properties disagree", createProbeBoot + "adb/mtp", false},
		{"probe command error", "getprop failed", false},
		{"parent canceled", createProbeBoot + "mtp/mtp", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			warns := 0
			m := New(r, logx.New(func(level logx.Level, msg string) {
				if level == logx.Warn && strings.Contains(msg, "继续正常初始化") {
					warns++
				}
			}))
			probes := 0
			m.ADB.Exec = func(_ context.Context, _ []string, out, stderr io.Writer) int {
				probes++
				if tc.canceled {
					cancel()
				}
				if tc.reply == "getprop failed" {
					fmt.Fprint(stderr, tc.reply)
					return 1
				}
				fmt.Fprint(out, tc.reply)
				return 0
			}
			err := m.waitNextCreateADB(ctx, 3, q, time.Minute, nil)
			if tc.canceled {
				if errs.CodeOf(err) != errs.Canceled || warns != 0 {
					t.Fatalf("canceled err=%v warnings=%d", err, warns)
				}
			} else if err != nil || warns != 1 {
				t.Fatalf("timeout err=%v warnings=%d", err, warns)
			}
			if probes == 0 {
				t.Fatal("no probe attempted")
			}
		})
	}
}
