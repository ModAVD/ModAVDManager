//go:build windows

package overlay

import (
	"context"
	"image"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"modavd/internal/avd"
	"modavd/internal/bootscreen"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/i18n"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/theme"
	"modavd/internal/win"
)

func init() { OS = WinWindows{} }

// WindowProgramWindows enumerates main windows of the Next window program (fishtank.exe); tests replace it.
var WindowProgramWindows = win.WindowProgramWindows

// WindowWait is how long a Next boot overlay waits for the window program's main window before exiting cleanly.
var WindowWait = 30 * time.Second

// WinWindows implements Windows on real Win32 windows.
type WinWindows struct{}

func (WinWindows) Windows(pid uint32) ([]uintptr, error)         { return win.EmulatorWindows(pid) }
func (WinWindows) IsToolbar(h uintptr) bool                      { return win.IsEmulatorToolbar(h) }
func (WinWindows) SetEnabled(h uintptr, on bool) bool            { return win.SetWindowEnabled(h, on) }
func (WinWindows) Enabled(h uintptr) bool                        { return win.IsWindowEnabled(h) }
func (WinWindows) Identity(h uintptr) (pid uint32, class string) { return win.WindowIdentity(h) }

// RunBootOverlay is `<exe> __bootoverlay <root> <i> <start pid> <start created> <round>`.
func RunBootOverlay(args []string, w io.Writer, makeService func(r *root.Root, log *logx.Logger) *Service) int {
	log := logx.New(logx.JSONSink(w, logx.Info))
	if len(args) != 5 {
		log.Errorf("开机遮罩的参数不对: %q", args)
		return 2
	}
	i, err1 := strconv.Atoi(args[1])
	pid, err2 := strconv.ParseUint(args[2], 10, 32)
	created, err3 := strconv.ParseUint(args[3], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || !root.ValidIndex(i) || pid == 0 || args[4] == "" {
		log.Errorf("开机遮罩的参数不对: %q", args)
		return 2
	}
	r, err := root.New(args[0])
	if err != nil {
		log.Errorf("开机遮罩找不到根目录 %s: %v", args[0], err)
		return errs.ExitCode(err)
	}
	i18n.Init()
	win.SetDPIAware()
	svc := makeService(r, log)
	l, free, err := host.TryLock(svc.LockPath(i, "overlay"))
	if err != nil {
		log.Errorf("实例 %d 开机遮罩的锁文件打不开: %v", i, err)
		return 1
	}
	if !free {
		return 0
	}
	defer l.Unlock()
	return NewRunner(svc, i, log, host.Process{PID: uint32(pid), Created: created}, args[4]).Run()
}

// Runner is one Windows boot-overlay process. Exported fields exist for white-box tests in emu.
type Runner struct {
	s      *Service
	i      int
	Log    *logx.Logger
	ops    Windows
	Watch  host.Process
	round  string
	screen bootscreen.Screen
	keeper *Keeper

	Find   func() (host.Process, bool, error)
	Probe  func(ctx context.Context) (booted, answered bool)
	BootID func(ctx context.Context) string
	Fixed  atomic.Pointer[Out]

	coverProgram func(q host.Process) (host.Process, bool)
	coverWindows func(pid uint32) ([]uintptr, error)
	coverToolbar func(h uintptr) bool
	coverProc    atomic.Pointer[host.Process]
	coverSeen    bool
	coverGaveUp  bool

	DesktopForeground func(syscall.GUID) uintptr
	StillForeground   func(uintptr) bool

	start     time.Time
	Out       atomic.Pointer[Out]
	qemu      atomic.Pointer[host.Process]
	QuitReq   atomic.Bool
	watchGone atomic.Bool

	released      bool
	ease          bootscreen.Ease
	lastEase      time.Time
	shownPct      float64
	indet         bool
	title         string
	note          string
	doneAt        time.Time
	frame         *image.RGBA
	lastDraw      time.Time
	lastWindow    time.Time
	watched       uint32
	LastFrame     win.Rect
	FrameOwner    QemuID
	windowTitle   string
	LastMaximized bool
	place         *BootPlace
	WorkAreas     func() []win.Rect
	desktopWindow atomic.Pointer[desktopWindow]
	desktopState  atomic.Pointer[desktopState]
}

type desktopWindow struct {
	handle uintptr
	pid    uint32
}

type desktopState struct {
	window     *desktopWindow
	foreground uintptr
}

func (r *Runner) trackDesktop(ctx context.Context) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var last *desktopWindow
	var id syscall.GUID
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			window := r.desktopWindow.Load()
			if window != last {
				last, id = window, syscall.GUID{}
			}
			if window == nil {
				continue
			}
			if win.WindowProcessID(window.handle) == window.pid {
				id = win.WindowDesktop(window.handle)
			}
			if out := r.Out.Load(); out != nil && out.Restarting {
				r.desktopState.Store(&desktopState{window, r.DesktopForeground(id)})
			} else {
				r.desktopState.Store(nil)
			}
		}
	}
}

