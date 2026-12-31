// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
)

// resetSizeCache starts a test with nothing counted and the real clock, and leaves it so.
func resetSizeCache(t *testing.T) {
	t.Helper()
	clear(sizeCache.entries)
	t.Cleanup(func() {
		clear(sizeCache.entries)
		sizeCacheNow = time.Now
	})
}

// countingSource is a source emulator that answers the commands that count a game, the way a guest does, and counts
// how many times it was asked for a size. apk and per are the bytes of the APK and of each resource; obb lists the
// OBB folder; failSize makes every size command fail.
type countingSource struct {
	*scriptedGuest
	mu2      sync.Mutex
	apk, per int
	obb      string
	failSize bool
}

func newCountingSource() *countingSource {
	c := &countingSource{apk: 1000, per: 5000}
	c.scriptedGuest = &scriptedGuest{reply: func(script string) (string, error) {
		c.mu2.Lock()
		defer c.mu2.Unlock()
		switch {
		case strings.Contains(script, "pm path --user 0"):
			return "package:/data/app/~~x/a.game-1/base.apk\n", nil
		case strings.Contains(script, "-mindepth 1 -maxdepth 1"):
			return c.obb, nil
		case strings.Contains(script, "-type f -print0 |"):
			if c.failSize {
				return "", errors.New("adb: device offline")
			}
			if strings.Contains(script, "/data/app/") {
				return strconv.Itoa(c.apk), nil
			}
			return strconv.Itoa(c.per), nil
		case strings.Contains(script, `[ -r "$p" ]`):
			return "", nil
		}
		return "", nil
	}}
	return c
}

// sizeCommands is how often the source was asked for a size (the APKs count as one, each resource as one).
func (c *countingSource) sizeCommands() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, s := range c.scripts {
		if strings.Contains(s, "-type f -print0 |") {
			n++
		}
	}
	return n
}

func (c *countingSource) set(f func()) {
	c.mu2.Lock()
	defer c.mu2.Unlock()
	f()
}

func sizeTestManager(t *testing.T) *Service { return rootManager(t) }

