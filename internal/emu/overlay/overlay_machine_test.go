package overlay

import (
	"strings"
	"testing"
	"time"

	"modavd/internal/bootscreen"
	"modavd/internal/emu/contract"
)

func setVar[T any](t *testing.T, p *T, v T) {
	t.Helper()
	saved := *p
	*p = v
	t.Cleanup(func() { *p = saved })
}

func TestOverlayMachineKeepsBridgeRestartCovered(t *testing.T) {
	start := time.Now()
	om := NewMachine(start)
	in := In{Now: start, QemuFound: true, Tracked: true, Booted: true, WatchAlive: true,
		Setup: contract.BootSetupState{Ready: true}, BridgeBoot: &contract.BridgeBootState{Step: "bridge", Done: 600}}
	if out := om.Next(in); out.Release || out.Exit || out.Stage != "bridge" || out.Percent != .6 {
		t.Fatalf("first guest is ready but update is pending: %+v", out)
	}
	in.BridgeBoot = &contract.BridgeBootState{Step: "bridge-restart", Done: 650, Restarting: true}
	in.QemuFound, in.Booted = false, false
	in.Now = start.Add(time.Second)
	om.Next(in)
	in.Now = in.Now.Add(QemuGrace + NoStartGrace)
	if out := om.Next(in); out.Release || out.Exit || !out.Restarting || out.Percent != .65 {
		t.Fatalf("no guest between cold boots: %+v", out)
	}
	in.QemuFound, in.Booted = true, true
	in.Now = in.Now.Add(time.Second)
	in.BridgeBoot = nil
	if out := om.Next(in); !out.Release || !out.Done || out.Exit || out.Percent != 1 {
		t.Fatalf("final boot is finished: %+v", out)
	}
}

func TestOverlayMachineBridgeTaskFirstBoot(t *testing.T) {
	start := time.Now()
	om := NewMachine(start)
	in := In{Now: start, QemuFound: true, Tracked: true, WatchAlive: true}
	for _, tc := range []struct {
		name             string
		answered, booted bool
		setup            contract.BootSetupState
		task             contract.BridgeBootState
		stage            string
		percent          float64
		startHeld        bool
	}{
		{name: "launch", task: contract.BridgeBootState{Step: "launch", Done: 50}, stage: "launch", percent: .05, startHeld: true},
		{name: "boot wait", task: contract.BridgeBootState{Step: "boot", Done: 150}, stage: "android", percent: .15, startHeld: true},
		{name: "android", answered: true, task: contract.BridgeBootState{Step: "boot", Done: 350}, stage: "android", percent: .35, startHeld: true},
		{name: "booted, no record", answered: true, booted: true, task: contract.BridgeBootState{Step: "boot", Done: 610},
			stage: contract.ReadyStepBoot, percent: .61, startHeld: true},
		{name: "setup step", answered: true, booted: true, setup: contract.BootSetupState{Step: "tune", Progress: 40},
			task: contract.BridgeBootState{Step: "tune", Done: 620}, stage: "tune", percent: .62, startHeld: true},
		{name: "set up, the task goes on", answered: true, booted: true, setup: contract.BootSetupState{Ready: true},
			task: contract.BridgeBootState{Step: contract.ReadyStepBoot, Done: 700, SetUp: true}, stage: contract.ReadyStepBoot, percent: .7},
		{name: "after a restart", answered: true, booted: true, setup: contract.BootSetupState{Step: "ime", Progress: 60},
			task: contract.BridgeBootState{Step: "tune", Done: 900, SetUp: true, Restarting: true}, stage: "tune", percent: .9},
	} {
		in.Now = in.Now.Add(time.Second)
		in.Answered, in.Booted, in.Setup, in.StartHeld = tc.answered, tc.booted, tc.setup, tc.startHeld
		task := tc.task
		in.BridgeBoot = &task
		out := om.Next(in)
		if d := out.Percent - tc.percent; out.Exit || out.Release || out.Done || out.Stage != tc.stage || d > 1e-9 || d < -1e-9 {
			t.Errorf("%s: %+v, want stage %s at %.2f", tc.name, out, tc.stage, tc.percent)
		}
	}
	in.Now = in.Now.Add(time.Second)
	in.BridgeBoot, in.Setup = nil, contract.BootSetupState{Ready: true}
	if out := om.Next(in); !out.Release || !out.Done {
		t.Errorf("the task ended: %+v", out)
	}
}

