//go:build windows

package emu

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
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/i18n"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/theme"
	"modavd/internal/win"
)

func init() { overlayOS = winWindows{} }

// windowProgramWindows are the main windows of the manager's window program (fishtank.exe); a variable for the tests.
var windowProgramWindows = win.WindowProgramWindows

// overlayWindowWait: how long a start over the new engine's window program waits for its main window before it goes on
// without the cover (the boot does not depend on it). A variable for the tests.
var overlayWindowWait = 30 * time.Second

// winWindows is overlayWindows on the real windows.
type winWindows struct{}

func (winWindows) Windows(pid uint32) ([]uintptr, error)         { return win.EmulatorWindows(pid) }
func (winWindows) IsToolbar(h uintptr) bool                      { return win.IsEmulatorToolbar(h) }
func (winWindows) SetEnabled(h uintptr, on bool) bool            { return win.SetWindowEnabled(h, on) }
func (winWindows) Enabled(h uintptr) bool                        { return win.IsWindowEnabled(h) }
func (winWindows) Identity(h uintptr) (pid uint32, class string) { return win.WindowIdentity(h) }

// RunBootOverlay is `<exe> __bootoverlay <root> <i> <start pid> <start created> <round>` (see overlay.go), started by
// startBootOverlay: it covers the windows of instance i's qemu (the window program's for the new engine) until the
// instance is online, and returns the exit code.
// Its messages go to w (stderr: <root>\logs\modavd-bootoverlay.log).
func RunBootOverlay(args []string, w io.Writer) int {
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
	m := New(r, log)
	l, free, err := host.TryLock(m.lockPath(i, "overlay"))
	if err != nil {
		log.Errorf("实例 %d 开机遮罩的锁文件打不开: %v", i, err)
		return 1
	}
	if !free {
		return 0 // the overlay of this instance runs already
	}
	defer l.Unlock()
	return newOverlayRun(m, i, log, host.Process{PID: uint32(pid), Created: created}, args[4]).run()
}

// overlayRun is one overlay process.
type overlayRun struct {
	m      *Manager
	i      int
	log    *logx.Logger
	ops    overlayWindows
	watch  host.Process // the process that started it, waited for with a handle
	round  string
	screen bootscreen.Screen
	keeper *windowKeeper
	// what it looks at (the tests replace them): the qemu of the instance, and the guest's boot state
	find   func() (host.Process, bool, error)
	probe  func(ctx context.Context) (booted, answered bool)
	bootID func(ctx context.Context) string // the guest's boot_id ("" when it cannot be read)
	fixed  atomic.Pointer[overlayOut]       // tests: publish this instead of the machine's decision (pictures of a state)

	// the process whose windows the cover goes over: the engine's own qemu for the classic engine; the new engine's
	// window program, found through its record (coverProgram; nil: the engine's own)
	coverProgram func(q host.Process) (host.Process, bool)
	coverWindows func(pid uint32) ([]uintptr, error)
	coverToolbar func(h uintptr) bool
	// coverProc is the window program the poller last found (nil: none); read by the window thread, written by the
	// poller only, so the process and file reads behind it are never on the window thread.
	coverProc   atomic.Pointer[host.Process]
	coverSeen   bool // a main window of it was there once
	coverGaveUp bool // the missing window was given up on (one line, then the overlay ends)

	desktopForeground func(syscall.GUID) uintptr
	stillForeground   func(uintptr) bool

	start time.Time
	// the poller's last answer, read by the window thread
	out  atomic.Pointer[overlayOut]
	qemu atomic.Pointer[host.Process] // the qemu the windows belong to: published whole, so its identity is never half of one
	// an end was asked for (by the poller, a signal, a close): a latch the window thread looks at on every turn, and the
	// keeper looks at before every disable
	quitReq   atomic.Bool
	watchGone atomic.Bool // the process that started it has ended (a handle wait says so)

	// owned by the window thread
	released    bool // the windows were given back (ready, or the cap)
	ease        bootscreen.Ease
	lastEase    time.Time
	shownPct    float64
	indet       bool // no real percentage: the bar is indeterminate
	title       string
	note        string
	doneAt      time.Time // when the window thread first saw the instance ready (the eruption's clock)
	frame       *image.RGBA
	lastDraw    time.Time
	lastWindow  time.Time
	watched     uint32
	lastFrame   win.Rect // the main window's frame, the place a replacement window is given (restarting)
	frameOwner  qemuID   // the qemu whose window lastFrame is
	windowTitle string

	// lastMaximized: that window was maximized. Its frame is the display's work area plus the hidden borders: a
	// replacement keeps the place the emulator gives it rather than being stretched over the display.
	lastMaximized bool
	place         *bootPlace        // the placing of the replacement window, once one shows
	workAreas     func() []win.Rect // the displays' work areas (win.WorkAreas; tests replace it)
	desktopWindow atomic.Pointer[overlayDesktopWindow]
	desktopState  atomic.Pointer[overlayDesktopState]
}

