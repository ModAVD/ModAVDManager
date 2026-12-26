package emu

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestRunLanes(t *testing.T) {
	// Every lane waits for all of them to have started: one after the other they would never get past it.
	var started atomic.Int32
	all := make(chan struct{})
	var steps [3][]int
	lane := func(n int) func() {
		return func() {
			if started.Add(1) == int32(len(steps)) {
				close(all)
			}
			select {
			case <-all:
			case <-time.After(10 * time.Second):
				t.Error("the lanes run one after the other")
			}
			steps[n] = append(steps[n], 1)
			steps[n] = append(steps[n], 2)
		}
	}
	runLanes(lane(0), lane(1), lane(2))
	for n, s := range steps {
		if len(s) != 2 || s[0] != 1 || s[1] != 2 {
			t.Fatalf("lane %d had not finished: %v", n, s)
		}
	}
}

func TestRunLanesPanic(t *testing.T) {
	finished := false
	defer func() {
		if p := recover(); p != "broken" || !finished {
			t.Fatalf("panic %v, the other lane finished: %t", p, finished)
		}
	}()
	runLanes(func() { panic("broken") }, func() { time.Sleep(10 * time.Millisecond); finished = true })
	t.Fatal("no panic")
}
