package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/logx"
	"modavd/internal/ui"
)

type fakeDesktop struct{ opened, closed int }

var officialWindow = &ui.Window{Wails: true, PID: 42}

func (d *fakeDesktop) Open(string) (*ui.Window, error) { d.opened++; return officialWindow, nil }
func (d *fakeDesktop) Close() error                    { d.closed++; return nil }

type flutterHarness struct {
	*flutterDesktop
	starts, browsers int
	exited           chan error
	asked            chan struct{}
}

func newFlutterHarness(next ui.Desktop, startErr error) *flutterHarness {
	h := &flutterHarness{exited: make(chan error, 1), asked: make(chan struct{}, 1)}
	h.flutterDesktop = &flutterDesktop{next: next, log: logx.Nop(), grace: 100 * time.Millisecond,
		start:    func() (<-chan error, error) { h.starts++; return h.exited, startErr },
		fallback: func() { h.browsers++ },
		again:    func() { h.asked <- struct{}{} },
	}
	return h
}

func (h *flutterHarness) open(t *testing.T, want *ui.Window) {
	t.Helper()
	if w, err := h.Open("http://127.0.0.1:1/?t=token"); err != nil || w != want {
		t.Fatalf("%+v %v", w, err)
	}
}

func TestFlutterOpens(t *testing.T) {
	next := &fakeDesktop{}
	h := newFlutterHarness(next, nil)
	h.open(t, nil)
	h.open(t, nil) // the second launch: another window of FlutterUI, no second manager
	if h.starts != 2 || next.opened != 0 || h.browsers != 0 {
		t.Fatalf("%d starts, %d official windows, %d browsers", h.starts, next.opened, h.browsers)
	}
	if err := h.Close(); err != nil || next.closed != 1 {
		t.Errorf("close: %v", err)
	}
	h.exited <- nil // closed by the user
	select {
	case <-h.asked:
		t.Error("another window for one that was closed")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestFlutterFallsBack(t *testing.T) {
	t.Run("cannot be run", func(t *testing.T) {
		next := &fakeDesktop{}
		h := newFlutterHarness(next, errors.New("exec format error"))
		h.open(t, officialWindow)
		h.open(t, officialWindow)
		if h.starts != 1 || next.opened != 2 {
			t.Errorf("%d starts, %d official windows", h.starts, next.opened)
		}
	})
	t.Run("ends at once, no official window in this build", func(t *testing.T) {
		h := newFlutterHarness(nil, nil)
		h.exited <- errors.New("exit status 127")
		h.open(t, nil)
		if h.browsers != 1 || h.Close() != nil {
			t.Errorf("%d browsers", h.browsers)
		}
	})
	t.Run("ends a little later", func(t *testing.T) {
		next := &fakeDesktop{}
		h := newFlutterHarness(next, nil)
		h.open(t, nil)
		h.exited <- errors.New("signal: aborted")
		select {
		case <-h.asked: // the manager is asked for a window again, as by a second launch
		case <-time.After(5 * time.Second):
			t.Fatal("nothing took its place")
		}
		h.open(t, officialWindow)
	})
}

func TestFlutterStaysThroughUpdate(t *testing.T) {
	for _, open := range []bool{true, false} {
		h := newFlutterHarness(nil, nil)
		h.stayed = func() bool { return open }
		h.open(t, nil)
		if (h.starts == 0) != open {
			t.Errorf("open %v: %d starts", open, h.starts)
		}
		h.open(t, nil) // asked for by the user
		if h.starts == 0 {
			t.Error("no window for the user")
		}
	}
}

func TestStartFlutter(t *testing.T) {
	// The test binary does not know --root and ends with an error, as a FlutterUI that cannot start does.
	exited, err := startFlutter(os.Args[0], t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err == nil {
			t.Error("no error")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("still runs")
	}
	if _, err := startFlutter(filepath.Join(t.TempDir(), "missing"), t.TempDir()); err == nil {
		t.Error("started nothing")
	}
}
