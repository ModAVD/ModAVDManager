//go:build windows

// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
)

// One game of an external emulator goes through the same transfer code: with a job it tells its estimate once its
// size is known (before the bytes move), and the install is a stage of its own; without a job (a batch of games, or
// the way the tests always ran it) it only has the copy lines.
func TestImportGameTellsTheTimeOfOneExternalGame(t *testing.T) {
	fakeStream(t, func(read, write string) int {
		if strings.HasPrefix(write, "cat > ") {
			return 100
		}
		return 200
	})
	run := func(ctx context.Context) []Progress {
		src, dst := flowGuests(t, false)
		var got []Progress
		_, err := importGame(ctx, src.device(), dst.device(), ImportGame{Package: "example.game", Data: []string{"files/assets"}}, func(p Progress) { got = append(got, p) })
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	steps := func(got []Progress) []string {
		var out []string
		for _, p := range got {
			out = append(out, p.Step)
		}
		return out
	}

	job := newImportJob("mumu", nil, 0)
	got := run(withImportJob(context.Background(), job))
	if got[0].Step != "estimate" || got[0].Estimate != 1+importInstallSeconds || got[0].Message != "预计用时：不到 1 分钟" {
		t.Fatalf("first report %+v", got[0])
	}
	installs := 0
	for _, p := range got {
		if p.Step == "install" {
			installs++
			if p.Remaining != 0 || p.Message != "正在安装 example.game…" {
				t.Fatalf("install stage %+v", p)
			}
		}
		if p.Step != "estimate" && p.Estimate != 0 {
			t.Fatalf("an estimate on a %s line: %+v", p.Step, p)
		}
	}
	if installs != 1 {
		t.Fatalf("steps %v", steps(got))
	}

	for _, p := range run(context.Background()) {
		if p.Step == "estimate" || p.Remaining != 0 || p.Speed != 0 {
			t.Fatalf("a time without a job: %+v", p)
		}
	}
}

// The games of one import are counted before it starts (or by the estimate); importGame then counts nothing, and the
// games' copies report one bar and one time left for all of them, whichever app is moving.
func TestImportGamesOfAnExternalEmulatorAreOneImport(t *testing.T) {
	clock := newManualClock()
	fakeStream(t, func(read, write string) int {
		if strings.HasPrefix(write, "cat > ") {
			return 20 * mib
		}
		return 40 * mib
	})
	inner := importStreamFunc
	setTestVar(t, &importStreamFunc, func(ctx context.Context, src, dst importDevice, read, write string, copyData func(w io.Writer, r io.Reader) error) error {
		clock.Add(10 * time.Second)
		return inner(ctx, src, dst, read, write, copyData)
	})
	games := []ImportGame{{Package: "example.game", Data: []string{"files/assets"}}, {Package: "example.game", Data: []string{"files/assets"}}}
	res := "/sdcard/Android/data/example.game/files/assets"
	counted := map[string]gameSizes{"example.game": {Resources: []string{res}, APKBytes: 20 * mib, ResourceBytes: 40 * mib,
		Sizes: map[string]int64{res: 40 * mib}, Skipped: map[string]unreadableInfo{res: {}}}}
	job := newImportJob("mumu", []int64{60 * mib, 60 * mib}, 0)
	job.now = clock.Now
	ctx := withImportJob(withImportSizes(context.Background(), counted), job)
	src, dst := flowGuests(t, false)
	var got []Progress
	results, err := src.m.importEach(ctx, src.device(), dst.device(), games, func(p Progress) { got = append(got, p) })
	if err != nil || len(results) != 2 {
		t.Fatalf("results %+v, err %v", results, err)
	}
	if src.ran("-type f -print0 |") {
		t.Fatalf("the source was counted again: %q", src.scripts)
	}
	prev, firstOfSecond, firstTime := -1, -1, 0.0
	for _, p := range got {
		if p.Total == 0 {
			continue
		}
		if p.Done < prev {
			t.Fatalf("the bar went back at %+v", p)
		}
		prev = p.Done
		if p.Step == "copy" && p.Remaining > 0 && firstTime == 0 {
			firstTime = p.Remaining
		}
		if p.Step == "copy" && p.DoneBytes == 0 && p.Done >= 500 && firstOfSecond < 0 {
			firstOfSecond = p.Done
		}
	}
	// the first time left already has the second game in it: 40 MiB of the first at 2 MiB/s, and the whole second one
	// with its install
	if want := 20.0 + 30 + 30; math.Abs(firstTime-want) > 3 {
		t.Fatalf("time left at the first game's install = %v, want about %v", firstTime, want)
	}
	if firstOfSecond != 500 {
		t.Fatalf("the second game starts at %d of 1000", firstOfSecond)
	}
	if last := got[len(got)-1]; last.Done != 1000 || last.Remaining != 1 {
		t.Fatalf("last report %+v", last)
	}
	// without counts in the context the game counts for itself, as it always did
	src2, dst2 := flowGuests(t, false)
	// (the streams above are bigger than this fake source's sizes, so the size check ends it; only the counting matters)
	_, _ = importGame(context.Background(), src2.device(), dst2.device(), ImportGame{Package: "example.game", Data: []string{"files/assets"}}, nil)
	if !src2.ran("-type f -print0 |") {
		t.Fatal("no count without the counts of the import")
	}
}

// A cancel says which game was only partly moved: the one that was being copied, not one that is done and not one whose
// copy had not begun.
func TestImportFromAnExternalEmulatorCanceledHalfWay(t *testing.T) {
	res := "/sdcard/Android/data/example.game/files/assets"
	counted := map[string]gameSizes{"example.game": {Resources: []string{res}, APKBytes: 100, ResourceBytes: 200,
		Sizes: map[string]int64{res: 200}, Skipped: map[string]unreadableInfo{res: {}}}}
	game := ImportGame{Package: "example.game", Data: []string{"files/assets"}}
	for _, tc := range []struct {
		name  string
		at    int // the copy (two for each game: its APK, its resources) that is canceled; 0: before the first one
		whole int // the games that are done by then
		half  bool
	}{{"nothing copied yet", 0, 0, false}, {"the APK of the first", 1, 0, true}, {"the resources of the first", 2, 0, true}, {"the resources of the second", 4, 1, true}} {
		t.Run(tc.name, func(t *testing.T) {
			fakeStream(t, func(read, write string) int {
				if strings.HasPrefix(write, "cat > ") {
					return 100
				}
				return 200
			})
			ctx, cancel := context.WithCancel(withImportSizes(context.Background(), counted))
			defer cancel()
			inner, n := importStreamFunc, 0
			setTestVar(t, &importStreamFunc, func(ctx context.Context, src, dst importDevice, read, write string, copyData func(w io.Writer, r io.Reader) error) error {
				if n++; n == tc.at {
					cancel()
					return context.Canceled
				}
				return inner(ctx, src, dst, read, write, copyData)
			})
			if tc.at == 0 {
				cancel()
			}
			src, dst := flowGuests(t, false)
			results, err := src.m.importEach(ctx, src.device(), dst.device(), []ImportGame{game, game}, nil)
			if errs.CodeOf(err) != errs.Canceled || strings.Contains(err.Error(), "example.game 没有搬完") != tc.half {
				t.Fatalf("err %v", err)
			}
			want := tc.whole
			if tc.half {
				want++
			}
			if len(results) != want {
				t.Fatalf("results %+v", results)
			}
			for k, r := range results {
				if last := tc.half && k == want-1; r.Incomplete != last || (r.Error != "") != last {
					t.Errorf("result %d: %+v", k, r)
				}
			}
		})
	}
}
