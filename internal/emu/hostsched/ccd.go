package hostsched

import (
	"slices"
	"strconv"
	"time"

	"modavd/internal/hostcpu"
	"modavd/internal/instsettings"
)

// CCDGroup describes one shared L3 in increasing order of the first logical
// processor. Its ID is local to this topology, not a firmware die number.
type CCDGroup struct {
	ID       int    `json:"id"`
	CPUs     string `json:"cpus"`
	Cores    int    `json:"cores"`
	Logical  int    `json:"logical"`
	CacheMiB int    `json:"cache_mib"`
}

type cpuSet = hostcpu.Set

type ccd struct {
	CCDGroup
	mask     cpuSet
	siblings []cpuSet
}

func topology(l3 []hostcpu.Cache, cores []cpuSet) []ccd {
	// Config and API v1 accept group IDs 0–63, independent of CPU IDs.
	if len(l3) < 2 || len(l3) > 64 {
		return nil
	}
	slices.SortFunc(l3, func(a, b hostcpu.Cache) int { return a.Mask.First() - b.Mask.First() })
	var groups []ccd
	var covered cpuSet
	for id, g := range l3 {
		if g.Mask.Empty() || !covered.Intersect(g.Mask).Empty() {
			return nil
		}
		covered = covered.Union(g.Mask)
		node := ccd{CCDGroup: CCDGroup{ID: id, CPUs: g.Mask.String(),
			Logical: g.Mask.Count(), CacheMiB: int(g.Size >> 20)}, mask: g.Mask}
		var found cpuSet
		for _, pair := range cores {
			inside := pair.Intersect(g.Mask)
			if inside.Empty() {
				continue
			}
			if inside != pair || !pair.Intersect(found).Empty() {
				return nil
			}
			found = found.Union(pair)
			node.siblings = append(node.siblings, pair)
		}
		if found != g.Mask {
			return nil
		}
		node.Cores = len(node.siblings)
		groups = append(groups, node)
	}
	return groups
}

func CCDOptions() []CCDGroup {
	groups := hostCCDs()
	options := make([]CCDGroup, 0, len(groups))
	for _, g := range groups {
		options = append(options, g.CCDGroup)
	}
	return options
}

// Always allow clearing a saved choice after moving an instance to another host.
func CCDSupported(mode string, groups []CCDGroup) bool {
	if mode == instsettings.AutoValue {
		return true
	}
	if len(groups) < 2 {
		return false
	}
	if mode == "off" || mode == "balanced" {
		return true
	}
	for _, g := range groups {
		if strconv.Itoa(g.ID) == mode {
			return true
		}
	}
	return false
}

func smp(args []string) int {
	count := 0
	for i, arg := range args {
		if arg != "-smp" {
			continue
		}
		if count != 0 || i+1 >= len(args) {
			return 0
		}
		n, err := strconv.Atoi(args[i+1])
		if err != nil || n < 1 || n > 64 || strconv.Itoa(n) != args[i+1] {
			return 0
		}
		count = n
	}
	return count
}

// eligible never widens the common mask or uses SMT to replace an unavailable
// physical core unless the vCPU count exceeds the whole group's physical size.
func eligible(groups []ccd, allowed cpuSet, count int) []ccd {
	var out []ccd
	for _, g := range groups {
		g.mask = g.mask.Intersect(allowed)
		available := 0
		for _, pair := range g.siblings {
			if !pair.Intersect(g.mask).Empty() {
				available++
			}
		}
		if count > 0 && g.mask.Count() >= count && available >= min(count, g.Cores) {
			out = append(out, g)
		}
	}
	return out
}

type worker interface {
	Mask() cpuSet
	Swap(from, to cpuSet) cpuSet
	CPUTime() (uint64, bool)
	Close()
}

type binding struct {
	workers           []worker
	original, applied []cpuSet
	groups            []ccd
	active            int
}

