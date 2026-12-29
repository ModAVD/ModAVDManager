//go:build windows

package overlay

import (
	"testing"
	"time"

	"modavd/internal/host"
	"modavd/internal/win"
)

func rectAt(x, y, w, h int32) win.Rect { return win.Rect{Left: x, Top: y, Right: x + w, Bottom: y + h} }

var placeWork = []win.Rect{{Right: 2560, Bottom: 1392}}

type placeLook struct {
	at    time.Duration
	frame win.Rect
}

func placeRun(p *BootPlace, t0 time.Time, looks []placeLook) map[int]win.Rect {
	moves := map[int]win.Rect{}
	for k, l := range looks {
		if to, _, move := p.Next(t0.Add(l.at), l.frame, placeWork); move {
			moves[k] = to
		}
	}
	return moves
}

func TestBootPlaceUndoneByTheEmulatorOnce(t *testing.T) {
	target := rectAt(900, 200, 854, 512)
	t0 := time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)
	p := NewBootPlace(QemuID{PID: 7, Created: 1}, target)
	centre, own := rectAt(853, 440, 854, 512), rectAt(100, 100, 854, 512)
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	looks := []placeLook{
		{0, centre},
		{ms(30), centre},
		{ms(90), own},
		{ms(260), own},
		{ms(300), target},
		{ms(700), target},
		{ms(1000), target},
		{ms(1300), target},
		{ms(2000), rectAt(1500, 150, 854, 512)},
		{ms(5000), rectAt(1500, 150, 854, 512)},
	}
	moves := placeRun(p, t0, looks)
	if len(moves) != 2 || moves[0] != target || moves[3] != target {
		t.Fatalf("moves %v, want the target at looks 0 and 3", moves)
	}
	if !p.Done {
		t.Fatal("not done after a second at the place")
	}
	if to, sized, move := p.Next(t0.Add(ms(6000)), own, placeWork); move || sized || to != (win.Rect{}) {
		t.Errorf("done, yet a move to %v", to)
	}
}

func TestBootPlaceWaitsForTheTurn(t *testing.T) {
	target := rectAt(287, 0, 480, 886)
	t0 := time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)
	p := NewBootPlace(QemuID{PID: 7, Created: 1}, target)
	land := rectAt(100, 100, 854, 512)
	to, sized, move := p.Next(t0, land, placeWork)
	want := rectAt(100, 187, 854, 512)
	if !move || sized || to != want {
		t.Fatalf("landscape window: move %v to %v sized %v, want %v unsized", move, to, sized, want)
	}
	for s := 1; s <= 15; s++ {
		if _, _, move := p.Next(t0.Add(time.Duration(s)*time.Second), want, placeWork); move || p.Done {
			t.Fatalf("waiting for the turn, %d s: move %v done %v", s, move, p.Done)
		}
	}
	at := t0.Add(16 * time.Second)
	for k := 0; k < 4; k++ {
		if _, _, move := p.Next(at.Add(time.Duration(k)*400*time.Millisecond), target, placeWork); move {
			t.Fatalf("turned onto the place, look %d: moved", k)
		}
	}
	if !p.Done {
		t.Fatal("not done after the turn")
	}

	p = NewBootPlace(QemuID{PID: 8, Created: 1}, target)
	p.Next(t0, land, placeWork)
	if to, sized, move := p.Next(t0.Add(16*time.Second), rectAt(392, 187, 270, 512), placeWork); !move || !sized || to != target {
		t.Fatalf("turned elsewhere: move %v to %v sized %v", move, to, sized)
	}
}

func TestBootPlaceGivesUp(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)
	p := NewBootPlace(QemuID{PID: 7, Created: 1}, rectAt(287, 0, 480, 886))
	land := rectAt(100, 187, 854, 512)
	p.Next(t0, land, placeWork)
	p.Next(t0.Add(PlaceTurnCap-time.Second), land, placeWork)
	if p.Done {
		t.Fatal("done before the cap")
	}
	p.Next(t0.Add(PlaceTurnCap), land, placeWork)
	if !p.Done {
		t.Fatal("not done at the turn cap")
	}

	target := rectAt(900, 200, 854, 512)
	p = NewBootPlace(QemuID{PID: 8, Created: 1}, target)
	moved := 0
	for k := 0; k <= 40; k++ {
		if _, _, move := p.Next(t0.Add(time.Duration(k)*100*time.Millisecond), rectAt(100, 100, 854, 512), placeWork); move {
			moved++
		}
	}
	if !p.Done || moved == 0 || moved > PlaceMoves {
		t.Fatalf("a window that never lands: done %v after %d moves", p.Done, moved)
	}
	if limit := int(PlaceSettle/PlaceRetry) + 1; moved > limit {
		t.Errorf("%d moves within the settle time (at most %d)", moved, limit)
	}

	p = NewBootPlace(QemuID{PID: 9, Created: 1}, target)
	moved = 0
	for k := 0; k < 200; k++ {
		if _, _, move := p.Next(t0.Add(time.Duration(k)*PlaceRetry), rectAt(100, 100, 600, 900), placeWork); move {
			moved++
		}
	}
	if moved > PlaceMoves {
		t.Errorf("%d moves, at most %d", moved, PlaceMoves)
	}
}

