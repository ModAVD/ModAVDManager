package provision

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"modavd/internal/emu/contract"
	emudiag "modavd/internal/emu/diag"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/logx"
)

const (
	DefaultCreateTimeout = 20 * time.Minute
	bootTimeout          = 10 * time.Minute
	SetupStopTimeout     = 3 * time.Minute
)

// Setup owns one initialization attempt. The caller holds that instance's
// existing create lock until Run returns, including after reporting errors.
type Setup struct {
	Attempt  Attempt
	Progress ProgressStore
	Log      *logx.Logger
}

type SetupRequest struct {
	Index         int
	Resume        bool
	Timeout       time.Duration
	Progress      func(contract.Progress)
	LogToInstance bool
}

// SetupPlan describes the installed image and present instance state, not side effects.
type SetupPlan struct {
	Engine                                           engine.Kind
	Initialized, Bridge, NextPlay, ExtendedNextSetup bool
}

// SetupEffects are the few operations that require the current Manager or guest.
// Every callback is bound to the same instance before entering the workflow.
type SetupEffects struct {
	Plan               func() SetupPlan
	StopLeftover       func(context.Context) error
	Boot               func(context.Context, bool, time.Duration, func(contract.Progress)) (logPath string, err error)
	Verify             func(context.Context, bool) error
	PreinstallMT       func(context.Context) error // optional, after verified boot and before shutdown
	Stop               func(context.Context) error
	KeepRunningOnError func(error) bool
	CurrentBootLog     func() string
	NewestLog          func(time.Time) string
	Complete           func(context.Context) error
}

