package ui

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/logx"
)

type fakeBrowseCloser struct {
	managerBackend
	end func(context.Context, gamesource.Source) error
}

func (f fakeBrowseCloser) LockGameBrowseSource(int) (func(), error) {
	return func() {}, nil
}

func (f fakeBrowseCloser) EndSourceBrowse(ctx context.Context, src gamesource.Source) error {
	return f.end(ctx, src)
}

func testSourceBrowsing(t *testing.T, end func(context.Context, gamesource.Source) error) (*server, gamesource.Source) {
	t.Helper()
	s := &server{mgr: fakeBrowseCloser{end: end}, log: logx.Nop()}
	t.Cleanup(s.closeSourceBrowses)
	return s, gamesource.Source{Kind: "modavd", Index: 2}
}

func mustOpenBrowse(t *testing.T, s *server, src gamesource.Source, id string) func(bool) error {
	t.Helper()
	finish, err := s.openSourceBrowse(src, id)
	if err != nil {
		t.Fatal(err)
	}
	return finish
}

func TestSourceBrowseFirstFailureDoesNotCloseAnotherBrowser(t *testing.T) {
	var stops int
	s, src := testSourceBrowsing(t, func(context.Context, gamesource.Source) error { stops++; return nil })
	a := mustOpenBrowse(t, s, src, "dialogA")
	b := mustOpenBrowse(t, s, src, "dialogB")
	if err := a(false); err != nil || stops != 0 {
		t.Fatalf("first request failed: stops=%d err=%v", stops, err)
	}
	if err := s.endSourceBrowse(src, "dialogA"); err != nil || stops != 0 {
		t.Fatalf("repeat close: stops=%d err=%v", stops, err)
	}
	if err := b(true); err != nil || stops != 0 {
		t.Fatalf("the other browser still holds it: stops=%d err=%v", stops, err)
	}
	if err := s.endSourceBrowse(src, ""); err != nil || stops != 0 {
		t.Fatalf("legacy close consumed a scoped ticket: stops=%d err=%v", stops, err)
	}
	if err := s.endSourceBrowse(src, "dialogB"); err != nil || stops != 1 {
		t.Fatalf("last browser closed: stops=%d err=%v", stops, err)
	}
}

func TestSourceBrowseCloseRacesRequestAndLostSuccess(t *testing.T) {
	var stops int
	s, src := testSourceBrowsing(t, func(ctx context.Context, _ gamesource.Source) error {
		if ctx.Err() != nil {
			t.Fatal("cleanup reused the canceled request context")
		}
		stops++
		return nil
	})
	if err := s.endSourceBrowse(src, "overtook"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.openSourceBrowse(src, "overtook"); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("late request: %v", err)
	}
	finish := mustOpenBrowse(t, s, src, "lostReply")
	if err := s.endSourceBrowse(src, "lostReply"); err != nil || stops != 0 {
		t.Fatalf("closed while listing: stops=%d err=%v", stops, err)
	}
	if err := finish(true); err != nil || stops != 1 {
		t.Fatalf("successful reply lost: stops=%d err=%v", stops, err)
	}
}

