//go:build windows

package ui

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
)

func TestManualGameFolderSession(t *testing.T) {
	h := newHarness(t, nil)
	const pick = "/api/game-sources/pick"
	var dir string
	calls := 0
	h.s.folders.pick = func(string) (string, error) { calls++; return dir, nil }
	expectError(t, h.do("POST", pick, `{"path":"untrusted"}`), 400, errs.Usage)
	if calls != 0 {
		t.Fatal("a supplied path opened the picker")
	}
	var rows []gamesource.Player
	expect(t, h.do("POST", pick, "{}"), 200, &rows)
	if rows == nil || len(rows) != 0 {
		t.Fatalf("cancel = %+v", rows)
	}
	dir = t.TempDir()
	expectError(t, h.do("POST", pick, "{}"), 404, errs.NotFound)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "nx_main"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nx_main", "MuMuManager.exe"), data, 0700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		expect(t, h.do("POST", pick, "{}"), 200, &rows)
		if len(rows) != 1 || rows[0].Name != "Manual" || rows[0].Install == "" || rows[0].Manual != nil {
			t.Fatalf("manual list = %+v", rows)
		}
	}
	id := rows[0].Install
	expect(t, h.do("GET", "/api/game-sources?target=3", ""), 200, &rows)
	if len(rows) != 2 || rows[0].Name != "MuMu" || rows[1].Install != id {
		t.Fatalf("merged list = %+v", rows)
	}
	body := fmt.Sprintf(`{"player":"mumu","source":0,"installation":%q,"games":[{"package":"example.game"}]}`, id)
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/import-game", body), 202, &j)
	h.waitJob(j.ID, stateIs(stateDone))
	h.f.mu.Lock()
	source := h.f.imports[0]
	h.f.mu.Unlock()
	if source.Manual == nil || source.Manual.ID() != id {
		t.Fatal("job lost the manual source")
	}
	if p, err := gamesource.Connect(t.Context(), source); err != nil || p.Port != 16384 || p.Install != id {
		t.Fatalf("connect = %+v, %v", p, err)
	}
	other := newHarness(t, nil)
	expect(t, other.do("GET", "/api/game-sources", ""), 200, &rows)
	if len(rows) != 1 || rows[0].Name != "MuMu" {
		t.Fatalf("folder survived the session: %+v", rows)
	}
}

func (b fakeBackend) ADBSource(_ context.Context, port int) (gamesource.Player, error) {
	return gamesource.Player{Source: gamesource.Source{Kind: "adb", Index: port, Install: strings.Repeat("a", 64)}, Port: port}, nil
}

func TestDirectADBInput(t *testing.T) {
	h := newHarness(t, nil)
	const endpoint = "/api/game-sources/adb"
	expectError(t, h.do("POST", endpoint, `{"port":58526,"host":"elsewhere"}`), 400, errs.Usage)
	var p gamesource.Player
	expect(t, h.do("POST", endpoint, `{"port":58526}`), 200, &p)
	if !p.DirectADB() || p.Port != 58526 {
		t.Fatal(p)
	}
	expectError(t, h.do("POST", "/api/game-sources/browse", `{"player":"adb","source":58526}`), 400, errs.InvalidArgument)
	body := fmt.Sprintf(`{"player":"adb","source":58526,"installation":%q,"games":[{"package":"a.game"}]}`, p.Install)
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/import-game", body), 202, &j)
	h.waitJob(j.ID, stateIs(stateDone))
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if len(h.f.imports) != 1 || h.f.imports[0] != p.Source {
		t.Fatalf("changed source: %+v", h.f.imports)
	}
}

