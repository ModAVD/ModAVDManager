package hostsched

import (
	"context"
	"os"
	"strconv"
	"time"

	"modavd/internal/adb"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
)

type CCDStatus struct {
	Mode            string `json:"mode"`
	Active          *int   `json:"active,omitempty"`
	Workers         int    `json:"workers,omitempty"`
	ExceedsCapacity bool   `json:"exceeds_capacity,omitempty"`
}

func wantsBinding(mode string) bool {
	return mode != "" && mode != "off" && mode != instsettings.AutoValue
}

// A saved ID may belong to a different machine. An absent group is not a
// capacity failure, and must never silently select another group.
func capacity(groups []ccd, mode string) int {
	limit := 0
	for _, g := range groups {
		if mode == "balanced" || mode == strconv.Itoa(g.ID) {
			limit = max(limit, g.Logical)
		}
	}
	return limit
}

func closeAll(ws []worker) {
	for _, w := range ws {
		w.Close()
	}
}

// ReadCCD is only for an explicit instance detail request. A stored choice
// alone, or a process mask covering several groups, is never proof of binding.
func ReadCCD(p host.Process, mode string) *CCDStatus {
	if !wantsBinding(mode) {
		return nil
	}
	groups := hostCCDs()
	if len(groups) < 2 {
		return nil
	}
	status := &CCDStatus{Mode: mode}
	args, err := p.CommandLine()
	if err != nil {
		return status
	}
	count := smp(args)
	limit := capacity(groups, mode)
	if count == 0 || limit == 0 {
		return status
	}
	status.ExceedsCapacity = count > limit
	if status.ExceedsCapacity {
		return status
	}
	ws := openWorkers(p, count, false)
	defer closeAll(ws)
	if len(ws) != count {
		return status
	}
	for _, g := range groups {
		if mode != "balanced" && strconv.Itoa(g.ID) != mode {
			continue
		}
		if within(ws, g.mask) {
			status.Active = &g.ID
			status.Workers = len(ws)
			break
		}
	}
	return status
}

func within(ws []worker, mask cpuSet) bool {
	for _, w := range ws {
		if actual := w.Mask(); actual.Empty() || actual.Intersect(mask) != actual {
			return false
		}
	}
	return len(ws) > 0
}

func measure(ws []worker) sample {
	s := sample{cpu: cpuTimes()}
	for _, w := range ws {
		ticks, ok := w.CPUTime()
		if !ok {
			return sample{}
		}
		s.workers += ticks
	}
	return s
}

// WatchCCD shares the existing per-instance Next watch lock and its QEMU exit
// signal. It only holds handles while an explicit vCPU policy is enabled.
func WatchCCD(ctx context.Context, r *root.Root, i int, p host.Process, log *logx.Logger) {
	if p.Created == 0 {
		return
	}
	dir, err := r.ResolveInstanceDir(i)
	if err != nil {
		return
	}
	var stamp os.FileInfo
	var saved string
	mode := func() string {
		current, err := os.Stat(instsettings.Path(dir))
		if err != nil {
			stamp = nil
			return ""
		}
		if stamp == nil || !os.SameFile(stamp, current) || !stamp.ModTime().Equal(current.ModTime()) || stamp.Size() != current.Size() {
			s, _ := instsettings.Load(dir, nil)
			if s.Unreadable() || s.Invalid(instsettings.KeyCCDAffinity) {
				stamp = nil
				return ""
			}
			stamp, saved = current, s.CCDAffinity
		}
		return saved
	}
	// Default scheduling is decided at boot. Don't keep a polling loop or
	// start managing a previously process-pinned QEMU on a settings edit.
	if initial := mode(); initial == "" || initial == instsettings.AutoValue {
		return
	}
	groups := hostCCDs()
	if len(groups) < 2 {
		return
	}
	owns := func() bool { return adb.QemuBelongsToNext(r, p, i) }
	if !owns() {
		return
	}
	args, err := p.CommandLine()
	count := smp(args)
	if err != nil || count == 0 {
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	// The boot watch can start as soon as QEMU publishes its runtime file,
	// before all vCPUs are identifiable. Retry only before the first
	// write. Never reacquire workers after losing a live binding.
	startup := time.Now().Add(10 * time.Second)
	for ctx.Err() == nil {
		want := mode()
		if want == instsettings.AutoValue {
			return
		}
		if wantsBinding(want) && capacity(groups, want) >= count {
			if !owns() {
				return
			}
			ws := openWorkers(p, count, true)
			if len(ws) == 0 && time.Now().Before(startup) {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					continue
				}
			}
			b := newBinding(ws, groups)
			if b == nil {
				closeAll(ws)
				log.Warnf("实例 %d 无法确认虚拟核线程或可用的单 CCD 范围，跳过绑核", i)
				return
			}
			startup = time.Time{}
			ok := b.run(ctx, tick.C, mode, measure, owns)
			restored := b.restore()
			closeAll(ws)
			if !ok || !restored {
				if ctx.Err() == nil {
					log.Warnf("实例 %d 的虚拟核或亲和性发生变化，单 CCD 调度已停止", i)
				}
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (b *binding) run(ctx context.Context, ticks <-chan time.Time, mode func() string, read func([]worker) sample, owns func() bool) bool {
	var prev sample
	var c chooser
	for ctx.Err() == nil {
		want := mode()
		if !wantsBinding(want) {
			return true
		}
		if !b.intact() {
			return false
		}
		var load map[int]float64
		if want == "balanced" {
			now := read(b.workers)
			load = loads(b.groups, prev, now, b.active)
			prev = now
		} else {
			prev = sample{}
		}
		target := c.choose(b.groups, want, b.active, load, time.Now())
		if target < 0 && want != "balanced" {
			// An unavailable selection must release an earlier valid one.
			if !b.restore() {
				return false
			}
		} else if target >= 0 && target != b.active {
			if !owns() {
				return false
			}
			if ctx.Err() != nil || mode() != want {
				continue
			}
			if !b.bind(target) {
				return false
			}
			c.since = time.Now()
		}
		select {
		case <-ctx.Done():
			return true
		case <-ticks:
		}
	}
	return true
}
