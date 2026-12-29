package shutdown

import (
	"context"
	"fmt"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/diag"
	"modavd/internal/emu/disk"
	"modavd/internal/errs"
	"modavd/internal/logx"
)

// LaunchingKillTimeout is the console kill's share (sending it + the exit wait) on the launching path after elapsed
// since the first look: what Budget leaves after elapsed and the terminate wait, at most the console path's own
// ConsoleKillTimeout + CloseTimeout, at least the ConsoleKillTimeout the command itself may take (only a
// startingQemuWait raised past 20 s could exceed the budget then).
func LaunchingKillTimeout(elapsed time.Duration) time.Duration {
	return min(max(Budget-ForceKillWait-elapsed, ConsoleKillTimeout), ConsoleKillTimeout+CloseTimeout)
}

// GracefulWindow is how long Android may take to shut down when the shutdown command goes out elapsed after the
// first look: until GracefulDeadline, which leaves the fallback its share of Budget (see FallbackKillTimeout).
func GracefulWindow(elapsed time.Duration) time.Duration {
	return max(GracefulDeadline-elapsed, 0)
}

// FallbackKillTimeout is the console kill's share (sending it + the exit wait) on the fallback after a failed graceful
// shutdown, elapsed after the first look: what Budget leaves after elapsed and the terminate wait, so a sync that
// failed at once (adbd already gone, ModAVD/ModAVD#88) leaves it more. At least FallbackKillMin (it falls back at
// GracefulDeadline, and the sync takes at most FallbackSyncTimeout), at most FallbackKillMax (a graceful shutdown that
// failed early).
func FallbackKillTimeout(elapsed time.Duration) time.Duration {
	return min(max(Budget-FallbackForceKillWait-elapsed, FallbackKillMin), FallbackKillMax)
}

// stopOps are the side effects of a stop, separated so the path selection can be tested without an emulator.
type Ops struct {
	Trace *diag.ShutdownTrace
	// VerifiedStop owns the entire shutdown, including an in-progress
	// launch. Never follow it with an unverified console or process kill.
	VerifiedStop func(force bool, deadline time.Time) (string, bool, error)
	// prepare makes the private adb server usable for this instance (adb.Client.PrepareForClose): what the server had
	// of it (StopResult.AdbState), and "" when it is usable, else why not.
	Prepare func() (state, problem string)
	// beforeShutdown records what a later look at the instance needs (ModAVD/ModAVD#89, stop_record.go: whether a game
	// is downloading, the guest kernel log) within budget; best effort, never fails. nil: nothing to record.
	BeforeShutdown func(budget time.Duration)
	// home sends an app in the foreground home within timeout (guestHomeCommand): sent, and adb's output when the
	// command failed ("" when it ran).
	Home func(timeout time.Duration) (bool, string)
	// releaseDownloadDisk is optional, only after HOME and only ahead of the normal shutdown sync.
	ReleaseDownloadDisk func(timeout time.Duration)
	// graceful asks Android to shut down and waits up to window for qemu to exit by itself; "" when it did, else why
	// not.
	Graceful func(window time.Duration) string
	// sync runs `sync` in the guest within timeout; ok and adb's output.
	Sync func(timeout time.Duration) (bool, string)
	// consoleKill sends the console kill and waits for qemu to exit, both within timeout.
	ConsoleKill func(timeout time.Duration) error
	Alive       func() bool
	// Direct finds the way to the guest that does not need adb (internal/guestctl); nil, or a nil result, without one.
	Direct func() *Direct
	// OnCrash is told that system_server ended during a graceful shutdown.
	OnCrash func()
	// forceKill terminates qemu (and its children) and waits up to wait for it to be gone (qemuKill.run). nil when it
	// is gone, and also when it was terminated but is still exiting after the wait (a warning then); an error only when
	// Windows refuses to end it at all (see qemuNotEnded), errs.Canceled when the wait was canceled.
	ForceKill func(wait time.Duration) error
	// refused: the guest answered adb at some point of this stop, but only to refuse it.
	refused bool
	// accepted: Android took a shutdown the direct way.
	accepted bool
}