type overlayDesktopWindow struct {
	handle uintptr
	pid    uint32
}

type overlayDesktopState struct {
	window     *overlayDesktopWindow
	foreground uintptr
}

// Desktop registration is a call to the Windows shell. Keep it off the
// overlay thread so a busy shell cannot hold up painting or QEMU's teardown.
func (r *overlayRun) trackDesktop(ctx context.Context) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var last *overlayDesktopWindow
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
			if out := r.out.Load(); out != nil && out.Restarting {
				r.desktopState.Store(&overlayDesktopState{window, r.desktopForeground(id)})
			} else {
				r.desktopState.Store(nil)
			}
		}
	}
}

func (r *overlayRun) showDetached() bool {
	state := r.desktopState.Load()
	return r.lastFrame.Width() > 0 && state != nil && state.window == r.desktopWindow.Load() &&
		r.stillForeground(state.foreground)
}

func newOverlayRun(m *Manager, i int, log *logx.Logger, watch host.Process, round string) *overlayRun {
	configured := ""
	if in, err := avd.Get(m.Root, i); err == nil {
		configured = in.Orientation()
	}
	mk, ok := m.readSetupMarker(i)
	portrait := bootOrientation(mk, ok, round, configured) == avd.OrientationPortrait
	r := &overlayRun{m: m, i: i, log: log, ops: overlayOS, watch: watch, round: round, screen: bootscreen.NewScreen(portrait),
		find:   func() (host.Process, bool, error) { return m.findQemu(i) },
		probe:  func(ctx context.Context) (bool, bool) { return m.bootProbe(ctx, i, 2*time.Second, false) },
		bootID: func(ctx context.Context) string { _, id, _ := m.guestBoot(ctx, i, false); return id }}
	r.workAreas = win.WorkAreas
	r.desktopForeground = win.DesktopForeground
	r.stillForeground = win.StillForeground
	r.coverWindows, r.coverToolbar = r.ops.Windows, r.ops.IsToolbar
	if kind, ok := instanceEngine(m.Root, i); ok && kind == engine.Next {
		// The new engine's qemu is headless: its window is the manager's window program, which may start after
		// this overlay. It is looked up by its record (verified like every other use of it) and its windows are
		// the window program's main windows (no side toolbar).
		r.coverProgram = func(q host.Process) (host.Process, bool) {
			p, ok := m.windowProgramOf(i, &q)
			return p, ok
		}
		r.coverWindows = func(pid uint32) ([]uintptr, error) { return windowProgramWindows(pid) }
		r.coverToolbar = func(uintptr) bool { return false }
	}
	if in, err := m.instance(i); err == nil {
		r.windowTitle = orText(in.Title, in.Name)
	}
	return r
}

// bootOrientation is the orientation this round boots in: the one its setup marker records when it names one, else the
// configured one. A title-bar rotation saves the next boot's orientation into the config, which a take-over of a running
// instance must not lay the boot screen out for.
func bootOrientation(mk setupMarker, ok bool, round, configured string) string {
	if ok && mk.Round == round && mk.Orientation != "" {
		return mk.Orientation
	}
	return configured
}