// The estimate counts what the games move on the source once and keeps the count for itself: asking again about the
// same selection within the minutes does not count twice. The import counts for itself: it never takes the
// estimate's count, and leaves it for the estimate. Another selection, source or root is another count.
func TestEstimateCountsAreKeptForTheEstimateOnly(t *testing.T) {
	resetSizeCache(t)
	ctx := context.Background()
	m := sizeTestManager(t)
	src := newCountingSource()
	dev := src.device()
	mumu := gamesource.Source{Kind: "mumu", Index: 0}
	g := ImportGame{Package: "a.game", Data: []string{"files/res"}}

	est, err := m.gameSizesFor(ctx, dev, mumu, g, true)
	if err != nil {
		t.Fatal(err)
	}
	if est.APKBytes != 1000 || est.ResourceBytes != 5000 || len(est.Resources) != 1 || src.sizeCommands() != 2 {
		t.Fatalf("first count %+v after %d size commands", est, src.sizeCommands())
	}
	// asked again for the same selection (the user ticked and unticked something else): no new count
	if again, err := m.gameSizesFor(ctx, dev, mumu, g, true); err != nil || again.ResourceBytes != 5000 || src.sizeCommands() != 2 {
		t.Fatalf("second estimate %+v %v, size commands %d", again, err, src.sizeCommands())
	}
	// another selection of the same app is counted; the first one stays
	more := ImportGame{Package: "a.game", Data: []string{"files/res", "files/more"}}
	if gs, err := m.gameSizesFor(ctx, dev, mumu, more, true); err != nil || gs.ResourceBytes != 10000 || src.sizeCommands() != 5 {
		t.Fatalf("other selection %+v %v, size commands %d", gs, err, src.sizeCommands())
	}
	if _, err := m.gameSizesFor(ctx, dev, mumu, g, true); err != nil || src.sizeCommands() != 5 {
		t.Fatalf("the first selection was forgotten: %d size commands", src.sizeCommands())
	}
	// the import counts for itself: it does not take the estimate's count, and does not spend it either
	if gs, err := m.gameSizesFor(ctx, dev, mumu, g, false); err != nil || gs.ResourceBytes != 5000 || src.sizeCommands() != 7 {
		t.Fatalf("the import did not count again: %+v %v, size commands %d", gs, err, src.sizeCommands())
	}
	if _, err := m.gameSizesFor(ctx, dev, mumu, g, false); err != nil || src.sizeCommands() != 9 {
		t.Fatalf("a second import reused a count: %d size commands", src.sizeCommands())
	}
	// the estimate's own count survived the imports: asking the estimate again does not count
	if _, err := m.gameSizesFor(ctx, dev, mumu, g, true); err != nil || src.sizeCommands() != 9 {
		t.Fatalf("the estimate counted again after imports: %d size commands", src.sizeCommands())
	}
	// another source, another app, another root: not the same count
	if _, err := m.gameSizesFor(ctx, dev, gamesource.Source{Kind: "mumu", Index: 1}, more, true); err != nil || src.sizeCommands() != 12 {
		t.Fatalf("other source: %d size commands", src.sizeCommands())
	}
	if _, err := m.gameSizesFor(ctx, dev, gamesource.Source{Kind: "ldplayer", Index: 0}, more, true); err != nil || src.sizeCommands() != 15 {
		t.Fatalf("other kind of source: %d size commands", src.sizeCommands())
	}
	if _, err := sizeTestManager(t).gameSizesFor(ctx, dev, mumu, more, true); err != nil || src.sizeCommands() != 18 {
		t.Fatalf("other root: %d size commands", src.sizeCommands())
	}
	// the order the folders were ticked in does not make another selection
	reordered := ImportGame{Package: "a.game", Data: []string{"files/more", "files/res"}}
	if key := sizeKey(m, mumu, reordered); key != sizeKey(m, mumu, more) {
		t.Fatalf("keys differ for the same folders: %q %q", key, sizeKey(m, mumu, more))
	}
}

func TestStaleOrUnusableCountsAreCountedAgain(t *testing.T) {
	resetSizeCache(t)
	ctx := context.Background()
	m := sizeTestManager(t)
	src := newCountingSource()
	dev := src.device()
	mumu := gamesource.Source{Kind: "mumu", Index: 0}
	g := ImportGame{Package: "a.game", Data: []string{"files/res"}}
	now := time.Unix(1_800_000_000, 0)
	sizeCacheNow = func() time.Time { return now }

	if _, err := m.gameSizesFor(ctx, dev, mumu, g, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(sizeCacheTTL - time.Second)
	if _, err := m.gameSizesFor(ctx, dev, mumu, g, true); err != nil || src.sizeCommands() != 2 {
		t.Fatalf("a count of %v ago was not used: %d size commands", sizeCacheTTL-time.Second, src.sizeCommands())
	}
	now = now.Add(2 * time.Second)
	if _, err := m.gameSizesFor(ctx, dev, mumu, g, true); err != nil || src.sizeCommands() != 4 {
		t.Fatalf("an old count was used: %d size commands", src.sizeCommands())
	}
	// an OBB file that appeared since: the import counts what the source has now (a kept count is not used, and a
	// kept estimate whose list differs is not used either)
	src.set(func() { src.obb = "\x00./main.obb\x00" })
	gs, err := m.gameSizesFor(ctx, dev, mumu, g, false)
	if err != nil || len(gs.Resources) != 2 || gs.ResourceBytes != 10000 {
		t.Fatalf("count with the new OBB: %+v %v", gs, err)
	}
	// a count that fails says why and is not kept
	src.set(func() { src.failSize = true })
	before := src.sizeCommands()
	if _, err := m.gameSizesFor(ctx, dev, mumu, g, true); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("err = %v", err)
	}
	src.set(func() { src.failSize = false })
	if gs, err := m.gameSizesFor(ctx, dev, mumu, g, true); err != nil || gs.ResourceBytes != 10000 || src.sizeCommands() <= before+1 {
		t.Fatalf("after the failure: %+v %v, size commands %d (was %d)", gs, err, src.sizeCommands(), before)
	}
	// a package name that is no package name is refused before the source is asked anything
	asked := len(src.scripts)
	if _, err := m.gameSizesFor(ctx, dev, mumu, ImportGame{Package: "../x"}, true); errs.CodeOf(err) != errs.InvalidArgument || len(src.scripts) != asked {
		t.Fatalf("bad package: %v", err)
	}
}