func (setup Setup) Run(ctx context.Context, req SetupRequest, fx SetupEffects) error {
	i := req.Index
	// a log older than this attempt is from an earlier boot of the index: not this failure's
	began := time.Now().Add(-2 * time.Second)
	if err := setup.Attempt.Set(i, Creating, "", ""); err != nil {
		return err
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultCreateTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	canceled := setup.Attempt.WatchCancel(cctx, cancel, i)
	defer func() {
		cancel()
		<-canceled
		if err := os.Remove(setup.Attempt.CancelPath(i)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			setup.Log.Warnf("实例 %d 没清理新建取消标记: %v", i, err)
		}
	}()
	// Publish the attempt before any qemu probe / leftover shutdown, so stop --all
	// can find a resume even with no qemu. Before this point the new attempt is
	// not published; target discovery is a snapshot, not a barrier to future creates.
	if req.Resume {
		if err := fx.StopLeftover(ctx); err != nil {
			// the leftover being stopped booted earlier: its log is the one that matters
			setup.recordFailure(i, err, fx.NewestLog(time.Time{}))
			return err
		}
	}
	planInput := fx.Plan()
	bridge := planInput.Bridge
	defer setup.Progress.Remove(i)
	boot := StageBoot
	if req.Resume {
		boot = StageColdBoot // the instance has booted before
	}
	k := planInput.Engine
	setupMode := k.Runtime().Setup
	plan := Plan(boot, !planInput.Initialized, bridge, setupMode == engine.SetupStock)
	what := "开机设置、宿主输入法、首次初始化"
	if setupMode == engine.SetupStock {
		what = "首次初始化"
	}
	if bridge {
		what += "、arm64 执行桥"
	}
	if setupMode == engine.SetupModules {
		plan = NextPlan(boot, false)
		what = "首次初始化（关蓝牙）"
		if planInput.NextPlay {
			what = "Google Play 系统首次初始化"
			if planInput.ExtendedNextSetup {
				plan = NextPlan(boot, true)
			}
		}
	}
	if fx.PreinstallMT != nil {
		// No guessed APK transfer duration: the first completed attempt samples
		// this optional stage, separately from the ordinary shutdown timing.
		plan = slices.Insert(plan, len(plan)-1, Stage{Step: "preinstall_mt"})
	}
	prog := NewProgress(i, plan, fx.CurrentBootLog)
	timing := NewTiming(setup.Attempt.Root, k, plan, time.Now(), DefaultCreateTimeout)
	// The CLI has no manager log. Keep the whole trace across reboots and
	// append after shutdown, when the emulator can no longer overwrite it.
	var trace strings.Builder
	traceProgress := ProgressTrace{Index: i, Line: func(line string) {
		setup.Log.Infof("%s", line)
		if req.LogToInstance {
			trace.WriteString(emudiag.EmulatorLogLine(line))
		}
	}}
	var lastDone int
	publish := func(now time.Time, ev contract.Progress) {
		traceProgress.Observe(now, ev)
		setup.Progress.Write(i, ev)
		if req.Progress != nil {
			req.Progress(ev)
		}
	}
	prog.OnEvent(func(ev contract.Progress) {
		now := time.Now()
		timing.Update(&ev, prog.Position(), now)
		if ev.Step == "preinstall_mt" {
			// There is no reported transfer percentage or reliable remaining time.
			ev.CreateETA, ev.Remaining = contract.CreateETA{}, 0
		}
		lastDone = ev.Done
		publish(now, ev)
	})
	prog.Stage("create", fmt.Sprintf("实例 %d：后台无头开机，做完%s后正常关机（一般几分钟）", i, what))
	setup.Log.Infof("实例 %d 新建后的初始化：后台无头开机，做完%s后正常关机", i, what)

	logFile, err := fx.Boot(cctx, !bridge, bootTimeout, prog.Boot)
	defer func() {
		traceProgress.Finish(time.Now())
		if trace.Len() > 0 {
			if logFile == "" {
				logFile = fx.NewestLog(began)
			}
			emudiag.AppendEmulatorLogText(logFile, trace.String())
		}
	}()

	if err == nil {
		err = fx.Verify(cctx, bridge)
	}
	if err == nil && fx.PreinstallMT != nil {
		err = contract.CtxErr(cctx)
		if err == nil {
			prog.Stage("preinstall_mt", fmt.Sprintf("实例 %d 正在预装 MT 管理器", i))
			err = fx.PreinstallMT(cctx)
		}
	}
	// An installer rollback may still need the running guest. All other outcomes shut it down on a separate deadline.
	installerUnsafe := fx.KeepRunningOnError(err)
	var stopErr error
	var cleanupOutput string
	if !installerUnsafe {
		if err == nil {
			prog.Stage("create_stop", fmt.Sprintf("实例 %d 初始化做完，先 sync 再正常关机", i))
		} else {
			// Cleanup has its own deadline. Do not advance the failed setup's
			// clock or publish its completion estimate to other processes.
			publish(time.Now(), contract.Progress{
				Step: "create_stop", Message: fmt.Sprintf("实例 %d 初始化没做完，先 sync 再正常关机", i),
				Done: lastDone, Total: contract.ProgressTotal,
			})
		}
		sctx, scancel := context.WithTimeout(context.WithoutCancel(ctx), SetupStopTimeout)
		stopErr = fx.Stop(sctx)
		scancel()
		if err != nil && stopErr != nil {
			// The primary error stays in the cause chain; cleanup is a separate failure.
			cleanupOutput = errs.LogText(stopErr)
		} else if stopErr != nil {
			err = errs.WrapCause(errs.CodeOf(stopErr), stopErr, "实例 %d 已完成初始化，但未能正常关机：%s", i)
		}
	}
	if err == nil {
		err = setup.Attempt.Finish(cctx, i)
	}
	if err != nil {
		switch {
		case installerUnsafe:
		case ctx.Err() == nil && cctx.Err() == context.DeadlineExceeded:
			err = errs.Wrap(errs.Timeout, err, fmt.Sprintf("实例 %d 新建后的初始化 %.0f 分钟没做完", i, timeout.Minutes()))
		case ctx.Err() != nil && errs.CodeOf(err) != errs.Canceled:
			err = errs.Wrap(errs.Canceled, err, "已取消")
		}
		// Start (including a bridge restart) can say it left qemu running. The
		// cleanup above has since stopped it; persist the final state instead.
		if errs.CodeOf(err) == errs.Canceled {
			if stopErr == nil {
				err = errs.Wrap(errs.Canceled, err, "新建初始化已取消，已关机")
			} else {
				// Keep the cancellation code, but do not hide that the cleanup could not
				// confirm the shutdown: the emulator may still be running in the background.
				err = errs.Wrap(errs.Canceled, err, "新建初始化已取消，但关机未确认，模拟器可能仍在运行")
			}
		}
		if logFile == "" {
			logFile = fx.NewestLog(began)
		}
		e := errs.As(err)
		setup.recordFailure(i, err, logFile)
		advice := e.Advice
		if !installerUnsafe {
			if errs.CodeOf(err) == errs.Canceled && stopErr != nil {
				// The background emulator may still be running: confirm the shutdown before
				// pointing the user at resuming or deleting the instance.
				advice = "请先正常关闭该实例并确认已关机"
			} else {
				advice = fmt.Sprintf("请继续新建（命令行用 modavd create --resume %d）", i)
				if fx.PreinstallMT != nil {
					advice = fmt.Sprintf("请选择 MT 管理器 APK 后继续新建（命令行用 modavd create --resume %d --preinstall-mt-apk APK）", i)
				}
				if e.Advice != "" { // what to do about the cause comes first: resuming alone fails the same way
					advice = e.Advice + "。" + advice
				}
			}
		}
		if logFile != "" {
			if cleanupOutput != "" {
				cleanupOutput += "\n"
			}
			cleanupOutput += logFile
		}
		return &errs.Error{Code: e.Code, Message: fmt.Sprintf("ModAVD 实例 %d 新建失败：%s", i, e.Message),
			Advice: advice, Cause: err, Output: cleanupOutput}
	}
	prog.Stage("done", fmt.Sprintf("实例 %d 新建完成，已关机；第一次开机不用再做初始化", i))
	if !req.Resume {
		if err := SaveTiming(setup.Attempt.Root, k, timing); err != nil {
			setup.Log.Debugf("create timing (%s): %v", k, err)
		}
	}
	setup.Log.Infof("实例 %d 新建完成", i)
	return fx.Complete(ctx)
}

func (setup Setup) recordFailure(i int, err error, logFile string) {
	if writeErr := setup.Attempt.Set(i, Failed, errs.As(err).Message, logFile); writeErr != nil {
		setup.Log.Warnf("未能保存实例 %d 的新建失败记录", i)
		setup.Log.Infof("%s", errs.LogText(writeErr))
	}
}
