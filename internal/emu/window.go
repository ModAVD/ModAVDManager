package emu

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
)

// qemuWindowed: qemu p runs with the emulator window. known=false when that cannot be told (its command line is
// unreadable).
func qemuWindowed(p host.Process) (windowed, known bool) {
	cmdline, err := p.CommandLine()
	return windowedFrom(p.Name, cmdline, err)
}

// qemuWindowedOf is qemuWindowed for instance i. The new engine's qemu never has a window of its
// own (the launcher always passes -no-window): its window is the manager's window program.
func (m *Manager) qemuWindowedOf(i int, p host.Process) (windowed, known bool) {
	_, windowed, known = m.windowTargetOf(i, p)
	return windowed, known
}

// windowedFrom tells a windowed qemu from a headless one by its executable and command line: for -no-window the
// emulator starts the -headless build of qemu (main-emulator.cpp; on Linux and macOS both builds have the same name)
// and passes -no-window on to it.
func windowedFrom(name string, cmdline []string, cmdlineErr error) (windowed, known bool) {
	if strings.Contains(strings.ToLower(name), "-headless") {
		return false, true
	}
	if cmdlineErr != nil {
		return false, false
	}
	return !slices.Contains(cmdline, "-no-window"), true
}

// windowConflict is the error of a start that would adopt instance i running the other way than opt asks for
// (windowed: how it runs now). Switching would take a restart, which nobody asked for: the caller shuts it down first.
func windowConflict(i int, opt StartOptions, windowed bool) error {
	const asIs = "（不指定 --window / --headless 就照原样接管）"
	switch {
	case opt.Window && !windowed:
		return errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正以无头方式运行，运行中不能换成带窗口", i).
			WithAdvice(fmt.Sprintf("先关机再换：modavd stop %d，再 modavd start %d --window%s", i, i, asIs)), map[string]string{errs.Reason: "window_mismatch"})
	case opt.Headless && windowed:
		return errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正带窗口运行，运行中不能换成无头", i).
			WithAdvice(fmt.Sprintf("先关机再换：modavd stop %d，再 modavd start %d --headless%s", i, i, asIs)), map[string]string{errs.Reason: "window_mismatch"})
	}
	return nil
}

// setEmulatorWindowsVisible is host.SetEmulatorWindowsVisible; a test replaces it.
var setEmulatorWindowsVisible = host.SetEmulatorWindowsVisible

// SetWindowVisible shows / hides the window of an instance booted with one (AUTO-MAS setVisible): the main window
// and the side toolbar get SW_SHOW / SW_HIDE. Hiding does not stop rendering or the screenshot channel (10-04: the
// shared-memory frame counter kept going at ~51 fps while hidden). A headless classic instance has no window and
// cannot get one after boot: that is Windows 0, not an error. The new engine's window is the manager's window
// program: showing a running headless instance starts it first (an existing one is reused). Unsupported hosts
// return errs.Unsupported before any query.
// On Windows, ordinary window failures are only logged, never returned: scripts call this
// every round in silent mode and an error would fail the whole run. The windows are those of the instance's window
// target (qemu for the classic engine, the window program for the new one), not looked up by title: the title is
// going to change (ModAVD/ModAVD#58).
func (m *Manager) SetWindowVisible(ctx context.Context, i int, visible bool) (*WindowResult, error) {
	if err := requireWindows(); err != nil {
		return nil, err
	}
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	m.RecoverOverlay(i)
	res := &WindowResult{Index: i, Visible: visible}
	p, ok, err := m.qemuOf(i)
	if err != nil {
		return nil, err
	}
	if !ok {
		return res, nil
	}
	pid, windowed, _ := m.windowTargetOf(i, p)
	// The new engine's window is a separate program: a running headless instance can get
	// one afterwards (the classic engine cannot switch without a restart).
	attached := false
	if in.Engine == engine.Next && visible && !windowed {
		if wp, started := m.attachWindow(ctx, in, p); started {
			pid, windowed, attached = wp.PID, true, true
		} else if problem := windowProgramProblem(m.Root); problem != nil {
			// Starting the window program is the only way to show a window here: say why it cannot run
			// instead of reporting no windows as if the instance simply had none.
			if err := ctxErr(ctx); err != nil {
				return nil, err
			}
			return nil, problem
		}
	}
	if attached {
		// A fresh window program takes a few seconds to show its window: give it that
		// before counting (and showing) the windows.
		for deadline := time.Now().Add(windowProgramShowWait); ; {
			if _, n, err := m.windowsShownOf(i, pid); err == nil && n > 0 {
				break
			}
			if !time.Now().Before(deadline) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	if pid == 0 || !windowed && in.Engine == engine.Next {
		return res, nil
	}
	verb := "隐藏"
	if visible {
		verb = "显示"
	}
	n, err := m.setWindowsVisibleOf(i, pid, visible)
	if err != nil {
		if errs.CodeOf(err) == errs.Unsupported {
			return nil, err
		}
		m.Log.Warnf("ModAVD 实例 %d %s窗口失败: %v", i, verb, err)
		return res, nil
	}
	res.Windows = n
	switch {
	case n > 0:
		m.Log.Infof("ModAVD 实例 %d 已%s窗口", i, verb)
	case visible && in.Engine == engine.Next && attached:
		m.Log.Infof("ModAVD 实例 %d 的窗口程序已启动，窗口还没出现；稍后再 show 一次", i)
	case visible && in.Engine == engine.Next:
		m.Log.Infof("ModAVD 实例 %d 的窗口程序没在运行，没有窗口可显示", i)
	case visible:
		m.Log.Infof("ModAVD 实例 %d 是无头开机的，没有窗口可显示；要窗口请关机后带窗口重新启动", i)
	}
	return res, nil
}
