package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/posix/game"
)

func TestPlayUsesOneWindowedStart(t *testing.T) {
	h := newHarness()
	const pkg = "com.example.game"
	h.fake.start = func(_ context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
		if i != 3 || !opt.Window || opt.Headless || !opt.Game || !opt.WaitGame || opt.Launch == nil ||
			opt.Launch.Package != pkg || opt.Launch.Activity != ".Main" || opt.Timeout != time.Minute {
			t.Fatalf("play options: %+v", opt)
		}
		return &emu.StartResult{Instance: sampleInstance(i), App: &emu.AppLaunch{OK: true, Package: pkg}, Game: &game.Result{Window: "drawn", End: "exited"}}, nil
	}
	r := h.run(t, nil, "play", "3", pkg+"/.Main", "--timeout", "60", "--wait", "--json")
	var env struct {
		OK   bool
		Data emu.StartResult
	}
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &env) != nil || !env.OK || env.Data.Game == nil || env.Data.Game.End != "exited" {
		t.Fatalf("play exit %d: %s %s", r.code, r.stdout, r.stderr)
	}
	if calls := h.fake.callList(); len(calls) != 1 || calls[0] != "start 3" {
		t.Fatalf("extra effects: %v", calls)
	}
}

func TestGameObservationExitCodes(t *testing.T) {
	for _, tc := range []struct {
		end  string
		want int
	}{{"", 0}, {"exited", 0}, {"stopped", 0}, {"rebooted", 0}, {"disconnected", 6}, {"canceled", 8}} {
		r := &emu.StartResult{App: &emu.AppLaunch{OK: true}, Game: &game.Result{Window: "timeout", End: tc.end}}
		if code := exitStart(r, false); code != tc.want {
			t.Fatalf("%s: exit %d, want %d", tc.end, code, tc.want)
		}
	}
	if code := exitStart(&emu.StartResult{App: &emu.AppLaunch{Code: "app_not_installed"}}, false); code != 3 {
		t.Fatalf("missing app exit = %d", code)
	}
}
func TestPlayRejectsBadTargetAndMode(t *testing.T) {
	for _, args := range [][]string{{"play", "3", "com.a;exit"}, {"play", "3", "com.a", "--headless"}, {"play", "3", "com.a", "--timeout", "0"}, {"play", "3"}} {
		h := newHarness()
		r := h.run(t, nil, args...)
		if r.code != 2 || len(h.fake.callList()) > 0 {
			t.Fatalf("%v: %d %v", args, r.code, h.fake.callList())
		}
	}
	h := newHarness()
	r := h.run(t, nil, "play", "--help")
	if r.code != 0 || !strings.Contains(r.stdout, "--wait") {
		t.Fatal(r.stdout, r.stderr)
	}
}
