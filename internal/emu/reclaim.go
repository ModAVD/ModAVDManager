package emu

// Manual disk reclaim (ModAVD/ModAVD#634): one action for "I deleted a game, make the
// disk file smaller now". Compact alone can only drop clusters the guest already
// reported free through trim, and trim needs the instance running; so reclaim does
// the whole sequence: boot if off, trim, wait for vold, shut down, compact, and
// bring a running instance back the way it ran.
//
// The wait reads vold's own completion line from logcat (`-v monotonic`): "Starting
// trim of /data" followed by "Trimmed N bytes on /data in Nms" from the same process
// and thread (TRIM.md). The sm request only starts the asynchronous maintenance, so
// its return is not the completion. The marker before the request is taken in
// logcat's own clock too (a log line written and read back), so old lines are never
// counted as this round's; /proc/uptime is only the fallback, and it is BOOTTIME on
// many kernels (never behind logcat's monotonic, so it can only miss lines, not
// match old ones). The wait is bounded and best effort: on the limit the compact
// goes on with reclaim_confirmed=false, since whatever vold freed meanwhile still
// shrinks.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
)

const (
	// reclaimTrimWait bounds the wait for vold's /data trim to finish.
	reclaimTrimWait = 5 * time.Minute
	// reclaimTrimPoll is how often the vold log is read again while waiting.
	reclaimTrimPoll = 2 * time.Second
	// reclaimLogcatLines is how many of the newest vold lines one poll reads.
	reclaimLogcatLines = 1000
	// reclaimCommandTimeout bounds one guest command of the wait (uptime, logcat).
	reclaimCommandTimeout = 30 * time.Second
)

// The limits, as variables so tests run without waiting minutes.
var (
	reclaimWaitLimit = reclaimTrimWait
	reclaimWaitEvery = reclaimTrimPoll
)

// Hooks for the tests (DiskReclaim without an emulator), like playStoreStart.
var (
	reclaimFindQemu = (*Manager).findQemu
	reclaimStart    = (*Manager).Start
	// reclaimStop only ever ends expect (the qemu this reclaim answers for): a boot that
	// took its place is left alone, and a kept one is busy, not a shutdown.
	reclaimStop = func(m *Manager, ctx context.Context, i int, expect *host.Process) ([]string, error) {
		sr, err := m.Stop(ctx, i, StopOptions{expect: expect})
		if err != nil {
			return nil, err
		}
		if sr.Method == "kept" {
			return sr.Warnings, errs.WithDetails(errs.Newf(errs.Busy,
				"ModAVD 实例 %d 在整理期间换了新的模拟器进程，没有关掉它", i),
				map[string]string{errs.Reason: "running"})
		}
		return sr.Warnings, m.waitQemuGone(ctx, i)
	}
	reclaimTrim     = (*Manager).DiskTrim
	reclaimWaitTrim = (*Manager).waitTrimDone
	reclaimCompact  = (*Manager).diskCompact
	reclaimWindowed = (*Manager).qemuWindowedOf
	// reclaimMarker is the point before the trim request in logcat's clock; the wait
	// only counts vold lines after it.
	reclaimMarker = (*Manager).guestMarker
	// reclaimPreflight refuses what the compact would surely refuse, while the
	// instance is still as it was.
	reclaimPreflight = (*Manager).reclaimPreflight
	// reclaimHasRoot judges a running boot's actual root with su. A Next Play image may run
	// without KernelSU, and modavd.toml may have changed since this boot: the next boot's
	// setting says nothing about it.
	reclaimHasRoot = func(m *Manager, ctx context.Context, i int) bool {
		res := m.su(ctx, i, "id -u", reclaimCommandTimeout)
		return res.Code == 0 && strings.TrimSpace(res.Out) == "0"
	}
	reclaimGuest = func(m *Manager, ctx context.Context, i int, command string) adb.Result {
		return m.shell(ctx, i, command, reclaimCommandTimeout)
	}
)

// DiskReclaimOptions is what DiskReclaim takes.
type DiskReclaimOptions struct {
	// Yes: a running instance may be shut down for the reclaim and is started again
	// the same way afterwards. Without it a running instance is errs.Busy.
	Yes bool
	// Progress, when set, receives numbered steps on a single nondecreasing bar.
	Progress func(Progress)
}

