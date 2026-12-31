//go:build linux && amd64

package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/emu/game"
	"modavd/internal/errs"
)

func TestStartWindowedGameOnLinux(t *testing.T) {
	t.Setenv("DISPLAY", ":1005")
	if !emu.GameSessionsSupported() {
		t.Fatal("fixture requires the existing Linux window-session capability")
	}
	for _, wait := range []bool{false, true} {
		args := []string{"start", "3", "--window", "--launch", "com.example.game/.Main", "--timeout", "60", "--json"}
		end := ""
		if wait {
			args = append(args, "--wait")
			end = "exited"
		}
		h := &gameStartStub{start: func(_ context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
			if i != 3 || !opt.Window || opt.Headless || !opt.Game || opt.WaitGame != wait || opt.Launch == nil ||
				opt.Launch.Package != "com.example.game" || opt.Launch.Activity != ".Main" || opt.Timeout != time.Minute {
				t.Fatalf("incorrect start options: %+v", opt)
			}
			return &emu.StartResult{
				App:  &emu.AppLaunch{Package: "com.example.game", OK: true},
				Game: &game.Result{Window: "drawn", End: end},
			}, nil
		}}
		code, out := h.run(t, args...)
		var e struct {
			OK   bool
			Data emu.StartResult
		}
		if code != 0 || h.calls != 1 || json.Unmarshal([]byte(out), &e) != nil || !e.OK ||
			e.Data.Game == nil || e.Data.Game.Window != "drawn" || e.Data.Game.End != end {
			t.Fatalf("%v: exit=%d calls=%d %s", args, code, h.calls, out)
		}
	}
}

func TestStartWindowedGameFailurePreservesNoLaunch(t *testing.T) {
	t.Setenv("DISPLAY", ":1005")
	args := []string{"start", "3", "--window", "--launch", "com.example.game", "--json"}
	h := &gameStartStub{}
	h.start = func(_ context.Context, _ int, opt emu.StartOptions) (*emu.StartResult, error) {
		if opt.Game {
			return nil, errs.New(errs.LaunchFailed, "fixture: window unavailable")
		}
		// The non-game path lacks the presentation gate, so this would open the app.
		return &emu.StartResult{App: &emu.AppLaunch{Package: "com.example.game", OK: true}}, nil
	}
	code, out := h.run(t, args...)
	if code != 7 || h.calls != 1 || !strings.Contains(out, "launch_failed") {
		t.Errorf("%v: exit=%d calls=%d %s", args, code, h.calls, out)
	}
}

func TestStartWaitValidationAndHeadlessControl(t *testing.T) {
	t.Setenv("DISPLAY", ":1005")
	for _, args := range [][]string{{"start", "3", "--wait", "--json"}, {"start", "3", "--window", "--wait", "--json"}, {"start", "3", "--launch", "com.example.game", "--wait", "--json"}} {
		h := &gameStartStub{}
		code, _ := h.run(t, args...)
		if code != 2 || h.calls != 0 {
			t.Fatalf("%v: exit=%d calls=%d", args, code, h.calls)
		}
	}
	h := &gameStartStub{}
	h.start = func(_ context.Context, _ int, opt emu.StartOptions) (*emu.StartResult, error) {
		if opt.Window || opt.Game || opt.WaitGame || opt.Launch == nil {
			t.Fatalf("ordinary launch changed %+v", opt)
		}
		return &emu.StartResult{App: &emu.AppLaunch{Package: "com.example.game", OK: true}}, nil
	}
	if code, out := h.run(t, "start", "3", "--headless", "--launch", "com.example.game", "--json"); code != 0 || h.calls != 1 {
		t.Fatalf("headless control %d %d %s", code, h.calls, out)
	}
	t.Setenv("DISPLAY", "")
	h = &gameStartStub{}
	code, out := h.run(t, "start", "3", "--window", "--launch", "com.example.game", "--wait", "--json")
	if code != 4 || h.calls != 0 || !strings.Contains(out, "unsupported") {
		t.Fatalf("no display wait %d %d %s", code, h.calls, out)
	}
}
