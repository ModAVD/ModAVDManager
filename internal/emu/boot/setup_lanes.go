package boot

import (
	"sync"
	"sync/atomic"
)

// RunSteps preserves step order, a pre-step stop check, and progress offsets.
func RunSteps(steps []func(), offset, total int, check func() error, progress func(int, int)) error {
	for k, step := range steps {
		if err := check(); err != nil {
			return err
		}
		progress(offset+k, total)
		step()
	}
	return nil
}

// LaneEffects are bound to the same setup attempt. Check may be called by
// more than one lane while storage readiness is being observed.
type LaneEffects struct {
	Check         func() error
	Progress      func(int, int)
	WaitStorage   func(halt func() bool) bool
	ReportStorage func()
}

// RunLanes waits for all lanes and the independent storage observation. Once a
// stop is seen, remember its first cause even if that condition later clears.
func RunLanes(lanes [][]func(), offset, total int, fx LaneEffects) (bool, error) {
	var (
		wg      sync.WaitGroup
		done    atomic.Int32
		stopped atomic.Bool
		latch   sync.Once
		stopErr error // why the lanes stopped, as first seen: a stop request taken back later still stopped them
	)
	done.Store(int32(offset))
	halt := func() bool {
		if stopped.Load() {
			return true
		}
		why := fx.Check()
		if why == nil {
			return false
		}
		latch.Do(func() { stopErr = why; stopped.Store(true) })
		return true
	}
	for _, lane := range lanes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, step := range lane {
				if halt() {
					return
				}
				step()
				fx.Progress(int(done.Add(1)), total)
			}
		}()
	}
	// /sdcard (see waitSDCard), alongside: the framework restarts that take it away (0a, 0b) are behind. Once the
	// lanes are done and it is still not there, the setup's record says that is what it waits for.
	storageReady := false
	sdcard := make(chan struct{})
	go func() {
		defer close(sdcard)
		storageReady = fx.WaitStorage(halt)
	}()
	wg.Wait()
	select {
	case <-sdcard:
	default:
		if !halt() {
			fx.ReportStorage()
		}
		<-sdcard
	}
	if stopped.Load() {
		return storageReady, stopErr
	}
	return storageReady, nil
}