func newBinding(workers []worker, groups []ccd) *binding {
	if len(workers) == 0 {
		return nil
	}
	b := &binding{workers: workers, active: -1}
	var common cpuSet
	for i, w := range workers {
		mask := w.Mask()
		if i == 0 {
			common = mask
		} else {
			common = common.Intersect(mask)
		}
		b.original = append(b.original, mask)
	}
	b.applied = slices.Clone(b.original)
	b.groups = eligible(groups, common, len(workers))
	if len(b.groups) == 0 {
		return nil
	}
	return b
}

func (b *binding) intact() bool {
	for i, w := range b.workers {
		if w.Mask() != b.applied[i] {
			return false
		}
	}
	return true
}

// Windows returns the previous mask atomically. Linux checks it immediately
// before setting affinity. Always read back and respect a competing writer.
func (b *binding) changeMask(i int, to cpuSet) bool {
	w, from := b.workers[i], b.applied[i]
	if w.Mask() != from {
		return false
	}
	if from == to {
		return true
	}
	prev := w.Swap(from, to)
	if prev.Empty() {
		return false
	}
	if prev != from {
		if w.Mask() == to {
			w.Swap(to, prev)
		}
		return false
	}
	// The write succeeded even if verification fails. Keep it in the
	// rollback set until we know that the thread has changed hands.
	b.applied[i] = to
	return w.Mask() == to
}

func (b *binding) restore() bool {
	ok := true
	for i := range b.workers {
		if b.applied[i] == b.original[i] {
			continue
		}
		if !b.changeMask(i, b.original[i]) {
			ok = false
		}
	}
	b.active = -1
	return ok
}

// Caller ends the session and restores the remaining owned masks on failure.
func (b *binding) bind(target int) bool {
	for _, g := range b.groups {
		if g.ID != target {
			continue
		}
		for i := range b.workers {
			if !b.changeMask(i, g.mask) {
				return false
			}
		}
		b.active = target
		return true
	}
	return false
}

type cpuTime struct{ total, idle uint64 }
type sample struct {
	cpu     []cpuTime
	workers uint64
}

// CPU and thread times share units on each host. Exclude this instance's
// vCPUs from the occupied group to avoid moving away from its own load.
func loads(groups []ccd, prev, now sample, active int) map[int]float64 {
	if len(prev.cpu) != len(now.cpu) || now.workers < prev.workers {
		return nil
	}
	out := make(map[int]float64, len(groups))
	for _, g := range groups {
		var total, idle uint64
		for i := range g.mask.CPUs {
			if i >= len(now.cpu) {
				return nil
			}
			a, z := prev.cpu[i], now.cpu[i]
			if z.total <= a.total || z.idle < a.idle || z.idle-a.idle > z.total-a.total {
				return nil
			}
			total += z.total - a.total
			idle += z.idle - a.idle
		}
		busy := total - idle
		if g.ID == active {
			busy -= min(busy, now.workers-prev.workers)
		}
		out[g.ID] = float64(busy) / float64(total)
	}
	return out
}

type chooser struct {
	since            time.Time
	pending, samples int
}

// Initial ties prefer more cache, then the first logical CPU. Migrate only
// after 3 consecutive samples with a 15-point advantage and 30s residency.
func (c *chooser) choose(groups []ccd, mode string, active int, load map[int]float64, now time.Time) int {
	if mode != "balanced" {
		c.samples = 0
		for _, g := range groups {
			if strconv.Itoa(g.ID) == mode {
				return g.ID
			}
		}
		return -1
	}
	best := -1
	for i, g := range groups {
		if _, ok := load[g.ID]; !ok {
			c.samples = 0
			return active
		}
		if best < 0 || load[g.ID] < load[groups[best].ID] || load[g.ID] == load[groups[best].ID] && g.CacheMiB > groups[best].CacheMiB {
			best = i
		}
	}
	if best < 0 {
		return -1
	}
	id := groups[best].ID
	if active < 0 {
		return id
	}
	if id == active || load[id]+0.15 > load[active] {
		c.samples = 0
		return active
	}
	if c.pending != id {
		c.pending = id
		c.samples = 0
	}
	c.samples++
	if c.samples < 3 || now.Sub(c.since) < 30*time.Second {
		return active
	}
	c.samples = 0
	return id
}
