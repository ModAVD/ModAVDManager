package boot

import (
	"errors"
	"slices"
	"sync"
	"testing"
)

func TestRunStepsStopsBetweenEffects(t *testing.T) {
	canceled := errors.New("stop")
	var calls []int
	mark := func(n int) func() { return func() { calls = append(calls, n) } }
	err := RunSteps([]func(){mark(10), mark(20)}, 4, 6, func() error {
		if len(calls) > 0 {
			return canceled
		}
		return nil
	}, func(n, _ int) { calls = append(calls, n) })
	if !errors.Is(err, canceled) || !slices.Equal(calls, []int{4, 10}) {
		t.Fatalf("calls %v error %v", calls, err)
	}
}

func TestLanesHoldOrderAndWaitForStorage(t *testing.T) {
	var mu sync.Mutex
	var steps, progress []int
	lstep := func(n int) func() {
		return func() { mu.Lock(); steps = append(steps, n); mu.Unlock() }
	}
	waitUntilReported := make(chan struct{})
	ok, err := RunLanes([][]func(){{lstep(1), lstep(2)}, {lstep(3), lstep(4)}}, 7, 11,
		LaneEffects{
			Check: func() error { return nil },
			Progress: func(n, _ int) {
				mu.Lock()
				progress = append(progress, n)
				mu.Unlock()
			},
			WaitStorage: func(halt func() bool) bool {
				<-waitUntilReported
				return !halt()
			},
			ReportStorage: func() { close(waitUntilReported) },
		})
	slices.Sort(progress)
	if err != nil || !ok || slices.Index(steps, 1) >= slices.Index(steps, 2) ||
		slices.Index(steps, 3) >= slices.Index(steps, 4) ||
		!slices.Equal(progress, []int{8, 9, 10, 11}) {
		t.Fatalf("result %v %v; steps %v, progress %v", ok, err, steps, progress)
	}
}
