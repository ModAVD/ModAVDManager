// Package gles32 manages the experimental OpenGL ES 3.2 reporting switch on classic bridge instances.
package guesttune

import (
	"context"
	"fmt"
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const (
	// MetaKey is instances.<i>.gles32 in mas-avd.json: true once `gles32 <i> on` wrote the line, false after off.
	// Absent on every instance that never had it.
	MetaKey = "gles32"
	// guestDir is where the script is pushed to; removed after each run.
	guestDir = "/data/local/tmp/modavd-gles32"
	// scriptTimeout bounds one run of the guest script.
	scriptTimeout = 2 * time.Minute
	// pushTimeout bounds the push of the script.
	pushTimeout = time.Minute
)

// The results of the guest script's runs (the word after RESULT).
const (
	ResultOn         = "on"
	ResultOff        = "off"
	ResultPendingOn  = "pending-on"
	ResultPendingOff = "pending-off"
	ResultReboot     = "reboot"
	ResultAlready    = "already"
	ResultNotWriting = "not-writable"
)

// GLES32ReasonNoBridge is the errs.Reason of the switch's refusal on an instance that does not boot with a writable
// system (errs.NotReady): the manager offers the bridge by it.
const GLES32ReasonNoBridge = "gles32_no_bridge"

// GLES32PlayStoreNote is the note on the result when the instance has the Play Store: the store keeps what it knew of
// the device.
const GLES32PlayStoreNote = "Play 商店会记着旧的设备信息；要它按新版本重新判断兼容，到 设置 → 应用 → Google Play 商店 → 存储，清除数据（账号不会退出）"

// GLES32Result is the result of `modavd gles32`.
type GLES32Result struct {
	Index  int    `json:"index"`
	Action string `json:"action"`
	// State is what the guest has after the action: on (the line is in and the guest reports 196610), off (neither),
	// pending-on / pending-off (the line and the reported version disagree: a cold boot is still to come).
	State     string   `json:"state"`
	Enabled   bool     `json:"enabled"`   // State is on
	Prop      string   `json:"prop"`      // ro.opengles.version as the guest reports it
	Restarted bool     `json:"restarted"` // it was shut down and booted cold
	Stopped   bool     `json:"stopped"`   // it was off before and is off again
	Notes     []string `json:"notes"`
	Warnings  []string `json:"warnings"`
}

// GLES32ScriptRun holds the parsed stdout of the guest GLES 3.2 script.
type GLES32ScriptRun struct {
	Ran    bool
	Result string
	Lines  []string
}

// GLES32Service runs GLES 3.2 checks and toggles on one ModAVD root.
type GLES32Service struct {
	Root                    *root.Root
	Log                     *logx.Logger
	ADB                     *adb.Client
	Shell                   func(ctx context.Context, i int, command string, timeout time.Duration) adb.Result
	Instance                func(i int) (*avd.Instance, error)
	NotCreated              func(i int, action string) error
	StrictEngine            func(in *avd.Instance) (engine.Spec, error)
	BridgeCheck             func(i int, cfg *avd.Ini) error
	LockBridgeOperation     func(i int) (*host.FileLock, error)
	OverlayPendingError     func(i int) error
	FindQemu                func(i int) (host.Process, bool, error)
	QemuWindowed            func(p host.Process) (bool, bool)
	NotRunningErr           func(i int) error
	StartBridgeLocked       func(ctx context.Context, i int, window bool) (warnings []string, err error)
	StopInstance            func(ctx context.Context, i int) (warnings []string, err error)
	InstallerXNeedsRecovery func(err error) bool
	PlayStoreWanted         func(i int) bool
	ParseRun                func(out string) GLES32ScriptRun
	RunScriptOverride       func(ctx context.Context, i int, action string) (GLES32ScriptRun, error)
}

func (s *GLES32Service) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

// GLES32Record reports whether instances.<i>.gles32 is true.
func GLES32Record(meta *jsonord.Obj) bool {
	if meta == nil {
		return false
	}
	b, ok := meta.Get(MetaKey).BoolVal()
	return ok && b
}

// Wanted reports whether the switch is on (bridge uninstall refuses).
func (s *GLES32Service) Wanted(i int) bool {
	return GLES32Record(s.Root.InstanceMeta(i))
}

// SetWanted persists instances.<i>.guesttune.
func (s *GLES32Service) SetWanted(i int, on bool) error {
	return s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(MetaKey, jsonord.NewBool(on))
		return nil
	})
}

// Check validates action, instance, engine, and bridge prerequisites without locking or booting.
func (s *GLES32Service) Check(i int, action string) error {
	_, err := s.check(i, action)
	return err
}