// noteRefusals remembers whether the guest refuses adb, whichever step hears of it: the last one may be cut short.
func (ops *Ops) noteRefusals() {
	note := func(output string) {
		ops.refused = ops.refused || strings.Contains(strings.ToLower(output), "device unauthorized")
	}
	home, sync, graceful := ops.Home, ops.Sync, ops.Graceful
	ops.Home = func(timeout time.Duration) (bool, string) {
		sent, failure := home(timeout)
		note(failure)
		return sent, failure
	}
	ops.Sync = func(timeout time.Duration) (bool, string) {
		ok, output := sync(timeout)
		if !ok {
			note(output)
		}
		return ok, output
	}
	ops.Graceful = func(window time.Duration) string {
		reason := graceful(window)
		note(reason)
		return reason
	}
}

// Direct are requests to the guest that do not go through adb. Home and Sync are like those of Ops.
type Direct struct {
	Home func(timeout time.Duration) (bool, string)
	Sync func(timeout time.Duration) (bool, string)
	// Shutdown has Android begin to power off; "" when it has, else why not.
	Shutdown func(timeout time.Duration) string
	WaitExit func(d time.Duration)
	// Crashed: system_server ended before it had handed the shutdown over to init. Asked once, after the exit.
	Crashed func() bool
	Close   func()
}

// directMinLeft is the least that must be left of a step's time to try it the second way: both ways share that time, so
// that Android keeps its part of Budget.
const directMinLeft = 200 * time.Millisecond

// useDirect puts the direct way in front of adb, which stays behind it. problem is why adb is of no use, or "".
func (ops *Ops) useDirect(log *logx.Logger, i int, problem string, d *Direct) {
	adbHome, adbSync, adbGraceful := ops.Home, ops.Sync, ops.Graceful
	ops.Home = func(timeout time.Duration) (bool, string) {
		// adb first: its script also looks for the download disk.
		started := time.Now()
		if problem == "" {
			sent, failure := adbHome(timeout)
			if failure == "" || timeout-time.Since(started) < directMinLeft {
				return sent, failure
			}
		}
		return d.Home(timeout - time.Since(started))
	}
	ops.Sync = func(timeout time.Duration) (bool, string) {
		started := time.Now()
		ok, output := d.Sync(timeout)
		left := timeout - time.Since(started)
		if ok || problem != "" || left < directMinLeft {
			return ok, output
		}
		return adbSync(left)
	}
	ops.Graceful = func(window time.Duration) string {
		started := time.Now()
		ops.Trace.Mark("control", "send")
		failure := d.Shutdown(min(window, DirectShutdownTimeout))
		if failure == "" {
			ops.accepted = true
			ops.Trace.Mark("control", "return state=accepted")
			d.WaitExit(max(window-time.Since(started), 0))
			if ops.Alive() {
				return fmt.Sprintf("%.0f 秒内没有自己退出", window.Seconds())
			}
			if d.Crashed() && ops.OnCrash != nil {
				ops.Trace.Mark("control", "system-server-crashed")
				ops.OnCrash()
				log.Warnf("ModAVD 实例 %d 关机时安卓的系统进程崩溃了。数据盘已正常关闭，但系统最后要保存的内容可能不完整", i)
			}
			return ""
		}
		ops.Trace.Mark("control", "return state=failed")
		left := window - time.Since(started)
		if problem != "" || left <= 0 {
			return failure
		}
		log.Infof("ModAVD 实例 %d 不经 adb 的关机没有开始（%s），改走 adb", i, failure)
		return adbGraceful(left)
	}
}

// gracefulSteps are the side effects of gracefulShutdown, separated for tests: the shutdown command and the probe
// (guestShutdownProbe), each an adb shell within timeout; alive and waitExit (up to d) on qemu.
type Guest struct {
	Trace    *diag.ShutdownTrace
	Shutdown func(timeout time.Duration) adb.Result
	Probe    func(timeout time.Duration) adb.Result
	Alive    func() bool
	WaitExit func(d time.Duration)
}

