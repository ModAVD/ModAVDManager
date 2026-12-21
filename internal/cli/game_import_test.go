//go:build windows

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/emu/gameimport"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/i18n"
)

func (f *fakeManager) SourcePlayers(_ context.Context, target int) ([]gamesource.Player, error) {
	f.record("source-players " + itoa(target))
	return []gamesource.Player{{Source: gamesource.Source{Kind: "mumu", Index: 0}, Name: "MuMu"}}, nil
}

func (*fakeManager) SourcePackages(context.Context, gamesource.Source) ([]string, error) {
	return []string{"example.game"}, nil
}

func (f *fakeManager) BrowseSourceApps(_ context.Context, source gamesource.Source, target int) ([]emu.ImportApp, error) {
	f.record("browse-source-apps " + source.Kind + " " + itoa(source.Index) + " " + itoa(target))
	app := emu.ImportApp{Package: "example.game", Name: "Example", APKBytes: 100, ResourceBytes: 200, EstimateSeconds: f.appEstimate}
	if f.appPartial {
		app.SkippedFiles, app.SkippedExample, app.SkippedDirs = 2, "/sdcard/Android/data/example.game/files/a", []string{"data/example.game/files/denied"}
	}
	return []emu.ImportApp{app}, nil
}

func (f *fakeManager) EstimateImportGames(_ context.Context, target int, source gamesource.Source, games []emu.ImportEstimateGame) (emu.ImportEstimate, error) {
	f.record("estimate-import " + source.Kind + " " + itoa(source.Index) + " " + itoa(target) + " " + itoa(len(games)))
	return emu.ImportEstimate{Seconds: 120, Bytes: 4096, Speed: 1024, SpeedFrom: "last"}, nil
}

func (f *fakeManager) SourceApps(ctx context.Context, source gamesource.Source, target int) ([]emu.ImportApp, error) {
	f.record("source-apps " + itoa(source.Index) + " " + itoa(target))
	if gameimport.EphemeralSourceBrowse(ctx) {
		f.record("ephemeral source-apps " + itoa(source.Index))
	}
	app := emu.ImportApp{Package: "example.game", Name: "Example", APKBytes: 100, ResourceBytes: 200, EstimateSeconds: f.appEstimate}
	if f.appPartial {
		app.SkippedFiles, app.SkippedExample, app.SkippedDirs = 2, "/sdcard/Android/data/example.game/files/a", []string{"data/example.game/files/denied"}
	}
	return []emu.ImportApp{app}, nil
}

func (f *fakeManager) SourceFiles(_ context.Context, source gamesource.Source, _, _ string, target int) ([]emu.ResourceEntry, error) {
	f.record("source-files " + itoa(source.Index) + " " + itoa(target))
	return []emu.ResourceEntry{{Name: "resources", Directory: true}}, nil
}

// Listing apps of a ModAVD source may have started that instance for browsing: the CLI ends that boot before it
// returns, since the idle timer lives in this process. An external source has nothing of ours to end.
func TestGameAppsEndsTheBrowsingBoot(t *testing.T) {
	h := newHarness()
	if r := h.run(t, nil, "game-apps", "modavd", "3"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if !slices.Contains(h.fake.callList(), "ephemeral source-apps 3") {
		t.Fatalf("calls=%v", h.fake.callList())
	}
	h = newHarness()
	if r := h.run(t, nil, "game-apps", "mumu", "0"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if slices.Contains(h.fake.callList(), "end-source-browse 0") {
		t.Fatalf("ended an external source's boot: %v", h.fake.callList())
	}
}

// --target is the instance an import would go into: the source list and a local source's browse pass it on (-1
// when it is not given), so the back end can leave out and refuse a source the import could not use.
func TestGameSourcesAndBrowseCarryTheTarget(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"game-sources"}, "source-players -1"},
		{[]string{"game-sources", "--target", "4"}, "source-players 4"},
		{[]string{"game-sources", "--target", "mas_4"}, "source-players 4"},
		{[]string{"game-apps", "modavd", "3"}, "source-apps 3 -1"},
		{[]string{"game-apps", "modavd", "3", "--target", "0"}, "source-apps 3 0"},
		{[]string{"game-files", "modavd", "3", "example.game", "--target", "4"}, "source-files 3 4"},
	} {
		h := newHarness()
		if r := h.run(t, nil, tc.args...); r.code != 0 {
			t.Fatalf("%v: exit %d %s", tc.args, r.code, r.stderr)
		}
		if !slices.Contains(h.fake.callList(), tc.want) {
			t.Errorf("%v: calls = %v, want %q", tc.args, h.fake.callList(), tc.want)
		}
	}
	h := newHarness()
	if r := h.run(t, nil, "game-apps", "modavd", "3", "--target", "abc"); r.code != 2 || len(h.fake.callList()) != 0 {
		t.Errorf("bad --target: exit %d calls %v", r.code, h.fake.callList())
	}
}