func (r *overlayRun) run() int {
	r.start = time.Now()
	r.lastEase = r.start
	om := newOverlayMachine(r.start)
	first := overlayOut{Stage: "launch", Percent: -1}
	r.out.Store(&first)
	me, _ := host.FindProcess(uint32(os.Getpid())) // zero when unreadable: the keeper then disables nothing
	// windows an overlay that is gone left disabled are given back before this one disables any
	if _, done := r.m.recoverOverlayMark(r.i, "", r.ops); !done {
		r.log.Warnf("实例 %d 上一个遮罩留下的窗口还没恢复完", r.i)
	}
	r.keeper = newWindowKeeper(r.m, r.i, r.ops, r.log, r.round, me, func(q host.Process) bool { return r.m.watchRunningFor(r.i, q) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var o *win.Overlay
	var oMu sync.Mutex
	// quit asks the loop to end: the latch (the window thread and the keeper look at it) first, then the message
	quit := func() {
		r.quitReq.Store(true)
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
			r.log.Infof("实例 %d 开机遮罩收到结束信号", r.i)
			quit()
		case <-ctx.Done():
		}
	}()
	go r.poll(ctx, om, quit)
	go r.trackDesktop(ctx)

	// whatever ends the loop (a panic included), the windows are given back and the mark is deleted
	defer r.keeper.Close("exit", 3*time.Second)
	err := win.RunOverlay(win.OverlayOptions{
		TickEvery: 33 * time.Millisecond,
		Tick:      r.tick,
		Wake: func(ov *win.Overlay) {
			oMu.Lock()
			o = ov
			oMu.Unlock()
			if r.quitReq.Load() { // an end was asked for before the loop began
				ov.Quit()
				return
			}
			r.maintain(ov, time.Now())
		},
		Paint:         r.paint,
		PaintDetached: r.paintDetached,
		// The emulator of this start was given the same saved theme (emulatorEnv); system follows Windows as it does.
		Palette: theme.Follow(theme.Preference(), time.Second, time.Now),
		OnClose: func(why string) {
			r.log.Infof("实例 %d 开机遮罩被要求结束（%s）", r.i, why)
			r.quitReq.Store(true)
			r.keeper.Close(why, time.Second) // the process may be ended right after the answer: the windows go back now
		},
		OnGDIFailure: r.gdiFailed,
	})
	cancel()
	if err != nil {
		r.log.Errorf("实例 %d 开机遮罩出错: %v", r.i, err)
		return 1
	}
	gdi, user := win.GUIObjects()
	r.log.Infof("实例 %d 开机遮罩结束，用了 %.1f 秒（结束时 GDI 对象 %d、USER 对象 %d）", r.i, time.Since(r.start).Seconds(), gdi, user)
	return 0
}

// gdiFailed writes down a drawing call of the overlay that failed (at most one of a kind a minute, win counts the rest):
// the evidence for a picture that went wrong on a machine we cannot reproduce it on (ModAVD/ModAVD#472).
func (r *overlayRun) gdiFailed(f win.GDIFailure) {
	code := "没有错误码"
	if f.Err != 0 {
		code = "错误码 " + strconv.FormatUint(uint64(f.Err), 10) + " " + f.Err.Error()
	}
	r.log.Warnf("实例 %d 开机遮罩绘制失败: %s（%s，%s），累计 %d 次，下一帧重画", r.i, f.Op, f.Detail, code, f.Count)
}

// overlaySnap is what the slow looks (adb) found out, read by the poller without waiting for them.
type overlaySnap struct {
	booted, answered atomic.Bool
	bootID           atomic.Pointer[string]
	stop             atomic.Bool // the poller has what it needed
}

func (s *overlaySnap) guestBootID() string {
	if p := s.bootID.Load(); p != nil {
		return *p
	}
	return ""
}

// probeLoop is the slow looking, on its own goroutine so that nothing the poller decides ever waits for adb: once a
// second, whether Android has booted (a getprop) and, from then on, the guest's boot_id (what bootSetupOf compares a
// record with).
func (r *overlayRun) probeLoop(ctx context.Context, s *overlaySnap) {
	for {
		if r.qemu.Load() != nil && !s.stop.Load() {
			pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			if !s.booted.Load() {
				b, a := r.probe(pctx)
				s.answered.Store(a)
				s.booted.Store(b)
			} else if id := r.bootID(pctx); id != "" {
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

// poll is the looking: every 100 ms what status would look at, the decision of the machine, published for the window
// thread. It also ends the overlay (quit) when the machine says so. It never waits for adb (probeLoop), for the other
// process's windows (windowKeeper) or for the process that started the overlay (a handle wait).
func (r *overlayRun) poll(ctx context.Context, om *overlayMachine, quit func()) {
	snap := &overlaySnap{}
	go r.probeLoop(ctx, snap)
	starter := make(chan struct{}, 1)
	go func() {
		r.watch.Wait(6 * time.Hour) // a handle to the process that started it: returns the moment it ends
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
			if p, ok, err := r.find(); err == nil {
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
		// the window program (the new engine's cover target), once a second: a process and file read, kept off the
		// window thread
		if r.coverProgram != nil && now.Sub(lastCover) >= time.Second {
			lastCover = now
			if p, ok := r.coverProgram(q); ok {
				pp := p
				r.coverProc.Store(&pp)
			} else {
				r.coverProc.Store(nil)
			}
		}
		startHeld := r.m.lockHeld(r.i, "start")
		booted := snap.booted.Load()
		in := overlayIn{Now: now, QemuFound: found, Answered: snap.answered.Load(), Booted: booted, StartHeld: startHeld,
			WatchAlive: !r.watchGone.Load(), Tracked: r.roundTracked()}
		if task, ok := r.m.readBridgeBoot(r.i); ok && task.Round == r.round {
			in.BridgeBoot = &task
		} else if bar, ok := r.m.readBootProgress(r.i); ok && bar.Round == r.round {
			in.Progress, in.ProgressStep = bar.Done, bar.Step
		}
		if found && booted {
			in.Setup = r.m.bootSetupOf(r.i, q, startHeld, now, snap.guestBootID, r.round)
		}
		out := om.Next(in)
		if f := r.fixed.Load(); f != nil {
			out = *f
			out.Decided = true
		}
		r.out.Store(&out)
		if out.Release && in.Setup.Ready {
			snap.stop.Store(true)
		}
		if out.Exit {
			r.log.Infof("实例 %d 开机遮罩该结束了: %s", r.i, out.Reason)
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

// roundTracked: this round's setup marker (written by the start before it started this overlay) or setup record is on disk.
func (r *overlayRun) roundTracked() bool {
	if mk, ok := r.m.readSetupMarker(r.i); ok && mk.Round == r.round {
		return true
	}
	rec, ok := r.m.readReady(r.i)
	return ok && rec.Round == r.round
}

// tick runs on the window thread about every 33 ms.
func (r *overlayRun) tick(o *win.Overlay) {
	if r.quitReq.Load() {
		o.Quit() // the latch: the request is not only a message
		return
	}
	now := time.Now()
	out := r.out.Load()
	if out == nil {
		return
	}
	if out.Decided {
		r.keeper.Decide()
	}
	if out.Release && !r.released {
		r.release(o)
	}
	if now.Sub(r.lastWindow) >= 100*time.Millisecond {
		r.maintain(o, now)
	}
	// the bar and the lines
	r.indet = out.Percent < 0
	if !r.indet {
		r.ease.Step(out.Percent, now.Sub(r.lastEase))
	}
	r.lastEase = now
	r.shownPct = r.ease.Value()
	r.title = overlayTitle(out.Stage)
	r.note = ""
	if out.Note != "" {
		r.note = overlayNote(out.Note)
	}
	if out.Done && r.doneAt.IsZero() {
		r.doneAt = now
	}
	if !r.doneAt.IsZero() { // the whole picture fades out at the end of the eruption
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

// maintain makes the covers fit the emulator's windows now and tells the keeper which windows have a cover.
func (r *overlayRun) maintain(o *win.Overlay, now time.Time) {
	r.lastWindow = now
	out := r.out.Load()
	restarting := out != nil && out.Restarting && !r.released
	qp := r.qemu.Load()
	if qp == nil {
		if restarting && r.showDetached() {
			o.Sync([]win.CoverSpec{{Rect: r.lastFrame, Main: true, Show: true}})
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
		o.Watch(pid) // its window events wake us at once: a move, a minimize, the boss key, the z-order
		r.watched = pid
	}
	wins, err := r.coverWindows(pid)
	if err != nil {
		return
	}
	var specs []win.CoverSpec
	id := qemuID{target.PID, target.Created}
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
				if to, sized, move := r.followMain(id, g, now, restarting); move {
					win.MoveBootWindow(h, to, sized)
				}
			} else if g.Minimized {
				r.lastFrame = win.Rect{}
			}
			if r.frameOwner == id {
				window := overlayDesktopWindow{h, pid}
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
		specs = append(specs, win.CoverSpec{Rect: r.lastFrame, Main: true, Show: true})
	}
	o.Sync(specs)
	if !r.coverSeen {
		r.giveUpCover(o, now)
	}
	if r.released || o.Quitting() || r.quitReq.Load() {
		return
	}
	// Covers first, then the windows stop taking input (the keeper does that, on its own goroutine): no moment in which
	// neither holds.
	var covered []uintptr
	for _, s := range specs {
		if s.Owner != 0 && o.CoverOf(s.Owner) != 0 {
			covered = append(covered, s.Owner)
		}
	}
	r.keeper.Track(target, slices.DeleteFunc(covered, o.GuestInputBlocked))
}

// coverWait: the covered process or its main window is not there (yet). After overlayWindowWait the cover is given up
// on: the boot goes on without it, as when the overlay cannot be started at all.
func (r *overlayRun) coverWait(now time.Time) bool {
	if r.coverProgram == nil || r.coverSeen || r.coverGaveUp || now.Sub(r.start) < overlayWindowWait {
		return false
	}
	r.coverGaveUp = true
	return true
}

// giveUpCover ends the overlay when coverWait says to, with one line: the boot does not depend on it.
func (r *overlayRun) giveUpCover(o *win.Overlay, now time.Time) {
	if !r.coverWait(now) {
		return
	}
	r.log.Warnf("实例 %d 的窗口程序在 %v 内没有出现窗口，这次没有开机遮罩（开机照常进行）", r.i, overlayWindowWait)
	r.quitReq.Store(true)
	r.keeper.Stop()
	o.Quit()
}

// followMain keeps lastFrame on the main window of qemu id, seen visible with geometry g. Restarting, a replacement
// window is first put where the old one was (overlay_place_windows.go): the move to make, if any, is returned, and
// lastFrame stays the old place until the placing is done. A replacement of a window that was minimized (no lastFrame)
// or maximized keeps the place the emulator gives it.
func (r *overlayRun) followMain(id qemuID, g win.Geometry, now time.Time, restarting bool) (to win.Rect, sized, move bool) {
	if restarting && r.frameOwner != id && r.lastFrame.Width() > 0 && !r.lastMaximized {
		if r.place == nil || r.place.owner != id {
			r.place = newBootPlace(id, r.lastFrame)
		}
		if to, sized, move = r.place.next(now, g.Frame, r.workAreas()); !r.place.done {
			return to, sized, move
		}
	}
	r.lastFrame, r.frameOwner, r.lastMaximized = g.Frame, id, g.Maximized
	return win.Rect{}, false, false
}

func (r *overlayRun) paintDetached(c *win.Canvas) {
	r.paint(c, true)
	w, h := c.Size()
	header := int32(min(38, h))
	c.FillRect(win.Rect{Right: int32(w), Bottom: header}, 0x20212d)
	c.TextAligned(r.windowTitle, win.Rect{Left: 12, Right: int32(max(w-82, 12)), Bottom: header}, 14, 0xe8e8ec, false, true)
	c.Text("−     ×", win.Rect{Left: int32(max(w-76, 0)), Right: int32(w), Bottom: header}, 16, 0xe8e8ec, false)
}

// release turns the covers into a layer the mouse goes through (the input is free at once, whatever the other process's
// windows do) and has the keeper give the windows back, in the background; the picture goes on being drawn (the cap's note).
func (r *overlayRun) release(o *win.Overlay) {
	r.released = true
	o.SetPassThrough(true)
	r.keeper.Release()
}

// state is what the picture shows at now.
func (r *overlayRun) state(now time.Time) bootscreen.State {
	st := bootscreen.State{Progress: r.shownPct, Indeterminate: r.indet, Elapsed: now.Sub(r.start), Step: r.title, Note: r.note}
	if !r.doneAt.IsZero() {
		st.Done, st.DoneFor = true, now.Sub(r.doneAt)
	}
	return st
}

// paint draws one frame of a cover (window thread).
func (r *overlayRun) paint(c *win.Canvas, main bool) {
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
		// the picture did not go on (win reported why): the background, not what the last frame left (ModAVD/ModAVD#472)
		c.Fill(bootscreen.Background)
	}
	for _, l := range labels {
		c.TextAligned(l.Text, win.Rect{Left: int32(l.X), Top: int32(l.Y), Right: int32(l.X + l.W), Bottom: int32(l.Y + l.H)}, l.Px, l.RGB, l.Bold, l.Left)
	}
}