// The source list and a local source's browse carry the import's target (the instance the dialog is for), so the back
// end can leave out and refuse a source the import could not use; a bad target is refused before the back end.
func TestGameSourcesCarryTheImportTarget(t *testing.T) {
	h := newHarness(t, nil)
	calls := func() []string {
		h.f.mu.Lock()
		defer h.f.mu.Unlock()
		return slices.Clone(h.f.sourceCalls)
	}
	var players []gamesource.Player
	expect(t, h.do("GET", "/api/game-sources?target=4", ``), 200, &players)
	expect(t, h.do("GET", "/api/game-sources", ``), 200, &players)
	expectError(t, h.do("GET", "/api/game-sources?target=5", ``), 400, errs.InvalidArgument)
	expectError(t, h.do("GET", "/api/game-sources?target=abc", ``), 400, errs.InvalidArgument)
	var apps []emu.ImportApp
	expect(t, h.do("POST", "/api/game-sources/browse", `{"player":"modavd","source":2,"target":0}`), 200, &apps)
	expect(t, h.do("POST", "/api/game-sources/browse", `{"player":"modavd","source":2}`), 200, &apps)
	var entries []emu.ResourceEntry
	expect(t, h.do("POST", "/api/game-sources/browse", `{"player":"modavd","source":2,"target":4,"package":"example.game"}`), 200, &entries)
	if got, want := calls(), []string{"players 4", "players -1", "apps 2 0", "apps 2 -1", "files 2 4"}; !slices.Equal(got, want) {
		t.Fatalf("source calls = %v, want %v", got, want)
	}
}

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
	expect(t, h.do("POST", "/api/game-sources/browse/end", `{"player":"mumu","source":0,"browse_id":"page-a"}`), 200, nil)
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/import-game", `{"player":"mumu","source":0,"browse_id":"page-b","games":[{"package":"example.game","data":["files/resources"]}]}`), 202, &j)
	if j.Index != 3 || j.Kind != kindGameImport || j.Target != "mumu-0 example.game+files/resources" {
		t.Fatal(j)
	}
	h.waitJob(j.ID, stateIs(stateDone))
	h.f.mu.Lock()
	endID := h.f.browseEnds[len(h.f.browseEnds)-1].BrowseID
	jobID := h.f.imports[len(h.f.imports)-1].BrowseID
	h.f.mu.Unlock()
	if endID != "page-a" || jobID != "page-b" {
		t.Fatalf("end=%q job=%q", endID, jobID)
	}
	expect(t, h.do("POST", "/api/instances/3/import-game", `{"player":"modavd","source":2,"games":[{"package":"example.game"}]}`), 202, &j)
	h.waitJob(j.ID, stateIs(stateDone))
	// Two installations of an emulator number their instances alike: each is a source of its own.
	for _, install := range []string{"aaaa", "bbbb"} {
		expect(t, h.do("POST", "/api/instances/3/import-game", `{"player":"ldplayer","source":0,"installation":"`+install+`","games":[{"package":"example.game"}]}`), 202, &j)
		if j.Target != "ldplayer-0@"+install+" example.game" {
			t.Fatal(j.Target)
		}
		h.waitJob(j.ID, stateIs(stateDone))
	}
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

func (b fakeBackend) SourcePlayers(_ context.Context, target int) ([]gamesource.Player, error) {
	b.f.mu.Lock()
	b.f.sourceCalls = append(b.f.sourceCalls, fmt.Sprintf("players %d", target))
	b.f.mu.Unlock()
	return []gamesource.Player{{Source: gamesource.Source{Kind: "mumu", Index: 0}, Name: "MuMu"}}, nil
}

func (b fakeBackend) BrowseSourceApps(ctx context.Context, source gamesource.Source, target int) ([]emu.ImportApp, error) {
	if source.Kind == "modavd" {
		return b.SourceApps(ctx, source, target)
	}
	return []emu.ImportApp{{Package: "example.game", Name: "示例游戏"}, {Package: "example.unnamed"}}, nil
}

func (fakeBackend) SourcePackages(context.Context, gamesource.Source) ([]string, error) {
	return []string{"example.game"}, nil
}