// DiskReclaimResult reports `modavd disk <id> reclaim` / POST disk-reclaim.
type DiskReclaimResult struct {
	Index int `json:"index"`
	// WasRunning: the instance was up when the call began.
	WasRunning bool `json:"was_running"`
	// Restarted: it was running and runs again, the same way (window or headless).
	Restarted bool `json:"restarted"`
	// Stopped: it was off before and is off after.
	Stopped bool `json:"stopped"`
	// TrimConfirmed: vold logged the /data trim's completion after this request.
	TrimConfirmed bool `json:"trim_confirmed"`
	// TrimTimedOut: the wait reached its limit; the compact went on.
	TrimTimedOut bool `json:"trim_timed_out,omitempty"`
	// TrimMessage: why the trim was not confirmed (a vold failure line, no
	// marker, an unreadable log ...). Empty when it was confirmed.
	TrimMessage string `json:"trim_message,omitempty"`
	// ReclaimSkipped: no trim was tried because this boot has no root (KernelSU off);
	// only the compact ran.
	ReclaimSkipped bool `json:"reclaim_skipped,omitempty"`
	// ReclaimMessage: why there was no trim.
	ReclaimMessage string `json:"reclaim_message,omitempty"`
	// DiscardMaxBytes is the data disk's advertised discard limit.
	DiscardMaxBytes int64 `json:"discard_max_bytes"`
	// Compact is the rewrite's result; nil when it was not reached.
	Compact *DiskCompactResult `json:"compact,omitempty"`
	// Warnings are the starts' and stops' warnings, and steps that did not stop the job.
	Warnings []string `json:"warnings"`
}

