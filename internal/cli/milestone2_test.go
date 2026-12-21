//go:build windows

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"reflect"
	"slices"
	"strings"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/logx"
)

func TestStdinEOFCancellation(t *testing.T) {
	t.Run("cancels on EOF when MODAVD_CANCEL_ON_EOF=1 and --json", func(t *testing.T) {
		t.Setenv("MODAVD_CANCEL_ON_EOF", "1")
		pr, pw := io.Pipe()
		defer pw.Close()

		h := newHarness()
		cleaned := false
		h.fake.start = func(ctx context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
			defer func() { cleaned = true }()
			go func() { _ = pw.Close() }()
			<-ctx.Done()
			return nil, ctx.Err()
		}

		var out, errb bytes.Buffer
		d := deps{
			newManager: func(_ string, log *logx.Logger) (manager, error) {
				h.fake.log = log
				return h.fake, nil
			},
			stdinTerminal: func(io.Reader) bool { return false },
		}
		code := run(context.Background(), []string{"start", "3", "--json"}, pr, &out, &errb, d)
		if code != 8 || !cleaned {
			t.Fatalf("code=%d cleaned=%v stdout=%q stderr=%q", code, cleaned, out.String(), errb.String())
		}
		env := envelope(t, out.String())
		if env["ok"] != false || env["error"].(map[string]any)["code"] != errs.Canceled {
			t.Fatalf("envelope=%v", env)
		}
	})

	t.Run("normal completion with open stdin", func(t *testing.T) {
		t.Setenv("MODAVD_CANCEL_ON_EOF", "1")
		pr, pw := io.Pipe()
		defer pw.Close()

		h := newHarness()
		var out, errb bytes.Buffer
		d := deps{
			newManager: func(_ string, log *logx.Logger) (manager, error) {
				h.fake.log = log
				return h.fake, nil
			},
			stdinTerminal: func(io.Reader) bool { return false },
		}
		code := run(context.Background(), []string{"info", "3", "--json"}, pr, &out, &errb, d)
		if code != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), errb.String())
		}
		if env := envelope(t, out.String()); env["ok"] != true {
			t.Fatalf("envelope=%v", env)
		}
	})

	t.Run("does not cancel without MODAVD_CANCEL_ON_EOF, without --json, or on raw commands", func(t *testing.T) {
		// Unset env with empty stdin
		t.Setenv("MODAVD_CANCEL_ON_EOF", "")
		h := newHarness()
		if r := h.run(t, nil, "info", "3", "--json"); r.code != 0 {
			t.Fatalf("unset env: code=%d %s", r.code, r.stderr)
		}

		// Set env, non-JSON
		t.Setenv("MODAVD_CANCEL_ON_EOF", "1")
		h = newHarness()
		h.fake.info = func(i int) (*emu.InstanceInfo, error) {
			in := sampleInstance(i)
			return &in, nil
		}
		if r := h.run(t, nil, "info", "3"); r.code != 0 {
			t.Fatalf("non-json: code=%d %s", r.code, r.stderr)
		}

		// Set env, --json + raw command (adb)
		h = newHarness()
		h.fake.adb = func(i int, args []string, stdout, stderr io.Writer) (int, error) {
			return 0, nil
		}
		if r := h.run(t, nil, "adb", "3", "--json", "get-state"); r.code != 0 {
			t.Fatalf("raw adb: code=%d %s", r.code, r.stderr)
		}
	})
}

func decodeProgressLines(t *testing.T, stderr string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(stderr), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("bad NDJSON line %q: %v", line, err)
		}
		if p, ok := m["progress"].(map[string]any); ok {
			out = append(out, p)
		}
	}
	return out
}

