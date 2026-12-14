// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

// What an import of a game from a source emulator moves, counted on the source (ModAVD/ModAVD#576): the size of its
// APKs and of each selected resource. importGame always counted it just before the copy; the estimate the import
// dialog shows before the user confirms needs the same numbers earlier. So the count is one piece of code
// (measureResources, measureGameSizes), and what the estimate counted is kept for a few minutes (sizeCache) and
// used by the import that follows, so the source is not walked twice.
//
// The kept numbers are only sizes. The import still lists the APKs and the resources itself, and uses the kept sizes
// only when the list of resources is the same; the copy checks every item against its size before it publishes it, so
// a size that went stale (a game that wrote files in between) ends the import with the usual error and changes
// nothing.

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
	apks, err := apkPaths(ctx, src, g.Package)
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

// ---- what the estimate counted, for the import that follows ----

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
func sizeKey(m *Manager, source gamesource.Source, g ImportGame) string {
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

func dropSizes(key string) {
	sizeCache.mu.Lock()
	defer sizeCache.mu.Unlock()
	delete(sizeCache.entries, key)
}

// gameSizesFor is the count of g on src. The estimate (keep true) stores it for the import; the import (keep false)
// takes a stored one and removes it, so one count serves one import. The resource list is read from the source each
// time (a listing of the OBB folder): a count whose list differs is not used.
func (m *Manager) gameSizesFor(ctx context.Context, src importDevice, source gamesource.Source, g ImportGame, keep bool) (gameSizes, error) {
	if !validPackageName(g.Package) {
		return gameSizes{}, errs.New(errs.InvalidArgument, "请选择第三方应用")
	}
	resources, err := resourcePaths(ctx, src, g)
	if err != nil {
		return gameSizes{}, err
	}
	key := sizeKey(m, source, g)
	if gs, ok := lookupSizes(key, resources); ok {
		if !keep {
			dropSizes(key)
		}
		return gs, nil
	}
	gs, err := measureGameSizes(ctx, src, g, resources)
	if err != nil {
		return gameSizes{}, err
	}
	if keep {
		storeSizes(key, gs)
	}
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
// time left). A count the estimate made is used (and used up).
func (m *Manager) measureGames(ctx context.Context, src importDevice, source gamesource.Source, games []ImportGame) (map[string]gameSizes, error) {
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
func (m *Manager) estimateExternalOn(ctx context.Context, src importDevice, source gamesource.Source, games []ImportEstimateGame) (ImportEstimate, error) {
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

// estimateExternal is EstimateImportGames for MuMu and LDPlayer. It does what browsing the source does and no more:
// it connects to the emulator that is running (the dialog listed its apps from it) and reads sizes with the same
// commands the import uses; a source that is not running is refused, not started. It ends within two minutes.
func (m *Manager) estimateExternal(ctx context.Context, source gamesource.Source, games []ImportEstimateGame) (ImportEstimate, error) {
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
	players, err := listExternalSources(ctx)
	if err != nil {
		return ImportEstimate{}, err
	}
	if !sourceReadyPlayer(players, source) {
		return ImportEstimate{}, errs.New(errs.NotReady, "源模拟器没有在运行，没法估算")
	}
	src, err := m.gameSource(ctx, source, noImportTarget)
	if err != nil {
		return ImportEstimate{}, err
	}
	defer src.disconnect()
	return m.estimateExternalOn(ctx, src, source, games)
}