// DiskReclaim reclaims and compacts instance i's data disk in one go. An instance
// that is off is booted headless, trimmed, shut down and kept off; a running one
// (only with opt.Yes) is trimmed in place, shut down, compacted and started again
// the way it ran (window or headless). An engine without trim or compact is
// refused before anything boots. A boot without root (a Next Play instance with
// KernelSU off) is not reclaimed: an instance that is off is only compacted, and
// a running one is not trimmed before it is shut down and started again. A start
// that finds the instance already running (another task booted it meanwhile) is
// errs.Busy: that boot is not this call's to end. A failed step ends the run
// there; an instance that was off is shut down again first (best effort), and
// one that was running is started again the same way even when the compact
// after the shutdown fails or is refused (the result keeps the failure).
func (m *Manager) DiskReclaim(ctx context.Context, i int, opt DiskReclaimOptions) (*DiskReclaimResult, error) {
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	if err := m.notCreated(i, "不能回收并整理磁盘"); err != nil {
		return nil, err
	}
	// The tools first, before any boot: an engine without trim has nothing to
	// reclaim, and without compact the file could not shrink afterwards.
	if _, err := requireDiskEngine(in, func(d engine.DiskOps) bool { return d.Trim }, "回收磁盘空间"); err != nil {
		return nil, err
	}
	if _, err := requireDiskEngine(in, func(d engine.DiskOps) bool { return d.Compact }, "整理磁盘"); err != nil {
		return nil, err
	}

	p, running, err := reclaimFindQemu(m, i)
	if err != nil {
		return nil, err
	}

	res := &DiskReclaimResult{Index: i, WasRunning: running, Warnings: []string{}}
	warn := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		m.Log.Warnf("%s", msg)
		res.Warnings = append(res.Warnings, msg)
	}
	windowed := false
	// owned: the qemu this call answers for, the one found running or the one its own
	// start launched. A stop only ever ends that process (StopOptions.expect).
	var owned host.Process
	// launcher: the emulator.exe this call's start ran, named only until qemu registers.
	// A cancel can come between the two, and the launcher is then all this call owns.
	var launcher host.Process
	// noRoot: this boot has no root, so the trim (su) cannot run; only the compact is done.
	noRoot := false
	if running {
		if !opt.Yes {
			return nil, errs.WithDetails(errs.Newf(errs.Busy,
				"ModAVD 实例 %d 正开着，回收并整理要先关机，做完再按原来的方式开回来", i).
				WithAdvice("实例开着时确认要关机：命令行加 --yes，管理器里在确认框点「关机并整理」"),
				map[string]string{errs.Reason: "running"})
		}
		owned = p
		var known bool
		windowed, known = reclaimWindowed(m, i, p)
		if !known {
			// It cannot be told whether it ran with a window: bring it back with one,
			// which the user can at least see.
			windowed = true
		}
		// A running instance is judged by the root this boot really has: modavd.toml may
		// have changed since, and a Next Play image can run without KernelSU.
		if in.NextPlay() && !reclaimHasRoot(m, ctx, i) {
			noRoot = true
			res.ReclaimSkipped = true
			res.ReclaimMessage = "这次开机的实例没有 root"
		}
	} else {
		// An instance that is off is judged before any boot by its effective settings: with
		// KernelSU off the Next Play image boots without root, and the trim's su would fail
		// only after a whole boot.
		settings := m.bootSettings(in)
		if in.NextPlay() && settings.NextKernelSU == "off" {
			noRoot = true
			res.ReclaimSkipped = true
			res.ReclaimMessage = "这台实例关了 KernelSU，开机也没有 root"
		}
	}
	bar := m.newReclaimBar(i, running, noRoot, opt.Progress)
	defer bar.save()
	if !running && noRoot {
		// No boot for a reclaim that cannot run: what is left is the offline compact, which
		// needs no root. The menu's 整理磁盘 stays available for these instances.
		compact, err := bar.compact(ctx, "没有 root，这次不回收，只整理磁盘")
		if err != nil {
			return res, err
		}
		res.Compact = compact
		res.Stopped = true
		bar.finish(fmt.Sprintf("实例 %d 没回收，只整理磁盘完成", i))
		return res, nil
	}

	// What the compact would surely refuse is refused before the instance is booted
	// or shut down: the overlay's entry, the volume's file system, a snapshots
	// directory and the minimum free space.
	if err := reclaimPreflight(m, ctx, i, !running); err != nil {
		return res, err
	}

	// ours: the last start was this call's (a start that was busy found another one under
	// way, and one that adopted a boot another task launched did not start it either).
	ours := false
	expect := func() *host.Process {
		if owned.PID == 0 {
			return nil
		}
		return &owned
	}
	shutdown := func(c context.Context) error {
		w, err := reclaimStop(m, c, i, expect())
		res.Warnings = append(res.Warnings, w...)
		if err != nil {
			return err
		}
		res.Stopped = !running
		return nil
	}
	// fail ends a failed run: an instance that was off is shut down again (best
	// effort, even after a cancel); what stands in the way is a warning and the
	// error stays the one that failed. A start canceled before qemu registered
	// left only its launcher: the qemu that launcher starts is waited for and
	// stopped by its identity (never whatever runs as the instance now), or the
	// launcher tree is ended. Without either (a start canceled while another
	// task's boot held the start lock) there is nothing to stop: a stop would
	// wait for that boot and then shut it down.
	fail := func(err error) (*DiskReclaimResult, error) {
		if running || !ours || res.Stopped || errs.CodeOf(err) == errs.Busy || installerXNeedsRecovery(err) {
			return res, err
		}
		if owned.PID == 0 {
			if launcher.PID != 0 {
				cleanup := context.WithoutCancel(ctx)
				if serr := m.waitLauncherQemu(cleanup, startedBoot{index: i, launcher: launcher},
					func(c context.Context, q host.Process) {
						w, serr := reclaimStop(m, c, i, &q)
						res.Warnings = append(res.Warnings, w...)
						if serr != nil {
							warn("实例 %d 原来是关着的，没做成后也没能关机：%s", i, errs.As(serr).Error())
							return
						}
						res.Stopped = true
					}); serr != nil {
					warn("实例 %d 没做成后也没能结束启动器（pid %d）：%s", i, launcher.PID, errs.As(serr).Error())
				}
			}
			return res, err
		}
		w, serr := reclaimStop(m, context.WithoutCancel(ctx), i, expect())
		res.Warnings = append(res.Warnings, w...)
		if serr != nil {
			warn("实例 %d 原来是关着的，没做成后也没能关机：%s", i, errs.As(serr).Error())
			return res, err
		}
		res.Stopped = true
		m.Log.Infof("实例 %d 原来是关着的，没做成后已经关机", i)
		return res, err
	}
	// bringBack starts a running instance again the way it ran. cause is the failure
	// that ended the reclaim (nil after a successful compact): it stays the returned
	// error even when the boot succeeds, so the caller sees both that the reclaim did
	// not finish and that the instance runs again.
	bringBack := func(cause error) (*DiskReclaimResult, error) {
		bar.begin("reclaim_restart", "正在按原来的方式开回来")
		sr, err := reclaimStart(m, ctx, i, StartOptions{Window: windowed, Headless: !windowed, noAutoTrim: !noRoot, Progress: bar.report})
		if err != nil {
			warn("实例 %d 没能按原来的方式开回来：%s", i, errs.As(err).Error())
			if cause != nil {
				return res, cause
			}
			return res, err
		}
		res.Warnings = append(res.Warnings, sr.Warnings...)
		res.Restarted = true
		return res, cause
	}

	if !running {
		bar.begin("reclaim_boot", "正在后台开机，准备回收磁盘空间")
		sr, err := reclaimStart(m, ctx, i, StartOptions{Headless: true, noAutoTrim: true, Progress: bar.report})
		if err != nil {
			ours = errs.CodeOf(err) != errs.Busy
			if sr != nil {
				// A start that failed after launching still names the qemu (or,
				// before it registers, the launcher) it made, so the cleanup below
				// cannot end a later boot.
				owned = sr.qemu
				launcher = sr.launcher
			}
			return fail(err)
		}
		if !sr.Launched {
			// Between the look above and this start another task booted the instance:
			// Start adopted its boot, which is not this call's to trim or to stop.
			return nil, errs.WithDetails(errs.Newf(errs.Busy,
				"ModAVD 实例 %d 刚被别的任务开机，这次不回收也不关机", i).
				WithAdvice("等那次开机做完；要整理磁盘请在实例关机后再来"),
				map[string]string{errs.Reason: "running"})
		}
		ours = true
		owned = sr.qemu
		res.Warnings = append(res.Warnings, sr.Warnings...)
	}

	if !noRoot {
		endTrim := bar.timed("reclaim_trim", "正在回收磁盘空间")
		// The marker before the request, in logcat's own clock: only vold lines of
		// this round count.
		marker, marked := reclaimMarker(m, ctx, i)
		trimRes, err := reclaimTrim(m, ctx, i)
		endTrim(err == nil)
		if err != nil {
			return fail(err)
		}
		if trimRes != nil {
			res.DiscardMaxBytes = trimRes.DiscardMaxBytes
		}
		if marked {
			endWait := bar.timed("reclaim_wait", "正在等回收完成")
			wait := reclaimWaitTrim(m, ctx, i, marker)
			endWait(wait.Confirmed)
			res.TrimConfirmed, res.TrimTimedOut, res.TrimMessage = wait.Confirmed, wait.TimedOut, wait.Message
			switch {
			case wait.Message != "":
				warn("实例 %d 的回收没确认完成：%s", i, wait.Message)
			case wait.TimedOut:
				warn("实例 %d 的回收没确认完成：等了 %.0f 分钟，照常整理磁盘", i, reclaimWaitLimit.Minutes())
			}
			if err := ctxErr(ctx); err != nil {
				return fail(err)
			}
		} else {
			res.TrimMessage = "读不到客体的运行时间"
			bar.begin("reclaim_wait", "读不到客体的运行时间，跳过等待")
			warn("实例 %d 读不到客体的运行时间，没等回收完成就整理", i)
		}
	}

	endStop := bar.timed("reclaim_stop", "正在正常关机")
	err = shutdown(ctx)
	endStop(err == nil)
	if err != nil {
		return fail(err)
	}

	compact, err := bar.compact(ctx, "正在整理磁盘")
	if err != nil {
		if !running {
			return res, err
		}
		if errs.CodeOf(err) == errs.Canceled {
			warn("实例 %d 已经关机，整理被取消，没有开回来", i)
			return res, err
		}
		warn("实例 %d 已经关机，整理没做成：%s，正在按原来的方式开回来", i, errs.As(err).Error())
		return bringBack(err)
	}
	res.Compact = compact

	if running {
		if _, err := bringBack(nil); err != nil {
			return res, err
		}
	}
	bar.finish(fmt.Sprintf("实例 %d 回收并整理完成", i))
	return res, nil
}

