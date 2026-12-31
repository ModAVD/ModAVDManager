package hostsched

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

// hostSchedulingReadback reports the state Windows left on qemu after the tuning calls. It is diagnostic only and
// deliberately tolerates a process disappearing or an older Windows lacking one of the read APIs.
func Readback(p host.Process) string {
	var parts []string
	if class, err := host.GetPriorityClass(p); err != nil {
		parts = append(parts, fmt.Sprintf("实际优先级读不到（%v）", err))
	} else {
		parts = append(parts, fmt.Sprintf("实际优先级 %s（0x%x）", priorityClassText(class), class))
	}
	if mask, err := host.GetAffinity(p); err != nil {
		parts = append(parts, fmt.Sprintf("实际亲和性掩码读不到（%v）", err))
	} else {
		parts = append(parts, fmt.Sprintf("实际亲和性掩码 0x%x", mask))
	}
	if controlled, throttled, err := host.ExecutionThrottling(p); err != nil {
		parts = append(parts, fmt.Sprintf("实际进程节流状态读不到（%v）", err))
	} else {
		parts = append(parts, fmt.Sprintf("实际进程节流 controlled=%t、throttled=%t", controlled, throttled))
	}
	return strings.Join(parts, "，")
}

func priorityClassText(class uint32) string {
	switch class {
	case 0x40:
		return "低"
	case 0x4000:
		return "低于正常"
	case 0x20:
		return "正常"
	case 0x8000:
		return "高于正常"
	case 0x80:
		return "高"
	case 0x100:
		return "实时"
	default:
		return "未知"
	}
}

// affinityLockWait is how long Apply waits for the lock around read-choose-pin.
const affinityLockWait = 10 * time.Second

// affinityLockPath is that lock, %LOCALAPPDATA%\ModAVD\affinity.lock: instances booting at the same time (one modavd
// process each, or several roots) must not all read the same load and pick the same group. The same for every process
// of the user, elevated or not; other users' processes are not excluded.
func affinityLockPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local")
	}
	return filepath.Join(base, "ModAVD", "affinity.lock")
}

// tuneHostScheduling raises the instance's qemu p to above normal priority and, on X3D parts, pins it to one of the L3
// groups (09-28 on a 7950X3D, Honkai: qemu CPU -20%, the game's main thread CPU per frame -25%; the high-clock CCD was
// no better than default). Only pinned when the L3 sizes differ; otherwise Windows decides. Which group: see PlanAffinity
// (ModAVD#34: pinning every instance to the big group left the other CCD idle). Only p is changed; every other qemu
// on the host, production's included, is only read. Returns the note for the log and the plan (its Spare sizes the
// busy loops of setupIdlepoll). settings says whether qemu's power throttling is turned off (qos_boost).
func Apply(p host.Process, cores int, settings instsettings.Settings, others func() []OtherQemu) (string, Plan) {
	if !root.CurrentPlatform().Windows() {
		plan := PlanAffinity(nil, CPUCount(nil), others(), cores)
		return "使用系统默认调度", plan
	}
	var notes []string
	if err := host.SetAboveNormalPriority(p); err != nil {
		notes = append(notes, fmt.Sprintf("设优先级失败（%v）", err))
	} else {
		notes = append(notes, "优先级高于正常")
	}
	notes = append(notes, QoSBoostNote(settings.QoSBoost, settings.Origin(instsettings.KeyQoSBoost),
		func() error { return host.DisableExecutionThrottling(p) }, func() error { return host.ReleaseExecutionThrottling(p) }))
	groups := host.L3Groups()
	// An explicit Next policy is owned by the boot watcher. A process-wide
	// mask here would also constrain the renderer and prevent live switching.
	if settings.CCDAffinity != "" && settings.CCDAffinity != instsettings.AutoValue && len(hostCCDs()) >= 2 {
		notes = append(notes, "单 CCD 设置 "+settings.CCDAffinity+"，不绑定整个进程")
		return strings.Join(notes, "，"), PlanAffinity(nil, CPUCount(groups), others(), cores)
	}
	if HasHeterogeneousL3(groups) {
		lock, ok, err := host.Lock(affinityLockPath(), affinityLockWait)
		if err != nil || !ok {
			notes = append(notes, "拿不到绑核锁，不绑核")
			plan := PlanAffinity(nil, CPUCount(groups), others(), cores)
			return strings.Join(notes, "，"), plan
		}
		defer lock.Unlock()
	}
	plan := PlanAffinity(groups, CPUCount(groups), others(), cores)
	if !HasHeterogeneousL3(groups) {
		return strings.Join(notes, "，"), plan
	}
	if plan.Unread > 0 {
		notes = append(notes, fmt.Sprintf("%d 个 qemu 读不到绑核，按绑在大 L3 算", plan.Unread))
	}
	if plan.Group < 0 {
		notes = append(notes, fmt.Sprintf("各组 L3 空余核数 %v 都不够 %d 个 vCPU，不绑核", plan.Free, cores))
	} else if err := host.SetAffinity(p, plan.Mask); err != nil {
		notes = append(notes, fmt.Sprintf("绑核失败（%v）", err))
	} else {
		notes = append(notes, fmt.Sprintf("绑定 L3 %d MB 的核心 %s（各组空余核数 %v，本实例 %d 个 vCPU）",
			groups[plan.Group].Size>>20, FormatMask(plan.Mask), plan.Free, cores))
	}
	return strings.Join(notes, "，"), plan
}

// otherQemus reads (never changes) every qemu process on the host except self: this root's, another root's,
// production's. vCPUs: hw.cpu.ncore of this root's instance it runs, else "-cores N" or the new engine's "-smp N" on
// its command line, else cores (a classic qemu's vCPU count is in the AVD config, not on a modavd or AUTO-MAS command
// line; the new engine's launcher writes it on qemu's).
func OtherProcesses(r *root.Root, self host.Process, cores int, isQemuName func(string) bool, cmdlineMatches func([]string, string, int) bool) []OtherQemu {
	procs, err := host.ListProcessesMatching(isQemuName)
	if err != nil {
		return nil
	}
	var insts []*avd.Instance
	var plan root.PortPlan
	if r != nil {
		insts, _ = avd.List(r)
		plan = r.Ports()
	}
	var out []OtherQemu
	for _, q := range procs {
		if q.PID == self.PID {
			continue
		}
		o := OtherQemu{Cores: cores}
		if mask, err := host.GetAffinity(q); err == nil {
			o.Mask = mask
		}
		if cmdline, err := q.CommandLine(); err == nil {
			o.Cores = qemuCores(r, q, cmdline, insts, plan, cores, cmdlineMatches)
		}
		out = append(out, o)
	}
	return out
}

// qemuCores is the vCPU count of qemu q (see otherQemus); insts are this root's instances, plan its port plan.
func qemuCores(r *root.Root, q host.Process, cmdline []string, insts []*avd.Instance, plan root.PortPlan, def int, cmdlineMatches func([]string, string, int) bool) int {
	for _, in := range insts {
		if cmdlineMatches(cmdline, root.AvdName(in.Index), plan.Console(in.Index)) &&
			adb.QemuBelongsTo(r, q, in.Index) {
			if n, ok := in.CPU(); ok && n > 0 {
				return n
			}
			break
		}
	}
	for k := 0; k+1 < len(cmdline); k++ {
		if cmdline[k] == "-cores" || cmdline[k] == "-smp" {
			if n, err := strconv.Atoi(cmdline[k+1]); err == nil && n > 0 {
				return n
			}
		}
	}
	return def
}
