package ui

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/logx"
	"modavd/internal/root"
)

type selectionBackend struct{ backend }

func (selectionBackend) ImportGames(context.Context, int, gamesource.Source, []emu.ImportGame, func(emu.Progress)) ([]emu.GameImportResult, error) {
	return nil, nil
}

func (selectionBackend) SourcePackages(_ context.Context, source gamesource.Source) ([]string, error) {
	if source.RunningOnly {
		return nil, errs.WithDetail(errs.New(errs.Busy, "stopped"), errs.Reason, "source_stopped")
	}
	return []string{"example.game"}, nil
}

func (b selectionBackend) SourceFiles(ctx context.Context, source gamesource.Source, _, _ string) ([]emu.ResourceEntry, error) {
	_, err := b.SourcePackages(ctx, source)
	return nil, err
}

func TestGameSelectionAcrossPorts(t *testing.T) {
	dir := t.TempDir()
	const path = "/api/instances/3/import-game"
	const data = `{"player":"mumu","source":0,"installation":"fixture","games":[{"package":"example.game","data":["files"]}]}`
	var firstPort int
	start := func(t *testing.T, dir string) (*server, func(string, string, string, int) string) {
		t.Helper()
		r, err := root.New(dir)
		if err != nil {
			t.Fatal(err)
		}
		s, err := newServer(Options{Root: r, newBackend: func(*logx.Logger) backend { return selectionBackend{} }})
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewUnstartedServer(s)
		s.port = ts.Listener.Addr().(*net.TCPAddr).Port
		if s.port == firstPort {
			other := httptest.NewUnstartedServer(s)
			ts.Close()
			ts = other
			s.port = ts.Listener.Addr().(*net.TCPAddr).Port
		}
		ts.Start()
		t.Log(ts.URL)
		t.Cleanup(func() {
			ts.Close()
			s.cancel()
			s.jobCancel()
			s.jobs.waitIdle(5 * time.Second)
		})
		return s, func(method, path, body string, status int) string {
			t.Helper()
			req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.token})
			req.Header.Set("Origin", ts.URL)
			req.Header.Set("Content-Type", "application/json")
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			out, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != status {
				t.Fatalf("%d %s %v", resp.StatusCode, out, err)
			}
			return strings.TrimSpace(string(out))
		}
	}
	t.Run("save", func(t *testing.T) {
		s, do := start(t, dir)
		firstPort = s.port
		do("POST", path, strings.Replace(data, `"package"`, `"overwrite":true,"package"`, 1), 202)
		b, err := os.ReadFile(s.gameSelectionPath(3))
		if err != nil || strings.Contains(string(b), "overwrite") {
			t.Fatalf("stored %s %v", b, err)
		}
	})
	t.Run("restart", func(t *testing.T) {
		_, do := start(t, dir)
		if got := do("GET", path, "", 200); got != data {
			t.Fatal(got)
		}
		if got := do("GET", "/api/instances/4/import-game", "", 200); got != "null" {
			t.Fatal(got)
		}
	})
	t.Run("running only", func(t *testing.T) {
		_, do := start(t, dir)
		for _, extra := range []string{"", `,"package":"example.game"`} {
			body := `{"player":"mumu","source":0,"running_only":true` + extra + "}"
			if got := do("POST", "/api/game-sources/browse", body, 409); !strings.Contains(got, `"reason":"source_stopped"`) {
				t.Fatal(got)
			}
			do("POST", "/api/game-sources/browse", strings.Replace(body, "true", "false", 1), 200)
		}
	})
	t.Run("different root", func(t *testing.T) {
		_, do := start(t, t.TempDir())
		if got := do("GET", path, "", 200); got != "null" {
			t.Fatal(got)
		}
	})
}
