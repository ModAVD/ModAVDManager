// Package hostsched makes QEMU placement decisions from host topology snapshots.
package hostsched

import (
	"fmt"
	"math"
	"math/bits"
	"runtime"
	"strconv"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/host"
)

// The execution speed throttling of qemu is turned off by default (ModAVD/ModAVD#290): a headless or background
// instance is otherwise an EcoQoS candidate, which on hybrid processors means the efficiency cores and lower clocks for
// the translated game's main thread. MODAVD_QOS_BOOST=0 or qos_boost = false in the instance's modavd.toml
// (instsettings) leave it to Windows (A/B runs, and the way back). The new engine's qemu turns it off by itself when it
// starts (goldfish plugin.cc, System::DisableAppNap), so leaving it to Windows takes a call too (ModAVD/ModAVD#821); for
// a qemu that never touched it that call changes nothing.

// QoSBoostNote runs disable (host.DisableExecutionThrottling) when on, else release (host.ReleaseExecutionThrottling),
// and says what came of it for the scheduling line; off, why names what turned it off (instsettings.Settings.Origin).
// A Windows without the switch is no failure.
func QoSBoostNote(on bool, why string, disable, release func() error) string {
	if !on {
		if err := release(); err != nil && errs.CodeOf(err) != errs.Unsupported {
			return "按 " + why + " 不关进程节流，" + fmt.Sprintf("交还给系统失败（%v）", err)
		}
		return "按 " + why + " 不关进程节流"
	}
	switch err := disable(); {
	case err == nil:
		return "已关进程节流"
	case errs.CodeOf(err) == errs.Unsupported:
		return "系统不支持关进程节流，跳过"
	default:
		return fmt.Sprintf("关进程节流失败（%v）", err)
	}
}

// CPUCount is the logical processor count: those under an L3 group, at least runtime.NumCPU.
func CPUCount(groups []host.L3Group) int {
	var all uint64
	for _, g := range groups {
		all |= g.Mask
	}
	return max(bits.OnesCount64(all), runtime.NumCPU())
}

// OtherQemu is another qemu on the host as PlanAffinity counts it.
type OtherQemu struct {
	Mask  uint64 // affinity mask; 0 when it could not be read
	Cores int    // vCPUs
}

// HasHeterogeneousL3 is true when the L3 groups differ in size (AMD X3D).
func HasHeterogeneousL3(groups []host.L3Group) bool {
	if len(groups) < 2 {
		return false
	}
	lo, hi := groups[0].Size, groups[0].Size
	for _, g := range groups {
		lo, hi = min(lo, g.Size), max(hi, g.Size)
	}
	return hi > lo
}

// Plan is where an instance goes and what is left of the host.
type Plan struct {
	Group int    // index in the L3 group list; -1: not pinned
	Mask  uint64 // processors of Group
	Free  []int  // free logical processors per group before this instance (nil without differing L3 groups)
	// Spare is the logical processors left after every qemu's vCPUs, this instance's included: in Group when pinned,
	// on the whole host otherwise. May be negative.
	Spare  int
	Unread int // other qemu whose affinity could not be read
}

// PlanAffinity is the pure decision. Without differing L3 groups nothing is pinned. Otherwise each other qemu loads the
// groups with its vCPUs in proportion to the processors its mask has in each (a mask inside one group loads that
// group only, one covering all of them spreads by group size); one whose mask could not be read counts as pinned to
// the big L3, as AUTO-MAS and older modavd pin. The instance goes to the group with the largest free share (free
// processors over the group's processors), the bigger L3 on a tie, then the lower mask: alone it gets the big L3 as
// before, also where the groups differ in processor count (Ryzen AI 300: 8 Zen5 threads with 16 MB, 16 Zen5c threads
// with 8 MB), and on equal groups (7950X3D) the share orders like the free count. A group with fewer free processors
// than cores is no option, and when none is left the instance is not pinned and Windows spreads it.
func PlanAffinity(groups []host.L3Group, cpuCount int, others []OtherQemu, cores int) Plan {
	plan := Plan{Group: -1, Spare: cpuCount - cores}
	for _, o := range others {
		plan.Spare -= o.Cores
		if o.Mask == 0 {
			plan.Unread++
		}
	}
	if !HasHeterogeneousL3(groups) {
		return plan
	}
	big := 0
	var all uint64
	for k, g := range groups {
		all |= g.Mask
		if g.Size > groups[big].Size || g.Size == groups[big].Size && g.Mask < groups[big].Mask {
			big = k
		}
	}
	load := make([]float64, len(groups))
	for _, o := range others {
		m := o.Mask & all
		if o.Mask == 0 {
			m = groups[big].Mask
		} else if m == 0 { // outside every group (another processor group): Windows' business, spread
			m = all
		}
		n := float64(bits.OnesCount64(m))
		for k, g := range groups {
			load[k] += float64(o.Cores) * float64(bits.OnesCount64(m&g.Mask)) / n
		}
	}
	plan.Free = make([]int, len(groups))
	total := make([]int, len(groups))
	for k, g := range groups {
		total[k] = bits.OnesCount64(g.Mask)
		plan.Free[k] = total[k] - int(math.Round(load[k]))
	}
	for k, g := range groups {
		if plan.Free[k] < cores {
			continue
		}
		c := plan.Group
		if c < 0 {
			plan.Group, plan.Mask = k, g.Mask
			continue
		}
		// free share: Free[k]/total[k] against Free[c]/total[c], without division
		share, other := plan.Free[k]*total[c], plan.Free[c]*total[k]
		if share > other || share == other &&
			(g.Size > groups[c].Size || g.Size == groups[c].Size && g.Mask < groups[c].Mask) {
			plan.Group, plan.Mask = k, g.Mask
		}
	}
	if plan.Group >= 0 {
		plan.Spare = plan.Free[plan.Group] - cores
	}
	return plan
}

// FormatMask renders a mask as "0–15" / "0–7,16–23".
func FormatMask(mask uint64) string {
	var parts []string
	for c := 0; c < 64; c++ {
		if mask>>c&1 == 0 {
			continue
		}
		e := c
		for e+1 < 64 && mask>>(e+1)&1 == 1 {
			e++
		}
		if e == c {
			parts = append(parts, strconv.Itoa(c))
		} else {
			parts = append(parts, fmt.Sprintf("%d–%d", c, e))
		}
		c = e
	}
	return strings.Join(parts, ",")
}
