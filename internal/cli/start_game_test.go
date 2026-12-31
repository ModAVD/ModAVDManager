package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/emu/game"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/testutil"
)

// Exercise game installation and launch on every host without an emulator or display.
type gameStartStub struct {
	manager
	start func(context.Context, int, emu.StartOptions) (*emu.StartResult, error)
	calls int
}

func (*gameStartStub) Wait(time.Duration) {}

func (m *gameStartStub) InstallNewAPK(_ context.Context, i int, path, pkg string) (*emu.InstallResult, error) {
	m.calls++
	return &emu.InstallResult{Index: i, APK: path, Package: pkg, Output: "Success"}, nil
}

func (m *gameStartStub) Start(ctx context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
	m.calls++
	return m.start(ctx, i, opt)
}

func (m *gameStartStub) run(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, stderr bytes.Buffer
	code := run(t.Context(), args, strings.NewReader(""), &out, &stderr, deps{
		newManager: func(string, *logx.Logger) (manager, error) { return m, nil },
	})
	if stderr.Len() > 0 {
		t.Log(stderr.String())
	}
	return code, out.String()
}

func TestInstallNewPackageCLI(t *testing.T) {
	const pkg = "com.example.game"
	h := &gameStartStub{}
	code, stdout := h.run(t, "--json", "install", "2", "game file.apk", "--new-package", pkg)
	var reply struct {
		OK   bool
		Data emu.InstallResult
	}
	if code != 0 || h.calls != 1 || json.Unmarshal([]byte(stdout), &reply) != nil || !reply.OK || reply.Data.Package != pkg ||
		reply.Data.Index != 2 || !filepath.IsAbs(reply.Data.APK) || filepath.Base(reply.Data.APK) != "game file.apk" {
		t.Fatalf("install exit %d, calls %d: %s", code, h.calls, stdout)
	}
}

// setGameSessions replaces what this computer says about game sessions.
func setGameSessions(t *testing.T, on bool) {
	old := gameSessionsSupported
	gameSessionsSupported = func() bool { return on }
	t.Cleanup(func() { gameSessionsSupported = old })
}

// Windowed starts must report game state and the appropriate exit code (ModAVD/ModAVD#1005).
func TestStartWindowedGameResult(t *testing.T) {
	setGameSessions(t, true)
	const pkg = "com.example.game"
	opened := &emu.AppLaunch{OK: true, Package: pkg, State: "launched"}
	for _, tc := range []struct {
		name   string
		result *emu.StartResult
		err    error
		code   int
	}{
		{"drawn", &emu.StartResult{App: opened, Game: &game.Result{Window: "drawn"}}, nil, 0},
		{"exited", &emu.StartResult{App: opened, Game: &game.Result{Window: "drawn", End: "exited"}}, nil, 0},
		{"interrupted", &emu.StartResult{App: opened, Game: &game.Result{Window: "unavailable", End: "rebooted", Interrupted: true}}, nil, 7},
		{"disconnected", &emu.StartResult{App: opened, Game: &game.Result{Window: "timeout", End: "disconnected"}}, nil, 6},
		{"canceled", &emu.StartResult{App: opened, Game: &game.Result{Window: "drawn", End: "canceled"}}, nil, 8},
		{"not installed", &emu.StartResult{App: &emu.AppLaunch{Package: pkg, Code: errs.AppNotInstalled}}, nil, 3},
		{"no window", nil, errs.New(errs.LaunchFailed, "no window"), 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wait := tc.result != nil && tc.result.Game != nil && tc.result.Game.End != ""
			args := []string{"start", "3", "--window", "--launch", pkg + "/.Main", "--timeout", "60", "--json"}
			if wait {
				args = append(args, "--wait")
			}
			h := &gameStartStub{start: func(_ context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
				if i != 3 || !opt.Game || !opt.Window || opt.Headless || opt.WaitGame != wait || opt.Launch == nil ||
					opt.Launch.Package != pkg || opt.Launch.Activity != ".Main" || opt.Timeout != time.Minute {
					t.Fatalf("start %d: %+v", i, opt)
				}
				return tc.result, tc.err
			}}
			code, out := h.run(t, args...)
			if code != tc.code || h.calls != 1 {
				t.Fatalf("exit %d, calls %d: %s", code, h.calls, out)
			}
			var reply struct {
				OK    bool
				Data  emu.StartResult
				Error struct{ Code string }
			}
			if err := json.Unmarshal([]byte(out), &reply); err != nil {
				t.Fatal(err)
			}
			if tc.err != nil {
				if reply.OK || reply.Error.Code != "launch_failed" || reply.Data.App != nil {
					t.Errorf("unexpected launch after window failure: %s", out)
				}
				return
			}
			if !reply.OK || !reflect.DeepEqual(reply.Data.Game, tc.result.Game) || !reflect.DeepEqual(reply.Data.App, tc.result.App) {
				t.Errorf("wrong launch result: %s", out)
			}
		})
	}
}