// reclaimPreflight refuses a reclaim whose compact would surely refuse, while the
// instance is still as it was. It reads only what is safe then: the overlay's
// entry (a regular file, not a link), the volume's file system, a snapshots
// directory, and the least free space a rewrite needs. A missing overlay is fine
// when this call boots the instance (the boot creates it). Internal qcow2
// snapshots, the backing chain, the exact allocation and the space it needs are
// only known with the image offline and locked: DiskCompact finds those after the
// shutdown, and a running instance is then started again.
func (m *Manager) reclaimPreflight(ctx context.Context, i int, willBoot bool) error {
	in, err := m.instance(i)
	if err != nil {
		return err
	}
	spec, err := requireDiskEngine(in, func(d engine.DiskOps) bool { return d.Compact }, "整理磁盘")
	if err != nil {
		return err
	}
	overlay := filepath.Join(in.Dir, spec.DataDiskOverlay())
	st, err := os.Lstat(overlay)
	if err != nil && !os.IsNotExist(err) {
		return errs.Wrap(errs.Internal, err, "查看数据盘覆盖层失败: "+overlay+": "+err.Error())
	}
	missing := err != nil || !st.Mode().IsRegular()
	if missing && !willBoot {
		return errs.Newf(errs.NotFound, "实例 %d 没有数据盘覆盖层: %s", i, overlay).
			WithAdvice("实例还没开过机，或数据盘不是这种格式")
	}
	if !missing {
		if err := checkCompactOverlayLinks(overlay, st); err != nil {
			return err
		}
	}
	fsPath := overlay
	if missing {
		// The boot creates the overlay in the instance directory: judge that volume.
		fsPath = in.Dir
	}
	if err := requireCompactFS(fsPath); err != nil {
		return err
	}
	if dirHasEntries(filepath.Join(in.Dir, "snapshots")) {
		return errs.New(errs.Unsupported, "实例里有内存快照（snapshots 目录非空），整理磁盘会和它们对不上").
			WithAdvice("先删掉快照再整理")
	}
	// The least a rewrite can need: even an empty disk keeps compactSpaceSlack
	// beyond the new image. More needs the live allocation, which is offline only.
	need, err := compactRequiredSpace(0)
	if err != nil {
		return err
	}
	free, err := hostDiskFree(in.Dir)
	if err != nil {
		return err
	}
	if free < uint64(need) {
		return errs.Newf(errs.Unsupported,
			"整理磁盘至少要 %s 可用空间，%s 所在磁盘只剩 %s，请先腾出空间再整理",
			gib(need), in.Dir, gib(int64(free))).
			WithAdvice("整理会先写一份新的数据盘，空间不够会写满磁盘、拖累同一个磁盘上开着的其他实例")
	}
	return ctxErr(ctx)
}

