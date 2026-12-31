package emu

import (
	"context"
	"fmt"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/hostlaunch"
	emuwindow "modavd/internal/emu/window"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

// windowTargetOf is (*Manager).windowTargetOf; a test replaces it.
var windowTargetOf = (*Manager).windowTargetOf

// emulatorWindowsShown is host.EmulatorWindowsShown; a test replaces it.
var emulatorWindowsShown = host.EmulatorWindowsShown

// qemuWindowed: qemu p runs with the emulator window. known=false when that cannot be told (its command line is
// unreadable).
func qemuWindowed(p host.Process) (windowed, known bool) {
	cmdline, err := p.CommandLine()
	return emuwindow.ClassicWindowed(p.Name, cmdline, err)
}

// qemuWindowedOf is qemuWindowed for instance i. The new engine's qemu never has a window of its
// own (the launcher always passes -no-window): its window is the manager's window program.
func (m *Manager) qemuWindowedOf(i int, p host.Process) (windowed, known bool) {
	_, windowed, known = m.windowTargetOf(i, p)
	return windowed, known
}

// setEmulatorWindowsVisible is host.SetEmulatorWindowsVisible; a test replaces it.
var setEmulatorWindowsVisible = host.SetEmulatorWindowsVisible

// raiseWindow is host.RaiseWindow; a test replaces it.
var raiseWindow = host.RaiseWindow

// SetWindowVisible shows / hides the window of an instance booted with one (AUTO-MAS setVisible): the main window
// and the side toolbar get SW_SHOW / SW_HIDE. Hiding does not stop rendering or the screenshot channel (10-04: the
// shared-memory frame counter kept going at ~51 fps while hidden). A headless classic instance has no window and
// cannot get one after boot: that is Windows 0, not an error. The new engine's window is the manager's window
// program: showing a running headless instance starts it first (an existing one is reused). Unsupported hosts
// return errs.Unsupported before any query. On Linux the window can be opened (showLinuxWindow) but not hidden.
// On Windows, ordinary window failures are only logged, never returned: scripts call this
// every round in silent mode and an error would fail the whole run. The windows are those of the instance's window
// target (qemu for the classic engine, the window program for the new one), not looked up by title: the title is
// going to change (ModAVD/ModAVD#58).
func (m *Manager) SetWindowVisible(ctx context.Context, i int, visible bool) (*WindowResult, error) {
	if engine.Next.Runtime().UsesDisplaySession() {
		if visible {
			return m.nextDisplayVisible(ctx, i, "Reveal")
		}
		return m.nextDisplayVisible(ctx, i, "Hide")
	}
	platform := root.CurrentPlatform()
	if !visible && !WindowHideSupported(platform) {
		return nil, errs.New(errs.Unsupported, "Linux 上不能隐藏实例窗口").
			WithAdvice(fmt.Sprintf("可以运行 modavd window %d detach 关闭窗口，实例会继续在后台运行", i))
	}
	if !windowShowSupported(platform, engine.Next.Runtime(), root.NativeDarwin) {
		return nil, noWindowError(platform)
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
	if platform.Linux() {
		return m.showLinuxWindow(ctx, in, p, res)
	}
	managed := in.Engine.Runtime().Window == engine.WindowManager
	pid, windowed, _ := m.windowTargetOf(i, p)
	// A managed window is a separate program: a running headless instance can get
	// one afterwards (the SDK launcher cannot switch without a restart).
	attached := false
	if managed && visible && !windowed {
		if wp, started := m.attachWindow(ctx, in, p); started {
			pid, windowed, attached = wp.PID, true, true
		} else if problem := emuwindow.Problem(m.Root); problem != nil {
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
	if pid == 0 || !windowed && managed {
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
	case visible && managed && attached:
		m.Log.Infof("ModAVD 实例 %d 的窗口程序已启动，窗口还没出现；稍后再 show 一次", i)
	case visible && managed:
		m.Log.Infof("ModAVD 实例 %d 的窗口程序没在运行，没有窗口可显示", i)
	case visible:
		m.Log.Infof("ModAVD 实例 %d 是无头开机的，没有窗口可显示；要窗口请关机后带窗口重新启动", i)
	}
	return res, nil
}

// noWindowError is why this host has no window to show or to close.
func noWindowError(p root.Platform) error {
	if p.Linux() {
		return errs.New(errs.Unsupported, "没有可用的图形桌面，不能打开或关闭实例窗口").
			WithAdvice("请在支持 X11 或 XWayland 的桌面会话中运行 ModAVD")
	}
	return requireWindows()
}

// showLinuxWindow opens the window program of the running instance, or keeps the one it has: Linux has no window calls
// that could show or raise it. q is the engine process the window belongs to.
func (m *Manager) showLinuxWindow(ctx context.Context, in *avd.Instance, q host.Process, res *WindowResult) (*WindowResult, error) {
	if _, windowed, _ := m.windowTargetOf(in.Index, q); !windowed {
		if err := emuwindow.Problem(m.Root); err != nil {
			return nil, err
		}
		if _, started := m.attachWindow(ctx, in, q); !started {
			if err := ctxErr(ctx); err != nil {
				return nil, err
			}
			return nil, errs.Newf(errs.NotReady, "实例 %d 的窗口未能打开", in.Index).WithOutput(m.windowProcess().LogPath(in.Index)).
				WithAdvice("请稍后重试；如果仍然无法打开，请关机后重新开机")
		}
	}
	res.Windows = 1
	return res, nil
}

// RaiseWindow is SetWindowVisible(true) for a user who asks for the window: it also comes to the front on Windows, and
// macOS has done so already. Windows 0 when the instance has none and cannot get one (a headless classic instance) or it
// has not come up in time.
func (m *Manager) RaiseWindow(ctx context.Context, i int) (*WindowResult, error) {
	res, err := m.SetWindowVisible(ctx, i, true)
	if err != nil || res.Windows == 0 || engine.Next.Runtime().Process != engine.WindowsNextProcess {
		return res, err
	}
	p, ok, err := m.qemuOf(i)
	if err != nil || !ok {
		return res, err
	}
	pid, _, _ := m.windowTargetOf(i, p)
	if _, err := raiseWindow(pid, m.managedWindow(i)); err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的窗口没能放到最前: %v", i, err)
	}
	return res, nil
}

// WindowStartReady reports whether a start that asks for a window would open one now. displayReady is
// GameSessionsSupported's answer: on macOS it has just verified the signature of the window program.
func WindowStartReady(r *root.Root, displayReady bool) bool {
	if engine.Next.Runtime().UsesDisplaySession() {
		return displayReady
	}
	p := root.CurrentPlatform()
	return p.Windows() || p.X11Display() && emuwindow.Problem(r) == nil
}

// PicturesDir is the current user's Pictures folder, "" and why when there is none. SavePicture writes a new file there.
func PicturesDir() (dir, why string) { return hostlaunch.PicturesDir() }

// DiskFree is how many bytes can still be written to the drive of path.
func DiskFree(path string) (uint64, error) { return hostDiskFree(path) }

// DownloadsDir is the current user's Downloads folder, "" and why when there is none.
func DownloadsDir() (dir, why string) { return hostlaunch.DownloadsDir() }

// DesktopDir is the current user's Desktop folder, "" and why when there is none.
func DesktopDir() (dir, why string) { return hostlaunch.DesktopDir() }

func SavePicture(dir, name string, data []byte) (file string, err error) {
	return hostlaunch.SavePicture(dir, name, data)
}

// Detach closes only the window and leaves the guest running headless; showing the window again brings it back. Only the
// new engine can: the classic one draws its window itself. Without a window there is nothing to do (Detached false).
func (m *Manager) Detach(ctx context.Context, i int) (*WindowResult, error) {
	if engine.Next.Runtime().UsesDisplaySession() {
		return m.nextDisplayVisible(ctx, i, "Detach")
	}
	platform := root.CurrentPlatform()
	if !windowDetachSupported(platform, engine.Next.Runtime(), root.NativeDarwin) {
		return nil, noWindowError(platform)
	}
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	if !windowDetachSupported(platform, in.Engine.Runtime(), root.NativeDarwin) {
		return nil, errs.Newf(errs.Unsupported, "实例 %d 是安卓 14，运行中不能转为后台运行", i).WithAdvice("请关机后再后台开机")
	}
	res := &WindowResult{Index: i}
	q, ok, err := m.qemuOf(i)
	if err != nil || !ok {
		return res, err
	}
	m.RecoverOverlay(i)
	res.Detached, err = m.windowProcess().Detach(ctx, i, q)
	return res, err
}

const (
	windowProgramName     = windowrec.ProgramName
	windowProgramExitWait = emuwindow.ExitWait
	windowProgramShowWait = emuwindow.ShowWait
)

type windowRecord = windowrec.Record

func (m *Manager) windowProcess() *emuwindow.ProcService {
	return emuwindow.NewProc(emuwindow.Dependencies{
		Root: m.Root, Log: m.Log, EngineEnv: func(i int) ([]string, error) { return m.emulatorEnv(engine.Next, i, m.Root.ShaderCacheDir()) },
		LockWindow: func(ctx context.Context, i int, wait time.Duration) (*host.FileLock, error) {
			return m.lock(ctx, i, "window", wait, "正在打开窗口")
		},
		BootIdentity: m.windowBootIdentity, WriteAtomic: writeFileReplace,
	}, emuwindow.ProcessOps{
		Find: windowProgramFind, Image: windowProgramImagePath, Command: windowProgramCommandLine, Wait: windowProgramWaited,
		Kill: windowProgramKill, Exited: windowProgramExited, ExitCode: windowProgramExitCode, Alive: windowProgramAlive,
		Spawn: windowProgramSpawn, Shown: windowProgramWindowsShown,
	}, windowProgramStartWait, windowProgramWindowGrace)
}

func (m *Manager) windowRecordPath(i int) string { return windowrec.Path(m.Root, i) }
func (m *Manager) removeWindowRecord(i int)      { m.windowProcess().Remove(i) }
func (m *Manager) windowProgramOf(i int, q *host.Process) (host.Process, bool) {
	if engine.Next.Runtime().UsesDisplaySession() {
		if q != nil {
			p, active, _ := m.nextDisplayTarget(i, *q)
			return p, active
		}
		return host.Process{}, false
	}
	return m.windowProcess().Find(i, q)
}
func (m *Manager) windowProgramCheck(i int, q *host.Process) (host.Process, windowRecord, error) {
	return m.windowProcess().Check(i, q)
}
func (m *Manager) startWindowProgram(ctx context.Context, in *avd.Instance, q host.Process,
	present ...*hostlaunch.PresentPipePair) (host.Process, bool) {
	m.TypingDone(in.Index) // the window needs the host IME, and tries less and less often to get it
	return m.windowProcess().Start(ctx, in, q, present...)
}
func (m *Manager) settleWindowProgram(i int, q host.Process, d time.Duration, verified func()) {
	m.windowProcess().Settle(i, q, d, verified)
}
func (m *Manager) windowProgramWindowClosing(i int, q host.Process) bool {
	return m.windowProcess().Closing(i, q)
}

// windowBootIdentity is what a window program of engine process q is recorded as belonging
// to: the setup marker's identity when it names q (the launcher the window was started next
// to, or qemu itself), else q's own (when a running instance is adopted or its window
// attached, q is the qemu startFindQemu handed over).
func (m *Manager) windowBootIdentity(i int, q host.Process) windowrec.Record {
	if mk, ok := m.readSetupMarker(i); ok {
		sameLauncher := mk.EmulatorPID != 0 && mk.EmulatorPID == q.PID && mk.EmulatorCreated == q.Created
		if sameLauncher || mk.Matches(q) {
			return windowrec.Record{QemuPID: mk.QemuPID, QemuCreated: mk.QemuCreated,
				EmulatorPID: mk.EmulatorPID, EmulatorCreated: mk.EmulatorCreated}
		}
	}
	return windowrec.Record{QemuPID: q.PID, QemuCreated: q.Created}
}

// The process side of the window program, replaceable by tests (which use a fake process table
// instead of starting anything).
var (
	windowProgramFind        = host.ProcessIdentity
	windowProgramImagePath   = func(p host.Process) (string, error) { return p.ImagePath() }
	windowProgramCommandLine = func(p host.Process) ([]string, error) { return p.CommandLine() }
	windowProgramWaited      = func(p host.Process, d time.Duration) bool { return p.Wait(d) }
	windowProgramKill        = host.KillTree
	windowProgramExited      = func(p host.Process, d time.Duration) bool { return p.Wait(d) }
	windowProgramExitCode    = func(p host.Process) (uint32, bool) { return p.ExitCode() }
	windowProgramAlive       = func(p host.Process) bool { return p.Alive() }
)

// windowProgramSpawn starts the window program (a variable for the tests).
var windowProgramSpawn = func(exe string, args []string, opt host.StartOptions) (host.Process, error) {
	return host.StartOrphan(exe, args, opt)
}

var (
	windowProgramStartWait   = emuwindow.DefaultStartWait
	windowProgramWindowGrace = emuwindow.DefaultWindowGrace
)

func (m *Manager) managedWindow(i int) bool {
	k, ok := instanceEngine(m.Root, i)
	return ok && k.Runtime().Window == engine.WindowManager
}

// A managed window has a separate close event from the QEMU process.
func (m *Manager) bootWindowClosingFor(i int, q host.Process) bool {
	if engine.Next.Runtime().UsesDisplaySession() {
		return false
	}
	if m.managedWindow(i) {
		return m.windowProgramWindowClosing(i, q)
	}
	return emuwindow.BootWindowClosing(q)
}

// attachWindow starts the window program of running instance i when it has none (a no-op when it
// already has one or the engine is not the new one). It returns the window program process when one
// runs afterwards.
func (m *Manager) attachWindow(ctx context.Context, in *avd.Instance, q host.Process) (host.Process, bool) {
	if in.Engine.Runtime().Window != engine.WindowManager {
		return host.Process{}, false
	}
	return m.startWindowProgram(ctx, in, q)
}

// windowTargetOf is the process whose windows belong to instance i running qemu p: qemu itself for
// the classic engine, the window program for the new one. windowed: it has a window now. known=false
// when that cannot be told.
func (m *Manager) windowTargetOf(i int, p host.Process) (pid uint32, windowed, known bool) {
	// The child of a headless Mac launcher has no -no-window argument.
	if engine.Next.Runtime().UsesDisplaySession() {
		target, active, known := m.nextDisplayTarget(i, p)
		return target.PID, active, known
	}
	if m.managedWindow(i) {
		wp, ok := m.windowProgramOf(i, &p)
		return wp.PID, ok, true
	}
	w, known := qemuWindowed(p)
	return p.PID, w, known
}

// windowsShownOf / setWindowsVisibleOf: the window API of instance i's target process.
func (m *Manager) windowsShownOf(i int, pid uint32) (bool, int, error) {
	if m.managedWindow(i) {
		return windowProgramWindowsShown(pid)
	}
	return emulatorWindowsShown(pid)
}

func (m *Manager) setWindowsVisibleOf(i int, pid uint32, visible bool) (int, error) {
	if m.managedWindow(i) {
		return setWindowProgramWindowsVisible(pid, visible)
	}
	return setEmulatorWindowsVisible(pid, visible)
}

// The window APIs above, replaceable by tests.
var (
	windowProgramWindowsShown      = host.WindowProgramWindowsShown
	setWindowProgramWindowsVisible = host.SetWindowProgramWindowsVisible
)

// FrameGenCapabilities is what this computer's graphics cards can do with the downloaded frame generation runtimes.
func FrameGenCapabilities(ctx context.Context, r *root.Root) (map[string]framegen.Capability, error) {
	return emuwindow.FrameGenCapabilities(ctx, r)
}