// The counts of one import: made when the import starts, for every game, even when the estimate counted the same
// selection minutes ago (the game may have written files since). The estimate's own count is kept for the estimate.
func TestMeasureGamesCountsAgainWhenTheImportStarts(t *testing.T) {
	resetSizeCache(t)
	ctx := context.Background()
	m := sizeTestManager(t)
	src := newCountingSource()
	dev := src.device()
	mumu := gamesource.Source{Kind: "mumu", Index: 0}
	games := []ImportGame{{Package: "a.game", Data: []string{"files/res"}}, {Package: "b.game"}}
	estimate := []ImportEstimateGame{{ImportApp: ImportApp{Package: "a.game"}, Data: []string{"files/res"}}, {ImportApp: ImportApp{Package: "b.game"}}}
	if _, err := m.estimateExternalOn(ctx, dev, mumu, estimate); err != nil {
		t.Fatal(err)
	}
	counted := src.sizeCommands()
	if counted != 3 { // a.game: its APK and one folder; b.game: its APK (no folder picked)
		t.Fatalf("estimate counted with %d size commands", counted)
	}
	// the import that follows counts again: the estimate's count is not used
	sizes, err := m.measureGames(ctx, dev, mumu, games)
	if err != nil {
		t.Fatal(err)
	}
	if src.sizeCommands() != counted+3 {
		t.Fatalf("the import did not count again: %d size commands after the estimate's %d", src.sizeCommands(), counted)
	}
	if sizes["a.game"].ResourceBytes != 5000 || sizes["b.game"].ResourceBytes != 0 || sizes["a.game"].APKBytes != 1000 {
		t.Fatalf("sizes = %+v", sizes)
	}
	// a second import counts for itself again
	if _, err := m.measureGames(ctx, dev, mumu, games); err != nil || src.sizeCommands() != counted+6 {
		t.Fatalf("second import: %v, size commands %d", err, src.sizeCommands())
	}
	// the estimate's count survived both imports: the estimate asked again does not count
	if _, err := m.estimateExternalOn(ctx, dev, mumu, estimate); err != nil || src.sizeCommands() != counted+6 {
		t.Fatalf("the estimate counted again after imports: %v, size commands %d", err, src.sizeCommands())
	}
	// the games reach importGame through the context, only when the folders are the ones counted
	gctx := withImportSizes(ctx, sizes)
	if gs, ok := importSizesFor(gctx, "a.game", sizes["a.game"].Resources); !ok || gs.ResourceBytes != 5000 {
		t.Fatalf("importSizesFor = %+v %v", gs, ok)
	}
	if _, ok := importSizesFor(gctx, "a.game", []string{"/sdcard/Android/data/a.game/files/other"}); ok {
		t.Fatal("a count for other folders was used")
	}
	if _, ok := importSizesFor(gctx, "c.game", nil); ok {
		t.Fatal("a count for another app was used")
	}
	if _, ok := importSizesFor(ctx, "a.game", nil); ok {
		t.Fatal("a count from nowhere")
	}
	// a game that cannot be counted ends it before anything moves
	src.set(func() { src.failSize = true })
	if _, err := m.measureGames(ctx, dev, mumu, []ImportGame{{Package: "z.game"}}); err == nil {
		t.Fatal("a failed count did not fail the import")
	}
}