func TestOverlayMachineBridgeTaskFirstBootKeepsTheCaps(t *testing.T) {
	setVar(t, &CapNote, 3*time.Second)
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	look := func(s float64, setup contract.BootSetupState, booted bool, task contract.BridgeBootState) In {
		return In{Now: t0.Add(time.Duration(s * float64(time.Second))), QemuFound: true, StartHeld: true,
			WatchAlive: true, Tracked: true, Answered: true, Booted: booted, Setup: setup, BridgeBoot: &task}
	}
	capped := contract.BootSetupState{Ready: true, Unfinished: "ime"}

	om := NewMachine(t0)
	if o := om.Next(look(30, contract.BootSetupState{Step: "ime", Progress: 60}, true, contract.BridgeBootState{Step: "ime", Done: 640})); o.Release {
		t.Fatalf("before the cap: %+v", o)
	}
	if o := om.Next(look(70, capped, true, contract.BridgeBootState{Step: "ime", Done: 640})); o.Exit || !o.Release || o.Note != "ime" {
		t.Fatalf("the setup's cap in the task's first boot: %+v", o)
	}
	if o := om.Next(look(73.1, capped, true, contract.BridgeBootState{Step: contract.ReadyStepBoot, Done: 640, SetUp: true})); !o.Exit || o.Reason != "cap" {
		t.Fatalf("after the note: %+v", o)
	}

	om = NewMachine(t0)
	hard := HardCap().Seconds() + 1
	if o := om.Next(look(10, contract.BootSetupState{}, false, contract.BridgeBootState{Step: "boot", Done: 300})); o.Release || o.Stage != "android" {
		t.Fatalf("Android booting in the task's first boot: %+v", o)
	}
	if o := om.Next(look(hard, contract.BootSetupState{}, false, contract.BridgeBootState{Step: "boot", Done: 400})); !o.Release || o.Note != "android" {
		t.Fatalf("the hard cap in the task's first boot: %+v", o)
	}

	for _, task := range []contract.BridgeBootState{
		{Step: contract.ReadyStepBoot, Done: 640, SetUp: true},
		{Step: "bridge", Done: 640, SetUp: true},
		{Step: "ime", Done: 900, SetUp: true, Restarting: true},
	} {
		om = NewMachine(t0)
		if o := om.Next(look(70, capped, true, task)); o.Release || o.Exit || o.Note != "" {
			t.Errorf("task %+v past the setup's cap: %+v, want the cover held", task, o)
		}
		if o := om.Next(look(hard, contract.BootSetupState{}, false, task)); o.Release || o.Exit {
			t.Errorf("task %+v past the hard cap: %+v, want the cover held", task, o)
		}
	}
}

func TestOverlayMachineLifecycle(t *testing.T) {
	t0 := time.Date(2026, 11, 27, 22, 0, 0, 0, time.UTC)
	om := NewMachine(t0)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	in := func(s float64) In {
		return In{Now: at(s), QemuFound: true, StartHeld: true, WatchAlive: true, Tracked: true}
	}
	step := func(i In) Out { return om.Next(i) }

	o := step(In{Now: at(0.2), StartHeld: true, WatchAlive: true, Tracked: true})
	if o.Exit || o.Release || o.Stage != "launch" || o.Percent >= 0 {
		t.Fatalf("waiting for the qemu: %+v", o)
	}
	if o = step(in(1)); o.Exit || o.Stage != "launch" || o.Percent >= 0 {
		t.Fatalf("qemu up: %+v", o)
	}
	a := in(14)
	a.Answered = true
	if o = step(a); o.Exit || o.Stage != "android" || o.Percent >= 0 {
		t.Fatalf("Android booting: %+v", o)
	}
	b := in(26)
	b.Answered, b.Booted, b.Setup = true, true, contract.BootSetupState{Step: contract.ReadyStepBoot}
	if o = step(b); o.Exit || o.Release || o.Stage != contract.ReadyStepBoot || o.Percent >= 0 {
		t.Fatalf("booted, no setup record yet: %+v", o)
	}
	last := -1.0
	for k, s := range []contract.BootSetupState{{Step: "vulkan_fix", Progress: 5}, {Step: "tune", Progress: 40}, {Step: "ime", Progress: 70},
		{Step: contract.ReadyStepSDCard, Progress: 95}} {
		b := in(27 + float64(k))
		b.Answered, b.Booted, b.Setup = true, true, s
		o = step(b)
		if o.Exit || o.Release || o.Stage != s.Step || o.Percent != float64(s.Progress)/100 || o.Percent < last {
			t.Fatalf("setup step %s: %+v (last %.2f)", s.Step, o, last)
		}
		last = o.Percent
	}
	b = in(32)
	b.Answered, b.Booted, b.Setup = true, true, contract.BootSetupState{Ready: true}
	if o = step(b); o.Exit || !o.Release || !o.Done || o.Percent != 1 || o.Stage != "ready" {
		t.Fatalf("ready: %+v", o)
	}
	b2 := in(33)
	b2.Answered, b2.Booted = true, true
	if o = step(b2); o.Exit || !o.Release || !o.Done {
		t.Fatalf("during the eruption: %+v", o)
	}
	if o = step(in(32 + DoneShow.Seconds() - 0.05)); o.Exit || !o.Done {
		t.Fatalf("a moment before the end of the show: %+v", o)
	}
	if o = step(in(32 + DoneShow.Seconds() + 0.05)); !o.Exit || o.Reason != "ready" || !o.Release {
		t.Fatalf("after the show: %+v", o)
	}
}

