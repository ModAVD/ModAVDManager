//go:build darwin && arm64 && cgo

package macos_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/displayproto"
	"modavd/internal/emu/window"
	"modavd/internal/errs"
	"modavd/internal/macos"
	"modavd/internal/root"
)

// ModAVD/ModAVD@9d77404da6c85aac025ef840b5484664e48a317a, tests/contracts/window/v1.
// Pin the manifest itself so replacing both the trace and its hash fails.
const windowManifestSHA = "a4a11325814d189d3b68effacf47e4a66c77e05f40fba4bb00c6d7712bb10cf2"

type replayHeader struct {
	Protocol int    `json:"window_protocol"`
	Build    string `json:"engine_build"`
}

type controlTrace struct {
	replayHeader
	Active       macos.DisplayTarget
	FirstFrameMS int `json:"first_frame_timeout_ms"`
	Events       []struct {
		Op, Session string
		Boot        string `json:"boot_id"`
		MS          int
		Expect      json.RawMessage
	}
	Expected struct {
		Timeouts   int
		InputOwner json.RawMessage `json:"input_owner"`
	}
}

func readControlTrace(t *testing.T) controlTrace {
	t.Helper()
	read := func(file, digest string, dest any) {
		t.Helper()
		data, err := os.ReadFile("../emu/window/testdata/protocol/v1/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
			t.Fatalf("%s differs from the reviewed Core fixture", file)
		}
		if err := json.Unmarshal(data, dest); err != nil {
			t.Fatal(err)
		}
	}
	var manifest struct {
		replayHeader
		Fixture string
		SHA     string `json:"fixture_sha256"`
	}
	read("manifest.json", windowManifestSHA, &manifest)
	if manifest.Fixture != "replay.json" || manifest.Protocol != displayproto.Version || manifest.Build != root.StockPreviewBuild {
		t.Fatal("incompatible window profile")
	}
	var trace controlTrace
	read(manifest.Fixture, manifest.SHA, &trace)
	if trace.replayHeader != manifest.replayHeader || trace.FirstFrameMS != 2000 ||
		trace.Active.Launch == "" || trace.Active.Boot == "" || trace.Active.Session == "" {
		t.Fatal("unexpected initial grant or trace")
	}
	return trace
}

// Core owns frames and touch projection. Manager replays the control
// events and checks the same holder throughout the frame timeline.
func TestWindowV1ControlReplay(t *testing.T) {
	trace := readControlTrace(t)
	// The fixture uses symbolic IDs. Give the active holder a real lease
	// and keep a stable wire ID for each symbolic session.
	lease := root.NextLease{QEMU: root.NextProcess{PID: 21, Created: 11}, LaunchID: macos.DisplayID(), BootID: "ec5a17f9-73ea-40c4-814c-6aca380d67e5"}
	current := window.PendingDisplay(lease)
	current.PID, current.Created, current.State = 42, 13, "active"
	active := macos.DisplayTarget{Session: current.WindowSessionID, Launch: current.LaunchID, Boot: current.BootID}
	sessions := map[string]string{trace.Active.Session: active.Session}
	boot := trace.Active.Boot
	var advances []int
	elapsed, timeouts := 0, 0
	seen := map[string]bool{}
	for i, event := range trace.Events {
		switch event.Op {
		case "frame", "down", "up":
			continue
		case "open_stream":
			advances, elapsed = nil, 0
			continue
		}
		var want string
		if err := json.Unmarshal(event.Expect, &want); err != nil {
			t.Fatal(err)
		}
		seen[event.Op] = true
		switch event.Op {
		case "client_eof":
			if want != "input_enabled" {
				t.Fatalf("event %d: unexpected EOF outcome %q", i, want)
			}
			t.Run(event.Op, func(t *testing.T) {
				checkLostReply(t, active, current.GrantRequestID)
			})
		case "input", "detach":
			if event.Session == "" || event.Session == trace.Active.Session {
				t.Fatalf("event %d: expected a different holder", i)
			}
			if sessions[event.Session] == "" {
				sessions[event.Session] = macos.DisplayID()
			}
			previous := active
			previous.Session = sessions[event.Session]
			t.Run(event.Op, func(t *testing.T) {
				checkStaleControl(t, event.Op, previous, active, current.GrantRequestID, want)
			})
		case "advance_ms":
			elapsed += event.MS
			advances = append(advances, event.MS)
			switch {
			case want == "waiting" && elapsed < trace.FirstFrameMS:
			case want == "frame_timeout" && elapsed == trace.FirstFrameMS:
				timeouts++
				t.Run("grant survives first frame deadline", func(t *testing.T) {
					checkGrantDeadline(t, advances)
				})
			default:
				t.Fatalf("event %d: unexpected frame deadline at %d ms", i, elapsed)
			}
		case "boot_changed":
			if event.Boot == "" || event.Boot == boot || want != "revoke_input" {
				t.Fatalf("unexpected boot at %d", i)
			}
			boot = event.Boot
			lease.BootID = "ac5a17f9-73ea-40c4-814c-6aca380d67e5"
		default:
			t.Fatalf("event %d: unhandled operation %q", i, event.Op)
		}
		if window.DisplayMatches(current, lease) != (boot == trace.Active.Boot) {
			t.Fatalf("event %d: invalid grant state", i)
		}
	}
	for _, op := range []string{"client_eof", "input", "detach", "advance_ms", "boot_changed"} {
		if !seen[op] {
			t.Errorf("fixture missing %s coverage", op)
		}
	}
	if timeouts == 0 || timeouts != trace.Expected.Timeouts || string(trace.Expected.InputOwner) != "null" || window.DisplayMatches(current, lease) {
		t.Fatal("incorrect final grant or timeout count")
	}
}

