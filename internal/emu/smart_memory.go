package emu

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	emuwindow "modavd/internal/emu/window"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

const smartMemoryKey = "smartMemoryOptimization"

const (
	smartMemoryInterval      = 2 * time.Minute
	smartMemoryPoll          = 5 * time.Second
	smartMemoryFreshBoot     = 90 // seconds of guest uptime; no boot GC when enabling on an existing session
	smartMemoryWorkingSetMin = 512 << 20
)

func smartMemoryEnabled(meta *jsonord.Obj) bool {
	if meta == nil {
		return false
	}
	on, ok := meta.Get(smartMemoryKey).BoolVal()
	return ok && on
}

func smartMemorySupported(in *avd.Instance) bool {
	return in != nil && root.CurrentPlatform().Windows() && in.Engine == engine.Next && nextServicesAvailable(in)
}

func (w *bootWatch) smartMemoryOptedIn() bool {
	meta, err := w.m.Root.ReadInstanceMeta(w.i)
	return err == nil && smartMemoryEnabled(meta)
}

func (w *bootWatch) smartMemoryTarget() bool {
	if !w.smartMemoryOptedIn() || w.m.lockHeld(w.i, "stop") {
		return false
	}
	in, err := w.m.instance(w.i)
	if err != nil || !smartMemorySupported(in) {
		return false
	}
	q, ok, err := w.m.qemuOf(w.i)
	return err == nil && ok && q.PID == w.q.PID && q.Created != 0 && q.Created == w.q.Created
}

var (
	smartMemoryProcessSnapshot = host.ProcessSnapshot
	smartMemoryWindowState     = host.WindowProgramWindowState
)

func (w *bootWatch) smartMemoryBackground() bool {
	// Hold the same lock as the launcher while inspecting its record and process.
	lock, locked, err := host.TryLock(w.m.lockPath(w.i, "window"))
	if err != nil || !locked {
		return false
	}
	defer lock.Unlock()

	var viewer host.Process
	if _, recorded := w.m.windowProcess().Read(w.i); recorded {
		var ok bool
		viewer, ok = w.m.windowProgramOf(w.i, &w.q)
		if !ok {
			return false
		}
	} else if _, err := os.Lstat(w.m.windowRecordPath(w.i)); !os.IsNotExist(err) {
		return false // An existing but unreadable or invalid record is uncertain.
	}

	// A window may have started even if writing its record failed. Check for
	// unrecorded viewers, including when a later launch wrote a valid record.
	procs, err := smartMemoryProcessSnapshot()
	if err != nil {
		return false
	}
	for _, p := range procs {
		if !emuwindow.IsProgramName(p.Name) || (p.PID == viewer.PID && p.Created == viewer.Created) {
			continue
		}
		if !w.smartMemoryOtherViewer(host.Process{PID: p.PID, Created: p.Created}) {
			return false
		}
	}
	if viewer.PID == 0 {
		return true
	}
	s, err := smartMemoryWindowState(viewer.PID)
	return err == nil && s.ForegroundKnown && !s.Foreground
}

func (w *bootWatch) smartMemoryOtherViewer(p host.Process) bool {
	if p.Created == 0 {
		return false
	}
	image, err := windowProgramImagePath(p)
	if err != nil {
		return false
	}
	same, known := windowrec.SamePathKnown(image, emuwindow.Exe(w.m.Root))
	if !known || !same {
		return known
	}
	args, err := windowProgramCommandLine(p)
	if err != nil {
		return false
	}
	// Only an explicit instance name can rule out this instance in the same root.
	other := false
	for _, arg := range args {
		name, ok := strings.CutPrefix(arg, "@"+root.AvdNamePrefix)
		if !ok {
			continue
		}
		index, err := strconv.Atoi(name)
		if err != nil || index < 0 || arg != "@"+root.AvdName(index) || index == w.i {
			return false
		}
		other = true
	}
	return other
}

type smartMemorySchedule struct {
	boot      string
	next      time.Time
	coldAfter int
}

func (s *smartMemorySchedule) due(now time.Time, boot string) (bootCheck, periodic bool) {
	if !isUUID(boot) {
		return false, false
	}
	if boot != s.boot {
		s.boot, s.next, s.coldAfter = boot, now.Add(smartMemoryInterval), 0
		return true, false
	}
	if now.Before(s.next) {
		return false, false
	}
	s.next = now.Add(smartMemoryInterval)
	return false, true
}

