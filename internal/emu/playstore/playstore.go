// Package playstore installs, uninstalls, checks status, and queries GSF ID
// for the Google Play Store inside classic and Next emulator instances.
package playstore

import (
	"context"
	"fmt"
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
	psdata "modavd/internal/playstore"
	"modavd/internal/root"
)

const (
	// MetaKey is instances.<i>.playStore in mas-avd.json.
	MetaKey       = "playStore"
	guestDir      = "/data/local/tmp/modavd-playstore"
	scriptTimeout = 5 * time.Minute
	pushTimeout   = 5 * time.Minute
)

// The results of the guest script's runs (the word after RESULT).
const (
	ResultInstalled   = "installed"
	ResultPartial     = "partial"
	ResultAbsent      = "absent"
	ResultReboot      = "reboot"
	ResultGone        = "gone"
	ResultNotWritable = "not-writable"
	ResultFailure     = "failed"
	ResultOK          = "ok"
	ResultNoID        = "no-id"
)

// UndoneAtBoot is the line of an install's undo when some of it takes effect at the next boot.
const UndoneAtBoot = "undone from the next boot"

// UncertifiedURL is where a GSF ID is registered.
const UncertifiedURL = "https://www.google.com/android/uncertified/"

// Values of errs.Reason on the store's refusals.
const (
	ReasonFiles       = "playstore_files_missing"
	ReasonNoBridge    = "no_bridge"
	ReasonUnsupported = "unsupported_guest"
	ReasonNoGSFID     = "no_gsf_id"
)

// Result is the result of `modavd playstore`.
type Result struct {
	Index     int      `json:"index"`
	Action    string   `json:"action"`
	State     string   `json:"state"`
	Installed bool     `json:"installed"`
	Files     []string `json:"files"`
	Restarted bool     `json:"restarted"`
	Stopped   bool     `json:"stopped"`
	Warnings  []string `json:"warnings"`
}

// GSFIDResult is the result of `modavd playstore <i> gsfid`.
type GSFIDResult struct {
	Index   int    `json:"index"`
	Decimal string `json:"decimal"`
	Hex     string `json:"hex"`
}

// ScriptRun is one run of the guest script.
type ScriptRun struct {
	Result string
	Lines  []string
	Ran    bool
}

// Record reads instances.<i>.playStore: ResultInstalled (true), ResultPartial ("partial"), or "".
func Record(meta *jsonord.Obj) string {
	if meta == nil {
		return ""
	}
	v := meta.Get(MetaKey)
	if b, ok := v.BoolVal(); ok && b {
		return ResultInstalled
	}
	if s, ok := v.Str(); ok && s == ResultPartial {
		return ResultPartial
	}
	return ""
}

// ParseRun splits the script's output into its lines and the RESULT word (the last one wins).
func ParseRun(out string) ScriptRun {
	run := ScriptRun{Lines: []string{}}
	for _, line := range contract.OutputLines(out) {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "RESULT "):
			run.Result = strings.TrimSpace(strings.TrimPrefix(line, "RESULT "))
		default:
			run.Lines = append(run.Lines, line)
		}
	}
	return run
}

// FileLines filters status lines about files and the placeholder.
func FileLines(lines []string) []string {
	out := []string{}
	for _, l := range lines {
		for _, p := range []string{"play ", "image ", "absent ", "staged ", "stub ", "package "} {
			if strings.HasPrefix(l, p) {
				out = append(out, l)
				break
			}
		}
	}
	return out
}

// NotRunning returns the standard "instance not running" error for bridge/playstore/ksu operations.
func NotRunning(i int) error {
	return errs.Newf(errs.Unsupported, "实例 %d 没开机", i).WithAdvice(fmt.Sprintf("先 modavd start %d", i))
}

// Service manages Play Store operations using callbacks into the core emulator manager.
type Service struct {
	Root                    *root.Root
	Log                     *logx.Logger
	ADB                     *adb.Client
	Shell                   func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result
	RequireWindows          func() error
	Instance                func(i int) (*avd.Instance, error)
	StrictEngineAt          func(i int, action string) (engine.Spec, error)
	RequireBootableEngine   func(in *avd.Instance) error
	RequireEngineFeature    func(spec engine.Spec, have bool, feature string) error
	NotCreated              func(i int, action string) error
	BridgeError             func(i int, cfg *avd.Ini) error
	FilesReady              func(dir string) bool
	LockBridgeOperation     func(i int) (*host.FileLock, error)
	OverlayPendingError     func(i int) error
	FindQemu                func(i int) (host.Process, bool, error)
	QemuWindowed            func(p host.Process) (bool, bool)
	StartBridgeLocked       func(ctx context.Context, i int, window bool) ([]string, error)
	StopInstance            func(ctx context.Context, i int) ([]string, error)
	InstallerXNeedsRecovery func(err error) bool
	RunScriptOverride       func(ctx context.Context, i int, action string) (ScriptRun, error)
}

