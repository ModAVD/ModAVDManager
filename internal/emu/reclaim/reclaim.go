// Package reclaim orchestrates end-to-end data disk space reclamation:
// boot if offline, guest FITRIM + vold completion polling, graceful shutdown,
// offline qcow2 compaction, and restoring previously running instances.
package reclaim

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/disk"
	"modavd/internal/emu/sharedisk"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const (
	TrimWait       = 5 * time.Minute
	TrimPoll       = 2 * time.Second
	CommandTimeout = 30 * time.Second
)

// Test-tunable wait limits.
var (
	WaitLimit = TrimWait
	WaitEvery = TrimPoll
)

// Options configures a DiskReclaim run.
type Options struct {
	Yes      bool
	Progress func(contract.Progress)
}

// Result reports `modavd disk <id> reclaim` / POST disk-reclaim.
type Result struct {
	Index           int                  `json:"index"`
	WasRunning      bool                 `json:"was_running"`
	Restarted       bool                 `json:"restarted"`
	Stopped         bool                 `json:"stopped"`
	TrimConfirmed   bool                 `json:"trim_confirmed"`
	TrimTimedOut    bool                 `json:"trim_timed_out,omitempty"`
	TrimMessage     string               `json:"trim_message,omitempty"`
	ReclaimSkipped  bool                 `json:"reclaim_skipped,omitempty"`
	ReclaimMessage  string               `json:"reclaim_message,omitempty"`
	DiscardMaxBytes int64                `json:"discard_max_bytes"`
	Compact         *disk.CompactOutcome `json:"compact,omitempty"`
	Warnings        []string             `json:"warnings"`
}

// StartOutcome summarizes the subset of StartResult needed by reclaim.
type StartOutcome struct {
	Launched bool
	Qemu     host.Process
	Launcher host.Process
	Warnings []string
}

// TrimWaitResult summarizes what WaitTrimDone observed in vold logcat.
type TrimWaitResult struct {
	Confirmed bool
	TimedOut  bool
	Message   string
}

// Service implements DiskReclaim via callbacks into the core manager and disk subpackage.
type Service struct {
	Root                    *root.Root
	Log                     *logx.Logger
	RequireLifecycle        func() error
	Instance                func(i int) (*avd.Instance, error)
	NotCreated              func(i int, action string) error
	RequireDiskEngine       func(in *avd.Instance, op func(engine.DiskOps) bool, what string) (engine.Spec, error)
	BootSettings            func(in *avd.Instance) instsettings.Settings
	BootEstimate            func(i int) time.Duration
	WriteFileReplace        func(path string, data []byte, tag string) error
	NewRound                func() string
	FindQemu                func(i int) (host.Process, bool, error)
	Windowed                func(i int, p host.Process) (bool, bool)
	HasRoot                 func(ctx context.Context, i int) bool
	Start                   func(ctx context.Context, i int, window, headless, noAutoTrim bool, progress func(contract.Progress)) (*StartOutcome, error)
	Stop                    func(ctx context.Context, i int, expect *host.Process) ([]string, error)
	WaitLauncherQemu        func(ctx context.Context, i int, launcher host.Process, onQemu func(context.Context, host.Process)) error
	Trim                    func(ctx context.Context, i int) (*disk.TrimResult, error)
	Compact                 func(ctx context.Context, i int, progress func(contract.Progress)) (*disk.CompactOutcome, error)
	GuestShell              func(ctx context.Context, i int, command string) adb.Result
	InstallerXNeedsRecovery func(err error) bool

	// Optional overrides for white-box tests in package emu.
	PreflightOverride func(ctx context.Context, i int, willBoot bool) error
	MarkerOverride    func(ctx context.Context, i int) (float64, bool)
	WaitTrimOverride  func(ctx context.Context, i int, marker float64) TrimWaitResult
}

func (s *Service) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