func TestOverlayMachineShowsTheStartBar(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	om := NewMachine(t0)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	look := func(s float64, bar int, f func(*In)) Out {
		in := In{Now: at(s), QemuFound: true, StartHeld: true, WatchAlive: true, Tracked: true, Progress: bar}
		if f != nil {
			f(&in)
		}
		return om.Next(in)
	}
	last := -1.0
	for _, c := range []struct {
		s     float64
		bar   int
		stage string
		f     func(*In)
	}{
		{0.5, 50, "launch", func(in *In) { in.QemuFound = false }},
		{1, 50, "launch", func(in *In) { in.ProgressStep = "launch" }},
		{3, 180, "android", func(in *In) { in.ProgressStep = contract.ReadyStepBoot }},
		{12, 420, "android", func(in *In) { in.Answered, in.ProgressStep = true, contract.ReadyStepBoot }},
		{24, 610, contract.ReadyStepBoot, func(in *In) {
			in.Answered, in.Booted, in.Setup = true, true, contract.BootSetupState{Step: contract.ReadyStepBoot}
		}},
		{25, 620, "tune", func(in *In) {
			in.Answered, in.Booted, in.Setup = true, true, contract.BootSetupState{Step: "tune", Progress: 40}
		}},
		{26, contract.ProgressTotal, contract.ReadyStepSDCard, func(in *In) {
			in.Answered, in.Booted, in.Setup = true, true, contract.BootSetupState{Step: contract.ReadyStepSDCard, Progress: 95}
		}},
	} {
		o := look(c.s, c.bar, c.f)
		want := float64(min(c.bar, contract.ProgressTotal-1)) / contract.ProgressTotal
		if o.Exit || o.Release || o.Stage != c.stage || o.Percent != want || o.Percent < last || o.Percent >= 1 {
			t.Fatalf("at %.1f s (bar %d): %+v, want stage %s at %.3f", c.s, c.bar, o, c.stage, want)
		}
		last = o.Percent
	}
	o := look(27, contract.ProgressTotal-1, func(in *In) { in.Answered, in.Booted, in.Setup = true, true, contract.BootSetupState{Ready: true} })
	if !o.Release || !o.Done || o.Percent != 1 || o.Stage != "ready" {
		t.Fatalf("ready: %+v", o)
	}

	om = NewMachine(t0)
	setVar(t, &HardCap, func() time.Duration { return 10 * time.Second })
	if o := look(11, 400, func(in *In) { in.Answered = true }); !o.Release || o.Percent != 1 || o.Note == "" {
		t.Fatalf("past the cap: %+v", o)
	}
	if StartBarFraction(-5) != 0 || StartBarFraction(contract.ProgressTotal+1) >= 1 {
		t.Error("StartBarFraction out of range")
	}
}

func TestOverlayDoneShowCoversTheEruption(t *testing.T) {
	if DoneShow < bootscreen.EruptionLength() || DoneShow > bootscreen.EruptionLength()+time.Second {
		t.Errorf("DoneShow %v, the eruption is %v", DoneShow, bootscreen.EruptionLength())
	}
	t0 := time.Date(2026, 11, 27, 22, 0, 0, 0, time.UTC)
	om := NewMachine(t0)
	look := func(s float64, found bool) Out {
		return om.Next(In{Now: t0.Add(time.Duration(s * float64(time.Second))), QemuFound: found, StartHeld: true, WatchAlive: true,
			Tracked: true, Answered: true, Booted: true, Setup: contract.BootSetupState{Ready: true}})
	}
	if o := look(10, true); !o.Done || o.Exit {
		t.Fatalf("ready: %+v", o)
	}
	look(10.5, false)
	if o := look(12.6, false); !o.Exit || o.Reason != "qemu-gone" {
		t.Errorf("the qemu went while the eruption was shown: %+v", o)
	}
}