func (r *Runner) showDetached() bool {
	state := r.desktopState.Load()
	return r.LastFrame.Width() > 0 && state != nil && state.window == r.desktopWindow.Load() &&
		r.StillForeground(state.foreground)
}

// NewRunner wires a Runner for instance i + round using callbacks from s.
func NewRunner(s *Service, i int, log *logx.Logger, watch host.Process, round string) *Runner {
	configured := ""
	if in, err := avd.Get(s.Root, i); err == nil {
		configured = in.Orientation()
	}
	mk, ok := s.ReadSetupMarker(i)
	portrait := BootOrientation(mk, ok, round, configured) == avd.OrientationPortrait
	r := &Runner{
		s: s, i: i, Log: log, ops: OS, Watch: watch, round: round, screen: bootscreen.NewScreen(portrait),
		Find:   func() (host.Process, bool, error) { return s.FindQemu(i) },
		Probe:  func(ctx context.Context) (bool, bool) { return s.BootProbe(ctx, i, 2*time.Second, false) },
		BootID: func(ctx context.Context) string { return s.GuestBootID(ctx, i) },
	}
	r.WorkAreas = win.WorkAreas
	r.DesktopForeground = win.DesktopForeground
	r.StillForeground = win.StillForeground
	r.coverWindows, r.coverToolbar = r.ops.Windows, r.ops.IsToolbar
	if s.ManagedWindow != nil && s.ManagedWindow(i) {
		r.coverProgram = func(q host.Process) (host.Process, bool) {
			return s.WindowProgramOf(i, &q)
		}
		r.coverWindows = func(pid uint32) ([]uintptr, error) { return WindowProgramWindows(pid) }
		r.coverToolbar = func(uintptr) bool { return false }
	}
	if s.WindowTitle != nil {
		r.windowTitle = s.WindowTitle(i)
	}
	return r
}

// BootOrientation prefers the orientation recorded on this round's setup marker over the AVD config.
func BootOrientation(mk SetupMarkerView, ok bool, round, configured string) string {
	if ok && mk.Round == round && mk.Orientation != "" {
		return mk.Orientation
	}
	return configured
}

