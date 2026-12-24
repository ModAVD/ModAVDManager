// SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/gamesource"
)

type namedBrowseFixture struct{ backend }

func (namedBrowseFixture) BrowseSourceApps(_ context.Context, s gamesource.Source, target int) ([]emu.ImportApp, error) {
	return []emu.ImportApp{{Package: "pkg.game", Name: "测试游戏", APKBytes: int64(target)}}, nil
}
func (namedBrowseFixture) SourcePackages(context.Context, gamesource.Source) ([]string, error) {
	return []string{"pkg.game"}, nil
}
func (namedBrowseFixture) SourceFiles(context.Context, gamesource.Source, string, string, int) ([]emu.ResourceEntry, error) {
	return []emu.ResourceEntry{{Name: "files", Directory: true}}, nil
}
func TestNamedImportBrowseOptIn(t *testing.T) {
	svr := &server{mgr: namedBrowseFixture{}}
	call := func(body string, out any) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/game-sources/browse", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		svr.handleGameBrowse(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	for _, src := range []string{"mumu", "ldplayer", "modavd"} {
		var apps []emu.ImportApp
		call(`{"source":0,"player":"`+src+`","target":2,"names":true}`, &apps)
		if len(apps) != 1 || apps[0].Package != "pkg.game" || apps[0].Name != "测试游戏" || apps[0].APKBytes != 2 {
			t.Fatalf("%s: %+v", src, apps)
		}
	}
	var pkgs []string
	call(`{"source":0,"player":"mumu"}`, &pkgs)
	if len(pkgs) != 1 || pkgs[0] != "pkg.game" {
		t.Fatal(pkgs)
	}
	var files []emu.ResourceEntry
	call(`{"source":0,"player":"mumu","names":true,"package":"pkg.game"}`, &files)
	if len(files) != 1 || files[0].Name != "files" {
		t.Fatal(files)
	}
}