func (w *bootWatch) watchSmartMemory(ctx context.Context) {
	if !root.CurrentPlatform().Windows() {
		return
	}
	ticker := time.NewTicker(smartMemoryPoll)
	defer ticker.Stop()
	var state smartMemorySchedule
	for {
		if ctx.Err() != nil {
			return
		}
		// Default-off means no ADB probes and no host memory calls.
		if w.smartMemoryOptedIn() {
			booted, id, _ := w.m.guestBoot(ctx, w.i, false)
			if booted {
				boot, periodic := state.due(time.Now(), id)
				if boot || periodic {
					w.smartMemoryCycle(ctx, &state, boot)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type smartMemoryOps struct {
	active     func() bool
	background func() bool
	shell      func(body string, timeout time.Duration) string
	trim       func(gcDone bool)
}

func (w *bootWatch) smartMemoryCycle(ctx context.Context, state *smartMemorySchedule, boot bool) {
	runSmartMemoryCycle(state, boot, smartMemoryOps{
		active:     func() bool { return ctx.Err() == nil && w.smartMemoryTarget() },
		background: w.smartMemoryBackground,
		shell: func(body string, timeout time.Duration) string {
			return w.smartMemoryShell(ctx, state.boot, body, timeout)
		},
		trim: w.smartMemoryTrim,
	})
}

func runSmartMemoryCycle(state *smartMemorySchedule, boot bool, ops smartMemoryOps) {
	if !ops.active() {
		return
	}
	if !boot {
		if !ops.background() || ops.shell("modavd_reclaim_quiet && echo smart-idle", 9*time.Second) != "smart-idle" {
			return
		}
		// Recheck after the five-second sample.
		if !ops.active() || !ops.background() {
			return
		}
	}
	n, didGC, ok := smartMemoryGCResult(ops.shell(smartMemoryGCAction(boot, state.coldAfter), 12*time.Second))
	if !ok {
		return
	}
	if didGC {
		state.coldAfter = n
	}
	// Still trim an idle host working set when Android has too little cold
	// cache to justify GC. No trim on guest/root/telemetry errors.
	if ops.active() && ops.background() {
		ops.trim(didGC)
	}
}

func smartMemoryGCAction(boot bool, coldAfter int) string {
	if boot {
		// Do not force startup GC by enabling the option on an old guest.
		return fmt.Sprintf(`
read -r uptime _ < /proc/uptime || exit 1
[ "${uptime%%%%.*}" -le %d ] || exit 0
[ -w /proc/sys/vm/drop_caches ] || exit 1
echo 1 > /proc/sys/vm/drop_caches || exit 1
after=$(modavd_reclaim_cold_kib) || after=0
printf 'smart-gc %%s\n' "$after"
`, smartMemoryFreshBoot)
	}
	return fmt.Sprintf(`
[ -w /proc/sys/vm/drop_caches ] || exit 1
cold=$(modavd_reclaim_cold_kib) || exit 1
if [ "$cold" -lt %d ]; then
  printf 'smart-gc-skip %%s\n' "$cold"
  exit 0
fi
echo 1 > /proc/sys/vm/drop_caches || exit 1
after=$(modavd_reclaim_cold_kib) || after=$cold
printf 'smart-gc %%s\n' "$after"
`, max(524288, coldAfter+262144))
}

func (w *bootWatch) smartMemoryTrim(gcDone bool) {
	before, err := host.GetProcessMemory(w.q)
	if err != nil || before.WorkingSet < smartMemoryWorkingSetMin || !w.smartMemoryOptedIn() {
		return
	}
	if err := host.TrimWorkingSet(w.q); err != nil {
		w.m.Log.Warnf("实例 %d 智能优化内存未能裁剪工作集: %v", w.i, err)
		return
	}
	if gcDone {
		w.m.Log.Infof("实例 %d 已回收安卓干净文件缓存并裁剪 QEMU 工作集", w.i)
	} else {
		w.m.Log.Infof("实例 %d 安卓冷文件缓存不足，仅裁剪 QEMU 工作集", w.i)
	}
}

func smartMemoryGCResult(s string) (cold int, didGC, ok bool) {
	f := strings.Fields(s)
	if len(f) != 2 || (f[0] != "smart-gc" && f[0] != "smart-gc-skip") {
		return 0, false, false
	}
	n, err := strconv.Atoi(f[1])
	return n, f[0] == "smart-gc", err == nil && n >= 0 && n <= 64<<20
}

func (w *bootWatch) smartMemoryShell(ctx context.Context, boot, body string, timeout time.Duration) string {
	if !isUUID(boot) || !w.q.Alive() {
		return ""
	}
	// Verify the guest boot again in the command: an ADB serial can be
	// reused if this instance exits while a probe is starting.
	check := "[ \"$(getprop sys.boot_completed)\" = 1 ] && [ \"$(cat /proc/sys/kernel/random/boot_id)\" = " + boot + " ] || exit 1\n"
	cmd := "su 0 sh -c '" + strings.ReplaceAll(check+smartMemoryGuestChecks+"\n"+body, "'", "'\\''") + "'"
	r := w.m.ADB.Run(ctx, adb.RunOptions{Serial: w.m.Root.Ports().Serial(w.i), Timeout: timeout, TotalTimeout: true}, "shell", cmd)
	if r.Code != 0 {
		return ""
	}
	return strings.TrimSpace(r.Out)
}
