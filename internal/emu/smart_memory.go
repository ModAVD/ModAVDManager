package emu

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	emuwatch "modavd/internal/emu/watch"
	emuwindow "modavd/internal/emu/window"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

func smartMemorySupported(in *avd.Instance) bool {
	return in != nil && smartMemoryEngine(root.CurrentPlatform(), in.Engine) && nextServicesAvailable(in)
}

// smartMemoryEngine: the engine and the host have it. Whether an instance does, its image and settings decide.
func smartMemoryEngine(p root.Platform, k engine.Kind) bool { return p.Windows() && k == engine.Next }

func (w *bootWatch) smartMemoryOptedIn() bool {
	meta, err := w.m.Root.ReadInstanceMeta(w.i)
	return err == nil && emuwatch.SmartMemoryEnabled(meta)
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

func (w *bootWatch) watchSmartMemory(ctx context.Context) {
	if !root.CurrentPlatform().Windows() {
		return
	}
	memory := emuwatch.SmartMemory{
		Active:     func() bool { return ctx.Err() == nil && w.smartMemoryTarget() },
		Background: w.smartMemoryBackground,
		Shell: func(cmd string, timeout time.Duration) string {
			if !w.q.Alive() {
				return ""
			}
			r := w.m.ADB.Run(ctx, adb.RunOptions{Serial: w.m.Root.Ports().Serial(w.i), Timeout: timeout, TotalTimeout: true}, "shell", cmd)
			if r.Code != 0 {
				return ""
			}
			return strings.TrimSpace(r.Out)
		},
		Trim: w.smartMemoryTrim,
	}
	memory.Run(ctx, func() string {
		// Default-off means no ADB probes and no host memory calls.
		if w.smartMemoryOptedIn() {
			booted, id, _ := w.m.guestBoot(ctx, w.i, false)
			if booted {
				return id
			}
		}
		return ""
	})
}

func (w *bootWatch) smartMemoryTrim(gcDone bool) {
	before, err := host.GetProcessMemory(w.q)
	if err != nil || before.WorkingSet < emuwatch.SmartMemoryWorkingSetMin || !w.smartMemoryOptedIn() {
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
