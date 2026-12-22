package guesttune

import (
	"context"
	"testing"
	"time"

	"modavd/internal/adb"
)

func TestPinRenderMode(t *testing.T) {
	type step struct {
		cmd, out string
		code     int
	}
	for _, tc := range []struct {
		name  string
		steps []step
		want  bool
	}{
		{"already pinned", []step{{getMatchContentRate, matchContentRateNever, 0}}, true},
		{"pin seamless", []step{
			{getMatchContentRate, "Match content frame rate type: 1", 0},
			{disableMatchContentRate, "", 0},
			{getMatchContentRate, matchContentRateNever, 0},
		}, true},
		{"pin nonseamless", []step{
			{getMatchContentRate, "Match content frame rate type: 2", 0},
			{disableMatchContentRate, "", 0},
			{getMatchContentRate, matchContentRateNever, 0},
		}, true},
		{"unsupported command", []step{{getMatchContentRate, "Unknown command", 1}}, false},
		{"unrecognized preference", []step{{getMatchContentRate, "unexpected", 0}}, false},
		{"write fails", []step{
			{getMatchContentRate, "Match content frame rate type: 1", 0},
			{disableMatchContentRate, "denied", 1},
		}, false},
		{"setter ineffective", []step{
			{getMatchContentRate, "Match content frame rate type: 1", 0},
			{disableMatchContentRate, "", 0},
			{getMatchContentRate, "Match content frame rate type: 1", 0},
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := tc.steps
			svc := Service{Shell: func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result {
				if i != 7 || len(steps) == 0 || steps[0].cmd != cmd {
					t.Fatalf("unexpected command on instance %d: %s", i, cmd)
				}
				step := steps[0]
				steps = steps[1:]
				return adb.Result{Out: step.out, Code: step.code}
			}}
			if got := svc.pinRenderMode(t.Context(), 7); got != tc.want || len(steps) != 0 {
				t.Fatalf("pinRenderMode=%v, want %v, remaining commands=%v", got, tc.want, steps)
			}
		})
	}
}