func (s *Service) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

// Dir is <runtime-sdk>/playstore.
func (s *Service) Dir() string {
	return filepath.Join(s.Root.RuntimeSDK(), root.PlayStoreDir)
}

// Ready checks that all 5 pinned Play Store files are present and valid.
func (s *Service) Ready() error {
	dir := s.Dir()
	check := s.FilesReady
	if check == nil {
		check = func(d string) bool { return root.PlayStoreComponent().Complete(d) }
	}
	if check(dir) {
		return nil
	}
	e := errs.New(errs.NotReady, "Google Play 商店所需的文件缺失或未通过校验").WithOutput(dir).
		WithAdvice("请导入 Google Play 商店组件文件")
	return errs.WithDetail(e, errs.Reason, ReasonFiles)
}

// Wanted reports whether instances.<i>.playStore indicates installed or partial.
func (s *Service) Wanted(i int) bool {
	return Record(s.Root.InstanceMeta(i)) != ""
}

// SetWanted writes a boolean playStore metadata entry.
func (s *Service) SetWanted(i int, on bool) error {
	return s.SetRecord(i, jsonord.NewBool(on))
}

// SetRecord writes a raw playStore metadata value.
func (s *Service) SetRecord(i int, v *jsonord.Value) error {
	return s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(MetaKey, v)
		return nil
	})
}

// Check validates preconditions before taking locks or booting.
func (s *Service) Check(i int, action string) error {
	_, err := s.check(i, action)
	return err
}

// builtIn: the image has the store, so its status needs neither a running guest nor the store's files.
func builtIn(in *avd.Instance, action string) bool { return action == "status" && in.NextPlay() }

func (s *Service) check(i int, action string) (*avd.Instance, error) {
	// Other hosts have the store only as part of the image: asking about it is all they can do.
	if err := s.RequireWindows(); err != nil && action != "status" {
		return nil, err
	}
	switch action {
	case "install", "uninstall", "status", "gsfid":
	default:
		return nil, errs.Newf(errs.Usage, "只能是 install、uninstall、status 或 gsfid，收到「%s」", action)
	}
	in, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	spec, err := s.StrictEngineAt(i, "没有修改")
	if err != nil {
		return nil, err
	}
	in.Engine = spec.Kind
	if in.LegacyNext() && action != "gsfid" {
		return nil, s.RequireBootableEngine(in)
	}
	if in.Engine == engine.Next && (action == "install" || action == "uninstall") {
		return nil, errs.WithDetail(errs.New(errs.Unsupported, "这个实例的系统镜像自带 Google Play 商店，不支持安装或移除"), errs.Reason, ReasonUnsupported)
	}
	if !builtIn(in, action) {
		if err := s.RequireEngineFeature(spec, spec.Features.PlayStore, "Google Play 商店"); err != nil {
			return nil, err
		}
	}
	if err := s.NotCreated(i, "不能装卸 Google Play 商店"); err != nil {
		return nil, err
	}
	if action == "install" {
		if err := s.BridgeError(i, in.Config); err != nil {
			return nil, err
		}
		if err := s.Ready(); err != nil {
			return nil, err
		}
	}
	return in, nil
}

