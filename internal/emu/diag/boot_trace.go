package diag

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/host"
	"modavd/internal/root"
)

// Like shutdown timing, collect only observations in memory. No additional
// guest commands, OS probes, lifecycle locks or waits on the startup path.
type BootTrace struct {
	mu        sync.Mutex // the lanes of a setup write side by side
	start     time.Time
	request   string
	instance  int
	round     int
	truncated bool
	events    int
	lines     strings.Builder
}

const (
	bootTimingMax    = 256 << 10
	bootTimingEvents = 384
)

func NewBootTrace(start time.Time, request string, instance int) *BootTrace {
	return &BootTrace{start: start, request: request, instance: instance}
}

func (t *BootTrace) Instance() int { return t.instance }

func (t *BootTrace) Text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lines.String()
}

func (t *BootTrace) Mark(round int, when time.Time, phase, Event string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.events >= bootTimingEvents {
		t.truncated = true
		return
	}
	t.events++
	fmt.Fprintf(&t.lines, "%s elapsed_ms=%d request=%s round=%d phase=%s %s\n",
		when.Format(time.RFC3339Nano), when.Sub(t.start).Milliseconds(), t.request, round, phase, Event)
}

// EnterRound identifies an attempt; restart reasons belong only to a successful launch.
func (t *BootTrace) EnterRound() {
	if t == nil {
		return
	}
	t.round++
	if t.round == 1 {
		t.Event("round", "start reason=initial")
	} else {
		t.Event("round", "start")
	}
}

func (t *BootTrace) Launched(reason string) {
	if reason != "" {
		t.Event("round", "launched reason="+reason)
	}
}

func (t *BootTrace) Event(phase, Event string) {
	if t != nil {
		t.Mark(t.round, time.Now(), phase, Event)
	}
}

type BootSpan struct {
	t     *BootTrace
	phase string
	round int
}

func (t *BootTrace) Begin(phase string) BootSpan {
	if t == nil {
		return BootSpan{}
	}
	t.Event(phase, "start")
	return BootSpan{t: t, phase: phase, round: t.round}
}

func (s *BootSpan) End(status string) {
	if s.t != nil {
		s.t.Mark(s.round, time.Now(), s.phase, "return status="+status)
		s.t = nil
	}
}

func (s *BootSpan) Finish(err error) {
	if err != nil {
		s.End("error")
	} else {
		s.End("ok")
	}
}

// A void/optional step returning is not proof that it did work or took effect.
func (t *BootTrace) Run(phase string, fn func()) {
	s := t.Begin(phase)
	fn()
	s.End("returned")
}

func (t *BootTrace) Finish(dir string, err error) {
	// Keep the terminal line even at the cap. It describes the manager's
	// result, not command/guest text or network transport serialization.
	now := time.Now()
	fmt.Fprintf(&t.lines, "%s elapsed_ms=%d request=%s round=%d phase=request return ok=%t truncated=%t endpoint=boot-return\n",
		now.Format(time.RFC3339Nano), now.Sub(t.start).Milliseconds(), t.request, t.round, err == nil, t.truncated)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return
	}
	name := root.AvdName(t.instance) + "-boot-timing.log"
	path := filepath.Join(dir, name)
	// A nested boot shares this request's trace; concurrent completed
	// requests may race here after their independent lifecycle locks ended.
	// Try once and drop diagnostics on contention, without delaying a boot.
	lock, ok, err := host.TryLock(filepath.Join(dir, "."+name+".lock"))
	if err != nil || !ok {
		return
	}
	defer lock.Unlock()
	for _, candidate := range []string{path, path + ".1"} {
		if st, err := os.Lstat(candidate); err == nil {
			if !st.Mode().IsRegular() {
				return
			}
		} else if !os.IsNotExist(err) {
			return
		}
	}
	limit := bootTimingMax - int64(t.lines.Len())
	if limit <= 0 {
		return
	}
	contract.RotateLog(path, limit)
	if st, err := os.Lstat(path); err == nil && st.Size() > limit {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(t.lines.String())
}