func TestSourceBrowseLostImportAckPinsSourceUntilWorkerDone(t *testing.T) {
	var stops int
	s, src := testSourceBrowsing(t, func(context.Context, gamesource.Source) error { stops++; return nil })
	finish := mustOpenBrowse(t, s, src, "pick")
	if err := finish(true); err != nil {
		t.Fatal(err)
	}
	release, err := s.holdImportSource(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.endSourceBrowse(src, "pick"); err != nil || stops != 0 {
		t.Fatalf("lost ack released worker's ref: stops=%d err=%v", stops, err)
	}
	if err := release(); err != nil || stops != 1 {
		t.Fatalf("failed/canceled worker did not clean up: stops=%d err=%v", stops, err)
	}
}

func TestSourceBrowseSlowCleanupFailureKeepsLeaseAndCanRetry(t *testing.T) {
	started := make(chan struct{})
	unblock := make(chan struct{})
	var stops atomic.Int32
	s, src := testSourceBrowsing(t, func(ctx context.Context, _ gamesource.Source) error {
		if stops.Add(1) == 1 {
			close(started)
			<-unblock
			return errors.New("simulated stop failure")
		}
		return nil
	})
	finish := mustOpenBrowse(t, s, src, "pick")
	if err := finish(true); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- s.endSourceBrowse(src, "pick") }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup didn't start")
	}
	_, busy := s.openSourceBrowse(src, "tooSoon")
	close(unblock)
	if errs.CodeOf(busy) != errs.Busy {
		t.Fatalf("new browser during stop: %v", busy)
	}
	if err := <-result; err == nil {
		t.Fatal("cleanup failure not surfaced")
	}
	if err := s.endSourceBrowse(src, "pick"); err != nil || stops.Load() != 2 {
		t.Fatalf("retry: stops=%d err=%v", stops.Load(), err)
	}
}

func TestClosedBrowseCapacityDoesNotPreventAdmissionOrOtherBrowsers(t *testing.T) {
	var stops int
	s, src := testSourceBrowsing(t, func(context.Context, gamesource.Source) error { stops++; return nil })
	for i := 0; i < sourceBrowseClosedLimit; i++ {
		if err := s.endSourceBrowse(src, fmt.Sprintf("closed_%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	finish := mustOpenBrowse(t, s, src, "existing")
	if err := finish(true); err != nil {
		t.Fatal(err)
	}
	release, err := s.holdImportSource(src)
	if err != nil {
		t.Fatal(err)
	}
	s.consumeImportBrowse(src, "unknown")
	if err := release(); err != nil || stops != 0 {
		t.Fatalf("foreign token released browse: stops=%d err=%v", stops, err)
	}
	if err := s.endSourceBrowse(src, "overtakingAtCapacity"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.openSourceBrowse(src, "overtakingAtCapacity"); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("saturated map let a delayed canceled request start: %v", err)
	}
	release, err = s.holdImportSource(src)
	if err != nil {
		t.Fatal(err)
	}
	s.consumeImportBrowse(src, "existing")
	if err := release(); err != nil || stops != 1 {
		t.Fatalf("admitted import did not consume its own browse: stops=%d err=%v", stops, err)
	}
}

func TestSourceBrowseShutdownUsesSharedBound(t *testing.T) {
	entered, stop := make(chan struct{}), make(chan struct{})
	s, src := testSourceBrowsing(t, func(context.Context, gamesource.Source) error {
		close(entered)
		<-stop
		return errors.New("temporary cleanup failure survives shutdown")
	})
	finish := mustOpenBrowse(t, s, src, "closing")
	if err := finish(true); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { s.closeSourceBrowsesWithin(5 * time.Millisecond); close(exited) }()
	defer close(stop)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("shutdown never started cleanup")
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("slow stop has blocked the manager's shutdown budget")
	}
}

func TestOrdinaryBrowsesReserveBoundedTombstoneCapacity(t *testing.T) {
	s, src := testSourceBrowsing(t, func(context.Context, gamesource.Source) error { return nil })
	for n := 0; n < sourceBrowseTicketLimit; n++ {
		id := fmt.Sprintf("session_%d", n)
		finish := mustOpenBrowse(t, s, src, id)
		if err := finish(n%2 == 0); err != nil {
			t.Fatal(err)
		}
		if n%2 == 0 {
			if err := s.endSourceBrowse(src, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.openSourceBrowse(src, "tooMany"); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("capacity allowed ordinary browes to grow without bound: %v", err)
	}
	if _, err := s.openSourceBrowse(src, "session_0"); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("admitted tombstone was evicted, delayed browse could revive: %v", err)
	}
	release, err := s.holdImportSource(src)
	if err != nil {
		t.Fatal(err)
	}
	s.consumeImportBrowse(src, "unknown")
	if err := release(); err != nil {
		t.Fatal(err)
	}
}