func TestOverlayMachineDonePhaseIgnoresTheStarterAndTheStartLock(t *testing.T) {
	t0 := time.Date(2026, 11, 27, 22, 0, 0, 0, time.UTC)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	ready := func(s float64) In {
		return In{Now: at(s), QemuFound: true, StartHeld: true, WatchAlive: true, Tracked: true, Answered: true, Booted: true,
			Setup: contract.BootSetupState{Ready: true}}
	}
	gone := func(i In) In { i.WatchAlive, i.StartHeld = false, false; return i }
	show := DoneShow.Seconds()

	t.Run("the starter is gone while the picture plays: it plays to its end", func(t *testing.T) {
		om := NewMachine(t0)
		if o := om.Next(ready(10)); !o.Done || o.Exit {
			t.Fatalf("ready: %+v", o)
		}
		for _, s := range []float64{10.22, 10.98, 11.6, 12.0, 10 + show - 0.05} {
			if o := om.Next(gone(ready(s))); o.Exit || !o.Done || !o.Release || o.Stage != "ready" {
				t.Fatalf("at %.2f s: the picture was cut: %+v", s, o)
			}
		}
		if o := om.Next(gone(ready(10 + show + 0.05))); !o.Exit || o.Reason != "ready" {
			t.Errorf("after the show: %+v", o)
		}
	})
	t.Run("before ready the starter gone ends it at once, the lock gone after 1.5 s", func(t *testing.T) {
		om := NewMachine(t0)
		x := In{Now: at(5), QemuFound: true, StartHeld: true, WatchAlive: false, Tracked: true}
		if o := om.Next(x); !o.Exit || o.Reason != "watch-gone" {
			t.Errorf("starter gone, not ready: %+v", o)
		}
		om = NewMachine(t0)
		a := In{Now: at(5), QemuFound: true, WatchAlive: true, Tracked: true}
		b := a
		b.Now = at(6.6)
		if o := om.Next(a); o.Exit {
			t.Fatalf("too early: %+v", o)
		}
		if o := om.Next(b); !o.Exit || o.Reason != "start-gone" {
			t.Errorf("lock gone, not ready: %+v", o)
		}
	})
	t.Run("the qemu going away in the done phase ends it, starter or not", func(t *testing.T) {
		om := NewMachine(t0)
		om.Next(ready(10))
		lost := func(s float64) In { i := gone(ready(s)); i.QemuFound = false; return i }
		if o := om.Next(lost(10.2)); o.Exit {
			t.Fatalf("one missed scan: %+v", o)
		}
		if o := om.Next(lost(10.2 + QemuGrace.Seconds() + 0.05)); !o.Exit || o.Reason != "qemu-gone" {
			t.Errorf("qemu gone: %+v", o)
		}
	})
	t.Run("the picture is up at most DoneCap whatever the show length", func(t *testing.T) {
		setVar(t, &DoneShow, time.Hour)
		om := NewMachine(t0)
		om.Next(ready(10))
		c := DoneCap.Seconds()
		if o := om.Next(gone(ready(10 + c - 0.05))); o.Exit {
			t.Fatalf("before the cap: %+v", o)
		}
		if o := om.Next(gone(ready(10 + c + 0.05))); !o.Exit || o.Reason != "done-cap" || !o.Release {
			t.Errorf("at the cap: %+v", o)
		}
	})
}

