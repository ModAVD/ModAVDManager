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

func TestStartWindowedGameAliasParity(t *testing.T) {
	t.Setenv("DISPLAY", ":1005")
	if !emu.GameSessionsSupported() {
		t.Fatal("fixture requires the existing Linux window-session capability")
	}
	for _, wait := range []bool{false, true} {
		var baseline string
		for _, alias := range []bool{true, false} {
			name := "start"
			args := []string{"start", "3", "--window", "--launch", "com.example.game/.Main", "--timeout", "60", "--json"}
			if alias {
				name = "play"
				args = []string{"play", "3", "com.example.game/.Main", "--timeout", "60", "--json"}
			}
			if wait {
				args = append(args, "--wait")
			}
			t.Run(name+map[bool]string{false: "", true: "-wait"}[wait], func(t *testing.T) {
				h := &playManager{}
				h.start = func(_ context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
					if i != 3 || !opt.Window || opt.Headless || !opt.Game || opt.WaitGame != wait || opt.Launch == nil || opt.Launch.Package != "com.example.game" || opt.Launch.Activity != ".Main" || opt.Timeout != time.Minute {
						t.Errorf("incorrect start options: %+v", opt)
						return nil, errs.New(errs.LaunchFailed, "missing game presentation")
					}
					r := &game.Result{Window: "drawn"}
					if wait {
						r.End = "exited"
					}
					return &emu.StartResult{App: &emu.AppLaunch{Package: "com.example.game", OK: true}, Game: r}, nil
				}
				code, out := h.run(t, args...)
				if code != 0 || h.calls != 1 {
					t.Fatalf("%v: exit=%d calls=%d %s", args, code, h.calls, out)
				}
				var e struct {
					OK   bool
					Data emu.StartResult
				}
				if json.Unmarshal([]byte(out), &e) != nil || !e.OK || e.Data.Game == nil {
					t.Fatal(out)
				}
				if alias {
					baseline = out
				} else if out != baseline {
					t.Errorf("different JSON alias: %q vs %q", baseline, out)
				}
			})
		}
	}
}

func TestStartWindowedGameFailurePreservesNoLaunch(t *testing.T) {
	t.Setenv("DISPLAY", ":1005")
	for _, args := range [][]string{{"play", "3", "com.example.game", "--json"}, {"start", "3", "--window", "--launch", "com.example.game", "--json"}} {
		h := &playManager{}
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
}

func TestStartWaitValidationAndHeadlessControl(t *testing.T) {
	t.Setenv("DISPLAY", ":1005")
	for _, args := range [][]string{{"start", "3", "--wait", "--json"}, {"start", "3", "--window", "--wait", "--json"}, {"start", "3", "--launch", "com.example.game", "--wait", "--json"}} {
		h := &playManager{}
		code, _ := h.run(t, args...)
		if code != 2 || h.calls != 0 {
			t.Fatalf("%v: exit=%d calls=%d", args, code, h.calls)
		}
	}
	h := &playManager{}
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
	h = &playManager{}
	code, out := h.run(t, "start", "3", "--window", "--launch", "com.example.game", "--wait", "--json")
	if code != 4 || h.calls != 0 || !strings.Contains(out, "unsupported") {
		t.Fatalf("no display wait %d %d %s", code, h.calls, out)
	}
}

func TestStartGeneralHelpKeepsPlayOnlyAsAlias(t *testing.T) {
	t.Setenv("DISPLAY", ":1005")
	h := &playManager{}
	code, out := h.run(t, "help", "--json")
	if code != 0 {
		t.Fatal(out)
	}
	if strings.Contains(out, "\"name\":\"play\"") {
		t.Error("play still listed in general help")
	}
	code, out = h.run(t, "help", "play", "--json")
	if code != 0 || !strings.Contains(out, "start") {
		t.Fatalf("alias help %d %s", code, out)
	}
}