// guestMarker is the point before a trim request in logcat's clock: one line is
// written with `log` and its timestamp read back, so the marker and vold's lines
// share one time base. /proc/uptime is the fallback when that fails; on kernels
// where it is BOOTTIME it is never behind logcat's monotonic, so it can only miss
// lines, never count an older round's. ok=false when neither can be read.
func (m *Manager) guestMarker(ctx context.Context, i int) (float64, bool) {
	res := reclaimGuest(m, ctx, i, `t=ModAVD-$$; log -t "$t" -p i reclaim-marker && logcat -d -v monotonic -s "$t"`)
	if res.Code == 0 {
		lines := strings.Split(strings.TrimSpace(res.Out), "\n")
		for k := len(lines) - 1; k >= 0; k-- {
			g := logcatMonotonic.FindStringSubmatch(lines[k])
			if g == nil || !strings.HasPrefix(g[4], "ModAVD") {
				continue
			}
			if at, err := strconv.ParseFloat(g[1], 64); err == nil {
				return at, true
			}
		}
	}
	res = reclaimGuest(m, ctx, i, "cat /proc/uptime")
	if res.Code != 0 {
		return 0, false
	}
	fields := strings.Fields(res.Out)
	if len(fields) == 0 {
		return 0, false
	}
	up, err := strconv.ParseFloat(fields[0], 64)
	return up, err == nil
}