func TestStructuredProgressCreateStartCloneReclaim(t *testing.T) {
	t.Run("create --json logs repeat boot ticks at Info with create_eta", func(t *testing.T) {
		h := newHarness()
		h.fake.create = func(req emu.CreateRequest) (*emu.InstanceInfo, error) {
			req.Progress(emu.Progress{Step: "boot", Message: "等开机", Done: 200, Total: 1000, CreateETA: emu.CreateETA{EndMS: 5000, TotalMS: 10000}})
			req.Progress(emu.Progress{Step: "boot", Message: "等开机中", Done: 260, Total: 1000, CreateETA: emu.CreateETA{EndMS: 4500, TotalMS: 10000}})
			req.Progress(emu.Progress{Step: "done", Message: "完成", Done: 1000, Total: 1000})
			in := sampleInstance(1)
			return &in, nil
		}
		r := h.run(t, nil, "create", "--json")
		if r.code != 0 {
			t.Fatalf("exit %d %s", r.code, r.stderr)
		}
		got := decodeProgressLines(t, r.stderr)
		if len(got) != 3 {
			t.Fatalf("progress count = %d, got %v", len(got), got)
		}
		if got[1]["step"] != "boot" || got[1]["done"] != float64(260) || got[1]["message"] != "等开机中" {
			t.Fatalf("second boot tick = %v", got[1])
		}
		eta, ok := got[1]["create_eta"].(map[string]any)
		if !ok || eta["end_ms"] != float64(4500) || eta["total_ms"] != float64(10000) {
			t.Fatalf("create_eta = %v", got[1]["create_eta"])
		}
		if _, has := got[2]["create_eta"]; has {
			t.Fatalf("zero create_eta should be omitted: %v", got[2])
		}
	})

	t.Run("start --json passes throttled/deduped progress", func(t *testing.T) {
		h := newHarness()
		h.fake.start = func(ctx context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
			if opt.Progress == nil {
				t.Fatal("start --json did not set opt.Progress")
			}
			opt.Progress(emu.Progress{Step: "launch", Message: "启动", Done: 50, Total: 1000})
			opt.Progress(emu.Progress{Step: "boot", Message: "等开机", Done: 100, Total: 1000})
			opt.Progress(emu.Progress{Step: "boot", Message: "等开机", Done: 100, Total: 1000}) // exact dup -> skipped
			opt.Progress(emu.Progress{Step: "boot", Message: "等开机", Done: 102, Total: 1000}) // same pct 10% -> skipped
			opt.Progress(emu.Progress{Step: "boot", Message: "等开机", Done: 110, Total: 1000}) // 11% -> emitted
			opt.Progress(emu.Progress{Step: "done", Message: "已开机", Done: 1000, Total: 1000})
			return &emu.StartResult{Instance: sampleInstance(i), Launched: true, Warnings: []string{}}, nil
		}
		r := h.run(t, nil, "start", "3", "--json")
		if r.code != 0 {
			t.Fatalf("exit %d %s", r.code, r.stderr)
		}
		got := decodeProgressLines(t, r.stderr)
		if len(got) != 4 {
			t.Fatalf("progress count = %d, got %v", len(got), got)
		}
		if got[0]["step"] != "launch" || got[1]["done"] != float64(100) || got[2]["done"] != float64(110) || got[3]["step"] != "done" {
			t.Fatalf("got %v", got)
		}

		// non-JSON start leaves opt.Progress nil
		h = newHarness()
		h.fake.start = func(ctx context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
			if opt.Progress != nil {
				t.Fatal("non-json start unexpectedly set opt.Progress")
			}
			return &emu.StartResult{Instance: sampleInstance(i), Launched: true, Warnings: []string{}}, nil
		}
		if r := h.run(t, nil, "start", "3"); r.code != 0 {
			t.Fatalf("non-json start: %d %s", r.code, r.stderr)
		}
	})

	t.Run("clone --json emits structured copy progress", func(t *testing.T) {
		h := newHarness()
		r := h.run(t, nil, "clone", "1", "--json")
		if r.code != 0 {
			t.Fatalf("exit %d %s", r.code, r.stderr)
		}
		got := decodeProgressLines(t, r.stderr)
		if len(got) != 1 || got[0]["step"] != "copy" || got[0]["message"] != "m" || got[0]["done"] != float64(500) || got[0]["total"] != float64(1000) {
			t.Fatalf("clone progress = %v", got)
		}
	})

	t.Run("disk reclaim --json emits progress and partial result on failure", func(t *testing.T) {
		h := newHarness()
		r := h.run(t, nil, "disk", "3", "reclaim", "--json")
		if r.code != 0 {
			t.Fatalf("exit %d %s", r.code, r.stderr)
		}
		got := decodeProgressLines(t, r.stderr)
		if len(got) < 3 || got[0]["step"] != "reclaim_trim" || got[0]["total"] != float64(1000) {
			t.Fatalf("reclaim progress = %v", got)
		}

		// Partial DiskReclaimResult emitted on error/cancel
		h = newHarness()
		h.fake.reclaim = &emu.DiskReclaimResult{Index: 3, Stopped: true, TrimConfirmed: true}
		h.fake.reclaimErr = errs.New(errs.Canceled, "已取消")
		r = h.run(t, nil, "disk", "3", "reclaim", "--json")
		if r.code != 8 {
			t.Fatalf("canceled reclaim exit %d, want 8 (%s)", r.code, r.stdout)
		}
		env := envelope(t, r.stdout)
		if env["ok"] != false || env["error"].(map[string]any)["code"] != errs.Canceled {
			t.Fatalf("envelope = %v", env)
		}
		data, ok := env["data"].(map[string]any)
		if !ok || data["index"] != float64(3) || data["stopped"] != true || data["trim_confirmed"] != true {
			t.Fatalf("partial data missing: %v", env["data"])
		}
		// Human mode also prints partial result before error
		r = h.run(t, nil, "disk", "3", "reclaim")
		if r.code != 8 || !strings.Contains(r.stdout, "回收已确认完成") || !strings.Contains(r.stderr, "错误：已取消") {
			t.Fatalf("human partial reclaim: code=%d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
		}

		// Failure without partial result omits "data" (no "data":null)
		for _, tc := range []struct {
			action string
			setup  func(*fakeManager)
		}{
			{"trim", func(f *fakeManager) {
				f.diskTrim = func(int) (*emu.DiskTrimResult, error) { return nil, errs.New(errs.Busy, "忙") }
			}},
			{"info", func(f *fakeManager) {
				f.diskInfo = func(int) (*emu.DiskInfoResult, error) { return nil, errs.New(errs.Busy, "忙") }
			}},
			{"details", func(f *fakeManager) {
				f.diskDetails = func(int) (*emu.DiskDetailsResult, error) { return nil, errs.New(errs.NotFound, "不存在") }
			}},
			{"compact", func(f *fakeManager) {
				f.diskCompact = func(int) (*emu.DiskCompactResult, error) { return nil, errs.New(errs.Busy, "忙") }
			}},
			{"reclaim", func(f *fakeManager) {
				f.reclaim = nil
				f.reclaimErr = errs.New(errs.Busy, "忙")
			}},
		} {
			h = newHarness()
			tc.setup(h.fake)
			r = h.run(t, nil, "disk", "3", tc.action, "--json")
			if r.code == 0 {
				t.Fatalf("disk %s unexpectedly succeeded: %s", tc.action, r.stdout)
			}
			env := envelope(t, r.stdout)
			if _, hasData := env["data"]; hasData || strings.Contains(r.stdout, `"data":null`) {
				t.Fatalf("disk %s error envelope leaked data: %s", tc.action, r.stdout)
			}
		}

		// import-game failure with empty/nil results also omits "data"
		h = newHarness()
		h.fake.importGames = func(int, gamesource.Source, []emu.ImportGame) ([]emu.GameImportResult, error) {
			return nil, errs.New(errs.Busy, "忙")
		}
		r = h.run(t, nil, "import-game", "ldplayer", "1", "3", "g1", "--json")
		if r.code != 5 {
			t.Fatalf("import-game error exit = %d, want 5", r.code)
		}
		env = envelope(t, r.stdout)
		if _, hasData := env["data"]; hasData || strings.Contains(r.stdout, `"data":null`) {
			t.Fatalf("import-game error envelope leaked data: %s", r.stdout)
		}
	})
}

func TestCheckRefreshAndSetNewFlags(t *testing.T) {
	h := newHarness()
	if r := h.run(t, nil, "check", "--refresh", "--json"); r.code != 0 {
		t.Fatalf("check --refresh: %d %s", r.code, r.stderr)
	}
	if calls := h.fake.callList(); !slices.Equal(calls, []string{"check 0 refresh=true"}) {
		t.Fatalf("calls = %v", calls)
	}

	h = newHarness()
	var gotReq emu.UpdateRequest
	h.fake.update = func(i int, req emu.UpdateRequest) (*emu.UpdateResult, error) {
		gotReq = req
		in := sampleInstance(i)
		return &emu.UpdateResult{
			Instance: in,
			Applied: map[string]any{
				"show_window_fps":           true,
				"device_profile":            "xiaomi-18",
				"smart_memory_optimization": false,
			},
		}, nil
	}
	r := h.run(t, nil, "set", "3", "--show-window-fps", "on", "--device-profile", "xiaomi-18", "--smart-memory-optimization", "off")
	if r.code != 0 {
		t.Fatalf("set new flags: %d %s", r.code, r.stderr)
	}
	if gotReq.ShowWindowFPS == nil || !*gotReq.ShowWindowFPS ||
		gotReq.DeviceProfile == nil || *gotReq.DeviceProfile != "xiaomi-18" ||
		gotReq.SmartMemoryOptimization == nil || *gotReq.SmartMemoryOptimization {
		t.Fatalf("gotReq = %+v", gotReq)
	}
	for _, want := range []string{"显示帧率 开", "机型预设 xiaomi-18", "智能优化内存 关"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("human stdout missing %q: %q", want, r.stdout)
		}
	}

	for _, bad := range [][]string{
		{"set", "3", "--show-window-fps", "yes"},
		{"set", "3", "--smart-memory-optimization", "maybe"},
	} {
		h = newHarness()
		if r := h.run(t, nil, bad...); r.code != 2 || h.newCalls != 0 {
			t.Errorf("%v: code=%d newCalls=%d", bad, r.code, h.newCalls)
		}
	}
}

