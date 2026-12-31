package hostsched

import (
	"context"
	"slices"
	"testing"
	"time"

	"modavd/internal/hostcpu"
)

func testCCDs() []ccd {
	// Non-contiguous SMT siblings, reversed enumeration, equal-size L3s.
	return topology([]hostcpu.Cache{{Mask: cpuSet{0xcc}, Size: 32 << 20}, {Mask: cpuSet{0x33}, Size: 32 << 20}}, []cpuSet{{0x11}, {0x22}, {0x44}, {0x88}})
}

// The same instance preference must work without any CPU model, cache-size
// or group-number assumptions. Real hosts may also interleave SMT siblings.
func TestCCDHostLayouts(t *testing.T) {
	for _, tc := range []struct {
		name               string
		cores              []int
		smt, workers, want int
	}{
		{"single L3", []int{8}, 2, 6, -1},
		{"equal 6+6", []int{6, 6}, 2, 6, 1},
		{"SMT disabled", []int{8, 8}, 1, 6, 1},
		{"unequal 8+4 without SMT", []int{8, 4}, 1, 6, 0},
		{"SMT required", []int{4, 4}, 2, 6, 1},
		{"four groups including CPU 63", []int{8, 8, 8, 8}, 2, 6, 3},
		{"eight groups across CPU 63", []int{8, 8, 8, 8, 8, 8, 8, 8}, 2, 6, 7},
		{"no group fits", []int{4, 4}, 1, 6, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var caches []hostcpu.Cache
			var cores []cpuSet
			var allowed cpuSet
			var offset int
			load := map[int]float64{}
			for id, n := range tc.cores {
				var mask cpuSet
				for range n {
					var core cpuSet
					for i := range tc.smt {
						core.Add(offset + i)
					}
					cores = append(cores, core)
					mask = mask.Union(core)
					offset += tc.smt
				}
				caches = append(caches, hostcpu.Cache{Mask: mask, Size: 32 << 20})
				allowed = allowed.Union(mask)
				load[id] = 1 / float64(id+1)
			}
			reversed := slices.Clone(caches)
			slices.Reverse(reversed)
			g := topology(reversed, cores)
			if len(tc.cores) == 1 && len(g) != 0 {
				t.Fatal("single shared cache must not advertise single CCD placement")
			}
			options := eligible(g, allowed, tc.workers)
			var c chooser
			id := c.choose(options, "balanced", -1, load, time.Now())
			if id != tc.want {
				t.Fatalf("picked %d, want %d, groups %+v", id, tc.want, g)
			}
			if id >= 0 {
				if g[id].Cores != tc.cores[id] || g[id].Logical != tc.smt*tc.cores[id] ||
					g[id].mask != caches[id].Mask {
					t.Fatalf("incorrect group %+v", g[id])
				}
				t.Logf("selected group %d, CPUs %s", id, g[id].CPUs)
			}
		})
	}
}

