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
type playManager struct {
	manager
	start func(context.Context, int, emu.StartOptions) (*emu.StartResult, error)
	calls int
}

func (*playManager) Wait(time.Duration) {}

func (m *playManager) InstallNewAPK(_ context.Context, i int, path, pkg string) (*emu.InstallResult, error) {
	m.calls++
	return &emu.InstallResult{Index: i, APK: path, Package: pkg, Output: "Success"}, nil
}

func (m *playManager) Start(ctx context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
	m.calls++
	return m.start(ctx, i, opt)
}

func (m *playManager) run(t *testing.T, args ...string) (int, string) {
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
	h := &playManager{}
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

func TestPlayUsesOneWindowedStart(t *testing.T) {
	h := &playManager{}
	const pkg = "com.example.game"
	h.start = func(_ context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
		if i != 3 || !opt.Window || opt.Headless || !opt.Game || !opt.WaitGame || opt.Launch == nil ||
			opt.Launch.Package != pkg || opt.Launch.Activity != ".Main" || opt.Timeout != time.Minute {
			t.Fatalf("play options: %+v", opt)
		}
		return &emu.StartResult{App: &emu.AppLaunch{OK: true, Package: pkg}, Game: &game.Result{Window: "drawn", End: "exited"}}, nil
	}
	code, stdout := h.run(t, "play", "3", pkg+"/.Main", "--timeout", "60", "--wait", "--json")
	var env struct {
		OK   bool
		Data emu.StartResult
	}
	if code != 0 || json.Unmarshal([]byte(stdout), &env) != nil || !env.OK || env.Data.Game == nil || env.Data.Game.End != "exited" {
		t.Fatalf("play exit %d: %s", code, stdout)
	}
	if h.calls != 1 {
		t.Fatalf("expected one Start, got %d", h.calls)
	}
}

// setGameSessions replaces what this computer says about game sessions.
func setGameSessions(t *testing.T, on bool) {
	old := gameSessionsSupported
	gameSessionsSupported = func() bool { return on }
	t.Cleanup(func() { gameSessionsSupported = old })
}

// TestPlayIsStartWithWindowAndLaunch (ModAVD/ModAVD#1005): where a game can be started in a window, both commands ask
// for the same start and give the same JSON and exit code, with and without --wait.
func TestPlayIsStartWithWindowAndLaunch(t *testing.T) {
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
		for _, extra := range [][]string{nil, {"--wait"}, {"--timeout", "60", "--wait"}} {
			var asked [2]emu.StartOptions
			var code [2]int
			var out [2]string
			for k, args := range [][]string{{"play", "3", pkg + "/.Main"}, {"start", "3", "--window", "--launch", pkg + "/.Main"}} {
				h := &playManager{start: func(_ context.Context, _ int, opt emu.StartOptions) (*emu.StartResult, error) {
					asked[k] = opt
					return tc.result, tc.err
				}}
				code[k], out[k] = h.run(t, append(append(args, extra...), "--json")...)
			}
			if !asked[0].Game || asked[0].WaitGame != (extra != nil) || !reflect.DeepEqual(asked[0], asked[1]) {
				t.Errorf("%s %v: play asks for %+v, start for %+v", tc.name, extra, asked[0], asked[1])
			}
			if code[0] != tc.code || code[0] != code[1] || out[0] != out[1] {
				t.Errorf("%s %v: play %d %s, start %d %s", tc.name, extra, code[0], out[0], code[1], out[1])
			}
			if tc.err != nil && strings.Contains(out[1], `"app"`) {
				t.Errorf("%s: an app in %s", tc.name, out[1])
			}
		}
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
		h := &playManager{start: func(_ context.Context, _ int, opt emu.StartOptions) (*emu.StartResult, error) {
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
			h := &playManager{}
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
	for _, args := range [][]string{{"start", "3", "--window", "--launch", "com.example.game", "--wait"}, {"play", "3", "com.example.game", "--wait"}, {"play", "3", "com.example.game"}} {
		var out, log bytes.Buffer
		code := run(t.Context(), append([]string{"--root", testutil.TempDir(t), "--json"}, args...), strings.NewReader(""), &out, &log, defaultDeps())
		if code != 4 || !strings.Contains(out.String(), `"code":"unsupported"`) {
			t.Errorf("%v: exit %d, %s %s", args, code, out.String(), log.String())
		}
	}
}

func TestPlayHelpPointsToStart(t *testing.T) {
	h := &playManager{}
	if _, out := h.run(t, "help"); strings.Contains(out, "\n  play ") || !strings.Contains(out, "\n  start ") {
		t.Errorf("help: %s", out)
	}
	_, out := h.run(t, "help", "--json")
	if strings.Contains(out, `"name":"play"`) || !strings.Contains(out, `"name":"start"`) {
		t.Errorf("help --json: %s", out)
	}
	if code, out := h.run(t, "help", "play"); code != 0 || !strings.Contains(out, "别名") || !strings.Contains(out, "modavd help start") {
		t.Errorf("help play: exit %d, %s", code, out)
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
func TestPlayRejectsBadTargetAndMode(t *testing.T) {
	for _, args := range [][]string{{"play", "3", "com.a;exit"}, {"play", "3", "com.a", "--headless"}, {"play", "3", "com.a", "--timeout", "0"}, {"play", "3"}} {
		h := &playManager{}
		code, stdout := h.run(t, args...)
		if code != 2 || h.calls != 0 {
			t.Fatalf("%v: %d %v", args, code, stdout)
		}
	}
	h := &playManager{}
	code, stdout := h.run(t, "play", "--help")
	if code != 0 || !strings.Contains(stdout, "--wait") {
		t.Fatal(stdout)
	}
}
