//go:build darwin && arm64 && cgo

package window

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/displayproto"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/macos"
	"modavd/internal/root"
	"modavd/internal/windowrec"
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
			grant := DisplayGrant{
				Call: func(command string) (string, error) {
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
				Publish: func(stage string) error { trace = append(trace, stage); return nil },
			}
			err := grant.Run(t.Context(), tt.fresh, tt.phase, "Activate")
			if !errors.Is(err, tt.want) || !slices.Equal(trace, strings.Fields(tt.trace)) || len(replies) != 0 {
				t.Fatalf("got %v %v", trace, err)
			}
		})
	}
}

func TestW2PreparingDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, timeout := range []time.Duration{time.Second, 5 * time.Second} {
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			attaches, polls, commits := 0, 0, 0
			g := DisplayGrant{
				Call: func(command string) (string, error) {
					switch command {
					case "Attach":
						attaches++
					case "Status":
						polls++
						if polls == 30 {
							return "Ready", nil
						}
					case "Commit":
						commits++
						return "Active", nil
					default:
						t.Fatalf("unexpected %s", command)
					}
					return "Preparing", nil
				},
				Publish: func(string) error { return nil },
			}
			err := g.Run(ctx, true, "pending", "Activate")
			cancel()
			if attaches != 1 || polls == 0 {
				t.Fatalf("Attach=%d, Status=%d", attaches, polls)
			}
			if timeout == time.Second {
				if !errors.Is(err, context.DeadlineExceeded) || errs.CodeOf(DisplayFailure(err)) != errs.Timeout || commits != 0 {
					t.Fatalf("expired grant: %v, commits=%d", err, commits)
				}
			} else if err != nil || polls != 30 || commits != 1 {
				t.Fatalf("slow first frame: %v, polls=%d, commits=%d", err, polls, commits)
			}
		}
	})
}

func TestW2WindowFailure(t *testing.T) {
	for _, tc := range []struct {
		cause error
		code  string
	}{
		{context.DeadlineExceeded, errs.Timeout},
		{context.Canceled, errs.Canceled},
		{macos.ErrDisplayPeer, errs.LaunchFailed},
	} {
		err := DisplayFailure(errors.Join(errors.New("private detail"), tc.cause))
		if errs.CodeOf(err) != tc.code || strings.Contains(err.Error(), "private detail") {
			t.Fatalf("got %v, want %s without private details", err, tc.code)
		}
	}
}

func TestW2JournalBeforeCommit(t *testing.T) {
	for _, fail := range []string{"granted", "active", "cancel"} {
		t.Run(fail, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			commits := 0
			g := DisplayGrant{Call: func(command string) (string, error) {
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
			}, Publish: func(phase string) error {
				if phase == fail {
					return macos.ErrStaleSession
				}
				if fail == "cancel" {
					cancel()
				}
				return nil
			}}
			if err := g.Run(ctx, true, "pending", "Activate"); err == nil || (commits == 1) != (fail == "active") {
				t.Fatalf("got %d commits, %v", commits, err)
			}
		})
	}
}

func TestW2MatchBootAndProcess(t *testing.T) {
	lease := root.NextLease{QEMU: root.NextProcess{PID: 21, Created: 11}, LaunchID: macos.DisplayID(), BootID: "ec5a17f9-73ea-40c4-814c-6aca380d67e5"}
	rec := PendingDisplay(lease)
	if rec.Engine != string(engine.Next) || rec.Protocol != 1 || rec.State != "pending" ||
		!displayproto.ValidID(rec.GrantRequestID) || !displayproto.ValidID(rec.WindowSessionID) ||
		!displayproto.ValidRendezvous(rec.Rendezvous) || DisplayMatches(rec, lease) {
		t.Fatal("invalid reservation before process launch")
	}
	rec.PID, rec.Created = 42, 13
	if !DisplayMatches(rec, lease) {
		t.Fatal("valid pending target")
	}
	rec.State = "active"
	if !DisplayMatches(rec, lease) {
		t.Fatal("valid target")
	}
	for _, change := range []func(*windowrec.Record){
		func(r *windowrec.Record) { r.BootID = "ac5a17f9-73ea-40c4-814c-6aca380d67e5" },
		func(r *windowrec.Record) { r.LaunchID = macos.DisplayID() },
		func(r *windowrec.Record) { r.QemuCreated++ },
		func(r *windowrec.Record) { r.QemuPID++ },
		func(r *windowrec.Record) { r.Protocol++ },
		func(r *windowrec.Record) { r.State = "unknown" },
		func(r *windowrec.Record) { r.WindowSessionID = "" },
		func(r *windowrec.Record) { r.GrantRequestID = "" },
	} {
		other := rec
		change(&other)
		if DisplayMatches(other, lease) {
			t.Fatal("stale record accepted")
		}
	}
}
