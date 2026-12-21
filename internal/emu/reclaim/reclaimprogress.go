package reclaim

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/emu/disk"
	"modavd/internal/root"
)

// History maps reclaim step names to recent successful durations in seconds.
type History map[string][]float64

// HistoryPath returns <avdHome>/.mas_<i>.reclaim-times.json.
func HistoryPath(r *root.Root, i int) string {
	return filepath.Join(r.AvdHome(), "."+root.AvdName(i)+".reclaim-times.json")
}

// Record appends elapsed to step's bounded history window.
func (h History) Record(step string, elapsed time.Duration) {
	if elapsed <= 0 {
		return
	}
	recent := append(h[step], elapsed.Seconds())
	h[step] = recent[max(0, len(recent)-contract.BootHistoryMax):]
}

// Stage describes one budgeted segment of a reclaim progress bar.
type Stage struct {
	Name     string
	Expect   time.Duration
	From, To int
}

// Bar plans, scales, and persists stage progress for one reclaim run.
type Bar struct {
	s       *Service
	i       int
	dirty   bool
	Stages  []Stage
	History History
	send    func(contract.Progress)
	stage   Stage
	msg     string
	last    int
}

// NewBar constructs a fixed multi-stage plan from historical medians and Start's boot estimate.
func (s *Service) NewBar(i int, running, noRoot bool, send func(contract.Progress)) *Bar {
	var h History
	if data, err := os.ReadFile(HistoryPath(s.Root, i)); err != nil || json.Unmarshal(data, &h) != nil || h == nil {
		h = make(History)
	}
	b := &Bar{s: s, i: i, History: h, send: send}
	var total float64
	add := func(name string, fallback time.Duration) {
		d := fallback
		if name != "reclaim_boot" && name != "reclaim_restart" {
			d = contract.MedianEstimate(h[name], fallback)
		}
		total += d.Seconds()
		b.Stages = append(b.Stages, Stage{Name: name, Expect: d})
	}
	if !running && !noRoot {
		add("reclaim_boot", s.BootEstimate(i))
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
		add("reclaim_restart", s.BootEstimate(i))
	}
	var elapsed float64
	from := 0
	for k := range b.Stages {
		st := &b.Stages[k]
		elapsed += st.Expect.Seconds()
		st.From = from
		st.To = max(from+1, min(contract.ProgressTotal-(len(b.Stages)-k-1), int(elapsed/total*contract.ProgressTotal)))
		from = st.To
	}
	return b
}

// Save writes updated timing history back to disk if any stage succeeded.
func (b *Bar) Save() {
	if !b.dirty {
		return
	}
	data, err := json.Marshal(b.History)
	if err == nil {
		err = b.s.WriteFileReplace(HistoryPath(b.s.Root, b.i), data, b.s.NewRound())
	}
	if err != nil {
		b.s.log().Debugf("实例 %d 记不下这次整理磁盘用时: %v", b.i, err)
	}
}

// Begin activates step and emits an initial progress event for it.
func (b *Bar) Begin(step, msg string) {
	for k, st := range b.Stages {
		if st.Name == step {
			b.stage = st
			b.msg = fmt.Sprintf("实例 %d 第 %d/%d 步：%s", b.i, k+1, len(b.Stages), msg)
			b.Report(contract.Progress{Total: contract.ProgressTotal})
			return
		}
	}
}

// Report rescales a nested operation's Progress onto the active stage's slice.
func (b *Bar) Report(p contract.Progress) {
	if b.send == nil || p.Total <= 0 {
		return
	}
	st := b.stage
	done := st.From + (st.To-st.From)*min(max(0, p.Done), p.Total)/p.Total
	b.last = max(b.last, min(contract.ProgressTotal-1, done))
	b.send(contract.Progress{Step: st.Name, Message: b.msg, Done: b.last, Total: contract.ProgressTotal, StepPercent: p.Percent()})
}

// Finish emits the terminal 100% progress event.
func (b *Bar) Finish(msg string) {
	if b.send != nil {
		b.send(contract.Progress{Step: "done", Message: msg, Done: contract.ProgressTotal, Total: contract.ProgressTotal})
	}
}

// Timed begins step, drives an estimated ticker while it runs, and records its duration when ok is true.
func (b *Bar) Timed(step, msg string) func(bool) {
	b.Begin(step, msg)
	start := time.Now()
	stop := func() {}
	if b.send != nil {
		last := 0
		stop = disk.ProgressTicker(func() {
			if done := contract.EstimatedDone(time.Since(start), b.stage.Expect, contract.ProgressTotal); done > last {
				last = done
				b.Report(contract.Progress{Done: done, Total: contract.ProgressTotal})
			}
		})
	}
	return func(ok bool) {
		stop()
		if ok {
			b.dirty = true
			b.History.Record(step, time.Since(start))
		}
	}
}

// Compact runs the reclaim's compact stage, wiring nested progress and recording non-skipped durations.
func (b *Bar) Compact(ctx context.Context, msg string) (*disk.CompactOutcome, error) {
	b.Begin("reclaim_compact", msg)
	start := time.Now()
	var report func(contract.Progress)
	if b.send != nil {
		report = b.Report
	}
	res, err := b.s.Compact(ctx, b.i, report)
	if err == nil {
		if res != nil && !res.Skipped {
			b.dirty = true
			b.History.Record("reclaim_compact", time.Since(start))
		}
		b.Report(contract.Progress{Done: contract.ProgressTotal, Total: contract.ProgressTotal})
	}
	return res, err
}