func (b fakeBackend) SourceApps(_ context.Context, source gamesource.Source, target int) ([]emu.ImportApp, error) {
	b.f.mu.Lock()
	b.f.sourceCalls = append(b.f.sourceCalls, fmt.Sprintf("apps %d %d", source.Index, target))
	b.f.mu.Unlock()
	return []emu.ImportApp{{Package: "example.game", Name: "Example", APKBytes: 100, ResourceBytes: 200}}, nil
}

func (b fakeBackend) SourceFiles(_ context.Context, source gamesource.Source, _, _ string, target int) ([]emu.ResourceEntry, error) {
	b.f.mu.Lock()
	b.f.sourceCalls = append(b.f.sourceCalls, fmt.Sprintf("files %d %d", source.Index, target))
	b.f.mu.Unlock()
	return []emu.ResourceEntry{{Name: "resources", Directory: true}}, nil
}

func (b fakeBackend) ImportGames(ctx context.Context, _ int, source gamesource.Source, games []emu.ImportGame, progress func(emu.Progress)) ([]emu.GameImportResult, error) {
	b.f.mu.Lock()
	b.f.imports = append(b.f.imports, source)
	reports, gate := slices.Clone(b.f.importProgress), b.f.importGate
	b.f.mu.Unlock()
	for _, p := range reports {
		progress(p)
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, canceledErr(ctx)
		}
	}
	return []emu.GameImportResult{{Package: games[0].Package}}, nil
}

// EstimateImportGames answers with the back end's own function over the sizes it was given, so that a test can tell
// that the page's numbers are the ones of emu.
func (b fakeBackend) EstimateImportGames(ctx context.Context, target int, source gamesource.Source, apps []emu.ImportEstimateGame) (emu.ImportEstimate, error) {
	var bytes int64
	var data []string
	for _, a := range apps {
		bytes += a.APKBytes + a.ResourceBytes
		data = append(data, a.Package+":"+strings.Join(a.Data, "+"))
	}
	b.f.mu.Lock()
	b.f.estimates = append(b.f.estimates, fmt.Sprintf("%s %d %d %d %d %s", source.Kind, source.Index, target, bytes, len(apps), strings.Join(data, ",")))
	gate := b.f.estimateGate
	b.f.mu.Unlock()
	if gate != nil { // a source that takes its time counting
		select {
		case <-gate:
		case <-ctx.Done():
			b.f.mu.Lock()
			b.f.estimateCanceled++
			b.f.mu.Unlock()
			return emu.ImportEstimate{}, canceledErr(ctx)
		}
	}
	if source.Kind != "modavd" {
		if source.Index == 9 {
			return emu.ImportEstimate{}, errs.New(errs.NotReady, "源模拟器没有在运行，没法估算")
		}
		// a vendor emulator counts its own sizes: 1 GiB for each app here
		return emu.EstimateImportTime(emu.ImportEstimateInput{Bytes: int64(len(apps)) << 30, Installs: len(apps)}), nil
	}
	if target != 4 {
		return emu.ImportEstimate{}, errs.New(errs.Unsupported, "只能导入到新类型实例")
	}
	return emu.EstimateImportTime(emu.ImportEstimateInput{Bytes: bytes, Installs: len(apps), BootTarget: true, StopTarget: true}), nil
}

func (b fakeBackend) EndSourceBrowse(_ context.Context, s gamesource.Source) {
	b.f.mu.Lock()
	b.f.browseEnds = append(b.f.browseEnds, s)
	b.f.mu.Unlock()
}

