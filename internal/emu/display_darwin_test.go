//go:build darwin && arm64 && cgo

package emu

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/macos"
	"modavd/internal/root"
)

func TestW2RecoverGrant(t *testing.T) {
	// "lost" means no reply, including the case in which Commit reached
	// the listener. The trace must never contain a second Attach or Revoke.
	for _, tt := range []struct {
		name, phase    string
		fresh          bool
		replies, trace string
		want           error
	}{
		{"normal", "pending", true, "Ready Active", "Attach granted Commit active", nil},
		{"lost attach", "pending", true, "lost Ready Active", "Attach Status granted Commit active", nil},
		{"lost commit", "pending", true, "Ready lost Active", "Attach granted Commit Status active", nil},
		{"both lost", "pending", true, "lost Ready lost Active", "Attach Status granted Commit Status active", nil},
		{"commit did not arrive", "pending", true, "Ready lost Ready lost Active", "Attach granted Commit Status granted Commit Status active", nil},
		{"restart before commit", "pending", false, "Ready Active", "Status granted Commit active", nil},
		{"restart after commit", "granted", false, "Active Active", "Status Activate active", nil},
		{"already active", "active", false, "Active Active", "Status Activate active", nil},
		{"different boot", "granted", false, "stale", "Status", macos.ErrStaleSession},
		{"replaced before commit", "pending", true, "Ready stale", "Attach granted Commit", macos.ErrStaleSession},
		{"wrong signature", "pending", true, "peer", "Attach", macos.ErrDisplayPeer},
		{"unrecorded commit", "pending", true, "Active", "Attach", macos.ErrStaleSession},
		{"phase rollback", "active", false, "Ready", "Status", macos.ErrDisplayControl},
		{"closed during activate", "active", false, "Active stale", "Status Activate", macos.ErrStaleSession},
		{"preparing", "pending", true, "Preparing Ready Active", "Attach Status granted Commit active", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var trace []string
			replies := strings.Fields(tt.replies)
			grant := displayGrant{
				call: func(command string) (string, error) {
					trace = append(trace, command)
					if len(replies) == 0 {
						t.Fatalf("unexpected command %s", command)
					}
					result := replies[0]
					replies = replies[1:]
					switch result {
					case "lost":
						return "", macos.ErrDisplayControl
					case "stale":
						return "", macos.ErrStaleSession
					case "peer":
						return "", macos.ErrDisplayPeer
					}
					return result, nil
				},
				publish: func(stage string) error { trace = append(trace, stage); return nil },
			}
			err := grant.run(t.Context(), tt.fresh, tt.phase, "Activate")
			if !errors.Is(err, tt.want) || !slices.Equal(trace, strings.Fields(tt.trace)) || len(replies) != 0 {
				t.Fatalf("got %v %v", trace, err)
			}
		})
	}
}

func TestW2JournalBeforeCommit(t *testing.T) {
	for _, fail := range []string{"granted", "active", "cancel"} {
		t.Run(fail, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			commits := 0
			g := displayGrant{call: func(command string) (string, error) {
				switch command {
				case "Attach":
					return "Ready", nil
				case "Commit":
					commits++
					return "Active", nil
				default:
					t.Fatalf("unexpected command %s", command)
					return "", nil
				}
			}, publish: func(phase string) error {
				if phase == fail {
					return macos.ErrStaleSession
				}
				if fail == "cancel" {
					cancel()
				}
				return nil
			}}
			if err := g.run(ctx, true, "pending", "Activate"); err == nil || (commits == 1) != (fail == "active") {
				t.Fatalf("got %d commits, %v", commits, err)
			}
		})
	}
}

func TestW2MatchBootAndProcess(t *testing.T) {
	rec := windowRecord{PID: 42, Created: 13, Engine: string(engine.Next), QemuPID: 21, QemuCreated: 11,
		Protocol: 1, State: "active", BootID: "ec5a17f9-73ea-40c4-814c-6aca380d67e5", LaunchID: macos.DisplayID(), WindowSessionID: macos.DisplayID(), GrantRequestID: macos.DisplayID(), Rendezvous: macos.DisplayID()[:16]}
	lease := root.NextLease{QEMU: root.NextProcess{PID: 21, Created: 11}, LaunchID: rec.LaunchID, BootID: rec.BootID}
	if !displayMatches(rec, lease) {
		t.Fatal("valid target")
	}
	for _, change := range []func(*windowRecord){
		func(r *windowRecord) { r.BootID = "ac5a17f9-73ea-40c4-814c-6aca380d67e5" },
		func(r *windowRecord) { r.LaunchID = macos.DisplayID() },
		func(r *windowRecord) { r.QemuCreated++ },
		func(r *windowRecord) { r.QemuPID++ },
		func(r *windowRecord) { r.Protocol++ },
		func(r *windowRecord) { r.State = "unknown" },
		func(r *windowRecord) { r.WindowSessionID = "" },
		func(r *windowRecord) { r.GrantRequestID = "" },
	} {
		other := rec
		change(&other)
		if displayMatches(other, lease) {
			t.Fatal("stale record accepted")
		}
	}
}
