//go:build windows

package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
)

func (f *fakeManager) SourcePlayers(_ context.Context, target int) ([]gamesource.Player, error) {
	f.record("source-players " + itoa(target))
	return []gamesource.Player{{Source: gamesource.Source{Kind: "mumu", Index: 0}, Name: "MuMu"}}, nil
}

func (*fakeManager) SourcePackages(context.Context, gamesource.Source) ([]string, error) {
	return []string{"example.game"}, nil
}

func (f *fakeManager) SourceApps(_ context.Context, source gamesource.Source, target int) ([]emu.ImportApp, error) {
	f.record("source-apps " + itoa(source.Index) + " " + itoa(target))
	return []emu.ImportApp{{Package: "example.game", Name: "Example", APKBytes: 100, ResourceBytes: 200}}, nil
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
	if !slices.Contains(h.fake.callList(), "end-source-browse 3") {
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

func (f *fakeManager) ImportGames(_ context.Context, target int, source gamesource.Source, games []emu.ImportGame, _ func(emu.Progress)) ([]emu.GameImportResult, error) {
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
			Package: "example.game", Incomplete: true, APKHash: "match", Retry: "safe",
			ResourcesDone: []string{"/sdcard/Android/data/example.game/files"},
			ResourcesLeft: []string{"/sdcard/Android/obb/example.game/main.obb"},
		}}, errs.New(errs.Canceled, "已取消")
	}
	r := h.run(t, nil, "import-game", "ldplayer", "2", "mas_3", "example.game")
	if r.code == 0 || !strings.Contains(r.stdout, "已写入资源：/sdcard/Android/data/example.game/files") ||
		!strings.Contains(r.stdout, "未完成的资源：/sdcard/Android/obb/example.game/main.obb") ||
		!strings.Contains(r.stdout, "可以直接重试") || strings.Contains(r.stdout, "覆盖") {
		t.Fatalf("human output: %q (code %d)", r.stdout, r.code)
	}
	j := h.run(t, nil, "import-game", "ldplayer", "2", "mas_3", "example.game", "--json")
	m := envelope(t, j.stdout)
	if j.code == 0 || m["ok"] != false || m["data"] == nil {
		t.Fatalf("json output: %q", j.stdout)
	}
}
