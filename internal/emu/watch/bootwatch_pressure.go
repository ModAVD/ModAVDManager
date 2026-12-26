package watch

import (
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"modavd/internal/host"
	"modavd/internal/hostmem"
	"modavd/internal/logx"
)

// PressureProbe reads host counters attached to the boot watch memory line.
type PressureProbe interface {
	Processes() ([]host.ProcessCounters, error)
	Paging() (host.Paging, error)
	Power() (host.PowerStatus, error)
	Window(pid uint32) (host.WindowState, error)
	Close()
}

// HostProbe is the real PressureProbe backed by internal/host.
type HostProbe struct {
	q host.PagingQuery
}

func (p *HostProbe) Processes() ([]host.ProcessCounters, error) { return host.ProcessSnapshot() }

func (p *HostProbe) Paging() (host.Paging, error) {
	if p.q == nil {
		q, err := host.OpenPaging()
		if err != nil {
			return host.Paging{}, err
		}
		p.q = q
	}
	g, err := p.q.Read()
	if err != nil {
		p.q.Close()
		p.q = nil
	}
	return g, err
}

func (p *HostProbe) Power() (host.PowerStatus, error) { return host.GetPowerStatus() }
func (p *HostProbe) Window(pid uint32) (host.WindowState, error) {
	return host.EmulatorWindowState(pid)
}

func (p *HostProbe) Close() {
	if p.q != nil {
		p.q.Close()
		p.q = nil
	}
}

type pressureCounters struct {
	at                time.Time
	faults            uint64
	hard              uint64
	hardOK            bool
	pagesIn, pagesOut uint64
	pagingOK          bool
}

// PressureState tracks cumulative host pressure counters across memory samples.
type PressureState struct {
	prev      *pressureCounters
	othersKey *string
	tight     bool
	processes map[uint32]host.ProcessCounters
	processAt time.Time
}

// BootAge returns how long qemu has run at now, or false if its start time is unknown.
func (w *BootWatch) BootAge(now time.Time) (time.Duration, bool) {
	start := w.Q.StartedAt()
	if start.IsZero() || now.Before(start) {
		return 0, false
	}
	return now.Sub(start), true
}

// Dense reports whether qemu is still in the dense sampling window after boot.
func (w *BootWatch) Dense(now time.Time) bool {
	age, ok := w.BootAge(now)
	return ok && age < hostmem.DenseMinutes*time.Minute
}

