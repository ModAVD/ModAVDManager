package provision

import (
	"testing"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/root"
)

func TestCreateTiming(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Unix(100, 0)
	plan := func() []Stage {
		return []Stage{{"create", StagePrepare}, {"launch", StageBoot}, {"launch", StageColdBoot}, {"create_stop", StageShutdown}}
	}
	sample := NewTiming(r, engine.Next, plan(), start, 20*time.Minute)
	if sample.eta.TotalMS != 60000 {
		t.Fatalf("defaults: %+v", sample.eta)
	}
	for pos, sec := range []int{0, 1, 31, 43, 50} {
		ev := contract.Progress{Total: contract.ProgressTotal}
		if pos == 4 {
			ev.Step = "done"
			ev.Done = contract.ProgressTotal
		}
		sample.Update(&ev, pos, start.Add(time.Duration(sec)*time.Second))
		if pos == 1 && ev.Remaining != 58 {
			t.Fatalf("early stage: %+v", ev)
		}
	}
	if err := SaveTiming(r, engine.Next, sample); err != nil {
		t.Fatal(err)
	}
	classic := NewTiming(r, engine.Classic, plan(), start, 20*time.Minute)
	if classic.eta.TotalMS != 60000 {
		t.Fatal("classic used next history")
	}
	learned := plan()
	next := NewTiming(r, engine.Next, learned, start, 20*time.Minute)
	if next.eta.TotalMS != 50000 || learned[1].Seconds != 30 || learned[2].Seconds != 12 {
		t.Fatalf("history: %+v %+v", next.eta, learned)
	}
	ev := contract.Progress{Total: contract.ProgressTotal}
	next.Update(&ev, 0, start.Add(10*time.Second))
	if ev.Remaining != 40 || ev.Done != 200 {
		t.Fatalf("elapsed: %+v", ev)
	}
	for _, sec := range []int{50, 55} {
		ev = contract.Progress{Total: contract.ProgressTotal}
		next.Update(&ev, 1, start.Add(time.Duration(sec)*time.Second))
		if ev.Remaining != 0 || ev.Done != 950 {
			t.Fatalf("overdue: %+v", ev)
		}
	}
}

func TestCreateTimingLinuxRepeat(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Unix(100, 0)
	run := func() int64 {
		plan := Plan(StageBoot, true, false, true)
		timing := NewTiming(r, engine.Classic, plan, start, 20*time.Minute)
		p := NewProgress(6, plan, nil)
		now := start
		p.OnEvent(func(ev contract.Progress) { timing.Update(&ev, p.Position(), now) })
		p.Stage("create", "")
		now = now.Add(time.Second)
		p.Boot(contract.Progress{Step: "launch"})
		now = now.Add(30 * time.Second)
		p.Boot(contract.Progress{Step: "first_boot"})
		now = now.Add(4 * time.Second)
		p.Stage("create_stop", "")
		now = now.Add(5 * time.Second)
		p.Stage("done", "")
		if err := SaveTiming(r, engine.Classic, timing); err != nil {
			t.Fatal(err)
		}
		return timing.eta.TotalMS
	}
	if got := run(); got != 46000 {
		t.Fatalf("first Linux plan: %d ms", got)
	}
	if got := run(); got != 40000 {
		t.Fatalf("second Linux plan: %d ms, want measured 1+30+4+5 seconds", got)
	}
}

// A create that stages the modules has no second boot in its plan. What it measures leaves the plan with the restart
// on its defaults, and the measurements of a create with the restart fit the shorter plan.
func TestCreateTimingWithoutRestart(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Unix(100, 0)
	run := func(restart bool, steps ...string) int64 {
		t.Helper()
		plan := NextPlan(StageBoot, true, restart)
		timing := NewTiming(r, engine.Next, plan, start, 20*time.Minute)
		estimate := timing.eta.TotalMS
		p, now, last := NewProgress(6, plan, nil), start, -1
		p.OnEvent(func(ev contract.Progress) {
			timing.Update(&ev, p.Position(), now)
			if ev.Done < last {
				t.Fatalf("the bar went back at %s: %d after %d", ev.Step, ev.Done, last)
			}
			last = ev.Done
		})
		p.Stage("create", "")
		for _, step := range steps {
			now = now.Add(4 * time.Second)
			p.Boot(contract.Progress{Step: step})
		}
		now = now.Add(4 * time.Second)
		p.Stage("create_stop", "")
		now = now.Add(4 * time.Second)
		p.Stage("done", "")
		if p.Position() != len(plan) {
			t.Fatalf("stopped at stage %d of %d", p.Position(), len(plan))
		}
		if err := SaveTiming(r, engine.Next, timing); err != nil {
			t.Fatal(err)
		}
		return estimate
	}
	one := []string{"launch", "ksu-install", "first_boot", "ime"}
	two := []string{"launch", "ksu-install", "ksu-restart", "launch", "first_boot", "ime"}
	if got := run(false, one...); got != 50000 {
		t.Fatalf("default estimate %d ms", got)
	}
	if got := run(false, one...); got != 24000 {
		t.Fatalf("measured estimate %d ms, want six stages of 4 s", got)
	}
	if got := run(true, two...); got != 24000+6000+17000 {
		t.Fatalf("estimate with the restart %d ms, want its two stages at their defaults", got)
	}
	if got := run(false, two...); got != 24000 { // the restart was needed after all
		t.Fatalf("estimate after a create with the restart %d ms", got)
	}
}
