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
	}{
		{"boot then disconnect", []string{"mtp/mtp", "offline", "missing", "adb/adb"}, ""},
		{"stable", []string{"adb/adb"}, ""},
		{"new boot", []string{"mtp/mtp", "reboot"}, errs.LaunchFailed},
		{"canceled", []string{"cancel"}, errs.Canceled},
		{"expired", nil, errs.Timeout},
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
				case "cancel":
					cancel()
					fmt.Fprint(out, createProbeBoot+"adb/adb")
				default:
					fmt.Fprint(out, createProbeBoot+reply)
				}
				return 0
			}
			budget := time.Second * 5
			if tc.replies == nil {
				budget = 0
			}
			err := m.waitNextCreateADB(ctx, i, q, budget)
			if (err == nil) != (tc.code == "") || (err != nil && errs.CodeOf(err) != tc.code) || count != len(tc.replies) {
				t.Fatalf("got err=%v after %d probes", err, count)
			}
		})
	}
	if registers != 1 {
		t.Fatalf("register attempts = %d", registers)
	}
	q.Created++
	if err := m.waitNextCreateADB(t.Context(), i, q, time.Second); !errors.Is(err, errBootStopped) {
		t.Fatalf("replaced process: %v", err)
	}
}
