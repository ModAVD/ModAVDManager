package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/logx"
)

func TestGameStartOptions(t *testing.T) {
	app, bad := "com.example.app/.Main", "bad;exit"
	for _, tc := range []struct {
		name                      string
		launch                    *string
		game, supported, headless bool
		code                      string
	}{
		{"desktop", &app, true, true, false, ""},
		{"no display", &app, true, true, true, errs.Unsupported},
		{"unsupported", &app, true, false, false, errs.Unsupported},
		{"missing target", nil, true, true, false, errs.InvalidArgument},
		{"bad target", &bad, true, false, false, errs.InvalidArgument},
		{"ordinary headless", nil, false, false, true, ""},
		{"ordinary desktop", &app, false, false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opt, err := startOptions(tc.launch, tc.game, tc.supported, tc.headless)
			if tc.code != "" {
				if err == nil || errs.CodeOf(err) != tc.code {
					t.Fatalf("got %v, want %s", err, tc.code)
				}
				return
			}
			if err != nil || opt.Game != tc.game || opt.Window == tc.headless || opt.Headless != tc.headless ||
				(opt.Launch == nil) != (tc.launch == nil) || opt.Launch != nil && opt.Launch.String() != *tc.launch {
				t.Fatal(opt, err)
			}
		})
	}
}

type gameStartBackend struct {
	backend
	index int
	opt   emu.StartOptions
}

func (b *gameStartBackend) Start(_ context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
	b.index, b.opt = i, opt
	return nil, errs.New(errs.Canceled, "test")
}

func TestGameStartHTTP(t *testing.T) {
	const play = `{"launch":"com.example.app/.Main","game":true}`
	desktop := http.StatusAccepted
	t.Setenv("DISPLAY", ":1")
	if !emu.GameSessionsSupported() {
		desktop = http.StatusUnprocessableEntity
	}
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"missing target", `{"game":true}`, http.StatusBadRequest},
		{"invalid target", `{"launch":"bad;exit","game":true}`, http.StatusBadRequest},
		{"ordinary", `{"launch":"com.example.app/.Main"}`, http.StatusAccepted},
		{"desktop", play, desktop},
		{"no display", play, desktop},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("WAYLAND_DISPLAY", "")
			t.Setenv("DISPLAY", ":1")
			if tc.name == "no display" {
				t.Setenv("DISPLAY", "")
				if runtime.GOOS == "linux" {
					tc.status = http.StatusUnprocessableEntity
				}
			}
			b := &gameStartBackend{}
			s := &server{hub: newHub(), log: logx.Nop(), jobCtx: t.Context(), newBackend: func(*logx.Logger) backend { return b }}
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/api/instances/3/start", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.SetPathValue("i", "3")
			s.handleStart(w, r)
			if w.Code != tc.status {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body, tc.status)
			}
			if tc.status != http.StatusAccepted {
				if len(s.jobs.list) != 0 {
					t.Fatal("rejected request started a job")
				}
				return
			}
			<-s.jobs.list[0].done
			if b.index != 3 || b.opt.Game != (tc.body == play) || !b.opt.Window || b.opt.Headless ||
				b.opt.Launch == nil || b.opt.Launch.String() != "com.example.app/.Main" {
				t.Fatal(b.index, b.opt)
			}
		})
	}
}

type gameCLI struct {
	backend
	args []string
}

func (c *gameCLI) runCLIJSON(_ context.Context, args []string, _ func(emu.Progress), _ any) error {
	c.args = args
	return nil
}

func TestGameCLIBackendUsesPlay(t *testing.T) {
	c := new(gameCLI)
	opt := emu.StartOptions{Game: true, WaitGame: true, Window: true, Timeout: 1500000000, Launch: &emu.AppTarget{Package: "com.example.game", Activity: ".Main"}}
	_, err := startWithSession(t.Context(), c, 2, opt)
	if err != nil || strings.Join(c.args, " ") != "play 2 com.example.game/.Main --wait --timeout=2" {
		t.Fatal(c.args, err)
	}
}
