//go:build windows

package ui

import (
	"context"
	"slices"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
)

func TestGameSourceRequired(t *testing.T) {
	h := newHarness(t, nil)
	expectError(t, h.do("POST", "/api/game-sources/browse", `{}`), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/instances/3/import-game", `{"games":[{"package":"example.game"}]}`), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/game-sources/browse", `{"source":0}`), 400, errs.InvalidArgument)
	var pkgs []string
	expect(t, h.do("POST", "/api/game-sources/browse", `{"player":"mumu","source":0}`), 200, &pkgs)
	if len(pkgs) != 1 {
		t.Fatal(pkgs)
	}
	// A ModAVD source lists apps with their sizes, not bare package names.
	var apps []emu.ImportApp
	expect(t, h.do("POST", "/api/game-sources/browse", `{"player":"modavd","source":2}`), 200, &apps)
	if len(apps) != 1 || apps[0].Package != "example.game" || apps[0].APKBytes != 100 || apps[0].ResourceBytes != 200 {
		t.Fatalf("apps = %+v", apps)
	}
	// Closing the dialog says the browse is over for that source.
	expect(t, h.do("POST", "/api/game-sources/browse/end", `{"player":"modavd","source":2}`), 200, nil)
	h.f.mu.Lock()
	ended := slices.Clone(h.f.browseEnds)
	h.f.mu.Unlock()
	if len(ended) != 1 || ended[0] != (gamesource.Source{Kind: "modavd", Index: 2}) {
		t.Fatalf("browse ends = %+v", ended)
	}
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/import-game", `{"player":"mumu","source":0,"games":[{"package":"example.game","data":["files/resources"]}]}`), 202, &j)
	if j.Index != 3 || j.Kind != kindGameImport {
		t.Fatal(j)
	}
	h.waitJob(j.ID, stateIs(stateDone))
	expect(t, h.do("POST", "/api/instances/3/import-game", `{"player":"modavd","source":2,"games":[{"package":"example.game"}]}`), 202, &j)
	h.waitJob(j.ID, stateIs(stateDone))
	// A local instance source moves whole directories: a subdirectory list is refused before any job, so the
	// back end (and with it any boot or write) is never reached.
	h.f.mu.Lock()
	imports := len(h.f.imports)
	h.f.mu.Unlock()
	expectError(t, h.do("POST", "/api/instances/3/import-game", `{"player":"modavd","source":2,"games":[{"package":"example.game","data":["files/resources"]}]}`), 400, errs.InvalidArgument)
	h.f.mu.Lock()
	after := len(h.f.imports)
	h.f.mu.Unlock()
	if after != imports {
		t.Fatalf("the refused import reached the back end (%d -> %d)", imports, after)
	}
}

func (fakeBackend) SourcePlayers(context.Context) ([]gamesource.Player, error) {
	return []gamesource.Player{{Source: gamesource.Source{Kind: "mumu", Index: 0}, Name: "MuMu"}}, nil
}

func (fakeBackend) SourcePackages(context.Context, gamesource.Source) ([]string, error) {
	return []string{"example.game"}, nil
}

func (fakeBackend) SourceApps(context.Context, gamesource.Source) ([]emu.ImportApp, error) {
	return []emu.ImportApp{{Package: "example.game", Name: "Example", APKBytes: 100, ResourceBytes: 200}}, nil
}

func (fakeBackend) SourceFiles(context.Context, gamesource.Source, string, string) ([]emu.ResourceEntry, error) {
	return []emu.ResourceEntry{{Name: "resources", Directory: true}}, nil
}

func (b fakeBackend) ImportGames(_ context.Context, _ int, source gamesource.Source, games []emu.ImportGame, _ func(emu.Progress)) ([]emu.GameImportResult, error) {
	b.f.mu.Lock()
	b.f.imports = append(b.f.imports, source)
	b.f.mu.Unlock()
	return []emu.GameImportResult{{Package: games[0].Package}}, nil
}

func (b fakeBackend) EndSourceBrowse(_ context.Context, s gamesource.Source) {
	b.f.mu.Lock()
	b.f.browseEnds = append(b.f.browseEnds, s)
	b.f.mu.Unlock()
}