// gracefulShutdown asks Android to shut down (guestShutdownCommand) and waits up to window, from the command on, for
// qemu to exit by itself; "" when it did, else why not (stopOps.graceful).
//
// The command waits for the device to go off: adb loses adbd on the way (exit 255, about 2.4 s after it), or it runs
// all of window while the framework takes its time, so its exit code says nothing about the shutdown by itself and
// only qemu's exit counts. It can come back with 0 while qemu still runs: svc returns by itself with a usage text or an
// unknown subcommand (no shutdown under way, and waiting would only use up the budget), but it has also come back with
// 0 while Android was in its low-level shutdown with adbd already gone (ModAVD/ModAVD#291; why is not known, so
// nothing here depends on the reason). And it can come back with anything else, and at once, without a shutdown
// (ModAVD/ModAVD#320: sent within a second of the guardian restarting zygote after the guest rebooted itself, svc is
// killed, rc 137). So whatever it came back with, it looks once more, within ProbeTimeout: only a guest that
// still answers normally (the probe runs to its end) and shows neither shutdown property has not begun to shut down.
// Everything else counts as a shutdown under way and waits for qemu as usual: a property set, and also an adb that
// fails or a probe cut short (offline, device not found, closed, a timeout), because adbd going away right after the
// command is what a shutdown does. A guest that has not begun gets the command again after p.ResendGap, at most
// p.Resends times (a command that arrives while a shutdown runs is ignored by Android, so one that is only late
// to show its properties does no harm); when that is used up, or the window has no room left for another round, the
// fallback starts at once. A guest that hangs instead costs the rest of the window, as a command that runs all of it
// does. The probes and the pauses count against window.
func (p Policy) Graceful(log *logx.Logger, i int, window time.Duration, s Guest) string {
	started := time.Now()
	var res adb.Result
	var ran, timeout time.Duration
	for sent := 1; ; sent++ {
		timeout = window - time.Since(started)
		if timeout <= 0 {
			break // adb would use its default timeout, spending the fallback's budget
		}
		sentAt := time.Now()
		if s.Trace != nil {
			s.Trace.Mark("svc", fmt.Sprintf("send attempt=%d", sent))
		}
		res = s.Shutdown(timeout)
		ran = time.Since(sentAt)
		if s.Trace != nil {
			s.Trace.Mark("svc", fmt.Sprintf("return attempt=%d rc=%d", sent, res.Code))
		}
		left := window - time.Since(started)
		if left <= 0 || !s.Alive() {
			break
		}
		// Whatever the command came back with, look at the guest: only one that answers normally and shows neither
		// property has not begun to shut down.
		probe := s.Probe(min(ProbeTimeout, left))
		sign := ShutdownSign(probe)
		if s.Trace != nil {
			s.Trace.Probe(sign, probe.Code)
		}
		if sign != "" || !s.Alive() {
			if res.Code == 0 {
				log.Infof("ModAVD 实例 %d 的关机命令返回了 0，看来安卓已经在关机（%s），照常等模拟器自己退出", i, contract.OrText(sign, "模拟器已退出"))
			}
			break
		}
		// The guest took no notice of the command (ModAVD/ModAVD#320: sent while the guardian restarts zygote after a
		// reboot of the guest, svc was killed within 0.2 s and nothing came of it, and waiting for the whole window only
		// ended in the kill). Send it again after a pause, a few times at most, all inside the same window.
		if sent > p.Resends || window-time.Since(started) <= p.ResendGap {
			// with the probe's own output: an empty property may also be one the shell cannot read
			reason := fmt.Sprintf("关机命令自己返回了，客体照常应答、没有关机的迹象，安卓没有开始关机: %s；查关机状态: %s",
				res.Out, strings.Join(contract.OutputLines(probe.Out), " "))
			if sent > 1 {
				reason += fmt.Sprintf("；关机命令一共发了 %d 次", sent)
			}
			return reason
		}
		log.Infof("ModAVD 实例 %d 的关机命令返回码 %d，但客体照常应答、没有关机的迹象，%.0f 秒后再发一次关机命令", i, res.Code,
			p.ResendGap.Seconds())
		s.WaitExit(p.ResendGap)
		if !s.Alive() {
			break
		}
		// The pause may have taken longer than it was given. adb.Client takes a limit of 0 or less for "use the default"
		// (20 s), so a command sent with nothing left of the window would eat the time of the sync and the console kill
		// after it: only a window that still has room for the command and the look at the guest gets another one.
		if window-time.Since(started) < p.ResendMinLeft {
			break
		}
	}
	if remaining := window - time.Since(started); remaining > 0 {
		s.WaitExit(remaining)
	}
	if s.Alive() {
		// one that failed before the window was over says why; one that ran all of it only timed out
		if res.Code != 0 && res.Out != "" && ran < timeout {
			return fmt.Sprintf("%.0f 秒内没有自己退出；关机命令返回码 %d: %s", window.Seconds(), res.Code, res.Out)
		}
		return fmt.Sprintf("%.0f 秒内没有自己退出", window.Seconds())
	}
	return ""
}