// voldLine is one parsed `logcat -v monotonic` line of the vold tag.
type voldLine struct {
	at       float64 // logcat's monotonic clock, seconds
	pid, tid string
	msg      string
}

// logcatMonotonic is the default logcat format with -v monotonic:
// "  123.456  789  1010 I vold    : message".
var logcatMonotonic = regexp.MustCompile(`^\s*(\d+\.\d+)\s+(\d+)\s+(\d+)\s+[VDIWEF]\s+(\S+)\s*:\s?(.*)$`)

// parseVoldTrimLog keeps the vold lines of a logcat dump.
func parseVoldTrimLog(text string) []voldLine {
	var out []voldLine
	for _, line := range strings.Split(text, "\n") {
		g := logcatMonotonic.FindStringSubmatch(line)
		if g == nil || g[4] != "vold" {
			continue
		}
		at, err := strconv.ParseFloat(g[1], 64)
		if err != nil {
			continue
		}
		out = append(out, voldLine{at: at, pid: g[2], tid: g[3], msg: strings.TrimSpace(g[5])})
	}
	return out
}

// trimLogState is what the vold lines after the marker say about one /data trim.
type trimLogState int

const (
	trimLogPending trimLogState = iota
	trimLogDone
	trimLogFailed
)

// voldTrimmed is vold's explicit success return for /data (TRIM.md).
var voldTrimmed = regexp.MustCompile(`^Trimmed \d+ bytes on /data in \d+(?:\.\d+)?ms$`)

// trimLogStateOf looks at the vold lines from marker (logcat's monotonic clock) on:
// the last "Starting trim of /data" and a return of the same process and thread
// after it. A failed trim or an ended maintenance without a return is a failure
// with the line's text; anything else is still pending.
func trimLogStateOf(lines []voldLine, marker float64) (trimLogState, string) {
	start := -1
	same := func(l voldLine) bool {
		return start >= 0 && l.pid == lines[start].pid && l.tid == lines[start].tid && l.at >= lines[start].at
	}
	for k, l := range lines {
		if l.at < marker {
			continue
		}
		switch {
		case l.msg == "Starting trim of /data":
			start = k
		case same(l) && voldTrimmed.MatchString(l.msg):
			return trimLogDone, ""
		case same(l) && strings.HasPrefix(l.msg, "Trim failed on /data"):
			return trimLogFailed, l.msg
		case start >= 0 && l.at >= lines[start].at && l.msg == "idle maintenance completed":
			return trimLogFailed, "vold 的空闲维护结束了，但没有 /data 的回收结果"
		}
	}
	return trimLogPending, ""
}

// trimWaitResult is what waitTrimDone saw.
type trimWaitResult struct {
	Confirmed bool
	TimedOut  bool
	Message   string
}

// waitTrimDone polls vold's log until it reports the /data trim that ran after
// marker finished, up to reclaimWaitLimit. A log it cannot read keeps it polling;
// the limit then reports TimedOut and the caller goes on.
func (m *Manager) waitTrimDone(ctx context.Context, i int, marker float64) trimWaitResult {
	deadline := time.Now().Add(reclaimWaitLimit)
	cmd := fmt.Sprintf(`logcat -d -t %d -v monotonic -b main,system -s "vold:*"`, reclaimLogcatLines)
	for {
		res := reclaimGuest(m, ctx, i, cmd)
		if ctx.Err() != nil {
			return trimWaitResult{}
		}
		if res.Code == 0 {
			switch state, msg := trimLogStateOf(parseVoldTrimLog(res.Out), marker); state {
			case trimLogDone:
				return trimWaitResult{Confirmed: true}
			case trimLogFailed:
				return trimWaitResult{Message: msg}
			}
		}
		if !time.Now().Before(deadline) {
			return trimWaitResult{TimedOut: true}
		}
		select {
		case <-ctx.Done():
			return trimWaitResult{}
		case <-time.After(reclaimWaitEvery):
		}
	}
}