// RunScript pushes playstore.sh (and component files for install) and runs action inside guest i.
func (s *Service) RunScript(ctx context.Context, i int, action string) (ScriptRun, error) {
	serial := s.Root.Ports().Serial(i)
	sh := func(cmd string, timeout time.Duration) adb.Result { return s.Shell(ctx, i, cmd, timeout) }
	if res := sh("su 0 rm -rf "+guestDir+" && mkdir -p "+guestDir, 0); res.Code != 0 {
		return ScriptRun{}, errs.Newf(errs.LaunchFailed, "实例 %d 无法创建 Google Play 商店所需的临时文件夹", i).
			WithOutput(fmt.Sprintf("%s (exit %d): %s", guestDir, res.Code, contract.Tail(res.Out, 300))).WithAdvice("重新启动实例后再试")
	}
	defer sh("su 0 rm -rf "+guestDir, 0)

	tmp, err := os.MkdirTemp("", "modavd-playstore-")
	if err != nil {
		return ScriptRun{}, errs.Wrap(errs.Internal, err, "无法在电脑上创建 Google Play 商店的临时文件夹")
	}
	defer os.RemoveAll(tmp)
	files, name := psdata.Files, guest.PlayStore
	list := filepath.Join(tmp, "files.txt")
	if err := os.WriteFile(list, []byte(psdata.ManifestFor(files)), 0o644); err != nil {
		return ScriptRun{}, errs.Wrap(errs.Internal, err, "无法保存 Google Play 商店的组件清单")
	}
	script, err := guest.LocalFile(filepath.Join(os.TempDir(), "modavd-guest"), name)
	if err != nil {
		return ScriptRun{}, errs.Wrap(errs.Internal, err, fmt.Sprintf("电脑无法为实例 %d 准备 Google Play 商店所需的文件", i)).
			WithOutput(name + ": " + err.Error()).WithAdvice("检查电脑的剩余存储空间后再试")
	}
	pushes := []string{script, list}
	if action == "install" {
		for _, f := range files {
			pushes = append(pushes, filepath.Join(s.Dir(), f.Name))
		}
	}
	for _, local := range pushes {
		res := s.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: pushTimeout, Reregister: true},
			"push", local, guestDir+"/"+filepath.Base(local))
		if res.Code != 0 {
			return ScriptRun{}, errs.Newf(errs.LaunchFailed, "无法将 Google Play 商店所需的文件传到实例 %d", i).
				WithOutput(fmt.Sprintf("%s (exit %d): %s", filepath.Base(local), res.Code, contract.Tail(res.Out, 300))).WithAdvice("重新启动实例后再试")
		}
	}
	res := sh(fmt.Sprintf("su 0 sh %s/%s %s %s", guestDir, name, action, guestDir), scriptTimeout)
	run := ParseRun(res.Out)
	run.Ran = true
	if run.Result == "" {
		msg := fmt.Sprintf("实例 %d 无法确认 Google Play 商店的安装状态，没能识别原因", i)
		switch action {
		case "install":
			msg = fmt.Sprintf("实例 %d 未能完成 Google Play 商店的安装，没能识别原因", i)
		case "uninstall":
			msg = fmt.Sprintf("实例 %d 未能完成 Google Play 商店的卸载，没能识别原因", i)
		case "gsfid":
			msg = fmt.Sprintf("实例 %d 未能获取 Google 服务框架 ID，没能识别原因", i)
		}
		return run, errs.New(errs.LaunchFailed, msg).
			WithOutput(fmt.Sprintf("%s (exit %d): %s", action, res.Code, contract.Tail(res.Out, 300))).WithAdvice("重新启动实例后再试")
	}
	return run, nil
}

func (s *Service) runScript(ctx context.Context, i int, action string) (ScriptRun, error) {
	if s.RunScriptOverride != nil {
		return s.RunScriptOverride(ctx, i, action)
	}
	return s.RunScript(ctx, i, action)
}

func failed(i int, action string, run ScriptRun) error {
	msg := fmt.Sprintf("实例 %d 无法确认 Google Play 商店的安装状态，没能识别原因", i)
	switch action {
	case "install":
		msg = fmt.Sprintf("实例 %d 未能完成 Google Play 商店的安装，没能识别原因", i)
	case "uninstall":
		msg = fmt.Sprintf("实例 %d 未能完成 Google Play 商店的卸载，没能识别原因", i)
	case "gsfid":
		msg = fmt.Sprintf("实例 %d 未能获取 Google 服务框架 ID，没能识别原因", i)
	}
	output := action + ": " + run.Result + "\n" + strings.Join(run.Lines, "\n")
	switch {
	case run.Result == ResultNotWritable:
		e := errs.Newf(errs.NotReady, "实例 %d 的系统文件当前不可修改", i).WithOutput(output).WithAdvice("请先给这个实例安装执行桥")
		return errs.WithDetail(e, errs.Reason, ReasonNoBridge)
	case action == "install" && run.Result == ResultPartial:
		return errs.Newf(errs.LaunchFailed, "实例 %d 未能安装 Google Play 商店，部分文件未能恢复原状", i).WithOutput(output).WithAdvice("请先卸载实例中的 Google Play 商店组件")
	case action == "install" && run.Result == ResultFailure:
		return errs.Newf(errs.LaunchFailed, "实例 %d 未能安装 Google Play 商店，这次写入的文件已撤回", i).WithOutput(output)
	}
	return errs.New(errs.LaunchFailed, msg).WithOutput(output)
}

func noGSFID(i int) error {
	e := errs.Newf(errs.NotReady, "实例 %d 还没有 GSF ID", i).
		WithAdvice("Google 服务框架联网登记后才有：开着网等一两分钟，再试一次")
	return errs.WithDetail(e, errs.Reason, ReasonNoGSFID)
}

