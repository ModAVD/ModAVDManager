// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// writePreviewTestInstance lays out one existing instance (the ini pointing at
// its .avd directory with a config.ini), classic unless a test marks it.
func writePreviewTestInstance(t *testing.T, r *root.Root, i int) {
	t.Helper()
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.AvdHome(), root.AvdName(i)+".avd")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.AvdHome(), root.AvdName(i)+".ini"), []byte("path="+dir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.ini"), []byte("hw.ramSize=2048\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func markPreviewTestEngine(t *testing.T, m *Service, i int, k engine.Kind) {
	t.Helper()
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(root.InstanceEngineKey, jsonord.NewString(string(k)))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// previewTestManager is a manager of a temporary root with the given instances
// and a recording fake launcher: a boot attempt is counted and fails at once,
// so no emulator is ever run and a refused entry point can prove it did not
// start anything.
func previewTestManager(t *testing.T, indexes ...int) (*Service, *[]int) {
	t.Helper()
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range indexes {
		writePreviewTestInstance(t, r, i)
	}
	m := &Service{Root: r, Log: logx.Nop(), ADB: adb.New(r, logx.Nop())}
	var starts []int
	setTestVar(t, &qemuScan, func([]int) map[int]host.Process { return map[int]host.Process{} })
	setTestVar(t, &startForImport, func(_ *Service, _ context.Context, i int, _ BootOptions) (StartOutcome, error) {
		starts = append(starts, i)
		return StartOutcome{}, errors.New("假启动器：不应该走到开机")
	})
	return m, &starts
}

// localSourceEntries are every way into a local source: `game-apps` and the
// browse-apps route end in SourceApps, `game-files` and browse-files in
// SourceFiles, `import-game` and the import route in ImportGames.
func localSourceEntries(m *Service, source gamesource.Source, target int) map[string]func() error {
	ctx := context.Background()
	return map[string]func() error{
		"list apps": func() error {
			_, err := m.SourceApps(ctx, source, target)
			return err
		},
		"list files": func() error {
			_, err := m.SourceFiles(ctx, source, "example.game", "", target)
			return err
		},
		"import": func() error {
			_, err := m.ImportGames(ctx, target, source, []ImportGame{{Package: "example.game"}}, nil)
			return err
		},
	}
}

func TestLocalSourceNextEngineIsRefusedWithoutBoot(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "1")
	m, starts := previewTestManager(t, 1, 2)
	markPreviewTestEngine(t, m, 1, engine.Next)
	source := gamesource.Source{Kind: "modavd", Index: 1}
	for name, entry := range localSourceEntries(m, source, 2) {
		t.Run(name, func(t *testing.T) {
			err := entry()
			if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "只能从经典实例搬") {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if len(*starts) != 0 {
		t.Fatalf("started %v for a new-engine source", *starts)
	}
}

func TestLocalSourceMissingIsRefusedWithoutBoot(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "1")
	m, starts := previewTestManager(t, 2)
	source := gamesource.Source{Kind: "modavd", Index: 1}
	for name, entry := range localSourceEntries(m, source, 2) {
		t.Run(name, func(t *testing.T) {
			err := entry()
			if errs.CodeOf(err) != errs.NotFound || !strings.Contains(err.Error(), "不存在") {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if len(*starts) != 0 {
		t.Fatalf("started %v for a missing source", *starts)
	}
}

func TestImportTargetClassicIsRefusedWithoutBoot(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "1")
	m, starts := previewTestManager(t, 1, 2)
	_, err := m.ImportGames(context.Background(), 2, gamesource.Source{Kind: "modavd", Index: 1},
		[]ImportGame{{Package: "example.game"}}, nil)
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "只能导入到新类型实例") {
		t.Fatalf("err = %v", err)
	}
	if len(*starts) != 0 {
		t.Fatalf("started %v for a classic target", *starts)
	}
}

// The new engine is open without the preview variable (set or not): the gate
// lets a local source through to the usual boot step when the import's target is
// a new-engine instance.
func TestLocalSourceReachesTheBootWithoutPreviewVariable(t *testing.T) {
	for _, env := range []string{"", "0", "1"} {
		t.Run("env="+env, func(t *testing.T) {
			t.Setenv(engine.PreviewEnv, env)
			m, starts := previewTestManager(t, 1, 2)
			markPreviewTestEngine(t, m, 2, engine.Next)
			source := gamesource.Source{Kind: "modavd", Index: 1}
			if _, err := m.SourceApps(context.Background(), source, 2); err == nil || !strings.Contains(err.Error(), "假启动器") {
				t.Fatalf("apps err = %v", err)
			}
			if _, err := m.SourceFiles(context.Background(), source, "example.game", "", 2); err == nil || !strings.Contains(err.Error(), "假启动器") {
				t.Fatalf("files err = %v", err)
			}
			if !slices.Equal(*starts, []int{1, 1}) {
				t.Fatalf("starts = %v", *starts)
			}
		})
	}
}

// Browsing a local source for a target the import cannot go into is refused
// before the source instance is started: a classic target (the import's
// importDirection check), no target, a missing target, a target whose engine this
// version does not know.
func TestLocalSourceBrowseIsRefusedWithoutBootForABadTarget(t *testing.T) {
	m, starts := previewTestManager(t, 1, 2, 3)
	markPreviewTestEngine(t, m, 3, engine.Kind("bogus"))
	source := gamesource.Source{Kind: "modavd", Index: 1}
	for _, tc := range []struct {
		name   string
		target int
		code   string
		substr string
	}{
		{"classic target", 2, errs.Unsupported, "只能导入到新类型实例"},
		{"same instance", 1, errs.InvalidArgument, "不能是同一台"},
		{"no target", noImportTarget, errs.InvalidArgument, "目标实例"},
		{"missing target", 4, errs.NotFound, "不存在"},
		{"unknown engine", 3, errs.Unsupported, "未知引擎"},
	} {
		for name, entry := range localSourceEntries(m, source, tc.target) {
			if name == "import" {
				continue // ImportGames takes the target as its own argument; its direction check is in the flow tests
			}
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				err := entry()
				if errs.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.substr) {
					t.Fatalf("err = %v, want %s containing %q", err, tc.code, tc.substr)
				}
			})
		}
	}
	if len(*starts) != 0 {
		t.Fatalf("started %v for a refused target", *starts)
	}
}

func fakeExternalSources(t *testing.T) []gamesource.Player {
	setTestVar(t, &tryOffline, func(context.Context, gamesource.Source) (importDevice, error) {
		return importDevice{}, errors.ErrUnsupported
	})
	t.Helper()
	external := []gamesource.Player{
		{Source: gamesource.Source{Kind: "mumu", Index: 0}, Name: "MuMu"},
		{Source: gamesource.Source{Kind: "ldplayer", Index: 1}, Name: "LDPlayer"},
	}
	setTestVar(t, &listExternalSources, func(context.Context) ([]gamesource.Player, error) { return external, nil })
	return external
}

func localPlayers(players []gamesource.Player) (locals []int) {
	for _, p := range players {
		if p.Kind == "modavd" {
			locals = append(locals, p.Index)
		}
	}
	return locals
}

// importSourceList, the whole of the filtering by the target's engine, needs no
// root and no platform: it runs everywhere.
func TestImportSourceList(t *testing.T) {
	external := []gamesource.Player{
		{Source: gamesource.Source{Kind: "mumu", Index: 0}, Name: "MuMu"},
		{Source: gamesource.Source{Kind: "ldplayer", Index: 1}, Name: "LDPlayer"},
	}
	instances := []InstanceSummary{
		{Index: 1, Title: "one"},
		{Index: 2, Title: "two", Engine: string(engine.Next)},
		{Index: 3, Title: "three", Engine: string(engine.Classic)}, // only an instance without the engine key is taken as classic
		{Index: 4, Title: "four"},
	}
	for _, tc := range []struct {
		name   string
		target engine.Kind
		inst   []InstanceSummary
		locals []int
	}{
		{"new-engine target lists the classic instances", engine.Next, instances, []int{1, 4}},
		{"new-engine target, no instances", engine.Next, nil, nil},
		{"classic target lists none", engine.Classic, instances, nil},
		{"unset engine counts as classic", "", instances, nil},
		{"unknown engine lists none", engine.Kind("bogus"), instances, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := slices.Clone(external)
			got := importSourceList(tc.target, external, tc.inst)
			if !slices.Equal(got[:len(external)], external) {
				t.Fatalf("the external sources come first and whole: %+v", got)
			}
			if locals := localPlayers(got); !slices.Equal(locals, tc.locals) {
				t.Fatalf("local sources = %v, want %v", locals, tc.locals)
			}
			if len(got) != len(external)+len(tc.locals) {
				t.Fatalf("got %d sources: %+v", len(got), got)
			}
			if !slices.Equal(external, before) {
				t.Fatalf("the external list was changed: %+v", external)
			}
		})
	}
	got := importSourceList(engine.Next, external, instances)
	if p := got[2]; p.Kind != "modavd" || p.Index != 1 || p.Name != "one" {
		t.Fatalf("local source = %+v", p)
	}
}

// The source list follows the import's target: a classic target (or none) sees
// the MuMu and LDPlayer sources only, read through the real entry (the
// new-engine side, which enumerates this root's instances, is in
// game_import_preview_windows_test.go: the instance listing is Windows-only).
func TestSourcePlayersClassicOrNoTargetListExternalOnly(t *testing.T) {
	external := fakeExternalSources(t)
	m, _ := previewTestManager(t, 1, 2, 3)
	markPreviewTestEngine(t, m, 3, engine.Next)
	for _, target := range []int{noImportTarget, 1, 2} {
		got, err := m.SourcePlayers(context.Background(), target)
		if err != nil {
			t.Fatalf("target %d: %v", target, err)
		}
		if !slices.Equal(got, external) {
			t.Fatalf("target %d (classic or none): sources = %+v, want the external ones only", target, got)
		}
	}
}

// The target's engine is read strictly: a missing target or one with an engine
// this version does not know fails the list, it is not taken for classic.
func TestSourcePlayersRefuseABadTarget(t *testing.T) {
	fakeExternalSources(t)
	m, _ := previewTestManager(t, 1, 3)
	markPreviewTestEngine(t, m, 3, engine.Kind("bogus"))
	if _, err := m.SourcePlayers(context.Background(), 4); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("missing target: %v", err)
	}
	if _, err := m.SourcePlayers(context.Background(), 3); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "未知引擎") {
		t.Fatalf("unknown engine target: %v", err)
	}
}