func TestCCDGroups(t *testing.T) {
	g := testCCDs()
	if len(g) != 2 || g[0].ID != 0 || g[0].CPUs != "0-1,4-5" || g[1].Cores != 2 || g[1].Logical != 4 {
		t.Fatal(g)
	}
	options := []CCDGroup{g[0].CCDGroup, g[1].CCDGroup}
	for _, m := range []string{"auto", "off", "balanced", "0", "1"} {
		if !CCDSupported(m, options) {
			t.Fatal(m)
		}
	}
	for _, m := range []string{"", "00", "2", "-1", "1-3", "Balanced"} {
		if CCDSupported(m, options) {
			t.Fatal(m)
		}
	}
	if !CCDSupported("auto", nil) || CCDSupported("balanced", nil) || CCDSupported("0", options[:1]) {
		t.Fatal("unsupported host")
	}
	for _, tc := range []struct {
		mask            uint64
		workers, groups int
	}{
		{0xff, 2, 2}, {0xff, 3, 2}, {0xff, 5, 0}, {0x11, 2, 0}, {0x03, 2, 1}, {0x13, 3, 1}, {0, 1, 0},
	} {
		if got := eligible(g, cpuSet{tc.mask}, tc.workers); len(got) != tc.groups {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
	for _, cores := range [][]cpuSet{{{1}, {2}, {4}}, {{1}, {3}, {4}, {8}}, {{5}, {10}}} {
		if topology([]hostcpu.Cache{{Mask: cpuSet{3}}, {Mask: cpuSet{12}}}, cores) != nil {
			t.Fatalf("accepted incomplete, overlapping or split cores %v", cores)
		}
	}
}

func TestCCDSMP(t *testing.T) {
	if n := smp([]string{"qemu", "-smp", "6", "-accel", "whpx"}); n != 6 {
		t.Fatal(n)
	}
	for _, args := range [][]string{nil, {"-smp"}, {"-smp", "0"}, {"-smp", "65"}, {"-smp", "01"}, {"-smp", "2", "-smp", "2"}, {"-smp", "2,cores=2"}} {
		if smp(args) != 0 {
			t.Fatal(args)
		}
	}
}

func TestCCDCapacity(t *testing.T) {
	g := testCCDs()
	g[1].Logical = 8
	for mode, want := range map[string]int{"balanced": 8, "0": 4, "1": 8, "12": 0, "auto": 0, "off": 0} {
		if got := capacity(g, mode); got != want {
			t.Errorf("capacity(%q) = %d, want %d", mode, got, want)
		}
	}
}

type testWorker struct {
	mask, takeover uint64
	high           uint64
	reject         bool
	failAfterWrite bool
	writes         []uint64
}

func (w *testWorker) Mask() cpuSet {
	if w.failAfterWrite && len(w.writes) > 0 {
		w.failAfterWrite = false
		return cpuSet{}
	}
	return cpuSet{w.mask, w.high}
}
func (w *testWorker) CPUTime() (uint64, bool) { return 0, true }
func (w *testWorker) Close()                  {}
func (w *testWorker) Swap(_, to cpuSet) cpuSet {
	mask := to[0]
	if w.reject {
		return cpuSet{}
	}
	if w.takeover != 0 {
		w.mask, w.takeover = w.takeover, 0
	}
	prev := cpuSet{w.mask, w.high}
	w.mask, w.high = mask, to[1]
	w.writes = append(w.writes, mask)
	return prev
}

func TestCCDWorkerOwnership(t *testing.T) {
	if newBinding(nil, testCCDs()) != nil {
		t.Fatal("missing workers must not acquire any group")
	}
	setup := func() (*binding, *testWorker, *testWorker) {
		x, y := &testWorker{mask: 0xff}, &testWorker{mask: 0xdf}
		return newBinding([]worker{x, y}, testCCDs()), x, y
	}
	t.Run("manual switch", func(t *testing.T) {
		b, x, y := setup()
		if !b.bind(0) || x.mask != 0x13 || !within(b.workers, cpuSet{0x33}) || !b.bind(1) || y.mask != 0xcc || !b.restore() || x.mask != 0xff || y.mask != 0xdf {
			t.Fatal(x, y)
		}
	})
	t.Run("partial failure", func(t *testing.T) {
		b, x, y := setup()
		y.reject = true
		if b.bind(1) || !b.restore() || x.mask != 0xff || y.mask != 0xdf {
			t.Fatal(x, y)
		}
	})
	t.Run("transient readback failure", func(t *testing.T) {
		b, x, y := setup()
		y.failAfterWrite = true
		if b.bind(1) || !b.restore() || x.mask != 0xff || y.mask != 0xdf || len(y.writes) != 2 {
			t.Fatal(x, y)
		}
	})
	t.Run("external change", func(t *testing.T) {
		b, x, y := setup()
		if !b.bind(1) {
			t.Fatal()
		}
		x.mask = 0x3
		if b.intact() || b.restore() || x.mask != 3 || y.mask != 0xdf || len(x.writes) != 1 {
			t.Fatal(x, y)
		}
	})
	t.Run("intervening writer", func(t *testing.T) {
		b, x, y := setup()
		y.takeover = 3
		if b.bind(1) || !b.restore() || y.mask != 3 || x.mask != 0xff {
			t.Fatal(x, y)
		}
	})
	t.Run("thread retired", func(t *testing.T) {
		b, x, y := setup()
		if !b.bind(0) {
			t.Fatal()
		}
		y.mask = 0
		if b.restore() || x.mask != 0xff || len(y.writes) != 1 {
			t.Fatal(x, y)
		}
	})
}

func TestCCDLoadAndSwitch(t *testing.T) {
	g := testCCDs()
	old, cur := sample{cpu: make([]cpuTime, 8)}, sample{cpu: make([]cpuTime, 8), workers: 200}
	for i := range cur.cpu {
		idle := uint64(25)
		if g[1].mask.Has(i) {
			idle = 70
		}
		cur.cpu[i] = cpuTime{total: 100, idle: idle}
	}
	load := loads(g, old, cur, 0)
	if load[0] != .25 || load[1] != .3 {
		t.Fatal(load)
	}
	if loads(g, cur, old, 0) != nil || loads(g, sample{}, cur, -1) != nil {
		t.Fatal("invalid sample counted")
	}
	var c chooser
	g[1].CacheMiB = 96
	if c.choose(g, "balanced", -1, map[int]float64{0: .1, 1: .1}, time.Now()) != 1 {
		t.Fatal("cache tie")
	}
	c.since = time.Now()
	for i, tc := range []struct {
		sec  int
		load float64
		want int
	}{
		{2, .5, 0}, {4, .5, 0}, {6, .5, 0}, {30, .39, 0}, {32, .45, 0}, {34, .47, 0}, {36, .45, 1},
	} {
		load[0] = tc.load
		if got := c.choose(g, "balanced", 0, load, c.since.Add(time.Duration(tc.sec)*time.Second)); got != tc.want {
			t.Fatalf("step %d: %d", i, got)
		}
	}
	if c.choose(g, "1", 0, nil, c.since) != 1 || c.choose(g, "0", 1, nil, c.since) != 0 {
		t.Fatal("manual must bypass cooldown")
	}
}

func TestCCDWatchSwitchAndDisable(t *testing.T) {
	w := &testWorker{mask: 255}
	b := newBinding([]worker{w}, testCCDs())
	ticks := make(chan time.Time, 2)
	ticks <- time.Now()
	ticks <- time.Now()
	mode := func() string {
		switch len(w.writes) {
		case 0:
			return "0"
		case 1:
			return "1"
		default:
			return "off"
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if !b.run(ctx, ticks, mode, nil, func() bool { return true }) || ctx.Err() != nil || !b.restore() || !slices.Equal(w.writes, []uint64{0x33, 0xcc, 0xff}) {
		t.Fatal(w)
	}
	w.writes = nil
	if b.run(ctx, nil, mode, nil, func() bool { return false }) || len(w.writes) > 0 {
		t.Fatal("touched unrelated instance")
	}
}

func TestCCDHighCPUPlacement(t *testing.T) {
	// Same 6+6 topology on both sides of CPU 63. A restricted host can
	// expose only one logical CPU for each physical core.
	var groups []hostcpu.Cache
	var cores []cpuSet
	for start := 0; start <= 64; start += 64 {
		var group cpuSet
		for i := range 6 {
			var pair cpuSet
			pair.Add(start + i)
			pair.Add(start + 16 + i)
			cores = append(cores, pair)
			group = group.Union(pair)
		}
		groups = append(groups, hostcpu.Cache{Mask: group, Size: 32 << 20})
	}
	g := topology(groups, cores)
	if len(g) != 2 || g[1].CPUs != "64-69,80-85" {
		t.Fatal(g)
	}
	w := &testWorker{mask: 0x3f, high: 0x3f}
	initial := w.Mask()
	b := newBinding([]worker{w}, g)
	if b == nil || !b.bind(1) || !within(b.workers, g[1].mask) || w.Mask() != (cpuSet{0, 0x3f}) {
		t.Fatal("lost high CPUs", w)
	}
	if !b.bind(0) || !within(b.workers, g[0].mask) || !b.restore() || w.Mask() != initial {
		t.Fatal("restore", w)
	}
	before, after := sample{cpu: make([]cpuTime, 86)}, sample{cpu: make([]cpuTime, 86)}
	for i := range after.cpu {
		after.cpu[i] = cpuTime{total: 100, idle: uint64(i/64) * 75}
	}
	if got := loads(g, before, after, -1); len(got) != 2 || got[0] != 1 || got[1] != .25 {
		t.Fatal(got)
	}
}