// POST /api/game-sources/estimate: the time of the apps the dialog ticked, from the sizes its listing gave. The same
// number the back end works out; a request body the page should not send is refused as everywhere else.
func TestGameImportEstimate(t *testing.T) {
	h := newHarness(t, nil)
	body := `{"player":"modavd","source":2,"target":4,"games":[{"package":"a.game","apk_bytes":1073741824,"resource_bytes":9663676416},{"package":"b.game","apk_bytes":100,"resource_bytes":0}]}`
	var got emu.ImportEstimate
	expect(t, h.do("POST", "/api/game-sources/estimate", body), 200, &got)
	want := emu.EstimateImportTime(emu.ImportEstimateInput{Bytes: 10<<30 + 100, Installs: 2, BootTarget: true, StopTarget: true})
	if got != want || got.Seconds <= 0 || got.SpeedFrom != "default" {
		t.Fatalf("estimate = %+v, want %+v", got, want)
	}
	h.f.mu.Lock()
	calls := slices.Clone(h.f.estimates)
	h.f.mu.Unlock()
	if !slices.Equal(calls, []string{"modavd 2 4 10737418340 2 a.game:,b.game:"}) {
		t.Fatalf("calls = %v", calls)
	}
	// the rows of the listing can be sent back whole (estimate_seconds is a field of them)
	expect(t, h.do("POST", "/api/game-sources/estimate", `{"player":"modavd","source":2,"target":4,"games":[{"package":"a.game","name":"A","apk_bytes":1,"resource_bytes":2,"estimate_seconds":9}]}`), 200, nil)
	expectError(t, h.do("POST", "/api/game-sources/estimate", `{"player":"modavd","source":2,"target":4,"seconds":5,"games":[{"package":"a.game"}]}`), 400, errs.Usage)
	expectError(t, h.do("POST", "/api/game-sources/estimate", `{"player":"modavd","source":2,"target":4,"games":[{"package":"a.game","apk_bytes":1,"speed":9}]}`), 400, errs.Usage)
	expectError(t, h.do("POST", "/api/game-sources/estimate", `{"player":"modavd","source":2,"games":[{"package":"a.game"}]}`), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/game-sources/estimate", `{"player":"modavd","source":2,"target":4,"games":[]}`), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/game-sources/estimate", `{"source":2,"target":4,"games":[{"package":"a.game"}]}`), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/game-sources/estimate", `{"player":"modavd","source":2,"target":3,"games":[{"package":"a.game"}]}`), 422, errs.Unsupported)
}

// MuMu and LDPlayer: the page does not know the sizes, so the request names the apps and the resource folders picked
// for them and the back end counts; no target is needed (the source is not started for it), an emulator that is not
// running is refused, and the same strict body applies.
func TestGameImportEstimateOfAVendorEmulator(t *testing.T) {
	h := newHarness(t, nil)
	var got emu.ImportEstimate
	expect(t, h.do("POST", "/api/game-sources/estimate", `{"player":"mumu","source":0,"installation":"fixture","games":[{"package":"a.game","data":["files/res","obb"]},{"package":"b.game"}]}`), 200, &got)
	want := emu.EstimateImportTime(emu.ImportEstimateInput{Bytes: 2 << 30, Installs: 2})
	if got != want {
		t.Fatalf("estimate = %+v, want %+v", got, want)
	}
	h.f.mu.Lock()
	calls := slices.Clone(h.f.estimates)
	h.f.mu.Unlock()
	if !slices.Equal(calls, []string{"mumu 0 -1 0 2 a.game:files/res+obb,b.game:"}) {
		t.Fatalf("calls = %v", calls)
	}
	expect(t, h.do("POST", "/api/game-sources/estimate", `{"player":"ldplayer","source":1,"target":3,"games":[{"package":"a.game"}]}`), 200, nil)
	expectError(t, h.do("POST", "/api/game-sources/estimate", `{"player":"mumu","source":9,"games":[{"package":"a.game"}]}`), 422, errs.NotReady)
	expectError(t, h.do("POST", "/api/game-sources/estimate", `{"player":"mumu","source":0,"games":[]}`), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/game-sources/estimate", `{"player":"mumu","games":[{"package":"a.game"}]}`), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/game-sources/estimate", `{"player":"mumu","source":0,"games":[{"package":"a.game","paths":["x"]}]}`), 400, errs.Usage)
}

