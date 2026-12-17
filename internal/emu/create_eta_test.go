package emu

import (
	"testing"
	"time"

	"modavd/internal/engine"
)

func TestCreateTiming(t *testing.T) {
	m := rootManager(t)
	start := time.Unix(100, 0)
	plan := func() []createStage {
		return []createStage{{"create", stagePrepare}, {"launch", stageBoot}, {"launch", stageColdBoot}, {"create_stop", stageShutdown}}
	}
	sample := m.createTiming(engine.Next, plan(), start)
	if sample.eta.TotalMS != 60000 {
		t.Fatalf("defaults: %+v", sample.eta)
	}
	for pos, sec := range []int{0, 1, 31, 43, 50} {
		ev := Progress{Total: progressTotal}
		if pos == 4 {
			ev.Step = "done"
			ev.Done = progressTotal
		}
		sample.update(&ev, pos, start.Add(time.Duration(sec)*time.Second))
		if pos == 1 && ev.Remaining != 58 {
			t.Fatalf("early stage: %+v", ev)
		}
	}
	m.recordCreateTiming(engine.Next, sample)
	classic := m.createTiming(engine.Classic, plan(), start)
	if classic.eta.TotalMS != 60000 {
		t.Fatal("classic used next history")
	}
	learned := plan()
	next := m.createTiming(engine.Next, learned, start)
	if next.eta.TotalMS != 50000 || learned[1].weight != 30 || learned[2].weight != 12 {
		t.Fatalf("history: %+v %+v", next.eta, learned)
	}
	ev := Progress{Total: progressTotal}
	next.update(&ev, 0, start.Add(10*time.Second))
	if ev.Remaining != 40 || ev.Done != 200 {
		t.Fatalf("elapsed: %+v", ev)
	}
	for _, sec := range []int{50, 55} {
		ev = Progress{Total: progressTotal}
		next.update(&ev, 1, start.Add(time.Duration(sec)*time.Second))
		if ev.Remaining != 0 || ev.Done != 950 {
			t.Fatalf("overdue: %+v", ev)
		}
	}
}

func TestCreateTimingLinuxRepeat(t *testing.T) {
	m := rootManager(t)
	start := time.Unix(100, 0)
	run := func() int64 {
		plan := createPlan(stageBoot, true, false, true)
		timing := m.createTiming(engine.Classic, plan, start)
		p := createProgress{plan: plan}
		now := start
		p.fn = func(ev Progress) { timing.update(&ev, p.pos, now) }
		p.stage("create", "")
		now = now.Add(time.Second)
		p.boot(Progress{Step: "launch"})
		now = now.Add(30 * time.Second)
		p.boot(Progress{Step: "first_boot"})
		now = now.Add(4 * time.Second)
		p.stage("create_stop", "")
		now = now.Add(5 * time.Second)
		p.stage("done", "")
		m.recordCreateTiming(engine.Classic, timing)
		return timing.eta.TotalMS
	}
	if got := run(); got != 46000 {
		t.Fatalf("first Linux plan: %d ms", got)
	}
	if got := run(); got != 40000 {
		t.Fatalf("second Linux plan: %d ms, want measured 1+30+4+5 seconds", got)
	}
}
