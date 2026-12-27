//go:build darwin && arm64 && cgo

package window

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
		Timeouts   int
	}
}

func readControlTrace(t *testing.T) controlTrace {
	t.Helper()
	read := func(file, digest string, dest any) {
		t.Helper()
		data, err := os.ReadFile("testdata/protocol/v1/" + file)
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

// Core replays frames, geometry and contacts. Here the peer is scripted.
// A display timeout must not expire the Manager operation or revoke W2.
func TestWindowV1ControlReplay(t *testing.T) {
	trace := readControlTrace(t)
	synctest.Test(t, func(t *testing.T) {
		lease := root.NextLease{QEMU: root.NextProcess{PID: 21, Created: 11}, LaunchID: macos.DisplayID(), BootID: "ec5a17f9-73ea-40c4-814c-6aca380d67e5"}
		current := PendingDisplay(lease)
		current.PID, current.Created, current.State = 42, 13, "active"
		original := current
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		start := time.Now()
		timeouts, controls := 0, 0
		for i, event := range trace.Events {
			var result string
			switch event.Op {
			case "frame", "open_stream", "down", "up":
				continue
			case "client_eof", "input", "detach":
				var calls []string
				writes := 0
				grant := DisplayGrant{
					Call: func(command string) (string, error) {
						calls = append(calls, command)
						if event.Session != "" && event.Session != trace.Active.Session {
							return "", macos.ErrStaleSession
						}
						return "Active", nil
					},
					Publish: func(state string) error { writes++; current.State = state; return nil },
				}
				err := grant.Run(ctx, false, current.State, "Activate")
				if event.Op == "client_eof" {
					if err != nil || !slices.Equal(calls, []string{"Status", "Activate"}) || writes != 1 {
						t.Fatalf("event %d: could not resume W2: %v %v", i, calls, err)
					}
					result = "input_enabled"
				} else {
					failure := DisplayFailure(err)
					if event.Session != "W1" || !slices.Equal(calls, []string{"Status"}) || writes != 0 || errs.CodeOf(failure) != errs.LaunchFailed {
						t.Fatalf("event %d: stale command changed the grant: %v %v", i, calls, err)
					}
					result = errs.DetailsOf(failure)[errs.Reason]
				}
			case "advance_ms":
				time.Sleep(time.Duration(event.MS) * time.Millisecond)
				result = "waiting"
				if time.Since(start) >= time.Duration(trace.FirstFrameMS)*time.Millisecond {
					timeouts++
					result = "frame_timeout"
				}
			case "boot_changed":
				if event.Boot != "B3" {
					t.Fatalf("unexpected boot at event %d", i)
				}
				lease.BootID = "ac5a17f9-73ea-40c4-814c-6aca380d67e5"
				if !DisplayMatches(current, lease) {
					result = "revoke_input"
				}
			default:
				t.Fatalf("event %d: unhandled operation %q", i, event.Op)
			}
			controls++
			var want string
			if json.Unmarshal(event.Expect, &want) != nil || result != want || current != original || ctx.Err() != nil || (event.Op != "boot_changed" && !DisplayMatches(current, lease)) {
				t.Fatalf("event %d %s: got %q, want %s or holder changed", i, event.Op, result, event.Expect)
			}
		}
		if controls != 6 || timeouts != trace.Expected.Timeouts || string(trace.Expected.InputOwner) != "null" || DisplayMatches(current, lease) {
			t.Fatal("incorrect final grant or timeout count")
		}
	})
}
