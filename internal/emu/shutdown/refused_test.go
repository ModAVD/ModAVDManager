package shutdown

import (
	"errors"
	"testing"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/logx"
)

// A running guest that refuses adb can be neither saved nor shut down: only force, or a guest still being created, ends it.
func TestRunRefusedADB(t *testing.T) {
	const refused = "adb.exe: device unauthorized.\nThis adb server's $ADB_VENDOR_KEYS is not set"
	for _, tc := range []struct {
		name       string
		out        string
		firstSync  bool
		endRefused bool
		force      bool
		method     string
		killed     bool
	}{
		{name: "refused", out: refused, method: "graceful"},
		{name: "refused only after the first sync", out: refused, firstSync: true, method: "sync_kill", killed: true},
		{name: "refused while creating", out: refused, endRefused: true, method: "sync_kill", killed: true},
		{name: "offline", out: "adb.exe: device offline", method: "sync_kill", killed: true},
		{name: "force", out: refused, force: true, method: "force", killed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			killed, syncs := false, 0
			ops := Ops{
				Prepare:  func() (string, string) { return "", "" },
				Home:     func(time.Duration) (bool, string) { return false, tc.out },
				Graceful: func(time.Duration) string { return "refused" },
				Sync: func(time.Duration) (bool, string) {
					syncs++
					if tc.firstSync && syncs == 1 {
						return true, ""
					}
					return false, tc.out
				},
				ConsoleKill: func(time.Duration) error { killed = true; return nil },
				Alive:       func() bool { return !killed },
				ForceKill:   func(time.Duration) error { killed = true; return nil },
			}
			method, _, err := Policy{EndRefused: tc.endRefused}.Run(t.Context(), logx.Nop(), 3, tc.force, time.Now(), ops)
			if method != tc.method || killed != tc.killed || errors.Is(err, contract.ErrADBRefused) == tc.killed || tc.killed && err != nil {
				t.Fatalf("method %q killed %v err %v", method, killed, err)
			}
		})
	}
}
