package emu

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/root"
)

// The plan is fixed at the start of a reclaim. Only durations of successful
// stages are learned; a timeout or a skipped rewrite must not train the bar.
type reclaimHistory map[string][]float64

func (m *Manager) reclaimHistoryPath(i int) string {
	return filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+".reclaim-times.json")
}

func (h reclaimHistory) record(step string, elapsed time.Duration) {
	if elapsed <= 0 {
		return
	}
	recent := append(h[step], elapsed.Seconds())
	h[step] = recent[max(0, len(recent)-bootHistoryMax):]
}

type reclaimStage struct {
	name     string
	expect   time.Duration
	from, to int
}

type reclaimBar struct {
	m       *Manager
	i       int
	dirty   bool
	stages  []reclaimStage
	history reclaimHistory
	send    func(Progress)
	stage   reclaimStage
	msg     string
	last    int
}

func (m *Manager) newReclaimBar(i int, running, noRoot bool, send func(Progress)) *reclaimBar {
	var h reclaimHistory
	if data, err := os.ReadFile(m.reclaimHistoryPath(i)); err != nil || json.Unmarshal(data, &h) != nil || h == nil {
		h = make(reclaimHistory)
	}
	b := &reclaimBar{m: m, i: i, history: h, send: send}
	var total float64
	add := func(name string, fallback time.Duration) {
		d := fallback
		if name != "reclaim_boot" && name != "reclaim_restart" {
			d = medianEstimate(h[name], fallback)
		}
		total += d.Seconds()
		b.stages = append(b.stages, reclaimStage{name: name, expect: d})
	}
	// Cold starts use Start's own median. For a first reclaim, budget a short
	// trim request, four polls, a graceful shutdown and a minute for the rewrite.
	if !running && !noRoot {
		add("reclaim_boot", m.bootEstimate(i))
	}
	if !noRoot {
		add("reclaim_trim", 2*time.Second)
		add("reclaim_wait", 8*time.Second)
	}
	if running || !noRoot {
		add("reclaim_stop", 10*time.Second)
	}
	add("reclaim_compact", 60*time.Second)
	if running {
		add("reclaim_restart", m.bootEstimate(i))
	}
	// Round cumulative boundaries, not the individual widths. Reserve at
	// least one unit per stage even with very skewed timings.
	var elapsed float64
	from := 0
	for k := range b.stages {
		s := &b.stages[k]
		elapsed += s.expect.Seconds()
		s.from = from
		s.to = max(from+1, min(progressTotal-(len(b.stages)-k-1), int(elapsed/total*progressTotal)))
		from = s.to
	}
	return b
}

func (b *reclaimBar) save() {
	if !b.dirty {
		return
	}
	m, i := b.m, b.i
	data, err := json.Marshal(b.history)
	if err == nil {
		err = writeFileReplace(m.reclaimHistoryPath(i), data, newRound())
	}
	if err != nil {
		m.Log.Debugf("实例 %d 记不下这次整理磁盘用时: %v", i, err)
	}
}

func (b *reclaimBar) begin(step, msg string) {
	for k, s := range b.stages {
		if s.name == step {
			b.stage = s
			b.msg = fmt.Sprintf("实例 %d 第 %d/%d 步：%s", b.i, k+1, len(b.stages), msg)
			b.report(Progress{Total: progressTotal})
			return
		}
	}
}

// Scale a nested Start/compact callback, retaining the outer step even when
// the inner operation announces "done". Only finish can complete the job.
func (b *reclaimBar) report(p Progress) {
	if b.send == nil || p.Total <= 0 {
		return
	}
	s := b.stage
	done := s.from + (s.to-s.from)*min(max(0, p.Done), p.Total)/p.Total
	b.last = max(b.last, min(progressTotal-1, done))
	b.send(Progress{Step: s.name, Message: b.msg, Done: b.last, Total: progressTotal, StepPercent: p.Percent()})
}

func (b *reclaimBar) finish(msg string) {
	if b.send != nil {
		b.send(Progress{Step: "done", Message: msg, Done: progressTotal, Total: progressTotal})
	}
}

// Collect ticks on one goroutine only. Join it before progressing, on error
// as well as success, so no old tick can race the next stage or the caller.
func progressTicker(tick func()) func() {
	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				tick()
			}
		}
	}()
	return func() { close(stop); <-stopped }
}

func (b *reclaimBar) timed(step, msg string) func(bool) {
	b.begin(step, msg)
	start := time.Now()
	stop := func() {}
	if b.send != nil {
		last := 0
		stop = progressTicker(func() {
			// A long wait can spend minutes in the last per mille. Do not
			// broadcast identical progress to the job on every tick.
			if done := estimatedDone(time.Since(start), b.stage.expect, progressTotal); done > last {
				last = done
				b.report(Progress{Done: done, Total: progressTotal})
			}
		})
	}
	return func(ok bool) {
		stop()
		if ok {
			b.dirty = true
			b.history.record(step, time.Since(start))
		}
	}
}

func (b *reclaimBar) compact(ctx context.Context, msg string) (*DiskCompactResult, error) {
	b.begin("reclaim_compact", msg)
	start := time.Now()
	var report func(Progress)
	if b.send != nil {
		report = b.report
	}
	res, err := reclaimCompact(b.m, ctx, b.i, report)
	if err == nil {
		if res != nil && !res.Skipped {
			b.dirty = true
			b.history.record("reclaim_compact", time.Since(start))
		}
		b.report(Progress{Done: progressTotal, Total: progressTotal})
	}
	return res, err
}

// DiskCompact's convert keeps using the bound qemu-img runner, which returns
// stdout only on exit. Measure the fresh image's actual allocation against
// the source's live clusters from qemu-img check. Metadata and zeroes can
// change the final size. Do not equate reaching the byte target with success.
const compactConverted = 900 // per mille; leave the check, compare and durable swap

func compactWritten(tmp string, total int64) int {
	if total <= 0 {
		return 0
	}
	st, err := os.Lstat(tmp)
	if err != nil || !st.Mode().IsRegular() {
		return 0
	}
	n, err := compactHostBytes(tmp)
	if err != nil {
		n = st.Size()
	}
	return min(compactConverted-1, int(float64(min(n, total))/float64(total)*compactConverted))
}

func watchCompact(tmp string, total int64, progress func(Progress)) func() {
	if progress == nil || total <= 0 {
		return func() {}
	}
	last := 0
	return progressTicker(func() {
		if done := compactWritten(tmp, total); done > last {
			last = done
			progress(Progress{Done: done, Total: progressTotal})
		}
	})
}