// Without game sessions (Windows), and without a window anywhere, start --launch stays an ordinary start.
func TestStartLaunchWithoutGameSession(t *testing.T) {
	for _, tc := range []struct {
		sessions bool
		args     []string
		window   bool
	}{
		{false, []string{"--window", "--launch", "com.example.game"}, true},
		{true, []string{"--launch", "com.example.game"}, false},
		{true, []string{"--headless", "--launch", "com.example.game"}, false},
	} {
		setGameSessions(t, tc.sessions)
		h := &gameStartStub{start: func(_ context.Context, _ int, opt emu.StartOptions) (*emu.StartResult, error) {
			if opt.Game || opt.WaitGame || opt.Window != tc.window || opt.Launch == nil {
				t.Errorf("%v: %+v", tc.args, opt)
			}
			return &emu.StartResult{App: &emu.AppLaunch{OK: true}}, nil
		}}
		if code, out := h.run(t, append([]string{"start", "3"}, tc.args...)...); code != 0 || h.calls != 1 {
			t.Errorf("%v: exit %d, %d starts, %s", tc.args, code, h.calls, out)
		}
	}
}

func TestWaitNeedsWindowAndLaunch(t *testing.T) {
	for _, sessions := range []bool{true, false} {
		setGameSessions(t, sessions)
		for _, args := range [][]string{{}, {"--window"}, {"--launch", "com.example.game"}, {"--headless", "--launch", "com.example.game"}} {
			h := &gameStartStub{}
			code, out := h.run(t, append([]string{"start", "3", "--wait", "--json"}, args...)...)
			if code != 2 || h.calls != 0 || !strings.Contains(out, `"code":"usage"`) || !strings.Contains(out, "--wait") {
				t.Errorf("%v: exit %d, %d starts, %s", args, code, h.calls, out)
			}
		}
	}
}

// The real manager refuses the wait before it looks at the instance, so there is none here.
func TestWaitWithoutGameSessionsIsUnsupported(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("MODAVD_NEXT_DISPLAY", "")
	args := []string{"--root", testutil.TempDir(t), "--json", "start", "3", "--window", "--launch", "com.example.game", "--wait"}
	var out, log bytes.Buffer
	code := run(t.Context(), args, strings.NewReader(""), &out, &log, defaultDeps())
	if code != 4 || !strings.Contains(out.String(), `"code":"unsupported"`) {
		t.Errorf("%v: exit %d, %s %s", args, code, out.String(), log.String())
	}
}

func TestStartGameHelp(t *testing.T) {
	h := &gameStartStub{}
	if code, out := h.run(t, "help"); code != 0 || strings.Contains(out, "\n  play ") || !strings.Contains(out, "\n  start ") {
		t.Errorf("help: %d %s", code, out)
	}
	if code, out := h.run(t, "help", "--json"); code != 0 || strings.Contains(out, `"name":"play"`) || !strings.Contains(out, `"name":"start"`) {
		t.Errorf("help --json: %d %s", code, out)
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
	for _, end := range []string{"rebooted", "stopped"} {
		r := &emu.StartResult{App: &emu.AppLaunch{OK: true}, Game: &game.Result{Window: "unavailable", End: end, Interrupted: true}}
		if code := exitStart(r, false); code != 7 {
			t.Fatalf("early %s: exit %d", end, code)
		}
	}
	if code := exitStart(&emu.StartResult{App: &emu.AppLaunch{Code: "app_not_installed"}}, false); code != 3 {
		t.Fatalf("missing app exit = %d", code)
	}
}

func TestWindowedStartRejectsBadTargetAndMode(t *testing.T) {
	for _, extra := range [][]string{{"--launch", "com.a;exit"}, {"--launch", "com.a", "--headless"}, {"--launch", "com.a", "--timeout", "0"}, {"--launch"}} {
		h := &gameStartStub{}
		args := append([]string{"start", "3", "--window"}, extra...)
		if code, out := h.run(t, args...); code != 2 || h.calls != 0 {
			t.Fatalf("%v: exit %d, calls %d: %s", args, code, h.calls, out)
		}
	}
}

// The removed command must never reach Start, including through help or --wait.
func TestPlayRemoved(t *testing.T) {
	if findCommand("play") != nil {
		t.Fatal("play is still registered")
	}
	d := deps{newManager: func(string, *logx.Logger) (manager, error) {
		t.Fatal("removed command reached manager")
		return nil, nil
	}}
	for _, args := range [][]string{
		{"play", "3", "com.example.game"},
		{"play", "3", "com.example.game/.Main", "--timeout", "60", "--wait"},
		{"play", "--help"}, {"help", "play"},
	} {
		for _, jsonMode := range []bool{false, true} {
			argv := args
			if jsonMode {
				argv = append([]string{"--json"}, args...)
			}
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), argv, strings.NewReader(""), &stdout, &stderr, d)
			output := stdout.String() + stderr.String()
			if code != 2 || !strings.Contains(output, "modavd start") || !strings.Contains(output, "--window --launch") {
				t.Errorf("%v: exit %d, %s", argv, code, output)
			}
			if jsonMode {
				var result struct {
					OK    bool
					Error struct{ Code string }
				}
				if json.Unmarshal(stdout.Bytes(), &result) != nil || result.OK || result.Error.Code != "usage" {
					t.Errorf("%v: %s", argv, stdout.String())
				}
			}
		}
	}
}