func TestGameImportExtensionsAndNewCommands(t *testing.T) {
	// --names & --keep-browse on game-apps / game-files
	h := newHarness()
	if r := h.run(t, nil, "game-apps", "modavd", "3", "--target", "4", "--names", "--keep-browse", "--json"); r.code != 0 {
		t.Fatalf("game-apps --names --keep-browse: %d %s", r.code, r.stderr)
	}
	if calls := h.fake.callList(); !slices.Equal(calls, []string{"browse-source-apps modavd 3 4"}) {
		t.Fatalf("calls = %v", calls)
	}

	h = newHarness()
	if r := h.run(t, nil, "game-files", "modavd", "3", "example.game", "--keep-browse", "--json"); r.code != 0 {
		t.Fatalf("game-files --keep-browse: %d %s", r.code, r.stderr)
	}
	if calls := h.fake.callList(); !slices.Equal(calls, []string{"source-files 3 -1"}) {
		t.Fatalf("calls = %v", calls)
	}

	// game-browse-end
	h = newHarness()
	r := h.run(t, nil, "game-browse-end", "modavd", "3", "--json")
	if r.code != 0 {
		t.Fatalf("game-browse-end: %d %s", r.code, r.stderr)
	}
	if env := envelope(t, r.stdout); env["ok"] != true || len(env["data"].(map[string]any)) != 0 {
		t.Fatalf("game-browse-end envelope = %v", env)
	}
	if calls := h.fake.callList(); !slices.Equal(calls, []string{"end-source-browse 3"}) {
		t.Fatalf("calls = %v", calls)
	}

	// game-estimate
	h = newHarness()
	estJSON := `[{"package":"a.game","apk_bytes":100,"resource_bytes":200,"data":["files/a"]}]`
	r = h.run(t, nil, "game-estimate", "mumu", "2", "--target", "3", "--games-json", estJSON, "--json")
	if r.code != 0 {
		t.Fatalf("game-estimate: %d %s", r.code, r.stderr)
	}
	data := envelope(t, r.stdout)["data"].(map[string]any)
	if data["seconds"] != float64(120) || data["bytes"] != float64(4096) || data["speed_from"] != "last" {
		t.Fatalf("estimate data = %v", data)
	}
	if r := h.run(t, nil, "game-estimate", "mumu", "2", "--target", "3", "--games-json", estJSON); r.code != 0 || !strings.Contains(r.stdout, "预计用时") {
		t.Fatalf("human estimate: %d %q", r.code, r.stdout)
	}
	for _, bad := range [][]string{
		{"game-estimate", "mumu", "2"},
		{"game-estimate", "mumu", "2", "--games-json", "not-json"},
	} {
		h = newHarness()
		if r := h.run(t, nil, bad...); r.code != 2 || h.newCalls != 0 {
			t.Errorf("%v: code=%d newCalls=%d", bad, r.code, h.newCalls)
		}
	}

	// import-game --games-json
	h = newHarness()
	var gotGames []emu.ImportGame
	h.fake.importGames = func(target int, source gamesource.Source, games []emu.ImportGame) ([]emu.GameImportResult, error) {
		gotGames = games
		return []emu.GameImportResult{{Package: games[0].Package}, {Package: games[1].Package}}, nil
	}
	gamesJSON := `[{"package":"g1","data":["files/a"],"overwrite":true},{"package":"g2"}]`
	r = h.run(t, nil, "import-game", "ldplayer", "1", "3", "--games-json", gamesJSON, "--json")
	if r.code != 0 || len(gotGames) != 2 || gotGames[0].Package != "g1" || !gotGames[0].Overwrite || gotGames[1].Package != "g2" {
		t.Fatalf("import-game --games-json: code=%d games=%+v stderr=%s", r.code, gotGames, r.stderr)
	}
	for _, bad := range [][]string{
		{"import-game", "ldplayer", "1", "3"},
		{"import-game", "ldplayer", "1", "3", "g1", "--games-json", gamesJSON},
		{"import-game", "ldplayer", "1", "3", "--games-json", gamesJSON, "--data", "files/a"},
		{"import-game", "ldplayer", "1", "3", "--games-json", gamesJSON, "--overwrite"},
		{"import-game", "ldplayer", "1", "3", "--games-json", "[]"},
		{"import-game", "ldplayer", "1", "3", "--games-json", "{"},
	} {
		h = newHarness()
		if r := h.run(t, nil, bad...); r.code != 2 || h.newCalls != 0 {
			t.Errorf("%v: code=%d newCalls=%d", bad, r.code, h.newCalls)
		}
	}
}

