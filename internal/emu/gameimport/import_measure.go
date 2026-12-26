// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

// What an import of a game from a source emulator moves, counted on the source (ModAVD/ModAVD#576): the size of its
// APKs and of each selected resource. importGame always counted it just before the copy; the estimate the import
// dialog shows before the user confirms needs the same numbers earlier. So the count is one piece of code
// (measureResources, measureGameSizes). What the estimate counted is kept for a few minutes (sizeCache), and only
// the estimate itself uses it: asking again about the same selection within those minutes does not count twice.
// The import does not use it: it counts again when it starts (the game may have written files after the estimate,
// and a stale byte count would end the copy with the usual error), and the copy checks every item against its size
// before it publishes it, so a size that changed mid-import ends the import and changes nothing.

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"modavd/internal/errs"
	"modavd/internal/gamesource"
)

// unreadableInfo is the files of one resource the source shell cannot read (they are left out of the copy and of its
// size): how many and one example.
type unreadableInfo struct {
	n       int
	example string
}

// gameSizes is the count of one game: the resources (the guest paths the import copies), the APKs' bytes and each
// resource's readable bytes.
type gameSizes struct {
	Resources     []string
	APKBytes      int64
	Sizes         map[string]int64
	Skipped       map[string]unreadableInfo
	ResourceBytes int64
}

// measureResources counts the readable bytes of each resource. Files the shell user cannot read (a game's crash dumps,
// say) are left out of the copy, so out of the size too.
func measureResources(ctx context.Context, src importDevice, resources []string) (sizes map[string]int64, skipped map[string]unreadableInfo, total int64, err error) {
	sizes = make(map[string]int64, len(resources))
	skipped = make(map[string]unreadableInfo, len(resources))
	for _, f := range resources {
		n, err := importSize(ctx, src, []string{f})
		if err != nil {
			return nil, nil, 0, err
		}
		cnt, skip, example, err := unreadableFiles(ctx, src, f)
		if err != nil {
			return nil, nil, 0, err
		}
		sizes[f] = n - skip
		skipped[f] = unreadableInfo{cnt, example}
		total += sizes[f]
	}
	return sizes, skipped, total, nil
}

// measureGameSizes counts what an import of g moves: its APKs and the resources it selects.
func measureGameSizes(ctx context.Context, src importDevice, g ImportGame, resources []string) (gameSizes, error) {
	apks, err := sourceAPKs(ctx, src, g.Package)
	if err != nil {
		return gameSizes{}, err
	}
	gs := gameSizes{Resources: resources}
	if gs.APKBytes, err = importSize(ctx, src, apks); err != nil {
		return gameSizes{}, err
	}
	gs.Sizes, gs.Skipped, gs.ResourceBytes, err = measureResources(ctx, src, resources)
	return gs, err
}

// ---- what the estimate counted, for the estimate that follows ----

const (
	sizeCacheTTL = 10 * time.Minute
	sizeCacheMax = 64
)

type cachedSizes struct {
	sizes gameSizes
	at    time.Time
}

var sizeCache = struct {
	mu      sync.Mutex
	entries map[string]cachedSizes
}{entries: map[string]cachedSizes{}}

// sizeCacheNow is the clock of the cache; a test replaces it.
var sizeCacheNow = time.Now

// sizeKey names one counted selection: the root (the page builds a Manager for every request), the source, the app
// and the resource folders picked for it. Another selection is another key, so it is counted again.
func sizeKey(m *Service, source gamesource.Source, g ImportGame) string {
	dir := ""
	if m != nil && m.Root != nil {
		dir = m.Root.Dir
	}
	data := slices.Clone(g.Data)
	slices.Sort(data)
	return strings.Join([]string{dir, source.Kind, strconv.Itoa(source.Index), source.Install, g.Package, strings.Join(data, "\x1f")}, "\x00")
}