func (s *GLES32Service) check(i int, action string) (*avd.Instance, error) {
	if !root.CurrentPlatform().Windows() {
		return nil, errs.New(errs.Unsupported, "当前平台暂不支持此操作")
	}
	switch action {
	case "on", "off", "status":
	default:
		return nil, errs.Newf(errs.Usage, "只能是 on、off 或 status，收到「%s」", action)
	}
	in, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	if err := s.NotCreated(i, "不能改它报的 GLES 版本"); err != nil {
		return nil, err
	}
	if action != "status" {
		// The engine first: a new-engine instance would otherwise hear about
		// the missing bridge, while the page hides this entry altogether.
		spec, err := s.StrictEngine(in)
		if err != nil {
			return nil, err
		}
		if err := engine.RequireFeature(spec, spec.Features.GLES32, "报告 GLES 3.2"); err != nil {
			return nil, err
		}
		if err := s.BridgeCheck(i, in.Config); err != nil {
			return nil, err
		}
	}
	return in, nil
}

// RunScript runs the guest script's action on instance i (running) as root; the push directory is removed afterwards.
func (s *GLES32Service) RunScript(ctx context.Context, i int, action string) (GLES32ScriptRun, error) {
	serial := s.Root.Ports().Serial(i)
	sh := func(cmd string, timeout time.Duration) adb.Result { return s.Shell(ctx, i, cmd, timeout) }
	if res := sh("su 0 rm -rf "+guestDir+" && mkdir -p "+guestDir, 0); res.Code != 0 {
		return GLES32ScriptRun{}, errs.Newf(errs.LaunchFailed, "实例 %d 无法创建 GLES 3.2 所需的临时文件夹", i).
			WithOutput(fmt.Sprintf("%s (exit %d): %s", guestDir, res.Code, contract.Tail(res.Out, 300))).WithAdvice("重新启动实例后再试")
	}
	defer sh("su 0 rm -rf "+guestDir, 0)
	script, err := guest.LocalFile(filepath.Join(os.TempDir(), "modavd-guest"), guest.GLES32)
	if err != nil {
		return GLES32ScriptRun{}, errs.Wrap(errs.Internal, err, fmt.Sprintf("电脑无法为实例 %d 准备 GLES 3.2 所需的文件", i)).
			WithOutput(guest.GLES32 + ": " + err.Error()).WithAdvice("检查电脑的剩余存储空间后再试")
	}
	res := s.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: pushTimeout, Reregister: true},
		"push", script, guestDir+"/"+guest.GLES32)
	if res.Code != 0 {
		return GLES32ScriptRun{}, errs.Newf(errs.LaunchFailed, "无法将 GLES 3.2 所需的文件传到实例 %d", i).
			WithOutput(fmt.Sprintf("%s (exit %d): %s", guest.GLES32, res.Code, contract.Tail(res.Out, 300))).WithAdvice("重新启动实例后再试")
	}
	res = sh(fmt.Sprintf("su 0 sh %s/%s %s", guestDir, guest.GLES32, action), scriptTimeout)
	run := s.ParseRun(res.Out)
	run.Ran = true
	if run.Result == "" {
		msg := fmt.Sprintf("实例 %d 无法读取 GLES 3.2 设置，没能识别原因", i)
		switch action {
		case "on":
			msg = fmt.Sprintf("实例 %d 未能开启 GLES 3.2，没能识别原因", i)
		case "off":
			msg = fmt.Sprintf("实例 %d 未能关闭 GLES 3.2，没能识别原因", i)
		}
		return run, errs.New(errs.LaunchFailed, msg).
			WithOutput(fmt.Sprintf("%s (exit %d): %s", action, res.Code, contract.Tail(res.Out, 300))).WithAdvice("重新启动实例后再试")
	}
	return run, nil
}

func (s *GLES32Service) runScript(ctx context.Context, i int, action string) (GLES32ScriptRun, error) {
	if s.RunScriptOverride != nil {
		return s.RunScriptOverride(ctx, i, action)
	}
	return s.RunScript(ctx, i, action)
}

func failedErr(i int, action string, run GLES32ScriptRun) error {
	msg := fmt.Sprintf("实例 %d 的 GLES 3.2 开关没做成（%s %s）", i, action, run.Result)
	if len(run.Lines) > 0 {
		msg += "：" + run.Lines[len(run.Lines)-1]
	}
	if run.Result == ResultNotWriting {
		e := errs.New(errs.NotReady, msg).WithAdvice(fmt.Sprintf("实例的系统镜像不可写：先运行 modavd bridge %d install，再试一次", i))
		return errs.WithDetail(e, errs.Reason, GLES32ReasonNoBridge)
	}
	return errs.New(errs.LaunchFailed, msg)
}

