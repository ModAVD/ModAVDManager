//go:build windows

// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
)

// EstimateImportGames of a local source is what the import dialog asks before the user confirms: from the sizes the
// listing gave, the state of the two instances and the root's last speed, and without starting anything. It goes
// through the real instance entry (the instance files, the process scan), so it runs where the new engine does. The
// arithmetic behind it is TestEstimateLocalImport, which runs everywhere.
func TestEstimateImportGames(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "1")
	m, starts := previewTestManager(t, 1, 2, 3)
	markPreviewTestEngine(t, m, 2, engine.Next)
	setTestVar(t, &tempBootAfter, func(time.Duration, func()) *time.Timer { return time.NewTimer(time.Hour) })
	source := gamesource.Source{Kind: "modavd", Index: 1}
	apps := []ImportEstimateGame{{ImportApp: ImportApp{Package: "a.game", APKBytes: 1 << 30, ResourceBytes: 9 << 30}}}
	ctx := context.Background()
	const transfer = 256 // 10 GiB at the default 40 MiB/s

	running := func(indexes ...int) {
		qemuScan = func([]int) map[int]host.Process {
			out := map[int]host.Process{}
			for _, i := range indexes {
				out[i] = host.Process{PID: uint32(100 + i), Created: uint64(1000 + i)}
			}
			return out
		}
	}
	estimate := func() ImportEstimate {
		t.Helper()
		est, err := m.EstimateImportGames(ctx, 2, source, apps)
		if err != nil {
			t.Fatal(err)
		}
		return est
	}

	// nothing runs: both instances start and are shut down by the import
	est := estimate()
	want := transfer + importInstallSeconds + importSourceBootSeconds + importTargetBootSeconds + importSourceStopSeconds + importTargetStopSeconds
	if est.Seconds != want || est.Bytes != 10<<30 || est.SpeedFrom != "default" || est.Speed != ImportDefaultSpeed {
		t.Fatalf("nothing running: %+v, want %d s", est, want)
	}
	// both run (the user's own): no start, no shutdown
	running(1, 2)
	if est := estimate(); est.Seconds != transfer+importInstallSeconds {
		t.Fatalf("both running: %+v", est)
	}
	// the source was started by the dialog's browsing: the import takes it over and shuts it down
	m.rememberTemporary(startedBoot{index: 1, qemu: host.Process{PID: 101, Created: 1001}})
	if est := estimate(); est.Seconds != transfer+importInstallSeconds+importSourceStopSeconds {
		t.Fatalf("source from browsing: %+v", est)
	}
	// the root's last import said 60 MiB/s
	m.recordImportSpeed(measuredJob(t, "modavd"))
	est = estimate()
	if est.SpeedFrom != "last" || math.Abs(float64(est.Speed)-60*mib) > 0.01*60*mib || est.Seconds != 171+importInstallSeconds+importSourceStopSeconds {
		t.Fatalf("with the last speed: %+v", est)
	}
	// two apps: the sizes add, each installs
	apps = append(apps, ImportEstimateGame{ImportApp: ImportApp{Package: "b.game", APKBytes: 1 << 30}})
	if two := estimate(); two.Bytes != 11<<30 || two.Seconds <= est.Seconds+importInstallSeconds {
		t.Fatalf("two apps: %+v after %+v", two, est)
	}
	apps = apps[:1]
	// the same number the app's own listing carries (SourceApps puts it in estimate_seconds)
	if own := m.importEstimate(source, 2, []ImportApp{apps[0].ImportApp}); own != estimate() {
		t.Fatalf("listing %+v, estimate %+v", own, estimate())
	}
	// a request that could not be imported is refused, and nothing is started or written
	fakeExternalSources(t) // MuMu and LDPlayer, neither of them running
	before := snapshotTree(t, m.Root.Dir)
	for _, tc := range []struct {
		name   string
		source gamesource.Source
		target int
		apps   []ImportEstimateGame
		code   string
		substr string
	}{
		{"external source that is not running", gamesource.Source{Kind: "mumu", Index: 0}, 2, apps, errs.NotReady, "没有在运行"},
		{"external source without an app", gamesource.Source{Kind: "mumu", Index: 0}, 2, nil, errs.InvalidArgument, "第三方应用"},
		{"missing source", gamesource.Source{Kind: "modavd", Index: 4}, 2, apps, errs.NotFound, "不存在"},
		{"classic target", source, 3, apps, errs.Unsupported, "只能导入到新类型实例"},
		{"no target", source, noImportTarget, apps, errs.InvalidArgument, "目标实例"},
		{"no app", source, 2, nil, errs.InvalidArgument, "第三方应用"},
		{"negative size", source, 2, []ImportEstimateGame{{ImportApp: ImportApp{Package: "a.game", ResourceBytes: -1}}}, errs.InvalidArgument, "负数"},
		{"folders of a local source", source, 2, []ImportEstimateGame{{ImportApp: ImportApp{Package: "a.game"}, Data: []string{"files"}}}, errs.InvalidArgument, "整个游戏"},
	} {
		_, err := m.EstimateImportGames(ctx, tc.target, tc.source, tc.apps)
		if errs.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.substr) {
			t.Errorf("%s: err = %v, want %s containing %q", tc.name, err, tc.code, tc.substr)
		}
	}
	if len(*starts) != 0 {
		t.Fatalf("started %v", *starts)
	}
	if after := snapshotTree(t, m.Root.Dir); !slices.Equal(before, after) {
		t.Fatalf("the estimate changed the root:\nbefore %v\nafter  %v", before, after)
	}
}