func TestMilestone2NewCommands(t *testing.T) {
	// bridge restore --start-result & check-restart
	h := newHarness()
	r := h.run(t, nil, "bridge", "3", "restore", "--start-result", "--json")
	if r.code != 0 {
		t.Fatalf("bridge restore --start-result: %d %s", r.code, r.stderr)
	}
	if data := envelope(t, r.stdout)["data"].(map[string]any); data["next_bridge_restored"] != true {
		t.Fatalf("restore start-result data = %v", data)
	}
	if r := h.run(t, nil, "bridge", "3", "restore", "--start-result"); r.code != 0 || !strings.Contains(r.stdout, "已开机") {
		t.Fatalf("human restore --start-result: %d %q", r.code, r.stdout)
	}
	if r := h.run(t, nil, "bridge", "3", "check-restart", "--json"); r.code != 0 || len(envelope(t, r.stdout)["data"].(map[string]any)) != 0 {
		t.Fatalf("check-restart ok: %d %s", r.code, r.stdout)
	}
	h.fake.checkRestart = func(int) error {
		return errs.WithDetail(errs.New(errs.Busy, "正在重启"), errs.Reason, "starting")
	}
	r = h.run(t, nil, "bridge", "3", "check-restart", "--json")
	if r.code != 5 || envelope(t, r.stdout)["error"].(map[string]any)["details"].(map[string]any)["reason"] != "starting" {
		t.Fatalf("check-restart busy: %d %s", r.code, r.stdout)
	}
	if r := h.run(t, nil, "bridge", "3", "install", "--start-result"); r.code != 2 {
		t.Fatalf("install --start-result should fail: %d", r.code)
	}

	// disk details
	h = newHarness()
	r = h.run(t, nil, "disk", "3", "details", "--json")
	if r.code != 0 || envelope(t, r.stdout)["data"].(map[string]any)["logical_bytes"] != float64(8<<30) {
		t.Fatalf("disk details: %d %s", r.code, r.stdout)
	}
	if r := h.run(t, nil, "disk", "3", "details"); r.code != 0 || !strings.Contains(r.stdout, "数据盘逻辑大小：8.0 GB") {
		t.Fatalf("human disk details: %d %q", r.code, r.stdout)
	}
	if r := h.run(t, nil, "disk", "3", "details", "--yes"); r.code != 2 {
		t.Fatalf("disk details --yes: %d", r.code)
	}

	// playstore check / gles32 check / ksu check
	h = newHarness()
	if r := h.run(t, nil, "playstore", "3", "check", "install", "--json"); r.code != 0 {
		t.Fatalf("playstore check: %d %s", r.code, r.stderr)
	}
	if r := h.run(t, nil, "gles32", "3", "check", "on", "--json"); r.code != 0 {
		t.Fatalf("gles32 check: %d %s", r.code, r.stderr)
	}
	if r := h.run(t, nil, "ksu", "3", "check", "module-install", "--json"); r.code != 0 {
		t.Fatalf("ksu check: %d %s", r.code, r.stderr)
	}
	if !slices.Equal(h.fake.callList(), []string{"playstore-check 3 install", "gles32-check 3 on", "ksu-check 3 module-install"}) {
		t.Fatalf("check calls = %v", h.fake.callList())
	}
	for _, bad := range [][]string{
		{"playstore", "3", "check"},
		{"playstore", "3", "check", "bogus"},
		{"playstore", "3", "install", "extra"},
		{"gles32", "3", "check"},
		{"gles32", "3", "check", "bogus"},
		{"gles32", "3", "on", "extra"},
		{"ksu", "3", "check"},
		{"ksu", "3", "check", "bogus"},
		{"ksu", "3", "check", "install", "--purge"},
		{"ksu", "3", "check", "install", "--no-reboot"},
	} {
		h = newHarness()
		if r := h.run(t, nil, bad...); r.code != 2 || h.newCalls != 0 {
			t.Errorf("%v: code=%d newCalls=%d", bad, r.code, h.newCalls)
		}
	}

	// free-index & create-space-check
	h = newHarness()
	r = h.run(t, nil, "free-index", "--json")
	if r.code != 0 || envelope(t, r.stdout)["data"].(map[string]any)["index"] != float64(1) {
		t.Fatalf("free-index: %d %s", r.code, r.stdout)
	}
	r = h.run(t, nil, "free-index", "--count", "1", "--json")
	if r.code != 0 || !reflect.DeepEqual(envelope(t, r.stdout)["data"].(map[string]any)["indexes"], []any{float64(1)}) {
		t.Fatalf("free-index --count 1: %d %s", r.code, r.stdout)
	}
	for _, bad := range [][]string{{"free-index", "--count", "0"}, {"free-index", "--count", "-2"}} {
		h = newHarness()
		if r := h.run(t, nil, bad...); r.code != 2 || h.newCalls != 0 {
			t.Errorf("%v: code=%d newCalls=%d", bad, r.code, h.newCalls)
		}
	}
	h = newHarness()
	if r := h.run(t, nil, "create-space-check", "--json"); r.code != 0 || len(envelope(t, r.stdout)["data"].(map[string]any)) != 0 {
		t.Fatalf("create-space-check ok: %d %s", r.code, r.stdout)
	}
	h.fake.space = func() error { return errs.New(errs.PrecheckFailed, "空间不够") }
	if r := h.run(t, nil, "create-space-check", "--json"); r.code != 4 || envelope(t, r.stdout)["error"].(map[string]any)["code"] != errs.PrecheckFailed {
		t.Fatalf("create-space-check fail: %d %s", r.code, r.stdout)
	}

	// device-options & diagnostics-preview
	h = newHarness()
	r = h.run(t, nil, "device-options", "3", "--json")
	if r.code != 0 || envelope(t, r.stdout)["data"].(map[string]any)["profile_available"] != true {
		t.Fatalf("device-options: %d %s", r.code, r.stdout)
	}
	if r := h.run(t, nil, "device-options", "3"); r.code != 0 || !strings.Contains(r.stdout, "default") {
		t.Fatalf("human device-options: %d %q", r.code, r.stdout)
	}
	r = h.run(t, nil, "diagnostics-preview", "3", "--json")
	if r.code != 0 || envelope(t, r.stdout)["data"].(map[string]any)["files"] != float64(2) {
		t.Fatalf("diagnostics-preview: %d %s", r.code, r.stdout)
	}
	if r := h.run(t, nil, "diagnostics-preview", "3"); r.code != 0 || !strings.Contains(r.stdout, "可清理日志 2 份") {
		t.Fatalf("human diagnostics-preview: %d %q", r.code, r.stdout)
	}

	// stop --targets
	h = newHarness()
	r = h.run(t, nil, "stop", "--targets", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"targets":[]`) {
		t.Fatalf("stop --targets empty: %d %s", r.code, r.stdout)
	}
	h.fake.running = func(context.Context) ([]int, error) { return []int{1, 3}, nil }
	r = h.run(t, nil, "stop", "--targets", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"targets":[1,3]`) {
		t.Fatalf("stop --targets non-empty: %d %s", r.code, r.stdout)
	}
	for _, bad := range [][]string{
		{"stop", "3", "--targets"},
		{"stop", "--targets", "--all"},
		{"stop", "--targets", "--force"},
		{"stop", "--targets", "--cancel-create"},
	} {
		h = newHarness()
		if r := h.run(t, nil, bad...); r.code != 2 || h.newCalls != 0 {
			t.Errorf("%v: code=%d newCalls=%d", bad, r.code, h.newCalls)
		}
	}

	// bosskey targets / toggle & window show-hidden / arrange
	h = newHarness()
	if r := h.run(t, nil, "bosskey", "targets", "--json"); r.code != 0 || !strings.Contains(r.stdout, `"boss_key":"Ctrl+Alt+Shift+0"`) {
		t.Fatalf("bosskey targets: %d %s", r.code, r.stdout)
	}
	if r := h.run(t, nil, "--json", "bosskey", "toggle", "--", "Ctrl+Alt+Shift+0"); r.code != 0 || !strings.Contains(r.stdout, `"visible":false`) {
		t.Fatalf("bosskey toggle: %d %s", r.code, r.stdout)
	}
	if r := h.run(t, nil, "window", "show-hidden", "--json"); r.code != 0 || !strings.Contains(r.stdout, `"instances":[1,2]`) {
		t.Fatalf("window show-hidden: %d %s", r.code, r.stdout)
	}
	if r := h.run(t, nil, "window", "arrange", "--json"); r.code != 0 || !strings.Contains(r.stdout, `"count":2`) {
		t.Fatalf("window arrange: %d %s", r.code, r.stdout)
	}
	for _, bad := range [][]string{
		{"bosskey", "targets", "extra"},
		{"bosskey", "toggle"},
		{"bosskey", "bogus"},
		{"window", "3"},
		{"window", "show-hidden", "extra"},
		{"window", "arrange", "extra"},
	} {
		h = newHarness()
		if r := h.run(t, nil, bad...); r.code != 2 || h.newCalls != 0 {
			t.Errorf("%v: code=%d newCalls=%d", bad, r.code, h.newCalls)
		}
	}

	// proxy-suggest & proxy-probe need no root.
	t.Run("proxy-suggest without root", func(t *testing.T) {
		// A configured SOCKS5 address is suggested without a network probe.
		t.Setenv("ALL_PROXY", "socks5://127.0.0.1:17890")
		h := newHarness()
		h.rootErr = errs.New(errs.NotFound, "没有根目录")
		r := h.run(t, nil, "proxy-suggest", "--json", "--root", `Z:\nowhere`)
		if r.code != 0 || h.newCalls != 0 {
			t.Fatalf("proxy-suggest: code=%d newCalls=%d stdout=%s stderr=%s", r.code, h.newCalls, r.stdout, r.stderr)
		}
		if data := envelope(t, r.stdout)["data"].(map[string]any); data["server"] != "socks5://10.0.2.2:17890" {
			t.Fatalf("proxy-suggest data = %v", data)
		}
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var buf [256]byte
			_, _ = c.Read(buf[:])
			_, _ = c.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			_ = c.Close()
		}
	}()
	h = newHarness()
	h.rootErr = errs.New(errs.NotFound, "没有根目录")
	r = h.run(t, nil, "--json", "proxy-probe", "--udp", "--", "http://"+ln.Addr().String())
	if h.newCalls != 0 {
		t.Fatalf("proxy-probe looked up root: %d", h.newCalls)
	}
	if env := envelope(t, r.stdout); r.code != 0 || env["ok"] != true {
		t.Fatalf("proxy-probe failed: %d %s", r.code, r.stdout)
	}
	if r := h.run(t, nil, "proxy-probe", "--udp", "--", "http://"+ln.Addr().String()); r.code != 0 || !strings.Contains(r.stdout, "HTTP 代理") {
		t.Fatalf("human proxy-probe: %d %q", r.code, r.stdout)
	}
}