func TestImportGamesArguments(t *testing.T) {
	h := newHarness()
	r := h.run(t, nil, "import-game", "ldplayer", "2", "mas_3", "example.game", "--data", "files/one", "--data", "files/two", "--overwrite", "--json")
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	if ok := envelope(t, r.stdout)["ok"]; ok != true {
		t.Fatal(r.stdout)
	}
}

func (f *fakeManager) ImportGames(_ context.Context, target int, source gamesource.Source, games []emu.ImportGame, progress func(emu.Progress)) ([]emu.GameImportResult, error) {
	for _, p := range f.importProgress {
		progress(p)
	}
	if f.importGames != nil {
		return f.importGames(target, source, games)
	}
	if target != 3 || source != (gamesource.Source{Kind: "ldplayer", Index: 2}) || len(games) != 1 || games[0].Package != "example.game" || !games[0].Overwrite || !slices.Equal(games[0].Data, []string{"files/one", "files/two"}) {
		return nil, fmt.Errorf("unexpected request %v %d %v", source, target, games)
	}
	return []emu.GameImportResult{{Package: games[0].Package}}, nil
}

// A canceled import still prints what reached the target, and --json carries it as the envelope's data.
func TestImportGamesPartialResultOnCancel(t *testing.T) {
	h := newHarness()
	h.fake.importGames = func(int, gamesource.Source, []emu.ImportGame) ([]emu.GameImportResult, error) {
		return []emu.GameImportResult{{
			Package: "example.game", Incomplete: true, APKHash: "match", Retry: "safe", Error: "已取消",
			SkippedDirs:   []string{"data/example.game/files/denied"},
			ResourcesDone: []string{"/sdcard/Android/data/example.game/files"},
			ResourcesLeft: []string{"/sdcard/Android/obb/example.game/main.obb"},
		}}, errs.New(errs.Canceled, "已取消")
	}
	r := h.run(t, nil, "import-game", "ldplayer", "2", "mas_3", "example.game")
	if r.code == 0 || !strings.Contains(r.stdout, "已写入资源：/sdcard/Android/data/example.game/files") ||
		!strings.Contains(r.stdout, "未完成的资源：/sdcard/Android/obb/example.game/main.obb") ||
		!strings.Contains(r.stdout, "源端无权读取，已跳过目录：data/example.game/files/denied") ||
		!strings.Contains(r.stdout, "已取消") ||
		!strings.Contains(r.stdout, "可以直接重试") || strings.Contains(r.stdout, "覆盖") {
		t.Fatalf("human output: %q (code %d)", r.stdout, r.code)
	}
	j := h.run(t, nil, "import-game", "ldplayer", "2", "mas_3", "example.game", "--json")
	m := envelope(t, j.stdout)
	if j.code == 0 || m["ok"] != false || !strings.Contains(j.stdout, `"skipped_dirs":["data/example.game/files/denied"]`) || !strings.Contains(j.stdout, `"error":"已取消"`) {
		t.Fatalf("json output: %q", j.stdout)
	}
}

func importProgressFixture() []emu.Progress {
	return []emu.Progress{
		{Step: "estimate", Message: "预计用时：约 5 分钟", Estimate: 300},
		{Step: "copy", Message: "正在导入 example.game（100 / 2000 MiB）", Done: 50, Total: 1000, DoneBytes: 100 << 20, TotalBytes: 2000 << 20, Speed: 80 << 20, Remaining: 1500},
		{Step: "copy", Message: "正在导入 example.game（1990 / 2000 MiB）", Done: 995, Total: 1000, DoneBytes: 1990 << 20, TotalBytes: 2000 << 20, Speed: 80 << 20, Remaining: 20},
		{Step: "install", Message: "正在安装 example.game…", Done: 995, Total: 1000},
	}
}

// The estimate is a line before the transfer, the lines of the transfer say how long is left, and the stages that move
// no bytes (the install) do not.
func TestImportGamesPrintsTheTimeLeft(t *testing.T) {
	h := newHarness()
	h.fake.importProgress = importProgressFixture()
	h.fake.importGames = func(int, gamesource.Source, []emu.ImportGame) ([]emu.GameImportResult, error) {
		return []emu.GameImportResult{{Package: "example.game"}}, nil
	}
	r := h.run(t, nil, "import-game", "ldplayer", "2", "mas_3", "example.game")
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	for _, want := range []string{
		"预计用时：约 5 分钟\n",
		"正在导入 example.game（100 / 2000 MiB），剩余约 25 分钟\n",
		"正在导入 example.game（1990 / 2000 MiB），剩余不到 1 分钟\n",
		"正在安装 example.game…\n",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr lacks %q: %q", want, r.stderr)
		}
	}
	if strings.Contains(r.stderr, "正在安装 example.game…，") || strings.Contains(r.stderr, "预计用时：约 5 分钟，") {
		t.Errorf("a stage without bytes tells a time left: %q", r.stderr)
	}
	// the English text goes through the catalog: the time left and its glue are translated (the console writer matches
	// a whole progress line only where punctuation splits it, as for every other progress line of this command)
	t.Setenv("MODAVD_LANG", "en")
	i18n.Set("en")
	t.Cleanup(func() { i18n.Set(i18n.Chinese) })
	en := newHarness()
	en.fake.importProgress = importProgressFixture()
	en.fake.importGames = h.fake.importGames
	if r := en.run(t, nil, "import-game", "ldplayer", "2", "mas_3", "example.game"); !strings.Contains(r.stderr, "(100 / 2000 MiB), about 25 min left\n") ||
		!strings.Contains(r.stderr, "(1990 / 2000 MiB), under 1 min left\n") || !strings.Contains(r.stderr, "about 5 min\n") {
		t.Errorf("english stderr: %q", r.stderr)
	}
}