// Run executes the full disk reclaim workflow on instance i.
func (s *Service) Run(ctx context.Context, i int, opt Options) (*Result, error) {
	if err := s.RequireLifecycle(); err != nil {
		return nil, err
	}
	in, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	if err := s.NotCreated(i, "不能回收并整理磁盘"); err != nil {
		return nil, err
	}
	if _, err := s.RequireDiskEngine(in, func(d engine.DiskOps) bool { return d.Trim }, "回收磁盘空间"); err != nil {
		return nil, err
	}
	spec, err := s.RequireDiskEngine(in, func(d engine.DiskOps) bool { return d.Compact }, "整理磁盘")
	if err != nil {
		return nil, err
	}
	if err := sharedisk.RequirePrivate(i, filepath.Join(in.Dir, spec.DataDiskOverlay())); err != nil {
		return nil, err
	}

	p, running, err := s.FindQemu(i)
	if err != nil {
		return nil, err
	}

	res := &Result{Index: i, WasRunning: running, Warnings: []string{}}
	warn := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		s.log().Warnf("%s", msg)
		res.Warnings = append(res.Warnings, msg)
	}
	windowed := false
	var owned host.Process
	var launcher host.Process
	noRoot := false
	if running {
		if !opt.Yes {
			return nil, errs.WithDetails(errs.Newf(errs.Busy,
				"ModAVD 实例 %d 正开着，回收并整理要先关机，做完再按原来的方式开回来", i).
				WithAdvice("实例开着时要先确认关机：命令行加 --yes，管理器里打开实例的「存储空间」，点「释放空间」，再点「关机并释放空间」"),
				map[string]string{errs.Reason: "running"})
		}
		owned = p
		var known bool
		windowed, known = s.Windowed(i, p)
		if !known {
			windowed = true
		}
		if in.NextPlay() && !s.HasRoot(ctx, i) {
			noRoot = true
			res.ReclaimSkipped = true
			res.ReclaimMessage = "这次开机的实例没有 root"
		}
	} else {
		settings := s.BootSettings(in)
		if in.NextPlay() && settings.NextKernelSU == "off" {
			noRoot = true
			res.ReclaimSkipped = true
			res.ReclaimMessage = "这台实例关了 KernelSU，开机也没有 root"
		}
	}
	bar := s.NewBar(i, running, noRoot, opt.Progress)
	defer bar.Save()
	if !running && noRoot {
		compact, err := bar.Compact(ctx, "没有 root，这次不回收，只整理磁盘")
		if err != nil {
			return res, err
		}
		res.Compact = compact
		res.Stopped = true
		bar.Finish(fmt.Sprintf("实例 %d 没回收，只整理磁盘完成", i))
		return res, nil
	}

	preflight := s.Preflight
	if s.PreflightOverride != nil {
		preflight = s.PreflightOverride
	}
	if err := preflight(ctx, i, !running); err != nil {
		return res, err
	}

	ours := false
	expect := func() *host.Process {
		if owned.PID == 0 {
			return nil
		}
		return &owned
	}
	shutdown := func(c context.Context) error {
		w, err := s.Stop(c, i, expect())
		res.Warnings = append(res.Warnings, w...)
		if err != nil {
			return err
		}
		res.Stopped = !running
		return nil
	}
	fail := func(err error) (*Result, error) {
		if running || !ours || res.Stopped || errs.CodeOf(err) == errs.Busy || s.InstallerXNeedsRecovery(err) ||
			errors.Is(err, contract.ErrADBRefused) {
			return res, err
		}
		if owned.PID == 0 {
			if launcher.PID != 0 {
				cleanup := context.WithoutCancel(ctx)
				if serr := s.WaitLauncherQemu(cleanup, i, launcher,
					func(c context.Context, q host.Process) {
						w, serr := s.Stop(c, i, &q)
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
		w, serr := s.Stop(context.WithoutCancel(ctx), i, expect())
		res.Warnings = append(res.Warnings, w...)
		if serr != nil {
			warn("实例 %d 原来是关着的，没做成后也没能关机：%s", i, errs.As(serr).Error())
			return res, err
		}
		res.Stopped = true
		s.log().Infof("实例 %d 原来是关着的，没做成后已经关机", i)
		return res, err
	}
	bringBack := func(cause error) (*Result, error) {
		bar.Begin("reclaim_restart", "正在按原来的方式开回来")
		sr, err := s.Start(ctx, i, windowed, !windowed, !noRoot, bar.Report)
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
		bar.Begin("reclaim_boot", "正在后台开机，准备回收磁盘空间")
		sr, err := s.Start(ctx, i, false, true, true, bar.Report)
		if err != nil {
			ours = errs.CodeOf(err) != errs.Busy
			if sr != nil {
				owned = sr.Qemu
				launcher = sr.Launcher
			}
			return fail(err)
		}
		if !sr.Launched {
			return nil, errs.WithDetails(errs.Newf(errs.Busy,
				"ModAVD 实例 %d 刚被别的任务开机，这次不回收也不关机", i).
				WithAdvice("等那次开机做完；要整理磁盘请在实例关机后再来"),
				map[string]string{errs.Reason: "running"})
		}
		ours = true
		owned = sr.Qemu
		res.Warnings = append(res.Warnings, sr.Warnings...)
	}

	if !noRoot {
		endTrim := bar.Timed("reclaim_trim", "正在回收磁盘空间")
		markerFn := s.GuestMarker
		if s.MarkerOverride != nil {
			markerFn = s.MarkerOverride
		}
		marker, marked := markerFn(ctx, i)
		trimRes, err := s.Trim(ctx, i)
		endTrim(err == nil)
		if err != nil {
			return fail(err)
		}
		if trimRes != nil {
			res.DiscardMaxBytes = trimRes.DiscardMaxBytes
		}
		if marked {
			endWait := bar.Timed("reclaim_wait", "正在等回收完成")
			waitFn := s.WaitTrimDone
			if s.WaitTrimOverride != nil {
				waitFn = s.WaitTrimOverride
			}
			wait := waitFn(ctx, i, marker)
			endWait(wait.Confirmed)
			res.TrimConfirmed, res.TrimTimedOut, res.TrimMessage = wait.Confirmed, wait.TimedOut, wait.Message
			switch {
			case wait.Message != "":
				warn("实例 %d 的回收没确认完成：%s", i, wait.Message)
			case wait.TimedOut:
				warn("实例 %d 的回收没确认完成：等了 %.0f 分钟，照常整理磁盘", i, WaitLimit.Minutes())
			}
			if err := contract.CtxErr(ctx); err != nil {
				return fail(err)
			}
		} else {
			res.TrimMessage = "读不到客体的运行时间"
			bar.Begin("reclaim_wait", "读不到客体的运行时间，跳过等待")
			warn("实例 %d 读不到客体的运行时间，没等回收完成就整理", i)
		}
	}

	endStop := bar.Timed("reclaim_stop", "正在正常关机")
	err = shutdown(ctx)
	endStop(err == nil)
	if err != nil {
		return fail(err)
	}

	compact, err := bar.Compact(ctx, "正在整理磁盘")
	if err != nil {
		if !running || errs.DetailsOf(err)[errs.Reason] == disk.CompactImageChanged {
			res.Stopped = true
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
	bar.Finish(fmt.Sprintf("实例 %d 回收并整理完成", i))
	return res, nil
}

// Preflight checks overlay links, filesystem atomicity, snapshots, and minimum headroom before booting or stopping.
func (s *Service) Preflight(ctx context.Context, i int, willBoot bool) error {
	in, err := s.Instance(i)
	if err != nil {
		return err
	}
	spec, err := s.RequireDiskEngine(in, func(d engine.DiskOps) bool { return d.Compact }, "整理磁盘")
	if err != nil {
		return err
	}
	if err := disk.CheckCompactRecovery(disk.CompactTempPath(in, spec)); err != nil {
		return err
	}
	overlay := filepath.Join(in.Dir, spec.DataDiskOverlay())
	st, err := os.Lstat(overlay)
	if err != nil && !os.IsNotExist(err) {
		return errs.Wrap(errs.Internal, err, "无法检查实例的数据盘文件").WithOutput(overlay + ": " + err.Error())
	}
	missing := err != nil || !st.Mode().IsRegular()
	if missing && !willBoot {
		return errs.Newf(errs.NotFound, "实例 %d 没有可整理的数据盘文件", i).WithOutput(overlay).
			WithAdvice("实例还没开过机，或数据盘不是这种格式")
	}
	if !missing {
		if err := disk.CheckCompactOverlayLinks(overlay, st); err != nil {
			return err
		}
	}
	fsPath := overlay
	if missing {
		fsPath = in.Dir
	}
	if err := disk.RequireCompactFS(fsPath); err != nil {
		return err
	}
	if disk.DirHasEntries(filepath.Join(in.Dir, "snapshots")) {
		return errs.New(errs.Unsupported, "实例保留着运行快照，整理磁盘后将无法使用这些快照").
			WithAdvice("如果要保留快照，请不要整理磁盘")
	}
	need, err := disk.CompactRequiredSpace(0)
	if err != nil {
		return err
	}
	free, err := disk.HostDiskFree(in.Dir)
	if err != nil {
		return err
	}
	if free < uint64(need) {
		return errs.Newf(errs.Unsupported,
			"整理磁盘至少需要 %s 可用空间，实例所在磁盘仅剩 %s", disk.GiB(need), disk.GiB(int64(free))).
			WithAdvice("请先在实例所在的电脑磁盘上腾出空间").WithOutput(in.Dir)
	}
	return contract.CtxErr(ctx)
}

// GuestMarker reads a monotonic timestamp in logcat's clock before sending the trim request.
func (s *Service) GuestMarker(ctx context.Context, i int) (float64, bool) {
	res := s.GuestShell(ctx, i, `t=ModAVD-$$; log -t "$t" -p i reclaim-marker && logcat -d -v monotonic -s "$t"`)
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
	res = s.GuestShell(ctx, i, "cat /proc/uptime")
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

// VoldLine is one parsed `logcat -v monotonic` line of the vold tag.
type VoldLine struct {
	At       float64
	PID, TID string
	Msg      string
}

var logcatMonotonic = regexp.MustCompile(`^\s*(\d+\.\d+)\s+(\d+)\s+(\d+)\s+[VDIWEF]\s+(\S+)\s*:\s?(.*)$`)

// ParseVoldTrimLog filters and parses vold lines from a monotonic logcat dump.
func ParseVoldTrimLog(text string) []VoldLine {
	var out []VoldLine
	for _, line := range strings.Split(text, "\n") {
		g := logcatMonotonic.FindStringSubmatch(line)
		if g == nil || g[4] != "vold" {
			continue
		}
		at, err := strconv.ParseFloat(g[1], 64)
		if err != nil {
			continue
		}
		out = append(out, VoldLine{At: at, PID: g[2], TID: g[3], Msg: strings.TrimSpace(g[5])})
	}
	return out
}

// TrimLogState classifies vold log progress for one /data trim after marker.
type TrimLogState int

const (
	TrimLogPending TrimLogState = iota
	TrimLogDone
	TrimLogFailed
)

var voldTrimmed = regexp.MustCompile(`^Trimmed \d+ bytes on /data in \d+(?:\.\d+)?ms$`)

// TrimLogStateOf inspects vold lines at or after marker for /data trim completion or failure.
func TrimLogStateOf(lines []VoldLine, marker float64) (TrimLogState, string) {
	start := -1
	same := func(l VoldLine) bool {
		return start >= 0 && l.PID == lines[start].PID && l.TID == lines[start].TID && l.At >= lines[start].At
	}
	for k, l := range lines {
		if l.At < marker {
			continue
		}
		switch {
		case l.Msg == "Starting trim of /data":
			start = k
		case same(l) && voldTrimmed.MatchString(l.Msg):
			return TrimLogDone, ""
		case same(l) && strings.HasPrefix(l.Msg, "Trim failed on /data"):
			return TrimLogFailed, l.Msg
		case start >= 0 && l.At >= lines[start].At && l.Msg == "idle maintenance completed":
			return TrimLogFailed, "vold 的空闲维护结束了，但没有 /data 的回收结果"
		}
	}
	return TrimLogPending, ""
}

// WaitTrimDone polls vold logcat until /data trim after marker completes, fails, or hits WaitLimit.
func (s *Service) WaitTrimDone(ctx context.Context, i int, marker float64) TrimWaitResult {
	deadline := time.Now().Add(WaitLimit)
	// logcat applies -t before filtering tags, so boot traffic can hide the start of this trim.
	const cmd = `logcat -d -v monotonic -b main,system -s "vold:*"`
	for {
		res := s.GuestShell(ctx, i, cmd)
		if ctx.Err() != nil {
			return TrimWaitResult{}
		}
		if res.Code == 0 {
			switch state, msg := TrimLogStateOf(ParseVoldTrimLog(res.Out), marker); state {
			case TrimLogDone:
				return TrimWaitResult{Confirmed: true}
			case TrimLogFailed:
				return TrimWaitResult{Message: msg}
			}
		}
		if !time.Now().Before(deadline) {
			return TrimWaitResult{TimedOut: true}
		}
		select {
		case <-ctx.Done():
			return TrimWaitResult{}
		case <-time.After(WaitEvery):
		}
	}
}