// ParseGSFID reads a gsfid run's decimal line and computes hex locally.
func ParseGSFID(i int, run ScriptRun) (*GSFIDResult, error) {
	switch run.Result {
	case ResultOK:
	case ResultNoID:
		return nil, noGSFID(i)
	default:
		return nil, failed(i, "gsfid", run)
	}
	for _, l := range run.Lines {
		d, ok := strings.CutPrefix(l, "decimal ")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(d), 10, 64)
		if err != nil {
			return nil, errs.Newf(errs.LaunchFailed, "实例 %d 返回的 Google 服务框架识别码无效", i).WithOutput(d)
		}
		if n == 0 {
			return nil, noGSFID(i)
		}
		return &GSFIDResult{Index: i, Decimal: strconv.FormatInt(n, 10), Hex: strconv.FormatUint(uint64(n), 16)}, nil
	}
	return nil, noGSFID(i)
}

// Run installs, uninstalls, or checks (status) the Google Play Store on instance i.
func (s *Service) Run(ctx context.Context, i int, action string) (*Result, error) {
	if action == "gsfid" {
		return nil, errs.New(errs.Usage, "gsfid 用 PlayStoreGSFID")
	}
	in, err := s.check(i, action)
	if err != nil {
		return nil, err
	}
	if builtIn(in, action) {
		return &Result{Index: i, Action: action, State: "built-in", Installed: true, Files: []string{}, Warnings: []string{}}, nil
	}
	return s.runChecked(ctx, in, action)
}

func (s *Service) runChecked(ctx context.Context, in *avd.Instance, action string) (*Result, error) {
	i := in.Index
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

	res := &Result{Index: i, Action: action, Files: []string{}, Warnings: []string{}}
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
			return nil, NotRunning(i)
		}
		return res, s.status(ctx, i, res)
	}

	warn := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		s.log().Warnf("%s", msg)
		res.Warnings = append(res.Warnings, msg)
	}
	ours := false
	boot := func() error {
		warnings, err := s.StartBridgeLocked(ctx, i, windowed)
		ours = errs.CodeOf(err) != errs.Busy
		if err != nil {
			return err
		}
		res.Warnings = append(res.Warnings, warnings...)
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
	fail := func(err error) (*Result, error) {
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

	run, err := s.runScript(ctx, i, action)
	switch action {
	case "install":
		if err == nil && run.Result != ResultInstalled {
			err = failed(i, "install", run)
		}
		if err != nil {
			if run.Result == ResultPartial || run.Ran && run.Result == "" {
				res.State = ResultPartial
				if werr := s.SetRecord(i, jsonord.NewString(ResultPartial)); werr != nil {
					warn("实例 %d 记不下 Google Play 商店只装了一部分：%s", i, errs.As(werr).Error())
				}
			}
			if wasRunning && slices.Contains(run.Lines, UndoneAtBoot) {
				warn("实例 %d 撤回的改动有一部分要关机再开机后才生效", i)
			}
			return fail(err)
		}
		if err := s.SetWanted(i, true); err != nil {
			return fail(err)
		}
		if err := restart(); err != nil {
			return fail(err)
		}
	case "uninstall":
		if err != nil {
			return fail(err)
		}
		if run.Result == ResultReboot {
			if err := restart(); err != nil {
				return fail(err)
			}
			if run, err = s.runScript(ctx, i, "uninstall"); err != nil {
				return fail(err)
			}
		}
		if run.Result != ResultGone {
			return fail(failed(i, "uninstall", run))
		}
		if err := s.SetWanted(i, false); err != nil {
			return fail(err)
		}
	}
	if err := s.status(ctx, i, res); err != nil {
		return fail(err)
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

// GSFID reads instance i's GSF ID (`modavd playstore <i> gsfid`).
func (s *Service) GSFID(ctx context.Context, i int) (*GSFIDResult, error) {
	if _, err := s.check(i, "gsfid"); err != nil {
		return nil, err
	}
	lock, err := s.LockBridgeOperation(i)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()
	_, running, err := s.FindQemu(i)
	if err != nil {
		return nil, err
	}
	if !running {
		return nil, NotRunning(i)
	}
	run, err := s.runScript(ctx, i, "gsfid")
	if err != nil {
		return nil, err
	}
	return ParseGSFID(i, run)
}

func (s *Service) status(ctx context.Context, i int, res *Result) error {
	run, err := s.runScript(ctx, i, "status")
	if err != nil {
		return err
	}
	switch run.Result {
	case ResultInstalled, ResultPartial, ResultAbsent:
	default:
		return failed(i, "status", run)
	}
	res.State, res.Installed, res.Files = run.Result, run.Result == ResultInstalled, FileLines(run.Lines)
	return nil
}