// lookupSizes is a count of the same selection less than sizeCacheTTL old whose resource list is the one given.
func lookupSizes(key string, resources []string) (gameSizes, bool) {
	sizeCache.mu.Lock()
	defer sizeCache.mu.Unlock()
	e, ok := sizeCache.entries[key]
	if !ok {
		return gameSizes{}, false
	}
	if sizeCacheNow().Sub(e.at) > sizeCacheTTL || !slices.Equal(e.sizes.Resources, resources) {
		delete(sizeCache.entries, key)
		return gameSizes{}, false
	}
	return e.sizes, true
}

func storeSizes(key string, gs gameSizes) {
	sizeCache.mu.Lock()
	defer sizeCache.mu.Unlock()
	now := sizeCacheNow()
	for k, e := range sizeCache.entries {
		if now.Sub(e.at) > sizeCacheTTL {
			delete(sizeCache.entries, k)
		}
	}
	if len(sizeCache.entries) >= sizeCacheMax {
		clear(sizeCache.entries)
	}
	sizeCache.entries[key] = cachedSizes{gs, now}
}

// gameSizesFor is the count of g on src. keep (only the estimate asks with it) uses a recent count of the same
// selection and stores what it counts, so the estimate asked twice in a row does not count twice; without it (the
// import, which counts for itself when it starts) the count is always made again: the source may have written more
// since the last count. The resource list is read from the source each time (a listing of the OBB folder); a kept
// count whose list differs is not used.
func (m *Service) gameSizesFor(ctx context.Context, src importDevice, source gamesource.Source, g ImportGame, keep bool) (gameSizes, error) {
	if !validPackageName(g.Package) {
		return gameSizes{}, errs.New(errs.InvalidArgument, "请选择第三方应用")
	}
	if src.direct && len(g.Data) > 0 {
		if err := checkPublicFolder(ctx, src, "data/"+g.Package); err != nil {
			return gameSizes{}, err
		}
	}
	resources, err := resourcePaths(ctx, src, g)
	if err != nil {
		return gameSizes{}, err
	}
	if !keep {
		return measureGameSizes(ctx, src, g, resources)
	}
	key := sizeKey(m, source, g)
	if gs, ok := lookupSizes(key, resources); ok {
		return gs, nil
	}
	gs, err := measureGameSizes(ctx, src, g, resources)
	if err != nil {
		return gameSizes{}, err
	}
	storeSizes(key, gs)
	return gs, nil
}

// ---- the counts of one import, passed down in the context (importGameFunc keeps its signature) ----

type importSizesKey struct{}

// withImportSizes gives importGame the counts made before the import started, by package.
func withImportSizes(ctx context.Context, sizes map[string]gameSizes) context.Context {
	return context.WithValue(ctx, importSizesKey{}, sizes)
}

// importSizesFor is the count made before the import for package pkg, when it is for the same resources.
func importSizesFor(ctx context.Context, pkg string, resources []string) (gameSizes, bool) {
	sizes, _ := ctx.Value(importSizesKey{}).(map[string]gameSizes)
	gs, ok := sizes[pkg]
	if !ok || !slices.Equal(gs.Resources, resources) {
		return gameSizes{}, false
	}
	return gs, true
}

// measureGames counts the games of an import before it starts, so that the whole import has one estimate (and one
// time left). The count is always made here, when the import starts: a count the estimate kept is the estimate's
// own, and the source may have written files since.
func (m *Service) measureGames(ctx context.Context, src importDevice, source gamesource.Source, games []ImportGame) (map[string]gameSizes, error) {
	out := make(map[string]gameSizes, len(games))
	for _, g := range games {
		gs, err := m.gameSizesFor(ctx, src, source, g, false)
		if err != nil {
			return nil, err
		}
		out[g.Package] = gs
	}
	return out, nil
}

// ImportEstimateGame is a game of an estimate request. For a local ModAVD source the sizes are the ones its listing
// gave (ImportApp); for MuMu and LDPlayer they are not known to the page, so the request names the app and the
// resource folders picked for it (Data, as in ImportGame) and the source is asked.
type ImportEstimateGame struct {
	ImportApp
	Data []string `json:"data,omitempty"`
}

