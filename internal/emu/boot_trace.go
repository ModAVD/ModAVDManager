package emu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/host"
	"modavd/internal/root"
)

type bootTraceKey struct{}

// Like shutdown timing, collect only observations in memory. No additional
// guest commands, OS probes, lifecycle locks or waits on the startup path.
type bootTrace struct {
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

func bootTiming(ctx context.Context) *bootTrace {
	t, _ := ctx.Value(bootTraceKey{}).(*bootTrace)
	return t
}

func (t *bootTrace) mark(round int, when time.Time, phase, event string) {
	if t == nil {
		return
	}
	if t.events >= bootTimingEvents {
		t.truncated = true
		return
	}
	t.events++
	fmt.Fprintf(&t.lines, "%s elapsed_ms=%d request=%s round=%d phase=%s %s\n",
		when.Format(time.RFC3339Nano), when.Sub(t.start).Milliseconds(), t.request, round, phase, event)
}

// enterRound identifies an attempt; restart reasons belong only to a successful launch.
func (t *bootTrace) enterRound() {
	if t == nil {
		return
	}
	t.round++
	if t.round == 1 {
		t.event("round", "start reason=initial")
	} else {
		t.event("round", "start")
	}
}

func (t *bootTrace) launched(reason string) {
	if reason != "" {
		t.event("round", "launched reason="+reason)
	}
}

func (t *bootTrace) event(phase, event string) {
	if t != nil {
		t.mark(t.round, time.Now(), phase, event)
	}
}

type bootSpan struct {
	t     *bootTrace
	phase string
	round int
}

func (t *bootTrace) begin(phase string) bootSpan {
	if t == nil {
		return bootSpan{}
	}
	t.event(phase, "start")
	return bootSpan{t: t, phase: phase, round: t.round}
}

func (s *bootSpan) end(status string) {
	if s.t != nil {
		s.t.mark(s.round, time.Now(), s.phase, "return status="+status)
		s.t = nil
	}
}

func (s *bootSpan) finish(err error) {
	if err != nil {
		s.end("error")
	} else {
		s.end("ok")
	}
}

// A void/optional step returning is not proof that it did work or took effect.
func (t *bootTrace) run(phase string, fn func()) {
	s := t.begin(phase)
	fn()
	s.end("returned")
}

func (t *bootTrace) finish(dir string, err error) {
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
	rotateLog(path, limit)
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