func TestEstimateExternalOn(t *testing.T) {
	resetSizeCache(t)
	ctx := context.Background()
	m := sizeTestManager(t)
	src := newCountingSource()
	dev := src.device()
	mumu := gamesource.Source{Kind: "mumu", Index: 0}
	one := []ImportEstimateGame{{ImportApp: ImportApp{Package: "a.game"}, Data: []string{"files/res"}}}
	two := append(slicesClone(one), ImportEstimateGame{ImportApp: ImportApp{Package: "b.game"}, Data: []string{"files/x", "files/y"}})

	est, err := m.estimateExternalOn(ctx, dev, mumu, one)
	want := EstimateImportTime(ImportEstimateInput{Bytes: 1000 + 5000, Installs: 1})
	if err != nil || est != want || est.SpeedFrom != "default" {
		t.Fatalf("one app: %+v %v, want %+v", est, err, want)
	}
	est, err = m.estimateExternalOn(ctx, dev, mumu, two)
	want = EstimateImportTime(ImportEstimateInput{Bytes: (1000 + 5000) + (1000 + 10000), Installs: 2})
	if err != nil || est != want {
		t.Fatalf("two apps: %+v %v, want %+v", est, err, want)
	}
	// this kind of source has its own last speed
	m.recordImportSpeed(measuredJob(t, "mumu"))
	est, _ = m.estimateExternalOn(ctx, dev, mumu, one)
	if est.SpeedFrom != "last" || math.Abs(float64(est.Speed)-60*mib) > 0.01*60*mib {
		t.Fatalf("with the last speed: %+v", est)
	}
	if est, _ = m.estimateExternalOn(ctx, dev, gamesource.Source{Kind: "ldplayer", Index: 0}, one); est.SpeedFrom != "default" {
		t.Fatalf("another kind of source: %+v", est)
	}
	// a failed count gives no estimate, not a part of one
	src.set(func() { src.failSize = true })
	if est, err := m.estimateExternalOn(ctx, dev, gamesource.Source{Kind: "mumu", Index: 3}, two); err == nil || est != (ImportEstimate{}) {
		t.Fatalf("failed count: %+v %v", est, err)
	}
}

func slicesClone[T any](s []T) []T { return append([]T(nil), s...) }

