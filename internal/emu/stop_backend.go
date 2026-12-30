package emu

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/shutdown"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestctl"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// stopOpsFor are the real side effects on qemu process p of instance i.
func (m *Manager) stopOpsFor(ctx context.Context, i int, p host.Process) shutdown.Ops {
	if engine.Next.Runtime().Process == engine.DarwinNextProcess {
		return shutdown.Ops{VerifiedStop: func(force bool, deadline time.Time) (string, bool, error) {
			return m.stopMacNext(ctx, i, p, force, deadline)
		}}
	}
	kind, _ := engine.Of(m.Root.InstanceMeta(i))
	packaged := kind.Runtime().Launch == engine.LaunchPackage
	ports := m.Root.Ports()
	console, serial := ports.Console(i), ports.Serial(i)
	homeScript := guestHomeScript
	if packaged {
		// The running engine names its ports in its runtime file; the plan may have changed since.
		if rt, ok := adb.NextRuntimeOf(m.Root, p, i); ok && rt.Console > 0 {
			console, serial = rt.Console, fmt.Sprintf("emulator-%d", rt.Console)
		}
	}
	closeRun := func(timeout time.Duration, args ...string) adb.Result {
		return m.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: timeout, Reregister: false, TotalTimeout: true}, args...)
	}
	trace, _ := ctx.Value(shutdownTraceKey{}).(*shutdownTrace)
	alive := func() bool {
		live := p.Alive()
		if !live {
			trace.ObserveExit()
		}
		return live
	}
	waitExit := func(d time.Duration) bool {
		exited := waitQemuExit(ctx, p, d)
		if exited {
			trace.ObserveExit()
		}
		return exited
	}
	var hasDownloadDisk bool
	ops := shutdown.Ops{
		Prepare: func() (string, string) { return m.ADB.PrepareForClose(ctx, console, adbServerStartOnClose) },
		Home: func(timeout time.Duration) (bool, string) {
			trace.Mark("home", "send")
			res := closeRun(timeout, "shell", homeScript)
			if trace != nil {
				trace.Mark("home", fmt.Sprintf("return rc=%d", res.Code))
			}
			if res.Code != 0 {
				return false, fmt.Sprintf("返回码 %d: %s", res.Code, res.Out)
			}
			lines := outputLines(strings.TrimSpace(res.Out))
			hasDownloadDisk = slices.Contains(lines, "dldisk")
			return slices.Contains(lines, "app"), ""
		},
		Graceful: func(window time.Duration) string {
			return shutdownPolicy().Graceful(m.Log, i, window, shutdown.Guest{
				Trace:    trace,
				Shutdown: func(timeout time.Duration) adb.Result { return closeRun(timeout, "shell", guestShutdownCommand) },
				Probe:    func(timeout time.Duration) adb.Result { return closeRun(timeout, "shell", guestShutdownProbe) },
				Alive:    alive,
				WaitExit: func(d time.Duration) { waitExit(d) },
			})
		},
		Sync: func(timeout time.Duration) (bool, string) {
			res := trace.RunSync(func() adb.Result { return closeRun(timeout, "shell", "sync") })
			return res.Code == 0, res.Out
		},
		ConsoleKill: func(timeout time.Duration) error {
			started := time.Now()
			if _, err := adb.Console(ctx, console, "kill", min(consoleKillTimeout, timeout)); err != nil {
				if !packaged {
					return err
				}
				// The new engine can reply "KO: Deadline Exceeded" while exiting normally.
				m.Log.Debugf("实例 %d 控制台 kill 的回复（不代表关机结果）: %v", i, err)
			}
			if remaining := timeout - time.Since(started); remaining > 0 {
				waitExit(remaining)
			}
			return nil
		},
		Alive: alive,
		Direct: func() *shutdown.Direct {
			if !packaged {
				return nil
			}
			return m.directStop(ctx, i, waitExit)
		},
		ForceKill: func(wait time.Duration) error {
			return qemuKill{
				alive:    alive,
				kill:     func() error { return host.KillTree(p) },
				waitExit: waitExit,
				refused:  func() bool { return terminateRefused(p) },
			}.run(ctx, m.Log, i, p.PID, wait)
		},
	}
	if !packaged {
		ops.BeforeShutdown = func(budget time.Duration) {
			m.recordBeforeShutdown(i, budget, func(command string, timeout time.Duration) adb.Result {
				return closeRun(timeout, "shell", command)
			}, time.Now)
		}
	}
	// Both engines: the download disk can hold /data busy through shutdown. The release also ends the game that
	// occupies it (the script's force-stop) while Android is not yet shutting down.
	ops.ReleaseDownloadDisk = func(timeout time.Duration) {
		if !hasDownloadDisk || !root.CurrentPlatform().Windows() {
			return
		}
		if command := downloadDiskReleaseCommand(); command != "" {
			if res := closeRun(timeout, "shell", command); res.Code != 0 {
				m.Log.Debugf("modavd-dldisk.sh release (mas_%d): rc=%d", i, res.Code)
			}
		}
	}
	return ops
}

// directProbe is how long the guest may take to answer at all. It looks for a client five times a second.
const directProbe = 1500 * time.Millisecond

// directProbeShared is the same where a question about the state (guestState) can be ahead of this one: the guest answers
// it to the end, also when nobody waits for the answer any more. A guest that seems to have no channel although adb does
// not reach it loses its power without a sync.
const directProbeShared = 2 * directProbe