// ShutdownSign reads guestShutdownProbe's result: "" when the guest answered normally (adb succeeded, the shell printed
// both properties and its last line) and neither property is set; else what says Android is shutting down: the
// property, or why the guest did not answer normally (adbd going away is part of a shutdown).
func ShutdownSign(res adb.Result) string {
	if res.Code != 0 {
		return fmt.Sprintf("查关机状态时 adb 返回码 %d: %s", res.Code, res.Out)
	}
	var req, ctl string
	var haveReq, haveCtl, end bool
	for _, line := range contract.OutputLines(res.Out) {
		line = strings.TrimSpace(line)
		switch {
		case line == ProbeEnd:
			end = true
		case strings.HasPrefix(line, "req="):
			req, haveReq = strings.TrimPrefix(line, "req="), true
		case strings.HasPrefix(line, "ctl="):
			ctl, haveCtl = strings.TrimPrefix(line, "ctl="), true
		}
	}
	switch {
	case !haveReq || !haveCtl || !end:
		return fmt.Sprintf("查关机状态的命令没有跑完: %s", res.Out)
	case req != "":
		return "sys.shutdown.requested=" + req
	case ctl != "":
		return "sys.powerctl=" + ctl
	}
	return ""
}

// runStop picks the path like AUTO-MAS _close and returns StopResult.Method and Synced; started is the first look for
// qemu, which the graceful path's time limits count from. A cancel never escalates: at every step that would end qemu
// harder it returns errs.Canceled instead (the instance may still be shutting down). When Windows refuses even the
// terminate, the forceKill error is returned: AUTO-MAS's close raises then too (psutil.AccessDenied out of
// kill_process_tree), and a success would report a qemu that keeps running as stopped.
func (p Policy) Run(ctx context.Context, log *logx.Logger, i int, force bool, started time.Time, ops Ops) (string, bool, error) {
	// Starting the private server and registering the instance count against the budget too: when that fails
	// there is neither a graceful shutdown nor a sync, only the console.
	// The direct way is looked for meanwhile, so that it takes no time of its own.
	found := make(chan *Direct, 1)
	if ops.Direct != nil {
		go func() { found <- ops.Direct() }()
	} else {
		found <- nil
	}
	ops.Trace.Mark("private-adb", "start")
	_, problem := ops.Prepare()
	if problem == "" {
		ops.Trace.Mark("private-adb", "return state=ready")
	} else {
		ops.Trace.Mark("private-adb", "return state=unavailable")
	}

	ops.noteRefusals()
	if d := <-found; d != nil {
		defer d.Close()
		ops.useDirect(log, i, problem, d)
		if problem != "" {
			log.Infof("ModAVD 实例 %d 私有 adb 用不了（%s），不经 adb 关机", i, problem)
			problem = ""
			// These need adb.
			ops.BeforeShutdown, ops.ReleaseDownloadDisk = nil, nil
		}
	}

	if force {
		ops.Trace.Mark("fallback", "start path=force")
		synced := syncBeforeKill(log, i, problem, SyncTimeout, ops.Sync)
		if err := stopCanceled(ctx, i); err != nil {
			return "force", synced, err
		}
		if err := ops.ForceKill(ForceKillWait); err != nil {
			return "force", synced, err
		}
		log.Infof("ModAVD 实例 %d 已强制关闭", i)
		return "force", synced, nil
	}

	if problem != "" {
		log.Warnf("ModAVD 实例 %d 私有 adb 用不了，不能正常关机也不能 sync，直接用控制台关: %s", i, problem)
		ops.Trace.Mark("fallback", "start path=no-adb")
		return endQemu(ctx, log, i, "console_kill", false, ConsoleKillTimeout+CloseTimeout, ForceKillWait, ops)
	}
	// While the game is still in front and its downloader still runs; within a budget that leaves Android's window its
	// worst-case minimum (stop_record.go). Only a cancel stops the shutdown here.
	if err := diag.BeforeShutdown(ctx, log, i, time.Since(started), ops.BeforeShutdown); err != nil {
		return "graceful", false, err
	}
	// The foreground app goes home first and gets p.HomeWait; the sync below takes what it wrote along (see the header
	// comment). A failure is only a warning.
	if err := p.sendHome(ctx, log, i, ops.Home); err != nil {
		return "graceful", false, err
	}
	// A download disk can hold /data busy through shutdown. Only spend spare
	// time on it, leaving the full sync timeout and Android's minimum window.
	left := GracefulWindow(time.Since(started))
	if deadline, ok := ctx.Deadline(); ok {
		left = min(left, time.Until(deadline))
	}
	if ops.ReleaseDownloadDisk != nil && ctx.Err() == nil &&
		left >= disk.DownloadDiskReleaseTimeout+ShutdownSyncTimeout+diag.GracefulWindowMin {
		ops.ReleaseDownloadDisk(disk.DownloadDiskReleaseTimeout)
	}
	// Before the shutdown command, while adbd surely answers (see the header comment). A failure is only a warning.
	presynced := syncBeforeShutdown(log, i, ops.Sync)
	if err := stopCanceled(ctx, i); err != nil {
		return "graceful", false, err
	}
	reason := ops.Graceful(GracefulWindow(time.Since(started)))
	if reason == "" {
		log.Infof("ModAVD 实例 %d 正常关机完成（%.1f s）", i, time.Since(started).Seconds())
		return "graceful", true, nil
	}
	if err := stopCanceled(ctx, i); err != nil {
		return "graceful", false, err
	}
	log.Warnf("ModAVD 实例 %d 正常关机没成（%s），退回 sync + 控制台 kill", i, reason)
	ops.Trace.Mark("fallback", "start path=graceful-failed")
	synced := syncBeforeKill(log, i, "", FallbackSyncTimeout, ops.Sync)
	if ops.refused && !ops.accepted && !presynced && !synced && !p.EndRefused {
		// Android runs and refuses adb, and does not answer without it either: neither the shutdown nor a sync can reach
		// it, so the console kill would cut the power under it (ModAVD/ModAVD#990). Only force does that.
		ops.Trace.Mark("fallback", "return reason=adb-refused")
		return "graceful", false, adbRefusedError(i)
	}
	return endQemu(ctx, log, i, "sync_kill", presynced || synced, FallbackKillTimeout(time.Since(started)),
		FallbackForceKillWait, ops)
}

