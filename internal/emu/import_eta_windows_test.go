//go:build windows

// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

import (
	"context"
	"strings"
	"testing"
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
