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
	Active struct {
		Launch  string `json:"launch_id"`
		Boot    string `json:"boot_id"`
		Session string `json:"window_session_id"`
	}
	FirstFrameMS int `json:"first_frame_timeout_ms"`
	Events       []struct {
		Op, Session string
		Boot        string `json:"boot_id"`
		MS          int
		Expect      json.RawMessage
	}
	Expected struct {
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
	if trace.replayHeader != manifest.replayHeader || len(trace.Events) != 31 || trace.Active.Launch != "L2" || trace.Active.Boot != "B2" || trace.Active.Session != "W2" {
		t.Fatal("unexpected initial grant or trace")
	}
	return trace
}

// Core owns the frame timeout. Replay the control side of the same timeline
// through the real v1 reader, grant state machine and public error mapping.
func TestWindowV1ControlReplay(t *testing.T) {
	trace := readControlTrace(t)
	lease := root.NextLease{QEMU: root.NextProcess{PID: 21, Created: 11}, LaunchID: macos.DisplayID(), BootID: "ec5a17f9-73ea-40c4-814c-6aca380d67e5"}
	current := window.PendingDisplay(lease)
	current.PID, current.Created, current.State = 42, 13, "active"
	original := current
	active := macos.DisplayTarget{Session: current.WindowSessionID, Launch: current.LaunchID, Boot: current.BootID}
	stale := active
	stale.Session = macos.DisplayID()
	var advances []int
	controls := 0
	for i, event := range trace.Events {
		switch event.Op {
		case "frame", "open_stream", "down", "up":
			continue
		}
		controls++
		var want string
		if err := json.Unmarshal(event.Expect, &want); err != nil {
			t.Fatal(err)
		}
		switch event.Op {
		case "client_eof", "input", "detach":
			target, state, issue := active, "Active", ""
			if event.Session == "W1" {
				target, state, issue = stale, "Rejected", "stale_session"
			} else if event.Session != "" && event.Session != trace.Active.Session {
				t.Fatalf("unknown session at %d", i)
			}
			var calls, writes []string
			grant := window.DisplayGrant{
				Call: func(cmd string) (string, error) {
					calls = append(calls, cmd)
					return macos.ReplayDisplayReply(target, current.GrantRequestID, cmd, state, issue)
				},
				Publish: func(state string) error { writes = append(writes, state); current.State = state; return nil },
			}
			err := grant.Run(t.Context(), false, current.State, "Activate")
			if event.Op == "client_eof" {
				if err != nil || want != "input_enabled" || !slices.Equal(calls, []string{"Status", "Activate"}) || !slices.Equal(writes, []string{"active"}) {
					t.Fatalf("event %d: could not resume W2: %v %v %v", i, calls, writes, err)
				}
			} else {
				failure := window.DisplayFailure(err)
				if err != macos.ErrStaleSession || !slices.Equal(calls, []string{"Status"}) || len(writes) != 0 || errs.CodeOf(failure) != errs.LaunchFailed || errs.DetailsOf(failure)[errs.Reason] != want {
					t.Fatalf("event %d: stale command: %v %v %v", i, calls, writes, err)
				}
			}
		case "advance_ms":
			advances = append(advances, event.MS)
			if want == "frame_timeout" {
				if trace.FirstFrameMS != 2000 || !slices.Equal(advances, []int{1999, 1}) {
					t.Fatal("unexpected frame timeline")
				}
				t.Run("grant survives first frame deadline", func(t *testing.T) {
					checkGrantDeadline(t, active, current.GrantRequestID, advances)
				})
			} else if want != "waiting" {
				t.Fatalf("unexpected frame event %d", i)
			}
		case "boot_changed":
			if event.Boot != "B3" || want != "revoke_input" {
				t.Fatalf("unexpected boot at %d", i)
			}
			lease.BootID = "ac5a17f9-73ea-40c4-814c-6aca380d67e5"
		default:
			t.Fatalf("event %d: unhandled operation %q", i, event.Op)
		}
		if current != original || window.DisplayMatches(current, lease) != (event.Op != "boot_changed") {
			t.Fatalf("event %d: invalid grant state", i)
		}
	}
	if controls != 6 || len(advances) != 2 || string(trace.Expected.InputOwner) != "null" || window.DisplayMatches(current, lease) {
		t.Fatal("incorrect final grant")
	}
}

func checkGrantDeadline(t *testing.T, target macos.DisplayTarget, request string, advances []int) {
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
				return macos.ReplayDisplayReply(target, request, cmd, state, "")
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