// sendHome sends an app in the foreground home and waits p.HomeWait for it; nothing when the home screen is in front.
// errs.Canceled when the wait is canceled.
func (p Policy) sendHome(ctx context.Context, log *logx.Logger, i int, home func(time.Duration) (bool, string)) error {
	sent, failure := home(HomeTimeout)
	if failure != "" {
		log.Warnf("ModAVD 实例 %d 关机前按 HOME 失败，照常关机: %s", i, failure)
		return nil
	}
	if !sent {
		return nil
	}
	log.Infof("ModAVD 实例 %d 前台的应用已退到后台，等 %.0f 秒让它保存再关机", i, p.HomeWait.Seconds())
	select {
	case <-ctx.Done():
		return stopCanceled(ctx, i)
	case <-time.After(p.HomeWait):
		return nil
	}
}

// syncBeforeShutdown: `sync` right before the shutdown command, so what the guest wrote until then reaches the
// virtual disk even when the shutdown then runs past its time and qemu has to be ended. Whether it did.
func syncBeforeShutdown(log *logx.Logger, i int, sync func(time.Duration) (bool, string)) bool {
	started := time.Now()
	ok, output := sync(ShutdownSyncTimeout)
	if ok {
		log.Debugf("ModAVD 实例 %d 发关机命令前 sync 完成（%.0f ms）", i, float64(time.Since(started).Microseconds())/1000)
	} else {
		log.Warnf("ModAVD 实例 %d 发关机命令前 sync 失败，照常关机: %s", i, output)
	}
	return ok
}

