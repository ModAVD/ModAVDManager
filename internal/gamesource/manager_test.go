// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

// The estimate connects to a source only while it runs: Connect refuses one that is off and never launches it,
// while Ready (browsing and the import) still starts one. Both read the instances through the control program,
// which the fake `run` below records, so "nothing was started" is a fact about the commands asked for.

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/errs"
)

const (
	mumuOffDict   = `{"0":{"index":"0","name":"MuMu","is_android_started":false,"is_process_started":false}}`
	mumuReadyDict = `{"0":{"index":"0","name":"MuMu","adb_port":16384,"is_android_started":true,"is_process_started":true,"player_state":"start_finished"}}`
)

// Connect refuses a source that is off, and the only command asked for is the read-only listing: no launch.
func TestConnectRefusesAClosedSourceWithoutLaunching(t *testing.T) {
	var commands []string
	i := installation{kind: "mumu", run: func(_ context.Context, args ...string) ([]byte, error) {
		commands = append(commands, strings.Join(args, " "))
		return []byte(mumuOffDict), nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := i.ready(ctx, Source{Kind: "mumu", Index: 0}, false); errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "没有在运行") {
		t.Fatalf("closed source: err = %v, want not_ready saying it is not running", err)
	}
	if len(commands) != 1 || commands[0] != "info -v all" {
		t.Fatalf("commands asked for a closed source: %q", commands)
	}
}

func TestReadyWithUnknownMuMuState(t *testing.T) {
	i := installation{kind: "mumu", run: func(_ context.Context, args ...string) ([]byte, error) {
		if strings.Join(args, " ") != "info -v all" {
			t.Fatalf("unexpected command %v", args)
		}
		return []byte(`{"index":0,"name":"MuMu"}`), nil
	}}
	_, err := i.ready(t.Context(), Source{Kind: "mumu"}, true)
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "手动") {
		t.Fatalf("expected manual start guidance, got %v", err)
	}
}

func TestReadyAfterSlowLaunch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		owner    *playerUse
		slowPoll bool
	}{
		{"import", &playerUse{}, false},
		{"poll crosses observation deadline", &playerUse{}, true},
		{"ready", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var launched time.Time
				i := installation{kind: "mumu", run: func(ctx context.Context, args ...string) ([]byte, error) {
					switch strings.Join(args, " ") {
					case "control -v 0 launch":
						launched = time.Now()
						return []byte(`{"errcode":0}`), nil
					case "info -v all":
						if tc.slowPoll && !launched.IsZero() && time.Since(launched) < 5*time.Second {
							<-ctx.Done()
							return nil, errs.New(errs.Timeout, "poll timed out")
						}
						if !launched.IsZero() && time.Since(launched) >= 7*time.Second {
							return []byte(mumuReadyDict), nil
						}
						return []byte(mumuOffDict), nil
					default:
						t.Fatalf("unexpected command %v", args)
						return nil, nil
					}
				}}
				p, err := i.waitReady(t.Context(), Source{Kind: "mumu"}, true, tc.owner)
				if err != nil || !p.Ready || p.Port != 16384 {
					t.Fatalf("after %v: port=%d, err=%v", time.Since(launched), p.Port, err)
				}
			})
		})
	}
}

// Ready is the version that starts: an instance that is off is launched once and then waited for, as before.
func TestReadyStillLaunchesAClosedSource(t *testing.T) {
	var commands []string
	i := installation{kind: "mumu", run: func(_ context.Context, args ...string) ([]byte, error) {
		commands = append(commands, strings.Join(args, " "))
		switch args[0] {
		case "control":
			return []byte(`{"errcode":0,"errmsg":""}`), nil
		}
		if len(commands) > 2 { // the listing after the launch: now running and ready
			return []byte(mumuReadyDict), nil
		}
		return []byte(mumuOffDict), nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p, err := i.ready(ctx, Source{Kind: "mumu", Index: 0}, true)
	if err != nil || p.Port != 16384 || !p.Ready {
		t.Fatalf("player = %+v, err = %v", p, err)
	}
	if len(commands) != 3 || commands[0] != "info -v all" || commands[1] != "control -v 0 launch" || commands[2] != "info -v all" {
		t.Fatalf("commands = %q", commands)
	}
}