func (s *GLES32Service) status(ctx context.Context, i int, res *GLES32Result) error {
	run, err := s.runScript(ctx, i, "status")
	if err != nil {
		return err
	}
	switch run.Result {
	case ResultOn, ResultOff, ResultPendingOn, ResultPendingOff:
	default:
		return failedErr(i, "status", run)
	}
	res.State, res.Enabled, res.Prop = run.Result, run.Result == ResultOn, ""
	for _, l := range run.Lines {
		if p, ok := strings.CutPrefix(l, "prop "); ok {
			res.Prop = strings.TrimSpace(p)
		} else if l == "prop" {
			res.Prop = ""
		}
	}
	return nil
}

// Run executes `modavd gles32 <i> on|off|status`.
func (s *GLES32Service) Run(ctx context.Context, i int, action string) (*GLES32Result, error) {
	if _, err := s.check(i, action); err != nil {
		return nil, err
	}
	lock, err := s.LockBridgeOperation(i)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()
	if action != "status" {
		if err := s.OverlayPendingError(i); err != nil {
			return nil, err
		}
	}

	res := &GLES32Result{Index: i, Action: action, Notes: []string{}, Warnings: []string{}}
	p, wasRunning, err := s.FindQemu(i)
	if err != nil {
		return nil, err
	}
	windowed := false
	if wasRunning {
		windowed, _ = s.QemuWindowed(p)
	}
	if action == "status" {
		if !wasRunning {
			return nil, s.NotRunningErr(i)
		}
		return res, s.status(ctx, i, res)
	}

	warn := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		s.log().Warnf("%s", msg)
		res.Warnings = append(res.Warnings, msg)
	}
	// ours: the last start was this call's (one that is busy found another start under way, not to be stopped)
	ours := false
	boot := func() error {
		w, err := s.StartBridgeLocked(ctx, i, windowed)
		ours = errs.CodeOf(err) != errs.Busy
		if err != nil {
			return err
		}
		res.Warnings = append(res.Warnings, w...)
		return nil
	}
	restart := func() error {
		w, err := s.StopInstance(ctx, i)
		res.Warnings = append(res.Warnings, w...)
		if err != nil {
			return err
		}
		res.Restarted = true
		return boot()
	}
	fail := func(err error) (*GLES32Result, error) {
		if wasRunning || !ours || s.InstallerXNeedsRecovery(err) {
			return res, err
		}
		w, serr := s.StopInstance(context.WithoutCancel(ctx), i)
		res.Warnings = append(res.Warnings, w...)
		if serr != nil {
			warn("实例 %d 原来是关着的，没做成后也没能关机：%s", i, errs.As(serr).Error())
			return res, err
		}
		res.Stopped = true
		s.log().Infof("实例 %d 原来是关着的，没做成后已经关机", i)
		return res, err
	}
	if !wasRunning {
		if err := boot(); err != nil {
			return fail(err)
		}
	}

	want, pending := ResultOn, ResultPendingOn
	if action == "off" {
		want, pending = ResultOff, ResultPendingOff
	}
	run, err := s.runScript(ctx, i, action)
	if err == nil && run.Result != ResultReboot && run.Result != ResultAlready {
		err = failedErr(i, action, run)
	}
	if err != nil {
		return fail(err)
	}
	if err := s.SetWanted(i, action == "on"); err != nil {
		return fail(err)
	}
	needBoot := run.Result == ResultReboot
	if !needBoot {
		if err := s.status(ctx, i, res); err != nil {
			return fail(err)
		}
		needBoot = res.State == pending
	}
	if needBoot {
		if err := restart(); err != nil {
			return fail(err)
		}
	}
	if err := s.status(ctx, i, res); err != nil {
		return fail(err)
	}
	if res.State != want {
		return fail(errs.Newf(errs.LaunchFailed, "实例 %d 冷启动后 ro.opengles.version 是「%s」（%s），和「%s」对不上", i, res.Prop, res.State, action).
			WithAdvice(fmt.Sprintf("运行 modavd gles32 %d status 再看一次；还不对就把这条 %s 的输出发给维护者", i, action)))
	}
	if s.PlayStoreWanted(i) {
		res.Notes = append(res.Notes, GLES32PlayStoreNote)
	}
	if !wasRunning {
		w, err := s.StopInstance(ctx, i)
		res.Warnings = append(res.Warnings, w...)
		if err != nil {
			return res, err
		}
		res.Stopped = true
	}
	return res, nil
}