// Run executes the Win32 overlay loop until the instance is ready, timed out, or closed.
func (r *Runner) Run() int {
	r.start = time.Now()
	r.lastEase = r.start
	om := NewMachine(r.start)
	first := Out{Stage: "launch", Percent: -1}
	r.Out.Store(&first)
	me, _ := host.FindProcess(uint32(os.Getpid()))
	if _, done := r.s.RecoverMark(r.i, "", r.ops); !done {
		r.Log.Warnf("实例 %d 上一个遮罩留下的窗口还没恢复完", r.i)
	}
	r.keeper = NewKeeper(r.s, r.i, r.ops, r.Log, r.round, me, func(q host.Process) bool { return r.s.WatchRunningFor(r.i, q) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var o *win.Overlay
	var oMu sync.Mutex
	quit := func() {
		r.QuitReq.Store(true)
		r.keeper.Stop()
		oMu.Lock()
		defer oMu.Unlock()
		if o != nil {
			o.Quit()
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	go func() {
		select {
		case <-sig:
			r.Log.Infof("实例 %d 开机遮罩收到结束信号", r.i)
			quit()
		case <-ctx.Done():
		}
	}()
	// A posted call is serviced ahead of low-priority WM_TIMER painting.
	// The regular tick still handles readiness before the first Wake.
	go r.poll(ctx, om, quit, func() {
		oMu.Lock()
		ov := o
		oMu.Unlock()
		if ov != nil {
			ov.Post(func() { r.tick(ov) })
		}
	})
	go r.trackDesktop(ctx)

	defer r.keeper.Close("exit", 3*time.Second)
	err := win.RunOverlay(win.OverlayOptions{
		TickEvery: 33 * time.Millisecond,
		Tick:      r.tick,
		Wake: func(ov *win.Overlay) {
			oMu.Lock()
			o = ov
			oMu.Unlock()
			if r.QuitReq.Load() {
				ov.Quit()
				return
			}
			r.Maintain(ov, time.Now())
		},
		Paint:         r.paint,
		PaintDetached: r.paintDetached,
		Palette:       theme.Follow(theme.Preference(), time.Second, time.Now),
		OnClose: func(why string) {
			r.Log.Infof("实例 %d 开机遮罩被要求结束（%s）", r.i, why)
			r.QuitReq.Store(true)
			r.keeper.Close(why, time.Second)
		},
		OnGDIFailure: r.gdiFailed,
	})
	cancel()
	if err != nil {
		r.Log.Errorf("实例 %d 开机遮罩出错: %v", r.i, err)
		return 1
	}
	gdi, user := win.GUIObjects()
	r.Log.Infof("实例 %d 开机遮罩结束，用了 %.1f 秒（结束时 GDI 对象 %d、USER 对象 %d）", r.i, time.Since(r.start).Seconds(), gdi, user)
	return 0
}

func (r *Runner) gdiFailed(f win.GDIFailure) {
	code := "没有错误码"
	if f.Err != 0 {
		code = "错误码 " + strconv.FormatUint(uint64(f.Err), 10) + " " + f.Err.Error()
	}
	r.Log.Warnf("实例 %d 开机遮罩绘制失败: %s（%s，%s），累计 %d 次，下一帧重画", r.i, f.Op, f.Detail, code, f.Count)
}

type overlaySnap struct {
	booted, answered atomic.Bool
	bootID           atomic.Pointer[string]
	stop             atomic.Bool
}

func (s *overlaySnap) guestBootID() string {
	if p := s.bootID.Load(); p != nil {
		return *p
	}
	return ""
}

func (r *Runner) probeLoop(ctx context.Context, s *overlaySnap) {
	for {
		if r.qemu.Load() != nil && !s.stop.Load() {
			pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			if !s.booted.Load() {
				b, a := r.Probe(pctx)
				s.answered.Store(a)
				s.booted.Store(b)
			} else if id := r.BootID(pctx); id != "" {
				s.bootID.Store(&id)
			}
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (r *Runner) poll(ctx context.Context, om *Machine, quit, wakeReady func()) {
	snap := &overlaySnap{}
	go r.probeLoop(ctx, snap)
	starter := make(chan struct{}, 1)
	go func() {
		r.Watch.Wait(6 * time.Hour)
		r.watchGone.Store(true)
		select {
		case starter <- struct{}{}:
		default:
		}
	}()
	var lastScan, lastCover time.Time
	var q host.Process
	var found bool
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		now := time.Now()
		if now.Sub(lastScan) >= 500*time.Millisecond || !found {
			if p, ok, err := r.Find(); err == nil {
				q, found = p, ok
				lastScan = now
				if ok {
					pp := p
					r.qemu.Store(&pp)
				} else {
					r.qemu.Store(nil)
				}
			}
		}
		if r.coverProgram != nil && now.Sub(lastCover) >= time.Second {
			lastCover = now
			if p, ok := r.coverProgram(q); ok {
				pp := p
				r.coverProc.Store(&pp)
			} else {
				r.coverProc.Store(nil)
			}
		}
		startHeld := r.s.LockHeld(r.i, "start")
		booted := snap.booted.Load()
		in := In{Now: now, QemuFound: found, Answered: snap.answered.Load(), Booted: booted, StartHeld: startHeld,
			WatchAlive: !r.watchGone.Load(), Tracked: r.roundTracked()}
		if task, ok := r.s.ReadBridgeBoot(r.i); ok && task.Round == r.round {
			in.BridgeBoot = &task
		} else if bar, ok := r.s.ReadBootProgress(r.i); ok && bar.Round == r.round {
			in.Progress, in.ProgressStep = bar.Done, bar.Step
		}
		if found && booted {
			in.Setup = r.s.BootSetupOf(r.i, q, startHeld, now, snap.guestBootID, r.round)
		}
		out := om.Next(in)
		if f := r.Fixed.Load(); f != nil {
			out = *f
			out.Decided = true
		}
		r.Out.Store(&out)
		if out.Release && in.Setup.Ready {
			snap.stop.Store(true)
		}
		if wakeReady != nil && r.finishOnInput(out) && !out.Exit {
			r.keeper.Release()
			wakeReady()
			wakeReady = nil
		}
		if out.Exit {
			r.Log.Infof("实例 %d 开机遮罩该结束了: %s", r.i, out.Reason)
			quit()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-starter:
		case <-t.C:
		}
	}
}

func (r *Runner) roundTracked() bool {
	if mk, ok := r.s.ReadSetupMarker(r.i); ok && mk.Round == r.round {
		return true
	}
	round, ok := r.s.ReadReadyRound(r.i)
	return ok && round == r.round
}

// Only the managed Next window skips the final animation. The machine
// still owns unfinished setup, bridge restarts and the bounded fallback.
func (r *Runner) finishOnInput(out Out) bool {
	return r.coverProgram != nil && out.Done && out.Release && r.Fixed.Load() == nil
}

func (r *Runner) tick(o *win.Overlay) {
	if r.QuitReq.Load() {
		o.Quit()
		return
	}
	now := time.Now()
	out := r.Out.Load()
	if out == nil {
		return
	}
	if out.Decided {
		r.keeper.Decide()
	}
	if out.Release && !r.released {
		r.release(o)
	}
	if r.finishOnInput(*out) && r.coverSeen && o.BootInputReleased() {
		r.QuitReq.Store(true)
		o.Quit()
		return
	}
	if now.Sub(r.lastWindow) >= 100*time.Millisecond {
		r.Maintain(o, now)
	}
	r.indet = out.Percent < 0
	if !r.indet {
		r.ease.Step(out.Percent, now.Sub(r.lastEase))
	}
	r.lastEase = now
	r.shownPct = r.ease.Value()
	r.title = Title(out.Stage)
	r.note = ""
	if out.Note != "" {
		r.note = Note(out.Note)
	}
	if out.Done && r.doneAt.IsZero() {
		r.doneAt = now
	}
	if !r.doneAt.IsZero() {
		o.SetAlpha(uint8(bootscreen.Fade(r.state(now))*255 + 0.5))
	}
	every := 50 * time.Millisecond
	if !r.doneAt.IsZero() {
		every = 33 * time.Millisecond
	}
	if now.Sub(r.lastDraw) >= every {
		r.lastDraw = now
		o.Invalidate()
	}
}

// Maintain syncs the cover windows to the target process's current geometry.
func (r *Runner) Maintain(o *win.Overlay, now time.Time) {
	r.lastWindow = now
	out := r.Out.Load()
	restarting := out != nil && out.Restarting && !r.released
	qp := r.qemu.Load()
	if qp == nil {
		if restarting && r.showDetached() {
			o.Sync([]win.CoverSpec{{Rect: r.LastFrame, Main: true, Show: true}})
		} else {
			o.Sync(nil)
		}
		return
	}
	q := *qp
	r.keeper.Engine(q)
	target := q
	if r.coverProgram != nil {
		p := r.coverProc.Load()
		if p == nil {
			o.Sync(nil)
			r.giveUpCover(o, now)
			return
		}
		target = *p
	}
	pid := target.PID
	if pid != r.watched {
		o.Watch(pid)
		r.watched = pid
	}
	wins, err := r.coverWindows(pid)
	if err != nil {
		return
	}
	var specs []win.CoverSpec
	id := QemuID{PID: target.PID, Created: target.Created}
	var mainCloaked, mainShown bool
	for _, h := range wins {
		g := win.GeometryOf(h)
		if !g.Exists {
			continue
		}
		spec := win.CoverSpec{Owner: h, Show: g.Visible && !g.Minimized && !g.Cloaked, Main: !r.coverToolbar(h)}
		if spec.Main {
			r.coverSeen = true
			mainCloaked = mainCloaked || g.Cloaked
			if spec.Show {
				mainShown = true
				if to, sized, move := r.FollowMain(id, g, now, restarting); move {
					win.MoveBootWindow(h, to, sized)
				}
			} else if g.Minimized {
				r.LastFrame = win.Rect{}
			}
			if r.FrameOwner == id {
				window := desktopWindow{h, pid}
				if previous := r.desktopWindow.Load(); previous == nil || *previous != window {
					r.desktopWindow.Store(&window)
				}
			}
			spec.Rect = g.Client
		} else {
			spec.Rect = g.Frame
		}
		specs = append(specs, spec)
	}
	if !mainShown {
		for i := range specs {
			specs[i].Show = false
		}
	}
	if restarting && !mainShown && !mainCloaked && r.showDetached() {
		specs = append(specs, win.CoverSpec{Rect: r.LastFrame, Main: true, Show: true})
	}
	o.Sync(specs)
	if !r.coverSeen {
		r.giveUpCover(o, now)
	}
	if r.released || o.Quitting() || r.QuitReq.Load() {
		return
	}
	var covered []uintptr
	for _, s := range specs {
		if s.Owner != 0 && o.CoverOf(s.Owner) != 0 {
			covered = append(covered, s.Owner)
		}
	}
	r.keeper.Track(target, slices.DeleteFunc(covered, o.GuestInputBlocked))
}

func (r *Runner) coverWait(now time.Time) bool {
	if r.coverProgram == nil || r.coverSeen || r.coverGaveUp || now.Sub(r.start) < WindowWait {
		return false
	}
	r.coverGaveUp = true
	return true
}

func (r *Runner) giveUpCover(o *win.Overlay, now time.Time) {
	if !r.coverWait(now) {
		return
	}
	r.Log.Warnf("实例 %d 的窗口程序在 %v 内没有出现窗口，这次没有开机遮罩（开机照常进行）", r.i, WindowWait)
	r.QuitReq.Store(true)
	r.keeper.Stop()
	o.Quit()
}

// FollowMain tracks the main window frame and places replacement windows after a bridge restart.
func (r *Runner) FollowMain(id QemuID, g win.Geometry, now time.Time, restarting bool) (to win.Rect, sized, move bool) {
	if restarting && r.FrameOwner != id && r.LastFrame.Width() > 0 && !r.LastMaximized {
		if r.place == nil || r.place.owner != id {
			r.place = NewBootPlace(id, r.LastFrame)
		}
		if to, sized, move = r.place.Next(now, g.Frame, r.WorkAreas()); !r.place.Done {
			return to, sized, move
		}
	}
	r.LastFrame, r.FrameOwner, r.LastMaximized = g.Frame, id, g.Maximized
	return win.Rect{}, false, false
}

func (r *Runner) paintDetached(c *win.Canvas) {
	r.paint(c, true)
	w, h := c.Size()
	header := int32(min(38, h))
	c.FillRect(win.Rect{Right: int32(w), Bottom: header}, 0x20212d)
	c.TextAligned(r.windowTitle, win.Rect{Left: 12, Right: int32(max(w-82, 12)), Bottom: header}, 14, 0xe8e8ec, false, true)
	c.Text("−     ×", win.Rect{Left: int32(max(w-76, 0)), Right: int32(w), Bottom: header}, 16, 0xe8e8ec, false)
}

func (r *Runner) release(o *win.Overlay) {
	r.released = true
	o.SetPassThrough(true)
	r.keeper.Release()
}

func (r *Runner) state(now time.Time) bootscreen.State {
	st := bootscreen.State{Progress: r.shownPct, Indeterminate: r.indet, Elapsed: now.Sub(r.start), Step: r.title, Note: r.note}
	if !r.doneAt.IsZero() {
		st.Done, st.DoneFor = true, now.Sub(r.doneAt)
	}
	return st
}

func (r *Runner) paint(c *win.Canvas, main bool) {
	w, h := c.Size()
	if !main {
		c.Fill(bootscreen.Background)
		return
	}
	if r.frame == nil || r.frame.Bounds().Dx() != w || r.frame.Bounds().Dy() != h {
		r.frame = image.NewRGBA(image.Rect(0, 0, w, h))
	}
	st := r.state(time.Now())
	labels := r.screen.Draw(r.frame, st)
	if !c.Image(r.frame) {
		c.Fill(bootscreen.Background)
	}
	for _, l := range labels {
		c.TextAligned(l.Text, win.Rect{Left: int32(l.X), Top: int32(l.Y), Right: int32(l.X + l.W), Bottom: int32(l.Y + l.H)}, l.Px, l.RGB, l.Bold, l.Left)
	}
}
