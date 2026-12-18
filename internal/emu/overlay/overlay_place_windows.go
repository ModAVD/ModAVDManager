//go:build windows

package overlay

import (
	"time"

	"modavd/internal/win"
)

const (
	PlaceRetry     = 250 * time.Millisecond
	PlaceSteady    = time.Second
	PlaceHits      = 3
	PlaceSettle    = 3 * time.Second
	PlaceTurnCap   = 60 * time.Second
	PlaceMoves     = 12
	PlaceTitleBand = 24
	PlaceTitleGrip = 48
)

// BootPlace tracks placing a replacement emulator window back onto its predecessor's screen position.
type BootPlace struct {
	owner    QemuID
	target   win.Rect
	seen     time.Time
	agreed   time.Time
	at       win.Rect
	atSince  time.Time
	hits     int
	lastMove time.Time
	moves    int
	Done     bool
}

// NewBootPlace creates a placement tracker for owner targeting target.
func NewBootPlace(owner QemuID, target win.Rect) *BootPlace {
	return &BootPlace{owner: owner, target: target}
}

// Wide reports whether r is landscape (or square).
func Wide(r win.Rect) bool { return r.Width() >= r.Height() }

// TitleOnScreen reports whether enough of r's title bar intersects one of work.
func TitleOnScreen(r win.Rect, work []win.Rect) bool {
	if len(work) == 0 {
		return true
	}
	band := win.Rect{Left: r.Left, Top: r.Top, Right: r.Right, Bottom: r.Top + PlaceTitleBand}
	for _, w := range work {
		x := min(band.Right, w.Right) - max(band.Left, w.Left)
		y := min(band.Bottom, w.Bottom) - max(band.Top, w.Top)
		if x >= PlaceTitleGrip && y >= PlaceTitleBand/2 {
			return true
		}
	}
	return false
}

func (p *BootPlace) goal(frame win.Rect, work []win.Rect) (to win.Rect, sized bool) {
	if Wide(frame) == Wide(p.target) {
		return p.target, true
	}
	w, h := int32(frame.Width()), int32(frame.Height())
	cx, cy := (p.target.Left+p.target.Right)/2, (p.target.Top+p.target.Bottom)/2
	to = win.Rect{Left: cx - w/2, Top: cy - h/2, Right: cx - w/2 + w, Bottom: cy - h/2 + h}
	if !TitleOnScreen(to, work) {
		to = win.Rect{Left: p.target.Left, Top: p.target.Top, Right: p.target.Left + w, Bottom: p.target.Top + h}
	}
	return to, false
}

// Next decides whether to move the replacement window seen at frame at time now.
func (p *BootPlace) Next(now time.Time, frame win.Rect, work []win.Rect) (to win.Rect, sized, move bool) {
	if p.Done {
		return win.Rect{}, false, false
	}
	if p.seen.IsZero() {
		p.seen = now
		if !TitleOnScreen(p.target, work) {
			p.Done = true
			return win.Rect{}, false, false
		}
	}
	agree := Wide(frame) == Wide(p.target)
	if !agree {
		p.agreed = time.Time{}
	} else if p.agreed.IsZero() {
		p.agreed = now
	}
	to, sized = p.goal(frame, work)
	if frame == to {
		if p.atSince.IsZero() || p.at != to {
			p.at, p.atSince, p.hits = to, now, 0
		}
		p.hits++
		if agree && p.hits >= PlaceHits && now.Sub(p.atSince) >= PlaceSteady {
			p.Done = true
		}
	} else {
		p.atSince, p.hits = time.Time{}, 0
	}
	switch {
	case p.Done:
	case agree && now.Sub(p.agreed) >= PlaceSettle, !agree && now.Sub(p.seen) >= PlaceTurnCap, p.moves >= PlaceMoves:
		p.Done = true
	case frame != to && now.Sub(p.lastMove) >= PlaceRetry:
		p.lastMove = now
		p.moves++
		return to, sized, true
	}
	return win.Rect{}, false, false
}
