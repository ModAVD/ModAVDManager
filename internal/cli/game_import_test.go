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

func (*fakeManager) SourcePlayers(context.Context) ([]gamesource.Player, error) {
	return []gamesource.Player{{Source: gamesource.Source{Kind: "mumu", Index: 0}, Name: "MuMu"}}, nil
}

func (*fakeManager) SourcePackages(context.Context, gamesource.Source) ([]string, error) {
	return []string{"example.game"}, nil
}

func (*fakeManager) SourceApps(context.Context, gamesource.Source) ([]emu.ImportApp, error) {
	return []emu.ImportApp{{Package: "example.game", Name: "Example", APKBytes: 100, ResourceBytes: 200}}, nil
}

func (*fakeManager) SourceFiles(context.Context, gamesource.Source, string, string) ([]emu.ResourceEntry, error) {
	return []emu.ResourceEntry{{Name: "resources", Directory: true}}, nil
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
		!strings.Contains(r.stdout, "可以直接重试") {
		t.Fatalf("human output: %q (code %d)", r.stdout, r.code)
	}
	j := h.run(t, nil, "import-game", "ldplayer", "2", "mas_3", "example.game", "--json")
	m := envelope(t, j.stdout)
	if j.code == 0 || m["ok"] != false || m["data"] == nil {
		t.Fatalf("json output: %q", j.stdout)
	}
}