// A request the page gives up on (the user changed the ticks) ends the back end's counting: the request context is
// canceled, so a source is not kept busy with answers nobody reads.
func TestGameImportEstimateStopsWhenTheRequestIsGivenUp(t *testing.T) {
	h := newHarness(t, nil)
	gate := make(chan struct{})
	h.f.mu.Lock()
	h.f.estimateGate = gate
	h.f.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, "POST", h.ts.URL+"/api/game-sources/estimate", strings.NewReader(`{"player":"mumu","source":0,"games":[{"package":"a.game"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", h.s.cookieName()+"="+testToken)
	req.Header.Set("Origin", h.ts.URL)
	done := make(chan error, 1)
	go func() {
		resp, err := h.client.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		done <- err
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		h.f.mu.Lock()
		n := len(h.f.estimates)
		h.f.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the estimate never reached the back end")
		}
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("the request was not given up")
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		h.f.mu.Lock()
		n := h.f.estimateCanceled
		h.f.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the back end went on counting after the request was given up")
		}
	}
	close(gate)
}

// The job of an import tells what the transfer says: the estimate on its own line before the bytes move, then the
// time left and the speed while they do, and nothing of the kind in a stage that moves no bytes.
func TestGameImportJobProgressCarriesTheTime(t *testing.T) {
	h := newHarness(t, nil)
	gate := make(chan struct{})
	h.f.mu.Lock()
	h.f.importGate = gate
	h.f.importProgress = []emu.Progress{
		{Step: "estimate", Message: "预计用时：约 5 分钟", Estimate: 300},
	}
	h.f.mu.Unlock()
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/import-game", `{"player":"modavd","source":2,"games":[{"package":"example.game"}]}`), 202, &j)
	v := h.waitJob(j.ID, func(v jobView) bool { return v.Progress != nil && v.Progress.Step == "estimate" })
	if v.Progress.Estimate != 300 || v.Progress.Remaining != 0 || v.Progress.Message != "预计用时：约 5 分钟" {
		t.Fatalf("estimate line: %+v", v.Progress)
	}
	close(gate)
	h.waitJob(j.ID, stateIs(stateDone))

	for _, tc := range []struct {
		name     string
		progress emu.Progress
		remain   float64
		speed    float64
		est      int
		message  string
	}{
		{"copy with a time left", emu.Progress{Step: "copy", Message: "正在导入 example.game（5 / 10 MiB）", Done: 500, Total: 1000, Speed: 83886080, Remaining: 187}, 187, 83886080, 0,
			"正在导入 example.game（5 / 10 MiB），剩余约 3 分钟"},
		{"copy before a time is known", emu.Progress{Step: "copy", Message: "正在导入 example.game（1 / 10 MiB）", Done: 500, Total: 1000}, 0, 0, 0,
			"正在导入 example.game（1 / 10 MiB）"},
		{"install", emu.Progress{Step: "install", Message: "正在安装 example.game…", Done: 500, Total: 1000}, 0, 0, 0, "正在安装 example.game…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := make(chan struct{})
			h.f.mu.Lock()
			h.f.importGate = gate
			h.f.importProgress = []emu.Progress{tc.progress}
			h.f.mu.Unlock()
			var j jobView
			expect(t, h.do("POST", "/api/instances/3/import-game", `{"player":"modavd","source":2,"games":[{"package":"example.game"}]}`), 202, &j)
			v := h.waitJob(j.ID, func(v jobView) bool { return v.Progress != nil && v.Progress.Step == tc.progress.Step })
			if v.Progress.Remaining != tc.remain || v.Progress.Speed != tc.speed || v.Progress.Estimate != tc.est || v.Progress.Done != 500 {
				t.Fatalf("progress %+v", v.Progress)
			}
			// the card and the activity list show the message: the time left is in it, for the byte stage only
			if v.Progress.Message != tc.message {
				t.Fatalf("message %q, want %q", v.Progress.Message, tc.message)
			}
			close(gate)
			h.waitJob(j.ID, stateIs(stateDone))
		})
	}
}