func TestOverlayMachineEndsWhenThereIsNothingToCover(t *testing.T) {
	t0 := time.Date(2026, 11, 27, 22, 0, 0, 0, time.UTC)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	base := func(s float64) In {
		return In{Now: at(s), QemuFound: true, StartHeld: true, WatchAlive: true, Tracked: true}
	}
	for _, c := range []struct {
		name   string
		run    func(om *Machine) (Out, Out)
		reason string
	}{
		{"the starting process is gone: at once", func(om *Machine) (Out, Out) {
			x := base(5)
			x.WatchAlive = false
			return om.Next(base(4)), om.Next(x)
		}, "watch-gone"},
		{"no start holds the lock for 1.5 s", func(om *Machine) (Out, Out) {
			x, y := base(5), base(6.4)
			x.StartHeld, y.StartHeld = false, false
			om.Next(base(4))
			om.Next(x)
			back := base(5.5)
			back.StartHeld = true
			om.Next(back)
			z := base(5.9)
			z.StartHeld = false
			om.Next(z)
			return om.Next(y), om.Next(func() In { w := base(7.5); w.StartHeld = false; return w }())
		}, "start-gone"},
		{"the qemu is gone for 2 s", func(om *Machine) (Out, Out) {
			om.Next(base(4))
			x, y := base(5), base(6.5)
			x.QemuFound, y.QemuFound = false, false
			om.Next(x)
			return om.Next(y), om.Next(func() In { w := base(7.1); w.QemuFound = false; return w }())
		}, "qemu-gone"},
		{"the qemu never comes", func(om *Machine) (Out, Out) {
			x, y := base(29), base(30.5)
			x.QemuFound, y.QemuFound = false, false
			return om.Next(x), om.Next(y)
		}, "qemu-never"},
	} {
		om := NewMachine(t0)
		before, end := c.run(om)
		if before.Exit {
			t.Errorf("%s: ended too early: %+v", c.name, before)
		}
		if !end.Exit || end.Reason != c.reason {
			t.Errorf("%s: %+v, want exit %s", c.name, end, c.reason)
		}
	}
	om := NewMachine(t0)
	om.Next(base(1))
	miss := base(2)
	miss.QemuFound = false
	om.Next(miss)
	if o := om.Next(base(2.5)); o.Exit {
		t.Errorf("one missed scan ended the overlay: %+v", o)
	}
	if o := om.Next(func() In { w := base(5); w.QemuFound = false; return w }()); o.Exit {
		t.Errorf("the miss count did not start over: %+v", o)
	}
}

func TestOverlayMachineCap(t *testing.T) {
	setVar(t, &CapNote, 3*time.Second)
	t0 := time.Date(2026, 11, 27, 22, 0, 0, 0, time.UTC)
	om := NewMachine(t0)
	in := func(s float64) In {
		return In{Now: t0.Add(time.Duration(s * float64(time.Second))), QemuFound: true, StartHeld: true, WatchAlive: true, Tracked: true,
			Answered: true, Booted: true, Setup: contract.BootSetupState{Ready: true, Unfinished: "ime"}}
	}
	o := om.Next(in(70))
	if o.Exit || !o.Release || o.Note != "ime" || o.Percent != 1 {
		t.Fatalf("at the cap: %+v", o)
	}
	later := in(71)
	later.Setup = contract.BootSetupState{Ready: true}
	if o = om.Next(later); o.Exit || !o.Release || o.Note != "ime" {
		t.Fatalf("during the note: %+v", o)
	}
	if o = om.Next(in(73.1)); !o.Exit || o.Reason != "cap" || !o.Release {
		t.Fatalf("after the note: %+v", o)
	}
}

func TestOverlayMachineTrackingAndHardCap(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 2, 0, 0, 0, time.UTC)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	om := NewMachine(t0)
	in := In{Now: at(0.5), QemuFound: true, StartHeld: true, WatchAlive: true}
	if o := om.Next(in); o.Exit || o.Decided {
		t.Fatalf("not tracked yet: %+v", o)
	}
	in.Now = at(2.1)
	if o := om.Next(in); !o.Exit || o.Reason != "untracked" || o.Decided || o.Release {
		t.Fatalf("never tracked: %+v", o)
	}
	om = NewMachine(t0)
	in.Now, in.Tracked = at(0.5), true
	if o := om.Next(in); o.Exit || !o.Decided {
		t.Fatalf("tracked: %+v", o)
	}
	in.Now, in.Tracked = at(5), false
	if o := om.Next(in); o.Exit || !o.Decided {
		t.Fatalf("tracked once: %+v", o)
	}
	setVar(t, &HardCap, func() time.Duration { return 90 * time.Second })
	in.Now = at(89)
	if o := om.Next(in); o.Release {
		t.Fatalf("before the hard cap: %+v", o)
	}
	in.Now = at(91)
	o := om.Next(in)
	if !o.Release || o.Exit || o.Note == "" || o.Percent != 1 {
		t.Fatalf("at the hard cap with adb silent: %+v", o)
	}
	in.Now = at(91 + CapNote.Seconds() + 0.1)
	if o = om.Next(in); !o.Exit || o.Reason != "cap" || !o.Release {
		t.Fatalf("after the note: %+v", o)
	}
}

func TestOverlayTextsAreTranslatedAndNameTheStep(t *testing.T) {
	seen := map[string]bool{}
	for _, stage := range []string{"launch", "android", "vulkan_fix", "tune", "ime", "first_boot", contract.ReadyStepSDCard, contract.ReadyStepBoot} {
		s := Title(stage)
		if s == "" || seen[s] {
			t.Errorf("stage %s: title %q (empty or the same as another)", stage, s)
		}
		seen[s] = true
	}
	if n := Note("ime"); !strings.Contains(n, "宿主输入法") {
		t.Errorf("note %q does not name the step", n)
	}
}