// The estimate asks an emulator only while it runs: it does not start one.
func TestSourceReadyPlayer(t *testing.T) {
	players := []gamesource.Player{
		{Source: gamesource.Source{Kind: "mumu", Index: 0, Install: "aa"}, Ready: true, Port: 16384},
		{Source: gamesource.Source{Kind: "mumu", Index: 1, Install: "aa"}, Running: true, Ready: false},
		{Source: gamesource.Source{Kind: "mumu", Index: 2, Install: "aa"}, Ready: true, Port: 0},
		{Source: gamesource.Source{Kind: "mumu", Index: 3, Install: "aa"}, Ready: true, Port: 16416, Error: 1},
		{Source: gamesource.Source{Kind: "mumu", Index: 4, Install: "bb"}, Ready: true, Port: 16448},
		{Source: gamesource.Source{Kind: "ldplayer", Index: 0, Install: "ld14"}},
		{Source: gamesource.Source{Kind: "ldplayer", Index: 0, Install: "ld9"}, Ready: true, Port: 5555},
	}
	for _, tc := range []struct {
		name   string
		source gamesource.Source
		want   bool
	}{
		{"ready", gamesource.Source{Kind: "mumu", Index: 0, Install: "aa"}, true},
		{"ready, installation not given", gamesource.Source{Kind: "mumu", Index: 0}, true},
		{"not ready", gamesource.Source{Kind: "mumu", Index: 1, Install: "aa"}, false},
		{"no port", gamesource.Source{Kind: "mumu", Index: 2, Install: "aa"}, false},
		{"an error", gamesource.Source{Kind: "mumu", Index: 3, Install: "aa"}, false},
		{"another installation of the same number", gamesource.Source{Kind: "mumu", Index: 4, Install: "aa"}, false},
		{"another kind of player", gamesource.Source{Kind: "ldplayer", Index: 1}, false},
		{"LDPlayer 9 is ready", gamesource.Source{Kind: "ldplayer", Index: 0, Install: "ld9"}, true},
		{"LDPlayer 14 is off", gamesource.Source{Kind: "ldplayer", Index: 0, Install: "ld14"}, false},
		{"unqualified LDPlayer uses the first installation", gamesource.Source{Kind: "ldplayer", Index: 0}, false},
		{"not listed", gamesource.Source{Kind: "mumu", Index: 9}, false},
	} {
		if got := sourceReadyPlayer(players, tc.source); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	if sourceReadyPlayer(nil, gamesource.Source{Kind: "mumu"}) {
		t.Error("no players: ready")
	}
}

func TestManualEstimateDoesNotRediscoverInstallations(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "shell"), 0700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "shell", "MuMuManager.exe")
	if err := os.WriteFile(exe, nil, 0600); err != nil {
		t.Fatal(err)
	}
	manual, err := gamesource.FromFolder(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	// An unavailable manual source stays unavailable even when other installations exist.
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	setTestVar(t, &listExternalSources, func(context.Context) ([]gamesource.Player, error) {
		t.Fatal("scanned automatic sources during a manual estimate")
		return nil, nil
	})
	s := gamesource.Source{Kind: "mumu", Install: manual.ID(), Manual: manual}
	games := []ImportEstimateGame{{ImportApp: ImportApp{Package: "example.game"}}}
	if _, err := (&Service{}).estimateExternal(t.Context(), s, games); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("unavailable source: %v", err)
	}
}

// The estimate asks an emulator only while it runs: a source that is off is refused before anything is connected
// to, and one that closes while the sizes are counted ends the estimate refused too. Nothing is started and
// nothing is connected to a second time (the connect is the one seam that could reach a launcher).
func TestEstimateExternalNeverStartsTheSource(t *testing.T) {
	setTestVar(t, &tryOffline, func(context.Context, gamesource.Source) (importDevice, error) {
		return importDevice{}, errors.ErrUnsupported
	})
	resetSizeCache(t)
	m, starts := previewTestManager(t)
	mumu := gamesource.Source{Kind: "mumu", Index: 0}
	games := []ImportEstimateGame{{ImportApp: ImportApp{Package: "a.game"}, Data: []string{"files/res"}}}
	offline := []gamesource.Player{{Source: mumu, Name: "MuMu"}}
	connected := 0
	setTestVar(t, &connectEstimateSource, func(_ *Service, _ context.Context, _ gamesource.Source) (importDevice, error) {
		connected++
		return importDevice{}, errors.New("不应该连到一个没在运行的来源")
	})

	// off in the listing: refused at once, nothing connected to
	setTestVar(t, &listExternalSources, func(context.Context) ([]gamesource.Player, error) { return offline, nil })
	if _, err := m.estimateExternal(context.Background(), mumu, games); errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "没法估算") {
		t.Fatalf("off source: err = %v, want not_ready saying no estimate", err)
	}
	if connected != 0 || len(*starts) != 0 {
		t.Fatalf("connected %d times and started %v for a source that is off", connected, *starts)
	}

	// running in the listing, closes while the sizes are counted: the count fails, the listing is read again and
	// says the source is gone; the estimate is refused, not retried with a start
	ready := []gamesource.Player{{Source: mumu, Name: "MuMu", Running: true, Ready: true, Port: 16384}}
	asked := 0
	setTestVar(t, &listExternalSources, func(context.Context) ([]gamesource.Player, error) {
		asked++
		if asked == 1 {
			return ready, nil
		}
		return offline, nil
	})
	src := newCountingSource()
	src.set(func() { src.failSize = true })
	setTestVar(t, &connectEstimateSource, func(_ *Service, _ context.Context, _ gamesource.Source) (importDevice, error) {
		connected++
		return src.device(), nil
	})
	if _, err := m.estimateExternal(context.Background(), mumu, games); errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "没法估算") {
		t.Fatalf("source that closed while counting: err = %v, want not_ready saying no estimate", err)
	}
	if asked != 2 || connected != 1 || len(*starts) != 0 {
		t.Fatalf("listings %d, connects %d, starts %v", asked, connected, *starts)
	}

	// a count that fails while the source is still running keeps its own error, not a refusal
	src.set(func() { src.failSize = true })
	setTestVar(t, &listExternalSources, func(context.Context) ([]gamesource.Player, error) { return ready, nil })
	if _, err := m.estimateExternal(context.Background(), mumu, games); err == nil || errs.CodeOf(err) == errs.NotReady || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("count failure with the source still running: err = %v, want the counting error", err)
	}
}

