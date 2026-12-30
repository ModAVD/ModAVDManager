package boot

import (
	"context"
	"os"
	"sync"
	"time"

	"modavd/internal/guestctl"
	"modavd/internal/host"
)

const (
	// guestStateFor is how long an answer of the guest's control program holds. The program serves one client at a time,
	// and the window and a stop need it as well, so the status polls must not each ask.
	guestStateFor = 5 * time.Second
	// guestStateKept is how long it goes on to hold when the next questions get no answer: a busy guest, or one that
	// answers somebody else just then, still runs.
	guestStateKept = 15 * time.Second
	// A program that does not answer, or not in full, is asked again after guestRetryMin, then ever later up to guestRetryMax.
	guestRetryMin = 5 * time.Second
	guestRetryMax = time.Minute
)

// GuestStates remembers what the guests said about themselves while adb gives no answer.
type GuestStates struct {
	mu sync.Mutex
	by map[int]*guestState
}

var guestStates sync.Map // the directory of a root -> its *GuestStates

// GuestStatesOf is shared by everything in this process that works on the root at dir: the manager's window has more than
// one emu.Manager, and they must not ask the same guest one after the other.
func GuestStatesOf(dir string) *GuestStates {
	g, _ := guestStates.LoadOrStore(dir, &GuestStates{})
	return g.(*GuestStates)
}

type guestState struct {
	mu     sync.Mutex
	owner  host.Process
	log    *PackagedBootReport
	state  guestctl.State
	said   time.Time // when the guest answered with state
	next   time.Time // ask no sooner
	misses int       // since state was given up
}

// Ask returns what is known about the Android of instance i in qemu q. The engine log of this very qemu comes first: as
// long as it does not report the boot as completed, there is nothing to ask. logPath may find none (""), which leaves it to
// the guest alone. The zero State means that nothing is known. A question that ctx ended says nothing about the guest.
func (g *GuestStates) Ask(ctx context.Context, i int, q host.Process, logPath func() string, ask func() (guestctl.State, error)) guestctl.State {
	if g == nil || q.PID == 0 || q.Created == 0 {
		return guestctl.State{}
	}
	g.mu.Lock()
	s := g.by[i]
	if s == nil || DifferentProcess(s.owner, q) {
		s = &guestState{owner: q}
		if g.by == nil {
			g.by = map[int]*guestState{}
		}
		g.by[i] = s
	}
	g.mu.Unlock()

	s.mu.Lock() // whoever comes meanwhile gets the same answer
	defer s.mu.Unlock()
	if time.Now().Before(s.next) {
		return s.state
	}
	if s.log == nil {
		s.log = bootLogOf(logPath(), q)
	}
	if s.log != nil && !s.log.completed() {
		return guestctl.State{}
	}
	state, err := ask()
	now := time.Now()
	if err == nil && state.Known {
		s.state, s.said, s.next, s.misses = state, now, now.Add(guestStateFor), 0
		return state
	}
	kept := err != nil && s.state.Known && now.Sub(s.said) < guestStateKept
	if !kept {
		s.state = guestctl.State{}
	}
	switch {
	case ctx.Err() != nil:
	case kept:
		s.next = now.Add(guestRetryMin)
	default:
		s.next = now.Add(min(guestRetryMin<<min(s.misses, 8), guestRetryMax))
		s.misses++
	}
	return s.state
}

// Forget drops what is known about instance i: adb answers again, and what the guest said before is out of date by the
// time adb is gone the next time.
func (g *GuestStates) Forget(i int) {
	if g == nil {
		return
	}
	g.mu.Lock()
	delete(g.by, i)
	g.mu.Unlock()
}

// bootLogOf reads the engine log at path from its start, nil when it cannot be the log of q: one that was not written to
// since q started is of an earlier boot.
func bootLogOf(path string, q host.Process) *PackagedBootReport {
	if path == "" {
		return nil
	}
	fi, err := os.Stat(path)
	if started := q.StartedAt(); err != nil || started.IsZero() || fi.ModTime().Before(started) {
		return nil
	}
	return &PackagedBootReport{path: path}
}

// completed reads on to the end of the log. A log that cannot be followed any more does not rule a completed boot out.
func (r *PackagedBootReport) completed() bool {
	for !r.Reported() {
		if r.invalid {
			return true
		}
		if r.offset == r.size {
			return false
		}
	}
	return true
}
