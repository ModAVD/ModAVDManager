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
	mu   sync.Mutex
	log  []string
	fail error
}

func (f *fakeConsole) Command(command string, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, strings.TrimPrefix(command, "event send "))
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
			return s.Set(t.Context(), 3, 100, 1, source, fingers)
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
			if err := s.Set(t.Context(), 3, 100, 1, "a", down); err != nil {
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

// After a failure, and in another process, nothing is taken to be on the screen.
func TestBroken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, opened := fake(t)
		s := &Screens{}
		one := []Finger{{1, 0, 0}}
		if err := s.Set(t.Context(), 3, 100, 1, "a", one); err != nil {
			t.Fatal(err)
		}
		f.fail = errors.New("gone")
		if err := s.Set(t.Context(), 3, 100, 1, "a", []Finger{{1, 1, 1}}); err == nil {
			t.Fatal("no error")
		}
		f.fail = nil
		f.take()
		for _, qemu := range []int{100, 200} {
			if err := s.Set(t.Context(), 3, qemu, 1, "a", one); err != nil {
				t.Fatal(err)
			}
			if got := f.take(); !strings.Contains(got[len(got)-1], "3:57:") || got[len(got)-2] != liftAll() {
				t.Fatalf("%q", got)
			}
		}
		if *opened != 3 {
			t.Fatalf("opened %d times", *opened)
		}
		s.Close(3)
	})
}