// gameSourceConnected (the estimate's connect) refuses a local source that is off instead of starting it; the
// browsing and import connect (gameSource) still starts it (the fake launcher records the starts here).
func TestGameSourceConnectedRefusesAClosedLocalSource(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "1")
	m, starts := previewTestManager(t, 1, 2)
	markPreviewTestEngine(t, m, 2, engine.Next)
	if _, err := m.gameSourceConnected(context.Background(), gamesource.Source{Kind: "modavd", Index: 1}, 2); errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "没法估算") {
		t.Fatalf("closed local source: err = %v, want not_ready saying no estimate", err)
	}
	if len(*starts) != 0 {
		t.Fatalf("started %v for a source that is off", *starts)
	}
}

// What the estimate says for a local source from the state of the two instances: the ones that are not running are
// started and shut down by the import, and so are the ones browsing started.
func TestEstimateLocalImport(t *testing.T) {
	const bytes = 800 * mib // 20 s at the default 40 MiB/s
	const base = 20 + importInstallSeconds
	for _, tc := range []struct {
		name                         string
		srcRun, dstRun, srcBr, dstBr bool
		want                         int
	}{
		{"nothing runs", false, false, false, false, base + importSourceBootSeconds + importTargetBootSeconds + importSourceStopSeconds + importTargetStopSeconds},
		{"both run, the user's own", true, true, false, false, base},
		{"the source was started by browsing", true, true, true, false, base + importSourceStopSeconds},
		{"the target was started by browsing", true, true, false, true, base + importTargetStopSeconds},
		{"only the target is off", true, false, false, false, base + importTargetBootSeconds + importTargetStopSeconds},
		{"only the source is off", false, true, false, false, base + importSourceBootSeconds + importSourceStopSeconds},
	} {
		if got := estimateLocalImport(bytes, 1, tc.srcRun, tc.dstRun, tc.srcBr, tc.dstBr, 0); got.Seconds != tc.want {
			t.Errorf("%s: %d s, want %d", tc.name, got.Seconds, tc.want)
		}
	}
	if got := estimateLocalImport(bytes, 3, true, true, false, false, 80*mib); got.Seconds != 10+3*importInstallSeconds || got.SpeedFrom != "last" {
		t.Errorf("three apps at the last speed: %+v", got)
	}
}

func TestSizeCacheStaysSmall(t *testing.T) {
	resetSizeCache(t)
	for k := 0; k < 3*sizeCacheMax; k++ {
		storeSizes(strings.Repeat("k", k+1), gameSizes{})
	}
	sizeCache.mu.Lock()
	n := len(sizeCache.entries)
	sizeCache.mu.Unlock()
	if n > sizeCacheMax {
		t.Fatalf("%d entries kept", n)
	}
}
