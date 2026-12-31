package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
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

// TestStartsWithoutWindow: an ordinary start runs in the background only where the window program of a display session is
// missing. A game asked for there is refused, not started without its window.
func TestStartsWithoutWindow(t *testing.T) {
	app := "com.example.app/.Main"
	for _, tc := range []struct {
		name     string
		platform root.Platform
		display  bool
		headless bool
	}{
		{"macOS without its window program", root.DarwinPlatform(), false, true},
		{"macOS with its window program", root.DarwinPlatform(), true, false},
		{"Windows", root.WindowsPlatform(), false, false},
		{"Linux desktop", root.LinuxPlatform(), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, _ := engine.ForPlatform(tc.platform, engine.Next)
			headless := startsWithoutWindow(spec.Runtime, tc.display)
			opt, err := startOptions(nil, false, tc.display, headless)
			if err != nil || opt.Headless != tc.headless || opt.Window == tc.headless {
				t.Fatalf("ordinary start: %+v, %v", opt, err)
			}
			if _, err := startOptions(&app, true, tc.display, headless); (err == nil) != tc.display || err != nil && errs.CodeOf(err) != errs.Unsupported {
				t.Fatalf("game: %v", err)
			}
		})
	}
}

type gameStartBackend struct {
	backend
	index int
	opt   emu.StartOptions
}

func (b *gameStartBackend) RootInfo() emu.RootInfo { return emu.RootInfo{} }

func (b *gameStartBackend) Start(_ context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
	b.index, b.opt = i, opt
	return nil, errs.New(errs.Canceled, "test")
}

func TestGameStartHTTP(t *testing.T) {
	const gameRequest = `{"launch":"com.example.app/.Main","game":true}`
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
		{"desktop", gameRequest, desktop},
		{"no display", gameRequest, desktop},
		{"Wayland only", gameRequest, http.StatusUnprocessableEntity},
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
			if tc.name == "Wayland only" {
				t.Setenv("DISPLAY", "")
				t.Setenv("WAYLAND_DISPLAY", "wayland-0")
				if runtime.GOOS == "linux" && HeadlessHost() {
					t.Fatal("a Wayland desktop is not headless")
				}
			}
			b := &gameStartBackend{}
			base, err := root.New(testutil.TempDir(t))
			if err != nil {
				t.Fatal(err)
			}
			s := &server{root: base, mgr: b, hub: newHub(), log: logx.Nop(), jobCtx: t.Context(), newBackend: func(*logx.Logger) backend { return b }}
			if tc.body == gameRequest {
				info := httptest.NewRecorder()
				s.handleInfo(info, httptest.NewRequest(http.MethodGet, "/api/info", nil))
				var data struct {
					GameSessions bool `json:"game_sessions"`
				}
				if info.Code != http.StatusOK || json.Unmarshal(info.Body.Bytes(), &data) != nil || data.GameSessions != (tc.status == http.StatusAccepted) {
					t.Fatalf("unexpected /api/info response %d %s", info.Code, info.Body)
				}
			}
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
			// without a verified window program an ordinary start on macOS runs in the background
			windowed := !root.CurrentPlatform().AppleSilicon() || emu.GameSessionsSupported()
			if b.index != 3 || b.opt.Game != (tc.body == gameRequest) || b.opt.Window != windowed || b.opt.Headless == windowed ||
				b.opt.Launch == nil || b.opt.Launch.String() != "com.example.app/.Main" {
				t.Fatal(b.index, b.opt)
			}
		})
	}
}

func TestShortcutStartsOneJobWithManagerCapabilities(t *testing.T) {
	t.Setenv("DISPLAY", ":1")
	for _, tc := range []struct {
		name           string
		target         string
		sessions, game bool
	}{
		{"ordinary", "", true, false},
		{"headless", "com.example.app", false, false},
		{"window", "com.example.app/.Main", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := root.New(testutil.TempDir(t))
			if err != nil {
				t.Fatal(err)
			}
			b := new(gameStartBackend)
			s := &server{root: base, mgr: b, hub: newHub(), log: logx.Nop(), jobCtx: t.Context(), newBackend: func(*logx.Logger) backend { return b }}
			_, err = s.startShortcut(StartRequest{Index: 3, Launch: tc.target}, tc.sessions)
			if err != nil {
				t.Fatal(err)
			}
			<-s.jobs.list[0].done
			if len(s.jobs.list) != 1 || b.index != 3 || b.opt.Game != tc.game || (b.opt.Launch == nil) != (tc.target == "") ||
				b.opt.Launch != nil && b.opt.Launch.String() != tc.target || tc.game && (!b.opt.Window || b.opt.Headless) {
				t.Fatal(b.index, b.opt)
			}
		})
	}
}