// PressureSample reads the probe at now for sample pm and returns the structured field and log suffix.
func (w *BootWatch) PressureSample(now time.Time, pm host.ProcessMemory, sys *host.SystemMemory) (hostmem.Sample, string) {
	st := &w.Memory.Pressure
	const mb = 1 << 20
	s := hostmem.Sample{Instance: w.I, QemuPID: w.Q.PID, QemuCreated: w.Q.Created, CommitMB: pm.Commit / mb,
		WorkingSetMB: pm.WorkingSet / mb}
	if age, ok := w.BootAge(now); ok {
		s.BootS = int64(age / time.Second)
	} else {
		s.BootS = -1
	}
	if sys != nil {
		s.System = &hostmem.System{AvailMB: sys.AvailPhys / mb, TotalMB: sys.TotalPhys / mb,
			CommittedMB: sys.Committed / mb, LimitMB: sys.CommitLimit / mb}
	}
	cur := pressureCounters{at: now, faults: pm.PageFaults}
	procs, perr := w.Probe.Processes()
	if perr == nil {
		for _, p := range procs {
			if p.PID == w.Q.PID && (p.Created == w.Q.Created || w.Q.Created == 0) {
				cur.hard, cur.hardOK = p.HardFaults, true
			}
		}
		w.LogOtherEmulators(now, s.BootS, procs)
		s.TopCPU = st.TopCPU(now, procs)
	}
	g, gerr := w.Probe.Paging()
	if gerr == nil {
		cur.pagesIn, cur.pagesOut, cur.pagingOK = g.PagesIn, g.PagesOut, true
	}

	var parts []string
	if prev := st.prev; prev != nil {
		s.IntervalS = int64(now.Sub(prev.at).Round(time.Second) / time.Second)
		span := fmt.Sprintf("近 %d 分钟：", max(1, (s.IntervalS+30)/60))
		var q []string
		if d, ok := Increase(prev.faults, cur.faults, true); ok {
			s.PageFaults = &d
			q = append(q, fmt.Sprintf("qemu 缺页 +%d", d))
		}
		if d, ok := Increase(prev.hard, cur.hard, prev.hardOK && cur.hardOK); ok {
			s.HardFaults = &d
			q = append(q, fmt.Sprintf("硬缺页 +%d", d))
		} else {
			q = append(q, "qemu 硬缺页读不到")
		}
		in, inOK := Increase(prev.pagesIn, cur.pagesIn, prev.pagingOK && cur.pagingOK)
		out, outOK := Increase(prev.pagesOut, cur.pagesOut, prev.pagingOK && cur.pagingOK)
		if inOK && outOK {
			s.PagesIn, s.PagesOut = &in, &out
			q = append(q, fmt.Sprintf("电脑从盘换入 +%d 页、换出 +%d 页", in, out))
		} else {
			q = append(q, "电脑换页读不到")
		}
		parts = append(parts, span+strings.Join(q, "，"))
	} else {
		parts = append(parts, "缺页和换页的增量从下一次采样起记")
		if perr != nil {
			parts = append(parts, "进程表读不到（"+perr.Error()+"）")
		}
		if gerr != nil {
			parts = append(parts, "换页计数读不到（"+gerr.Error()+"）")
		}
	}
	st.prev = &cur

	if w.NoWindow {
		// qemu has no window of its own, which would read as headless
	} else if ws, err := w.Probe.Window(w.Q.PID); err != nil {
		parts = append(parts, "窗口状态读不到")
	} else {
		s.Window = WindowStateOf(ws)
		parts = append(parts, WindowText(s.Window))
	}
	if ps, err := w.Probe.Power(); err != nil {
		parts = append(parts, "电源读不到")
	} else {
		parts = append(parts, PowerText(ps, &s))
	}
	if s.System.Tight() {
		parts = append(parts, fmt.Sprintf("电脑内存紧张（提交到上限的 %d %%，可用 %d MB）", s.System.CommitPct(), s.System.AvailMB))
	}
	if s.BootS >= 0 {
		parts = append(parts, fmt.Sprintf("开机后 %d 分钟", s.BootS/60))
	}
	if s.TopCPU != nil {
		parts = append(parts, "宿主 CPU 前几名："+hostmem.CPUText(s.TopCPU))
	}
	return s, strings.Join(parts, "；")
}

// TopCPU computes the top 5 host CPU consumers by executable name between snapshots.
func (st *PressureState) TopCPU(now time.Time, procs []host.ProcessCounters) []hostmem.CPUProcess {
	previous, previousAt := st.processes, st.processAt
	st.processes = make(map[uint32]host.ProcessCounters, len(procs))
	for _, p := range procs {
		st.processes[p.PID] = p
	}
	st.processAt = now
	if previous == nil || previousAt.IsZero() || !now.After(previousAt) || runtime.NumCPU() <= 0 {
		return nil
	}
	total := uint64(now.Sub(previousAt).Nanoseconds()/100) * uint64(runtime.NumCPU())
	if total == 0 {
		return nil
	}
	top := make([]hostmem.CPUProcess, 0, 5)
	for _, p := range procs {
		old, ok := previous[p.PID]
		if !ok || old.Created != p.Created || p.Name == "" || p.CPUTime <= old.CPUTime {
			continue
		}
		name := filepath.Base(p.Name)
		if name == "." || strings.ContainsAny(name, "/\\:\r\n") {
			continue
		}
		pct := math.Round(min(1, float64(p.CPUTime-old.CPUTime)/float64(total))*10000) / 100
		top = append(top, hostmem.CPUProcess{Name: name, Percent: pct})
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].Percent != top[j].Percent {
			return top[i].Percent > top[j].Percent
		}
		return top[i].Name < top[j].Name
	})
	if len(top) == 0 {
		return nil
	}
	return top[:min(len(top), 5)]
}