// --json: the same events as log lines, each with a "progress" object of numbers.
func TestImportGamesJSONProgressFields(t *testing.T) {
	h := newHarness()
	h.fake.importProgress = importProgressFixture()
	h.fake.importGames = func(int, gamesource.Source, []emu.ImportGame) ([]emu.GameImportResult, error) {
		return []emu.GameImportResult{{Package: "example.game"}}, nil
	}
	r := h.run(t, nil, "import-game", "ldplayer", "2", "mas_3", "example.game", "--json")
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	var progress []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(r.stderr), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if p, ok := m["progress"].(map[string]any); ok {
			progress = append(progress, p)
		}
	}
	want := []map[string]any{
		{"stage": "estimate", "step": "estimate", "message": "预计用时：约 5 分钟", "done": float64(0), "total": float64(0), "estimate_seconds": 300.0},
		{"stage": "copy", "step": "copy", "message": "正在导入 example.game（100 / 2000 MiB）", "done": float64(50), "total": float64(1000), "done_bytes": float64(100 << 20), "total_bytes": float64(2000 << 20), "speed": float64(80 << 20), "remaining_seconds": 1500.0},
		{"stage": "copy", "step": "copy", "message": "正在导入 example.game（1990 / 2000 MiB）", "done": float64(995), "total": float64(1000), "done_bytes": float64(1990 << 20), "total_bytes": float64(2000 << 20), "speed": float64(80 << 20), "remaining_seconds": 20.0},
		{"stage": "install", "step": "install", "message": "正在安装 example.game…", "done": float64(995), "total": float64(1000)},
	}
	if !reflect.DeepEqual(progress, want) {
		t.Fatalf("progress objects\n got %v\nwant %v", progress, want)
	}
	if ok := envelope(t, r.stdout)["ok"]; ok != true {
		t.Fatal(r.stdout)
	}
}

// game-apps of a local source says how long importing each app alone takes: a line in the text, a number in --json.
func TestGameAppsEstimate(t *testing.T) {
	h := newHarness()
	h.fake.appEstimate = 300
	r := h.run(t, nil, "game-apps", "modavd", "3", "--target", "4")
	if r.code != 0 || !strings.Contains(r.stdout, "预计用时：约 5 分钟") {
		t.Fatalf("exit %d: %q %q", r.code, r.stdout, r.stderr)
	}
	j := h.run(t, nil, "game-apps", "modavd", "3", "--target", "4", "--json")
	data, _ := envelope(t, j.stdout)["data"].([]any)
	if len(data) != 1 || data[0].(map[string]any)["estimate_seconds"] != 300.0 {
		t.Fatalf("json: %q", j.stdout)
	}
	// no estimate: no line and no key
	none := newHarness()
	if r := none.run(t, nil, "game-apps", "modavd", "3", "--target", "4"); strings.Contains(r.stdout, "预计") {
		t.Fatalf("an estimate from nowhere: %q", r.stdout)
	}
	if j := none.run(t, nil, "game-apps", "modavd", "3", "--target", "4", "--json"); strings.Contains(j.stdout, "estimate_seconds") {
		t.Fatalf("an estimate key from nowhere: %q", j.stdout)
	}
}

// What the list says about unreadable files and directories is a forecast, not a promise: the import retries them as
// the game's own user, so nothing in it says they will be skipped.
func TestGameAppsForecastIsNotAPromiseToSkip(t *testing.T) {
	h := newHarness()
	h.fake.appPartial = true
	r := h.run(t, nil, "game-apps", "modavd", "3", "--target", "4")
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	for _, want := range []string{"2 个文件普通权限读不了，导入时改用游戏自己的身份再读，仍读不了的才跳过（例如 /sdcard/Android/data/example.game/files/a）", "普通权限读不了，导入时改用游戏自己的身份再读，仍读不了的才跳过：data/example.game/files/denied"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("missing %q in %q", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "将跳过") || strings.Contains(r.stdout, "跳过 2") {
		t.Errorf("the list promises a skip: %q", r.stdout)
	}
}