// runLaunchingStop ends a qemu that appeared while Stop waited for a start that had not launched it yet: straight to
// the console kill within killTimeout, then the terminate (see the header comment). Method launching_kill (its own
// name, not console_kill: that one means the private adb of a booted guest was unusable and data may be lost; here
// there is no guest data yet), never synced.
func RunLaunching(ctx context.Context, log *logx.Logger, i int, killTimeout time.Duration, ops Ops) (string, bool, error) {
	log.Infof("ModAVD 实例 %d 的模拟器刚起来，安卓还没开机，不做正常关机和 sync，直接从控制台关", i)
	ops.Trace.Mark("fallback", "start path=launching")
	return endQemu(ctx, log, i, "launching_kill", false, killTimeout, ForceKillWait, ops)
}

// endQemu is the end of every path but force: the console kill (sending it and the exit wait within killTimeout),
// then, when qemu still runs, the terminate with forceWait, which appends "+terminate" to method.
func endQemu(ctx context.Context, log *logx.Logger, i int, method string, synced bool, killTimeout, forceWait time.Duration,
	ops Ops) (string, bool, error) {
	if err := stopCanceled(ctx, i); err != nil {
		return method, synced, err
	}
	ops.Trace.Mark("console", "start")
	if err := ops.ConsoleKill(killTimeout); err != nil {
		log.Warnf("实例 %d 控制台 kill 失败，改为强制结束: %v", i, err)
	}
	ops.Trace.Mark("console", "return")
	if ops.Alive() {
		if err := stopCanceled(ctx, i); err != nil {
			return method, synced, err
		}
		log.Warnf("ModAVD 实例 %d 未在 %.0f 秒内退出，强制结束", i, killTimeout.Seconds())
		method += "+terminate"
		ops.Trace.Mark("terminate", "start")
		if err := ops.ForceKill(forceWait); err != nil {
			return method, synced, err
		}
	}
	log.Infof("ModAVD 实例 %d 已关闭", i)
	return method, synced, nil
}

// adbRefusedError: the shutdown stopped short of ending a running Android that refuses adb.
func adbRefusedError(i int) error {
	return errs.Wrap(errs.Timeout, contract.ErrADBRefused, fmt.Sprintf("实例 %d 的安卓拒绝管理器连接，没法正常关机，也没法先保存数据，所以没有关", i)).
		WithAdvice("请在模拟器窗口的「允许 USB 调试吗？」里点「允许」，再关机；也可以在安卓里关机。强制关机会丢失还没保存的数据")
}

// syncBeforeKill: `sync` before a console kill / terminate, so the guest page cache reaches the virtual disk. A
// failure is only a warning. problem != "" means the private adb is unusable (then it is the failure).
func syncBeforeKill(log *logx.Logger, i int, problem string, timeout time.Duration, sync func(time.Duration) (bool, string)) bool {
	started := time.Now()
	ok, output := false, problem
	if problem == "" {
		ok, output = sync(timeout)
	}
	if ok {
		log.Infof("ModAVD 实例 %d 关机前 sync 完成（%.0f ms）", i, float64(time.Since(started).Microseconds())/1000)
	} else {
		log.Warnf("ModAVD 实例 %d 关机前 sync 失败，照常关机: %s", i, output)
	}
	return ok
}

func stopCanceled(ctx context.Context, i int) error {
	return contract.StopCanceled(ctx, i)
}
