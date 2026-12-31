// Package livetouch puts fingers on the screen of a running instance while they move, several at a time. `input tap` and
// `input swipe` can only repeat a gesture that is over, and start a program in the guest for each.
//
// The events go to the guest's touch screen through the emulator's console (`event send`), as multi-touch protocol B.
package livetouch

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"modavd/internal/adb"
	"modavd/internal/root"
)

const (
	// The window and scripts (minitouch, adb) put their fingers in the first slots of the same device.
	firstSlot  = 5
	MaxFingers = 5

	axisMax  = 32767 // of ABS_MT_POSITION_X and Y
	pressure = 512   // half of the most, as for mapped keys
	size     = 6

	step = 2 * time.Second // for one command, and to connect
	// lost: a page that has a finger down says so at least every half second. One that says nothing any more (the phone
	// is out of reach) must not leave it on the screen.
	lost = 1500 * time.Millisecond
	idle = 10 * time.Second
)

// ErrTooMany: there is no room for another finger.
var ErrTooMany = errors.New("同时按住的手指太多")

// Finger is one that is on the screen. X and Y are shares (0–1) of the screen as the hardware has it, not turned.
type Finger struct {
	ID int64   `json:"id"`
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
}

type console interface {
	Command(command string, timeout time.Duration) error
	Close() error
}

// open is adb.OpenConsole; a test replaces it.
var open = func(ctx context.Context, port int) (console, error) {
	c, err := adb.OpenConsole(ctx, port, step)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Screens are the touch screens of the instances. A nil *Screens has none.
type Screens struct {
	isolated *root.Root
	mu       sync.Mutex
	of       map[int]*screen
}

// New keeps the isolated Next endpoint out of the host console path.
func New(r *root.Root) *Screens {
	if root.NativeDarwin {
		return &Screens{isolated: r}
	}
	return &Screens{}
}

func (t *Screens) connect(ctx context.Context, i, port int) (console, error) {
	if t.isolated != nil {
		return adb.OpenNextConsole(ctx, t.isolated, i, port, step)
	}
	return open(ctx, port)
}

type owner struct {
	source string
	id     int64
}

type contact struct {
	slot int
	x, y int
}

type screen struct {
	mu       sync.Mutex
	conn     console
	down     map[owner]*contact
	tracking int
	idle     *time.Timer
	watch    map[string]*time.Timer // of the sources that have a finger down
}

func (t *Screens) at(i int) *screen {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.of == nil {
		t.of = map[int]*screen{}
	}
	if t.of[i] == nil {
		t.of[i] = &screen{down: map[owner]*contact{}, watch: map[string]*time.Timer{}}
	}
	return t.of[i]
}

// Has says that there is a connection to instance i, so the process it was made to is still thought to run.
func (t *Screens) Has(i int) bool {
	s := t.at(i)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn != nil
}

// Set says which fingers of source are on the screen of instance i, which has its console at port:
// a new one is put down, one that is not there any more is lifted, the others move. The fingers of other sources stay.
func (t *Screens) Set(ctx context.Context, i, port int, source string, fingers []Finger) error {
	s := t.at(i)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil && len(s.down) == 0 && len(fingers) > 0 && s.conn.Command("event send 0:0:0", step) != nil {
		s.drop() // the instance was started again since: nothing was on the screen, so another connection does
	}
	if s.conn == nil {
		if len(fingers) == 0 {
			return nil
		}
		conn, err := t.connect(ctx, i, port)
		if err != nil {
			return err
		}
		s.conn = conn
		// one that a connection of before has left behind
		if err := s.conn.Command("event send "+liftAll(), step); err != nil {
			s.drop()
			return err
		}
	}
	events, full := s.change(source, fingers)
	if events != "" {
		if err := s.conn.Command("event send "+events, step); err != nil {
			s.drop()
			return err
		}
	}
	s.keep(source)
	return full
}

// change is what has to be sent, "" for nothing. When there is no room the fingers there are stay as they were.
func (s *screen) change(source string, fingers []Finger) (string, error) {
	now := map[owner]Finger{}
	for _, f := range fingers {
		now[owner{source, f.ID}] = f
	}
	var b strings.Builder
	used := map[int]bool{}
	for o, c := range s.down {
		if _, stays := now[o]; o.source == source && !stays {
			fmt.Fprintf(&b, "3:47:%d 3:57:-1 ", c.slot)
			delete(s.down, o)
			continue
		}
		used[c.slot] = true
	}
	var full error
	for _, f := range fingers { // in the order they came down
		o, x, y := owner{source, f.ID}, axis(f.X), axis(f.Y)
		c := s.down[o]
		switch {
		case c == nil:
			slot := firstSlot
			for used[slot] {
				slot++
			}
			if slot >= firstSlot+MaxFingers {
				full = ErrTooMany
				continue
			}
			used[slot] = true
			s.tracking = s.tracking%0xffff + 1
			s.down[o] = &contact{slot, x, y}
			fmt.Fprintf(&b, "3:47:%d 3:57:%d 3:48:%d 3:49:%d 3:58:%d 3:53:%d 3:54:%d ", slot, s.tracking, size, size, pressure, x, y)
		case c.x != x || c.y != y:
			c.x, c.y = x, y
			fmt.Fprintf(&b, "3:47:%d 3:53:%d 3:54:%d ", c.slot, x, y)
		}
	}
	if b.Len() == 0 {
		return "", full
	}
	return b.String() + "0:0:0", full
}

func axis(share float64) int { return int(math.Round(min(1, max(0, share)) * axisMax)) }

func liftAll() string {
	var b strings.Builder
	for n := range MaxFingers {
		fmt.Fprintf(&b, "3:47:%d 3:57:-1 ", firstSlot+n)
	}
	return b.String() + "0:0:0"
}

// keep: the timers after a change. The lock is held. A timer that runs out just as something changes waits for the lock,
// and is not the one that counts any more when it gets it.
func (s *screen) keep(source string) {
	if s.watch[source] != nil {
		s.watch[source].Stop()
		delete(s.watch, source)
	}
	for o := range s.down {
		if o.source == source {
			var timer *time.Timer
			timer = time.AfterFunc(lost, func() { s.lost(source, &timer) })
			s.watch[source] = timer
			break
		}
	}
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	if len(s.down) == 0 {
		var timer *time.Timer
		timer = time.AfterFunc(idle, func() { s.rest(&timer) })
		s.idle = timer
	}
}

// lost: nothing was heard of source any more, its fingers are lifted.
func (s *screen) lost(source string, timer **time.Timer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watch[source] != *timer {
		return
	}
	if events, _ := s.change(source, nil); events != "" && s.conn.Command("event send "+events, step) != nil {
		s.drop()
		return
	}
	s.keep(source)
}

// rest: nobody has touched the screen for a while.
func (s *screen) rest(timer **time.Timer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idle == *timer {
		s.drop()
	}
}

// drop ends the connection. The lock is held.
func (s *screen) drop() {
	for source, timer := range s.watch {
		timer.Stop()
		delete(s.watch, source)
	}
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	if s.conn != nil {
		if len(s.down) > 0 {
			s.conn.Command("event send "+liftAll(), step/4)
		}
		s.conn.Close()
		s.conn = nil
	}
	clear(s.down)
}

// Close lifts the fingers on instance i and ends the connection. Without one it does nothing.
func (t *Screens) Close(i int) {
	if t == nil {
		return
	}
	s := t.at(i)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drop()
}
