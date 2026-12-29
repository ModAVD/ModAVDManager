package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/emu/game"
	"modavd/internal/logx"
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