// Increase returns cur - prev when both readings are valid and monotonic.
func Increase(prev, cur uint64, ok bool) (uint64, bool) {
	if !ok || cur < prev {
		return 0, false
	}
	return cur - prev, true
}

// WindowStateOf maps host.WindowState into a hostmem window state constant.
func WindowStateOf(s host.WindowState) string {
	switch {
	case s.Windows == 0:
		return hostmem.WindowHeadless
	case !s.Visible:
		return hostmem.WindowHidden
	case s.Minimized:
		return hostmem.WindowMinimized
	case s.Foreground:
		return hostmem.WindowForeground
	}
	return hostmem.WindowBackground
}

// WindowText returns the human-readable Chinese description for a window state.
func WindowText(state string) string {
	switch state {
	case hostmem.WindowHeadless:
		return "无头（没有窗口）"
	case hostmem.WindowHidden:
		return "窗口隐藏"
	case hostmem.WindowMinimized:
		return "窗口最小化"
	case hostmem.WindowForeground:
		return "窗口在前台"
	}
	return "窗口在后台"
}

// PowerText formats host power source status and populates the sample's power fields.
func PowerText(p host.PowerStatus, s *hostmem.Sample) string {
	var t string
	switch p.AC {
	case host.PowerAC:
		s.Power, t = hostmem.PowerAC, "接电"
		if !p.HasBattery {
			t = "接电（没有电池）"
		}
	case host.PowerBattery:
		s.Power, t = hostmem.PowerBattery, "用电池"
		if p.Percent >= 0 {
			t = fmt.Sprintf("用电池（剩 %d %%）", p.Percent)
		}
	default:
		t = "电源读不到"
	}
	if p.HasBattery && p.Percent >= 0 {
		pct := p.Percent
		s.BatteryPct = &pct
	}
	if p.Saver {
		s.Saver = true
		t += "，省电模式开"
	}
	return t
}

// LogOtherEmulators logs other known emulator processes when their names change.
func (w *BootWatch) LogOtherEmulators(now time.Time, bootS int64, procs []host.ProcessCounters) {
	st := &w.Memory.Pressure
	const mb = 1 << 20
	var list []hostmem.Other
	for _, p := range procs {
		if p.PID == w.Q.PID {
			continue
		}
		if _, ok := hostmem.KnownEmulator(p.Name); ok {
			list = append(list, hostmem.Other{Name: p.Name, CommitMB: p.Commit / mb, WorkingSetMB: p.WorkingSet / mb})
		}
	}
	key := hostmem.OthersKey(list)
	first := st.othersKey == nil
	if !first && *st.othersKey == key {
		return
	}
	st.othersKey = &key
	when := "开机守护起来时"
	if bootS >= 0 {
		when = fmt.Sprintf("开机后 %d 分钟", bootS/60)
	}
	what := "电脑上别的模拟器进程"
	if !first {
		what = "电脑上别的模拟器进程有变化"
	}
	if list == nil {
		list = []hostmem.Other{}
	}
	w.S.log().LogFields(logx.Info, fmt.Sprintf("实例 %d %s（%s）：%s", w.I, what, when, hostmem.OthersText(list)),
		logx.Fields{hostmem.OthersField: hostmem.Others{Instance: w.I, QemuPID: w.Q.PID, QemuCreated: w.Q.Created,
			BootS: bootS, List: list}})
}