// sourceReadyPlayer reports whether the listed players have the source, running and ready for adb. The estimate
// asks the source only while it is: it never starts one (browsing did, to list its apps).
func sourceReadyPlayer(players []gamesource.Player, source gamesource.Source) bool {
	for _, p := range players {
		if p.Kind == source.Kind && p.Index == source.Index && (source.Install == "" || p.Install == source.Install) {
			return p.Error == 0 && p.Ready && p.Port > 0
		}
	}
	return false
}

// estimateExternalOn is the estimate of importing games from an external emulator already connected as src.
func (m *Service) estimateExternalOn(ctx context.Context, src importDevice, source gamesource.Source, games []ImportEstimateGame) (ImportEstimate, error) {
	var bytes int64
	for _, eg := range games {
		gs, err := m.gameSizesFor(ctx, src, source, ImportGame{Package: eg.Package, Data: eg.Data}, true)
		if err != nil {
			return ImportEstimate{}, err
		}
		bytes += gs.APKBytes + gs.ResourceBytes
	}
	return EstimateImportTime(ImportEstimateInput{Bytes: bytes, Installs: len(games), LastSpeed: m.lastImportSpeed(source.Kind)}), nil
}

// connectEstimateSource connects an estimate to its source: gameSourceConnected, which connects only while the
// source is running and refuses one that is off instead of starting it. A variable for tests.
var connectEstimateSource = func(m *Service, ctx context.Context, source gamesource.Source) (importDevice, error) {
	return m.gameSourceConnected(ctx, source, noImportTarget)
}

// estimateExternal is EstimateImportGames for external sources. It does what browsing the source does and no more:
// it connects to the emulator that is running (the dialog listed its apps from it) and reads sizes with the same
// commands the import uses; a source that is not running is refused, not started, and one that goes offline while
// the sizes are counted ends the estimate refused the same way. It ends within two minutes.
func (m *Service) estimateExternal(ctx context.Context, source gamesource.Source, games []ImportEstimateGame) (ImportEstimate, error) {
	if len(games) == 0 {
		return ImportEstimate{}, errs.New(errs.InvalidArgument, "请选择第三方应用")
	}
	for _, g := range games {
		if !validPackageName(g.Package) {
			return ImportEstimate{}, errs.New(errs.InvalidArgument, "请选择第三方应用")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if source.Kind == "adb" {
		// A direct source has no vendor listing. Revalidate the selected boot.
		src, err := connectEstimateSource(m, ctx, source)
		if err != nil {
			return ImportEstimate{}, err
		}
		defer src.disconnect()
		pkgs, err := packageList(ctx, src, "-3")
		if err != nil {
			return ImportEstimate{}, err
		}
		for _, g := range games {
			if !slices.Contains(pkgs, g.Package) {
				return ImportEstimate{}, errs.New(errs.InvalidArgument, "请选择第三方应用")
			}
		}
		return m.estimateExternalOn(ctx, src, source, games)
	}
	list := listExternalSources
	if source.Manual != nil {
		list = source.Manual.List
	}
	players, err := list(ctx)
	if err != nil {
		return ImportEstimate{}, err
	}
	if !sourceReadyPlayer(players, source) {
		return ImportEstimate{}, errs.New(errs.NotReady, "源模拟器没有在运行，没法估算")
	}
	src, err := connectEstimateSource(m, ctx, source)
	if err != nil {
		return ImportEstimate{}, err
	}
	defer src.disconnect()
	est, err := m.estimateExternalOn(ctx, src, source, games)
	if err != nil {
		// The source can close while the sizes are counted. Then it cannot be estimated now; the check again only
		// reads the list, and starting it to count again is not the estimate's to do.
		if players, lerr := list(ctx); lerr == nil && !sourceReadyPlayer(players, source) {
			return ImportEstimate{}, errs.New(errs.NotReady, "源模拟器没有在运行，没法估算")
		}
		return ImportEstimate{}, err
	}
	return est, nil
}
