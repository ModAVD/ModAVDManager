package livetouch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type fakeConsole struct {
	mu       sync.Mutex
	log      []string
	fail     error
	failOnce error
}

func (f *fakeConsole) Command(command string, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, strings.TrimPrefix(command, "event send "))
	if err := f.failOnce; err != nil {
		f.failOnce = nil
		return err
	}
	return f.fail
}
func (f *fakeConsole) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, "close")
	return nil
}
func (f *fakeConsole) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.log
	f.log = nil
	return l
}

func fake(t *testing.T) (*fakeConsole, *int) {
	f, opened := &fakeConsole{}, 0
	before := open
	t.Cleanup(func() { open = before })
	open = func(context.Context, int) (console, error) { opened++; return f, nil }
	return f, &opened
}

func TestFingers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, opened := fake(t)
		s := &Screens{}
		set := func(source string, fingers ...Finger) error {
			return s.Set(t.Context(), 3, 1, source, fingers)
		}
		want := func(step string, err, wantErr error, lines ...string) {
			t.Helper()
			if got := f.take(); !errors.Is(err, wantErr) || !slices.Equal(got, lines) {
				t.Fatalf("%s: %v\n%q\nwant\n%q", step, err, got, lines)
			}
		}
		want("nothing to lift, nothing opened", set("a"), nil)
		want("down", set("a", Finger{7, 0, 1}), nil, liftAll(), "3:47:5 3:57:1 3:48:6 3:49:6 3:58:512 3:53:0 3:54:32767 0:0:0")
		want("still there", set("a", Finger{7, 0, 1}), nil)
		want("a second one, the first moves", set("a", Finger{7, .5, 1}, Finger{8, 2, -1}), nil,
			"3:47:5 3:53:16384 3:54:32767 3:47:6 3:57:2 3:48:6 3:49:6 3:58:512 3:53:32767 3:54:0 0:0:0")
		want("another page, the same number", set("b", Finger{7, 0, 0}), nil, "3:47:7 3:57:3 3:48:6 3:49:6 3:58:512 3:53:0 3:54:0 0:0:0")
		want("the first is lifted", set("a", Finger{8, 1, 0}), nil, "3:47:5 3:57:-1 0:0:0")
		want("its slot is used again, and there are only so many", set("b", Finger{7, 0, 0}, Finger{1, 0, 0}, Finger{2, 0, 0}, Finger{3, 0, 0}, Finger{4, 0, 0}), ErrTooMany,
			"3:47:5 3:57:4 3:48:6 3:49:6 3:58:512 3:53:0 3:54:0 3:47:8 3:57:5 3:48:6 3:49:6 3:58:512 3:53:0 3:54:0 3:47:9 3:57:6 3:48:6 3:49:6 3:58:512 3:53:0 3:54:0 0:0:0")
		want("all of a page's", set("a"), nil, "3:47:6 3:57:-1 0:0:0")
		s.Close(3)
		want("closed with fingers on it", nil, nil, liftAll(), "close")
		s.Close(3)
		(*Screens)(nil).Close(3)
		want("closed already", nil, nil)
		if *opened != 1 {
			t.Fatalf("opened %d times", *opened)
		}
	})
}

// A page that falls silent leaves no finger behind; the connection is let go of later.
func TestLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, _ := fake(t)
		s := &Screens{}
		down := []Finger{{1, .5, .5}}
		for range 4 { // held still, it says so
			if err := s.Set(t.Context(), 3, 1, "a", down); err != nil {
				t.Fatal(err)
			}
			time.Sleep(lost / 2)
		}
		if got := f.take(); len(got) != 2 {
			t.Fatalf("%q", got)
		}
		time.Sleep(lost)
		synctest.Wait()
		if got := f.take(); !slices.Equal(got, []string{"3:47:5 3:57:-1 0:0:0"}) {
			t.Fatalf("%q", got)
		}
		time.Sleep(idle + time.Second)
		synctest.Wait()
		if got := f.take(); !slices.Equal(got, []string{"close"}) {
			t.Fatalf("%q", got)
		}
	})
}

// A timer that ran out just before the finger was said again changes nothing when it gets the lock after that.
func TestLateTimers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, _ := fake(t)
		s := &Screens{}
		set := func(fingers ...Finger) {
			t.Helper()
			if err := s.Set(t.Context(), 3, 1, "a", fingers); err != nil {
				t.Fatal(err)
			}
		}
		set(Finger{1, 0, 0})
		old := s.at(3).watch["a"]
		set(Finger{1, 0, 0})
		f.take()
		s.at(3).lost("a", &old)
		if got := f.take(); len(got) != 0 {
			t.Fatalf("the finger is still there: %q", got)
		}
		set()
		end := s.at(3).idle
		set(Finger{2, 0, 0})
		f.take()
		s.at(3).rest(&end)
		if got := f.take(); len(got) != 0 || !s.Has(3) {
			t.Fatalf("the connection is in use: %q", got)
		}
		s.Close(3)
	})
}

// After a failure nothing is taken to be on the screen, and the next finger gets another connection.
func TestBroken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, opened := fake(t)
		s := &Screens{}
		set := func(fingers ...Finger) error { return s.Set(t.Context(), 3, 1, "a", fingers) }
		if s.Has(3) || set(Finger{1, 0, 0}) != nil || !s.Has(3) {
			t.Fatal("no connection")
		}
		f.fail = errors.New("gone")
		if set(Finger{1, 1, 1}) == nil || s.Has(3) {
			t.Fatal("it is still taken to be good")
		}
		f.fail = nil
		f.take()
		if err := set(Finger{1, 0, 0}); err != nil {
			t.Fatal(err)
		}
		if got := f.take(); len(got) != 2 || got[0] != liftAll() || !strings.Contains(got[1], "3:57:") {
			t.Fatalf("%q", got)
		}
		// the instance is started again while nothing is on it: found out before the next finger comes down
		if err := set(); err != nil {
			t.Fatal(err)
		}
		f.take()
		f.failOnce = errors.New("gone")
		if err := set(Finger{2, 0, 0}); err != nil {
			t.Fatal(err)
		}
		if got := f.take(); !slices.Equal(got[:3], []string{"0:0:0", "close", liftAll()}) || *opened != 3 {
			t.Fatalf("%q, opened %d times", got, *opened)
		}
		s.Close(3)
	})
}
