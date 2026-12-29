package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/logx"
)

type flutterHarness struct {
	*flutterDesktop
	starts, browsers int
	runs             atomic.Bool // a FlutterUI that this manager did not start
	exited           chan error
	asked            chan struct{}
}

func newFlutterHarness(startErr error) *flutterHarness {
	h := &flutterHarness{exited: make(chan error, 1), asked: make(chan struct{}, 1)}
	h.flutterDesktop = &flutterDesktop{log: logx.Nop(), grace: 100 * time.Millisecond, poll: time.Millisecond,
		running:  h.runs.Load,
		start:    func() (<-chan error, error) { h.starts++; return h.exited, startErr },
		fallback: func() { h.browsers++ },
		again:    func() { h.asked <- struct{}{} },
	}
	return h
}

func (h *flutterHarness) open(t *testing.T, starts, browsers int) {
	t.Helper()
	if w, err := h.Open("http://127.0.0.1:1/?t=token"); err != nil || w != nil {
		t.Fatalf("%+v %v", w, err)
	}
	if h.starts != starts || h.browsers != browsers {
		t.Fatalf("%d starts, %d browsers; want %d, %d", h.starts, h.browsers, starts, browsers)
	}
}

func (h *flutterHarness) isOpen() bool {
	w := h.Window()
	if w == nil {
		return false
	}
	select {
	case <-w.Done:
		return false
	default:
		return true
	}
}

func (h *flutterHarness) waitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-h.Window().Done:
	case <-time.After(5 * time.Second):
		t.Fatal("still counts as open")
	}
}

func TestFlutterOpens(t *testing.T) {
	h := newFlutterHarness(nil)
	h.open(t, 1, 0)
	if !h.isOpen() {
		t.Error("it does not count as a window")
	}
	h.open(t, 1, 0) // the second launch: it is open already
	h.exited <- nil // closed by the user
	h.waitClosed(t)
	select {
	case <-h.asked:
		t.Error("another window for one that was closed")
	case <-time.After(100 * time.Millisecond):
	}
	h.open(t, 2, 0)
}

func TestFlutterFallsBack(t *testing.T) {
	t.Run("cannot be run", func(t *testing.T) {
		h := newFlutterHarness(errors.New("exec format error"))
		h.open(t, 1, 1)
		h.open(t, 1, 2)
		if h.Window() != nil {
			t.Error("a browser page counts as a window")
		}
	})
	t.Run("ends at once", func(t *testing.T) {
		h := newFlutterHarness(nil)
		h.exited <- errors.New("exit status 127")
		h.open(t, 1, 1)
	})
	t.Run("ends a little later", func(t *testing.T) {
		h := newFlutterHarness(nil)
		h.open(t, 1, 0)
		h.exited <- errors.New("signal: aborted")
		select {
		case <-h.asked: // the manager is asked for a window again, as by a second launch
		case <-time.After(5 * time.Second):
			t.Fatal("nothing took its place")
		}
		h.open(t, 1, 1)
		if h.Window() != nil { // the browser page needs its time to connect
			t.Error("the FlutterUI that ended still counts")
		}
	})
}

func TestFlutterStaysThroughUpdate(t *testing.T) {
	h := newFlutterHarness(nil)
	h.keep()
	if h.Window() != nil {
		t.Error("kept what does not run")
	}
	h.runs.Store(true)
	h.keep()
	if !h.isOpen() {
		t.Error("it does not count as a window")
	}
	h.open(t, 0, 0) // with the start of the new manager, and asked for by the user
	h.runs.Store(false)
	h.waitClosed(t)
	h.open(t, 1, 0)
}

// The kept FlutterUI was closed a moment ago, and the next poll is still to come.
func TestFlutterOpensRightAfterKeptOneIsClosed(t *testing.T) {
	h := newFlutterHarness(nil)
	h.poll = time.Minute
	h.runs.Store(true)
	h.keep()
	h.runs.Store(false)
	h.open(t, 1, 0)
	h.open(t, 1, 0) // the new one is open
	h.exited <- nil
	h.waitClosed(t)
}

func TestFlutterOpenedByUser(t *testing.T) {
	h := newFlutterHarness(errors.New("exec format error"))
	h.open(t, 1, 1) // even when an earlier try failed
	h.runs.Store(true)
	h.open(t, 1, 1)
	if !h.isOpen() {
		t.Error("it does not count as a window")
	}
	h.open(t, 1, 1)
	h.runs.Store(false)
	h.waitClosed(t)
}

func TestStartFlutter(t *testing.T) {
	// The test binary does not know --root and ends with an error, as a FlutterUI that cannot start does.
	said, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer said.Close()
	saved := os.Stderr
	os.Stderr = said
	exited, err := startFlutter(os.Args[0], t.TempDir())
	os.Stderr = saved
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
	if b, err := os.ReadFile(said.Name()); err != nil || !strings.Contains(string(b), "root") {
		t.Errorf("the reason is lost: %q %v", b, err)
	}
	if _, err := startFlutter(filepath.Join(t.TempDir(), "missing"), t.TempDir()); err == nil {
		t.Error("started nothing")
	}
}

// Only a manager that cannot open a window sends the second launch to the browser, not one that takes its time.
func TestSecondLaunchWaitsForSlowManager(t *testing.T) {
	saved := postTimeout
	defer func() { postTimeout = saved }()
	slow := func(r *http.Request, _ []byte) { <-r.Context().Done() }
	for _, tc := range []struct {
		status    int
		onRequest func(*http.Request, []byte)
		opened    bool
	}{
		{http.StatusNoContent, nil, true},
		{http.StatusUnprocessableEntity, nil, false},
		{http.StatusNoContent, slow, true},
	} {
		if postTimeout = 30 * time.Second; tc.onRequest != nil {
			postTimeout = 100 * time.Millisecond
		}
		st, _ := fakeManager(t, tc.status, "", tc.onRequest)
		if status, _, err := postManager(st, "api/window", struct{}{}); windowOpened(status, err) != tc.opened {
			t.Errorf("%d %v", status, err)
		}
	}
	if windowOpened(postError(postManager(state{URL: "http://127.0.0.1:1/", Port: 1}, "api/window", struct{}{}))) {
		t.Error("nobody answers")
	}
}

func postError(status int, _ []byte, err error) (int, error) { return status, err }