// directStop is the way to instance i's guest without adb, nil when nothing answers there: an instance started by an
// older version, one without KernelSU, or a guest that is not up yet. The connection ends with ctx or qemu.
func (m *Manager) directStop(ctx context.Context, i int, waitExit func(time.Duration) bool) *shutdown.Direct {
	probe := directProbe
	if in, err := m.instance(i); err == nil && answersWithoutADB(in, m.Root.InstanceMeta(i)) {
		probe = directProbeShared
	}
	c, err := guestctl.Dial(ctx, guestctl.Find(m.Root.Dir, i))
	if err == nil {
		if _, err = c.Call(ctx, guestctl.Status, probe); err != nil {
			c.Close()
		}
	}
	if err != nil {
		m.Log.Debugf("实例 %d 没有不经 adb 的关机通道: %v", i, err)
		return nil
	}
	return &shutdown.Direct{
		Home: func(timeout time.Duration) (bool, string) {
			r, err := c.Call(ctx, guestctl.Home, timeout)
			if err != nil {
				return false, err.Error()
			}
			return r["home"] == "app", ""
		},
		Sync: func(timeout time.Duration) (bool, string) {
			if _, err := c.Call(ctx, guestctl.Sync, timeout); err != nil {
				return false, err.Error()
			}
			return true, ""
		},
		Shutdown: func(timeout time.Duration) string {
			r, err := c.Shutdown(ctx, timeout)
			if err != nil {
				return err.Error()
			}
			m.Log.Debugf("实例 %d 的安卓开始关机（%s）", i, r["via"])
			if r["framework"] == "silent" {
				m.Log.Warnf("ModAVD 实例 %d 的安卓系统没有及时响应关机，已直接关闭。数据盘会正常关闭，但应用最后的更改可能没有保存", i)
			}
			return ""
		},
		WaitExit: func(d time.Duration) { waitExit(d) },
		Crashed:  c.Crashed,
		Close:    c.Close,
	}
}

// qemuKill are the side effects of AUTO-MAS _force_kill on one qemu, separated for tests: alive (Process.Alive), kill
// (host.KillTree), waitExit (waitQemuExit) and refused (terminateRefused).
type qemuKill struct {
	alive    func() bool
	kill     func() error
	waitExit func(time.Duration) bool
	refused  func() bool
}

// run is AUTO-MAS _force_kill on qemu pid of instance i: terminate it and its children, wait up to wait for it to
// exit, and succeed unless Windows demonstrably refuses to end it.
//
// Like _force_kill, which swallows psutil.TimeoutExpired and reports OFFLINE, a terminated qemu that is still exiting
// after the wait is a success (with a warning): Windows ends a process only once all its threads have left the
// kernel, and a WHPX qemu releasing gigabytes of guest memory can take longer than the 2-5 s waits. restart waits for
// the exit itself before it boots again (cli waitQemuGone), stop --all only reports.
//
// A kill error is not a refusal by itself. After the console kill qemu is often already exiting, and TerminateProcess
// then answers access denied (STATUS_PROCESS_IS_TERMINATING) on a handle that has the right to terminate; psutil's
// proc_kill swallows exactly that error, so AUTO-MAS never sees it. Only when qemu still runs after the wait and
// Windows will not even open it for terminating (a qemu started elevated, e.g. by AUTO-MAS running as administrator,
// while modavd is not; psutil raises AccessDenied there) is it errs.Internal with the administrator hint.
func (q qemuKill) run(ctx context.Context, log *logx.Logger, i int, pid uint32, wait time.Duration) error {
	if !q.alive() {
		return nil
	}
	killErr := q.kill()
	// Still wait after a refused kill: an earlier console kill may be ending it.
	if q.waitExit(wait) {
		return nil
	}
	if err := contract.StopCanceled(ctx, i); err != nil {
		return err
	}
	if killErr != nil {
		if q.refused() {
			if !q.alive() {
				return nil // it got there meanwhile
			}
			return qemuNotEnded(i, pid, killErr)
		}
		log.Debugf("结束实例 %d 的 qemu（pid %d）时 Windows 答复: %v（它已经在退出）", i, pid, killErr)
	}
	log.Warnf("ModAVD 实例 %d 的 qemu（pid %d）已强制结束，还在退出（等了 %.0f 秒）；稍后用 modavd status %d 确认它已退出",
		i, pid, wait.Seconds(), i)
	return nil
}

// terminateRefused: Windows will not open p for terminating, so no kill of ours can even begin (it runs at a higher
// integrity level, e.g. started by AUTO-MAS running as administrator). false when it can be opened: a kill that
// failed anyway met a process that is already exiting (see qemuKill.run). false too when p is gone: its PID is
// unused, or names a newer process (the creation time differs).
func terminateRefused(p host.Process) bool {
	return host.TerminateRefused(p)
}

// qemuNotEnded is the error of a stop after which qemu pid still runs because Windows refused to terminate it
// (killErr).
func qemuNotEnded(i int, pid uint32, killErr error) error {
	return errs.Wrap(errs.Internal, killErr, fmt.Sprintf("实例 %d 的模拟器仍未退出", i)).WithOutput(fmt.Sprintf("pid %d: %v", pid, killErr)).
		WithAdvice("它可能是以管理员身份启动的，请以管理员身份运行 ModAVD 或 AUTO-MAS，再关一次")
}

// waitQemuExit waits up to d for p to exit, in short slices so a cancel is noticed. Returns whether it is gone. Where
// SYNCHRONIZE is denied, Process.Wait / Alive read the exit code instead, so a qemu whose exit code has become
// readable counts as gone too.
func waitQemuExit(ctx context.Context, p host.Process, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return !p.Alive()
		}
		if p.Wait(min(remaining, 200*time.Millisecond)) {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
	}
}

func shutdownPolicy() shutdown.Policy {
	return shutdown.Policy{HomeWait: homeWait, Resends: shutdownResends, ResendGap: shutdownResendGap, ResendMinLeft: shutdownResendMinLeft}
}