// The gate is only for this root's instances: an external emulator passes it
// untouched, without touching any instance.
func TestCheckLocalSourceLeavesExternalAlone(t *testing.T) {
	m, starts := previewTestManager(t)
	in, err := m.checkLocalSource(gamesource.Source{Kind: "mumu", Index: 0})
	if in != nil || err != nil {
		t.Fatalf("in = %v, err = %v", in, err)
	}
	if len(*starts) != 0 {
		t.Fatalf("started %v", *starts)
	}
}

// snapshotTree records a root's entries (path, size, modification time) to prove an entry point wrote nothing.
func snapshotTree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			// A directory's own time changes on Windows without anyone writing a file in it.
			out = append(out, p+"|dir")
			return nil
		}
		out = append(out, fmt.Sprintf("%s|%d|%d", p, info.Size(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// A local instance source moves whole Android/data and Android/obb directories: a subdirectory list is refused
// at the entry, before the source is started and before anything is written.
func TestLocalSourceImportWithDataIsRefusedWithoutBoot(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "1")
	m, starts := previewTestManager(t, 1, 2)
	markPreviewTestEngine(t, m, 2, engine.Next)
	before := snapshotTree(t, m.Root.Dir)
	_, err := m.ImportGames(context.Background(), 2, gamesource.Source{Kind: "modavd", Index: 1},
		[]ImportGame{{Package: "example.game", Data: []string{"files"}}}, nil)
	if errs.CodeOf(err) != errs.InvalidArgument || !strings.Contains(err.Error(), "整个游戏") {
		t.Fatalf("err = %v", err)
	}
	if len(*starts) != 0 {
		t.Fatalf("started %v before refusing a subdirectory", *starts)
	}
	if after := snapshotTree(t, m.Root.Dir); !slices.Equal(before, after) {
		t.Fatalf("the refused import changed the root:\nbefore %v\nafter  %v", before, after)
	}
}

// The same import without a subdirectory list goes on to the boot (which the fake launcher refuses here).
func TestLocalSourceImportWithoutDataReachesTheBoot(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "1")
	if _, ok := engine.For(engine.Next); !ok {
		t.Skip("the new engine is Windows-only")
	}
	m, starts := previewTestManager(t, 1, 2)
	markPreviewTestEngine(t, m, 2, engine.Next)
	saved := hostSystemMemory
	t.Cleanup(func() { hostSystemMemory = saved })
	hostSystemMemory = func() (host.SystemMemory, error) {
		return host.SystemMemory{TotalPhys: 64 << 30, AvailPhys: 64 << 30, CommitLimit: 64 << 30}, nil
	}
	_, err := m.ImportGames(context.Background(), 2, gamesource.Source{Kind: "modavd", Index: 1},
		[]ImportGame{{Package: "example.game"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "假启动器") {
		t.Fatalf("err = %v", err)
	}
	if !slices.Equal(*starts, []int{1}) {
		t.Fatalf("starts = %v", *starts)
	}
}
