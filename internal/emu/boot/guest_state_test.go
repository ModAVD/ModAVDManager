package boot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/guestctl"
	"modavd/internal/host"
)

// The guest serves one client at a time, so it is asked far less often than the manager polls.
func TestGuestStatesAskSeldom(t *testing.T) {
	up := guestctl.State{Booted: true, Framework: true, Known: true}
	for _, c := range []struct {
		name   string
		answer guestctl.State
		err    error
		want   guestctl.State
		asked  []int // seconds
	}{
		{"up", up, nil, up, []int{0, 6, 12, 18, 24, 30, 36, 42, 48, 54}},
		{"no answer", guestctl.State{}, errors.New("i/o timeout"), guestctl.State{}, []int{0, 6, 18, 39}},
		{"an older guest", guestctl.State{Booted: true}, nil, guestctl.State{}, []int{0, 6, 18, 39}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var g GuestStates
				q, started := host.Process{PID: 4, Created: 5}, time.Now()
				var asked []int
				for time.Since(started) < time.Minute {
					got := g.Ask(t.Context(), 1, q, func() string { return "" }, func() (guestctl.State, error) {
						asked = append(asked, int(time.Since(started).Seconds()))
						return c.answer, c.err
					})
					if got != c.want {
						t.Fatalf("after %v: %+v", time.Since(started), got)
					}
					time.Sleep(3 * time.Second)
				}
				if !slices.Equal(asked, c.asked) {
					t.Fatalf("asked at %v, want %v", asked, c.asked)
				}
			})
		})
	}
}

// A question without an answer does not undo the last one at once: the guest is busy, or answers somebody else.
func TestGuestStatesOutliveAMiss(t *testing.T) {
	up := guestctl.State{Booted: true, Framework: true, Known: true}
	for _, c := range []struct {
		name     string
		silent   func(s int) bool // after s seconds
		canceled bool
		older    bool
		unknown  []int // seconds at which nothing was known
	}{
		{"one", func(s int) bool { return s == 6 }, false, false, nil},
		{"two", func(s int) bool { return s == 6 || s == 12 }, false, false, nil},
		{"for good", func(s int) bool { return s >= 6 }, false, false, []int{18, 21, 24, 27}},
		{"for a while", func(s int) bool { return s >= 6 && s < 24 }, false, false, []int{18, 21}},
		{"the caller went away", func(s int) bool { return s == 6 || s == 9 }, true, false, nil},
		{"an answer that does not say it", func(s int) bool { return s == 6 }, false, true, []int{6, 9}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var g GuestStates
				var unknown []int
				for s := 0; s < 30; s += 3 {
					ctx, cancel := context.WithCancel(t.Context())
					got := g.Ask(ctx, 1, host.Process{PID: 4, Created: 5}, func() string { return "" }, func() (guestctl.State, error) {
						switch {
						case !c.silent(s):
							return up, nil
						case c.older:
							return guestctl.State{Booted: true}, nil
						case c.canceled:
							cancel()
						}
						return guestctl.State{}, errors.New("no answer")
					})
					cancel()
					if got == (guestctl.State{}) {
						unknown = append(unknown, s)
					} else if got != up {
						t.Errorf("after %d s: %+v", s, got)
					}
					time.Sleep(3 * time.Second)
				}
				if !slices.Equal(unknown, c.unknown) {
					t.Errorf("unknown at %v, want %v", unknown, c.unknown)
				}
			})
		})
	}
}

// Nobody asked for a long time: the answer of then is no answer now.
func TestGuestStatesForgetWithTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g GuestStates
		q := host.Process{PID: 4, Created: 5}
		answer, err := guestctl.State{Booted: true, Framework: true, Known: true}, error(nil)
		ask := func(ctx context.Context) guestctl.State {
			return g.Ask(ctx, 1, q, func() string { return "" }, func() (guestctl.State, error) { return answer, err })
		}
		ask(t.Context())
		time.Sleep(time.Hour)
		answer, err = guestctl.State{}, context.Canceled
		gone, cancel := context.WithCancel(t.Context())
		cancel()
		if got := ask(gone); got != (guestctl.State{}) {
			t.Errorf("%+v", got)
		}
	})
}

func TestGuestStatesOfARootAreShared(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	if GuestStatesOf(a) != GuestStatesOf(a) || GuestStatesOf(a) == GuestStatesOf(b) {
		t.Error("one for each root")
	}
}

func TestGuestStatesBelongToOneBoot(t *testing.T) {
	var g GuestStates
	asked := 0
	ask := func(q host.Process) guestctl.State {
		return g.Ask(t.Context(), 1, q, func() string { return "" }, func() (guestctl.State, error) {
			asked++
			return guestctl.State{Booted: true, Framework: true, Known: true}, nil
		})
	}
	first, second := host.Process{PID: 4, Created: 5}, host.Process{PID: 4, Created: 6}
	ask(first)
	ask(first)
	if ask(second); asked != 2 {
		t.Errorf("another qemu: asked %d times", asked)
	}
	g.Forget(1)
	if ask(second); asked != 3 {
		t.Errorf("after adb answered: asked %d times", asked)
	}
	if got := ask(host.Process{PID: 4}); got != (guestctl.State{}) || asked != 3 {
		t.Errorf("a process that cannot be told from another one: %+v, asked %d times", got, asked)
	}
	var none *GuestStates
	none.Forget(1)
	if got := none.Ask(t.Context(), 1, first, nil, nil); got != (guestctl.State{}) {
		t.Errorf("%+v", got)
	}
}

func TestGuestStatesShareOneQuestion(t *testing.T) {
	var g GuestStates
	var wg sync.WaitGroup
	asked := 0
	for range 4 {
		wg.Go(func() {
			if got := g.Ask(t.Context(), 1, host.Process{PID: 4, Created: 5}, func() string { return "" }, func() (guestctl.State, error) {
				asked++
				time.Sleep(50 * time.Millisecond)
				return guestctl.State{Booted: true, Framework: true, Known: true}, nil
			}); !got.Up() {
				t.Errorf("%+v", got)
			}
		})
	}
	wg.Wait()
	if asked != 1 {
		t.Errorf("asked %d times", asked)
	}
}

// The engine log of this boot decides whether the guest is asked at all.
func TestGuestStatesReadTheLogFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mas_1.log")
	logged := func(s string) time.Time {
		t.Helper()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
		fi, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		return fi.ModTime()
	}
	self, ok := host.ProcessIdentity(uint32(os.Getpid()))
	if !ok || self.StartedAt().IsZero() {
		t.Skip("no process times here")
	}
	var g GuestStates
	asked := 0
	ask := func() bool {
		return g.Ask(t.Context(), 1, self, func() string { return path }, func() (guestctl.State, error) {
			asked++
			return guestctl.State{Booted: true, Framework: true, Known: true}, nil
		}).Up()
	}
	logged("INFO | starting\n")
	if ask() || ask() || asked != 0 {
		t.Errorf("Android still boots: asked %d times", asked)
	}
	logged("WARNING | Boot completed in 7000 ms\r\r\n") // as the launcher writes it on Windows
	if !ask() || asked != 1 {
		t.Errorf("booted: asked %d times", asked)
	}
	// A log of an earlier boot says nothing about this qemu, which then answers for itself.
	g.Forget(1)
	if err := os.WriteFile(path, []byte("INFO | starting\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := self.StartedAt().Add(-time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if !ask() || asked != 2 {
		t.Errorf("a log that is older than qemu: asked %d times", asked)
	}
}