func TestBootPlaceOnScreen(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)
	p := NewBootPlace(QemuID{PID: 7, Created: 1}, rectAt(3000, 200, 854, 512))
	if _, _, move := p.Next(t0, rectAt(100, 100, 854, 512), placeWork); move || !p.Done {
		t.Fatalf("an old place off the displays: move %v done %v", move, p.Done)
	}
	p = NewBootPlace(QemuID{PID: 8, Created: 1}, rectAt(287, 1300, 480, 886))
	to, sized, move := p.Next(t0, rectAt(100, 100, 854, 512), placeWork)
	if !move || sized || to != rectAt(287, 1300, 854, 512) {
		t.Fatalf("middle off the screen: move %v to %v sized %v", move, to, sized)
	}
	for _, tc := range []struct {
		r    win.Rect
		want bool
	}{
		{rectAt(100, 100, 854, 512), true},
		{rectAt(-830, 100, 854, 512), false},
		{rectAt(-800, 100, 854, 512), true},
		{rectAt(100, 1385, 854, 512), false},
		{rectAt(100, -10, 854, 512), true},
		{rectAt(100, -20, 854, 512), false},
		{rectAt(2540, 100, 854, 512), false},
		{rectAt(100, 100, 854, 512), true},
	} {
		if got := TitleOnScreen(tc.r, placeWork); got != tc.want {
			t.Errorf("TitleOnScreen(%v) = %v, want %v", tc.r, got, tc.want)
		}
	}
	if !TitleOnScreen(rectAt(-5000, -5000, 10, 10), nil) {
		t.Error("no work areas known: the place must be given")
	}
}

func TestOverlayFollowMainMaximizedAndMinimized(t *testing.T) {
	now := time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)
	old, repl := QemuID{PID: 1, Created: 1}, QemuID{PID: 2, Created: 2}
	r := &Runner{WorkAreas: func() []win.Rect { return placeWork }}
	maxFrame := win.Rect{Left: -8, Top: -8, Right: 2568, Bottom: 1400}
	r.FollowMain(old, win.Geometry{Exists: true, Visible: true, Maximized: true, Frame: maxFrame}, now, false)
	if r.LastFrame != maxFrame || !r.LastMaximized {
		t.Fatalf("old window: %v %v", r.LastFrame, r.LastMaximized)
	}
	newFrame := rectAt(100, 100, 854, 512)
	if _, _, move := r.FollowMain(repl, win.Geometry{Exists: true, Visible: true, Frame: newFrame}, now, true); move {
		t.Error("the replacement of a maximized window was moved")
	}
	if r.LastFrame != newFrame || r.FrameOwner != repl || r.LastMaximized {
		t.Errorf("not followed: %v %v %v", r.LastFrame, r.FrameOwner, r.LastMaximized)
	}

	r = &Runner{WorkAreas: func() []win.Rect { return placeWork }, FrameOwner: old}
	if _, _, move := r.FollowMain(repl, win.Geometry{Exists: true, Visible: true, Frame: newFrame}, now, true); move || r.LastFrame != newFrame {
		t.Errorf("after a minimized window: move %v, LastFrame %v", move, r.LastFrame)
	}

	r = &Runner{WorkAreas: func() []win.Rect { return placeWork }}
	oldFrame := rectAt(900, 200, 854, 512)
	r.FollowMain(old, win.Geometry{Exists: true, Visible: true, Frame: oldFrame}, now, false)
	if to, sized, move := r.FollowMain(repl, win.Geometry{Exists: true, Visible: true, Frame: newFrame}, now, true); !move || !sized || to != oldFrame {
		t.Fatalf("replacement: move %v to %v sized %v", move, to, sized)
	}
	if r.LastFrame != oldFrame || r.FrameOwner != old {
		t.Errorf("LastFrame moved on before the placing is done: %v %v", r.LastFrame, r.FrameOwner)
	}
}

func TestOverlayDoesNotShowDetachedCoverWithoutDesktop(t *testing.T) {
	r := &Runner{LastFrame: rectAt(100, 100, 400, 300)}
	r.Out.Store(&Out{Restarting: true})
	var shown bool
	err := win.RunOverlay(win.OverlayOptions{Wake: func(o *win.Overlay) {
		r.Maintain(o, time.Now())
		shown = o.CoverOf(0) != 0
		o.Quit()
	}})
	if err != nil || shown {
		t.Fatalf("detached cover with unknown virtual desktop: shown %v, error %v", shown, err)
	}
}

func TestFinishOnInputOnlyForManagedReadyWindow(t *testing.T) {
	r := &Runner{}
	ready := Out{Done: true, Release: true, Stage: "ready"}
	if r.finishOnInput(ready) {
		t.Fatal("classic window must keep its final animation")
	}
	r.coverProgram = func(q host.Process) (host.Process, bool) { return q, true }
	for _, out := range []Out{{}, {Restarting: true}, {Release: true, Note: "sdcard"}, {Done: true}} {
		if r.finishOnInput(out) {
			t.Fatalf("premature release: %+v", out)
		}
	}
	if !r.finishOnInput(ready) {
		t.Fatal("managed window must finish on input release")
	}
	r.Fixed.Store(&ready)
	if r.finishOnInput(ready) {
		t.Fatal("the preview must keep its animation")
	}
}