func checkLostReply(t *testing.T, active macos.DisplayTarget, request string) {
	peer := macos.NewReplayPeer(t, active, request)
	var calls, writes []string
	grant := window.DisplayGrant{
		Call: func(cmd string) (string, error) {
			calls = append(calls, cmd)
			if len(calls) == 1 {
				state, err := peer(active, cmd, macos.LostReply)
				if state != "" || err != macos.ErrDisplayControl {
					t.Fatalf("expected EOF from reply reader, got %q, %v", state, err)
				}
				return state, err
			}
			return peer(active, cmd, macos.NormalReply)
		},
		Publish: func(state string) error { writes = append(writes, state); return nil },
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := grant.Run(ctx, false, "active", "Activate")
	if err != nil || !slices.Equal(calls, []string{"Status", "Status", "Activate"}) || !slices.Equal(writes, []string{"active"}) {
		t.Fatalf("lost reply recovery: %v %v %v", calls, writes, err)
	}
}

func checkStaleControl(t *testing.T, op string, previous, active macos.DisplayTarget, request, want string) {
	peer := macos.NewReplayPeer(t, active, request)
	// A successful reply from the new holder and an explicit rejection
	// echoing the old request must independently map to stale_session.
	for _, fault := range []macos.ReplayFault{macos.OtherSessionReply, macos.NormalReply} {
		var err error
		if op == "detach" {
			_, err = peer(previous, "Detach", fault)
		} else {
			// Core handles touch input. A stale Manager cannot restore input
			// by activating a different holder after the status check.
			g := window.DisplayGrant{
				Call: func(cmd string) (string, error) {
					if cmd != "Status" {
						t.Fatalf("unexpected command after stale status: %s", cmd)
					}
					return peer(previous, cmd, fault)
				},
				Publish: func(string) error { t.Fatal("republished stale grant"); return nil },
			}
			err = g.Run(t.Context(), false, "active", "Activate")
		}
		failure := window.DisplayFailure(err)
		if err != macos.ErrStaleSession || errs.CodeOf(failure) != errs.LaunchFailed || errs.DetailsOf(failure)[errs.Reason] != want {
			t.Fatalf("%s fault %d: %v, %v", op, fault, err, failure)
		}
	}
	if state, err := peer(active, "Status", macos.NormalReply); err != nil || state != "Active" {
		t.Fatalf("current holder lost after %s: %q, %v", op, state, err)
	}
}

func checkGrantDeadline(t *testing.T, advances []int) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		ready := make(chan struct{})
		var calls, writes []string
		g := window.DisplayGrant{
			Call: func(cmd string) (string, error) {
				calls = append(calls, cmd)
				state := "Preparing"
				select {
				case <-ready:
					state = "Active"
				default:
				}
				return state, nil
			},
			Publish: func(value string) error { writes = append(writes, value); return nil },
		}
		done := make(chan error, 1)
		go func() { done <- g.Run(ctx, false, "active", "Activate") }()
		synctest.Wait()
		for _, ms := range advances {
			time.Sleep(time.Duration(ms) * time.Millisecond)
			synctest.Wait()
			select {
			case err := <-done:
				t.Fatalf("control ended at the display boundary: %v", err)
			default:
			}
			if err := ctx.Err(); err != nil {
				t.Fatalf("control context ended early: %v", err)
			}
		}
		// Only the peer's next Active reply can finish the operation.
		close(ready)
		if err := <-done; err != nil || ctx.Err() != nil || !slices.Equal(writes, []string{"active"}) || len(calls) < 3 || calls[len(calls)-1] != "Activate" {
			t.Fatalf("resume: %v %v %v", err, calls, writes)
		}
		for _, cmd := range calls[:len(calls)-1] {
			if cmd != "Status" {
				t.Fatalf("unexpected command %q", cmd)
			}
		}
	})
}
