// Package launchapp validates Android package/activity targets and launches apps
// inside a running emulator instance (`start --launch` and `modavd launch`).
package appctl

import (
	"context"
	"fmt"
	"modavd/internal/emu/contract"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/errs"
	"modavd/internal/logx"
)

const (
	// AppLaunchTimeout is how long start --launch waits for the app to be the resumed activity.
	AppLaunchTimeout = 30 * time.Second
	appPollEvery     = 500 * time.Millisecond
	appMaxNameLen    = 255
)

// AppTarget is the app start --launch opens: a package, and optionally the activity (".Main" relative to the
// package, or the full class name); without one the package's launcher activity is looked up in the guest.
type AppTarget struct {
	Package  string
	Activity string
}

// ParseAppTarget reads "<package>" or "<package>/<activity>". The error is errs.InvalidArgument.
func ParseAppTarget(s string) (AppTarget, error) {
	pkg, act, hasAct := strings.Cut(s, "/")
	if !ValidPackage(pkg) {
		return AppTarget{}, errs.Newf(errs.InvalidArgument, "应用包名不对：「%s」（只能是 com.example.app 这样的 Java 包名，字母、数字、下划线和点）", s).
			WithAdvice("格式：<包名> 或 <包名>/<Activity>")
	}
	if hasAct && !validAppActivity(act) {
		return AppTarget{}, errs.Newf(errs.InvalidArgument, "Activity 名不对：「%s」（只能是类名，字母、数字、下划线和点，可以以点开头；不支持带 $ 的内部类）", act).
			WithAdvice("格式：<包名> 或 <包名>/<Activity>")
	}
	return AppTarget{Package: pkg, Activity: act}, nil
}

// Validate checks a target that did not come from ParseAppTarget.
func (a AppTarget) Validate() error {
	if !ValidPackage(a.Package) || a.Activity != "" && !validAppActivity(a.Activity) {
		s := a.Package
		if a.Activity != "" {
			s += "/" + a.Activity
		}
		_, err := ParseAppTarget(s)
		if err == nil {
			err = errs.Newf(errs.InvalidArgument, "应用包名不对：「%s」", s)
		}
		return err
	}
	return nil
}

func (a AppTarget) String() string {
	if a.Activity == "" {
		return a.Package
	}
	return a.Package + "/" + a.Activity
}

// ValidPackage reports whether s is a valid Android package name: at least two dot-separated segments,
// each starting with a letter followed by letters, digits, or underscores.
func ValidPackage(s string) bool {
	if s == "" || len(s) > appMaxNameLen {
		return false
	}
	segs := strings.Split(s, ".")
	if len(segs) < 2 {
		return false
	}
	for _, seg := range segs {
		if !javaName(seg, false) {
			return false
		}
	}
	return true
}

// validAppActivity: a class name, as a manifest writes it: ".Main" (relative to the package) or "com.example.Main".
func validAppActivity(s string) bool {
	if s == "" || len(s) > appMaxNameLen {
		return false
	}
	s = strings.TrimPrefix(s, ".")
	for _, seg := range strings.Split(s, ".") {
		if !javaName(seg, true) {
			return false
		}
	}
	return true
}

// javaName: ASCII letters, digits and '_' (a class name may start with '_'; a package segment starts with a letter).
func javaName(s string, classStart bool) bool {
	if s == "" {
		return false
	}
	for k, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case r == '_' && (k > 0 || classStart):
		case r >= '0' && r <= '9' && k > 0:
		default:
			return false
		}
	}
	return true
}

// What AppLaunch.State says about how the app got to the front (only set when OK).
const (
	// AppLaunched: the app had no process before the request (a cold start), or that could not be read.
	AppLaunched = "launched"
	// AppResumed: the app had a process but was not in front; this request brought it back.
	AppResumed = "resumed"
	// AppAlreadyRunning: a package without an activity was asked for and it was the resumed activity already; no
	// am start was sent.
	AppAlreadyRunning = "already-running"
)

// AppLaunch is what start --launch did (StartResult.App). OK means the app is the resumed activity; otherwise Code
// (errs.AppNotInstalled, errs.AppLaunchFailed, errs.Timeout, errs.Canceled), Message and Advice say why. The instance
// itself is up either way.
type AppLaunch struct {
	Package string `json:"package"`
	// Component is the activity that was started, "<package>/<class>"; empty when none was found, and when the app was
	// in front already (State already-running: nothing was looked up or started).
	Component string `json:"component,omitempty"`
	OK        bool   `json:"ok"`
	// State is how the app got to the front: AppLaunched, AppResumed or AppAlreadyRunning. Only set when OK.
	State   string  `json:"state,omitempty"`
	Seconds float64 `json:"seconds"`
	Code    string  `json:"code,omitempty"`
	Message string  `json:"message,omitempty"`
	Advice  string  `json:"advice,omitempty"`
	Output  string  `json:"output,omitempty"`
}

// Err is the failure as an error (nil when OK).
func (a *AppLaunch) Err() error {
	if a == nil || a.OK {
		return nil
	}
	return errs.New(a.Code, a.Message).WithAdvice(a.Advice).WithOutput(a.Output)
}

// Guest is how Launch reaches the guest; tests inject a fake. Every call carries the context it must stop with.
type Guest struct {
	Shell func(ctx context.Context, command string, timeout time.Duration) adb.Result
	// Timeout is how long the app has to become the resumed activity. A
	// positive Poll overrides the default retry schedule with a fixed interval.
	Timeout time.Duration
	Poll    time.Duration
}

// ForegroundTopScript prints "top: " and the first topResumedActivity / mResumedActivity line of dumpsys.
const ForegroundTopScript = `echo "top: $(dumpsys activity activities | grep -m1 -E 'topResumedActivity|mResumedActivity')"`

// Check installation, PID and (for a package-only launch) the foreground
// in one read-only shell. Preserve an empty pm reply even on exit code 0.
func appProbeScript(t AppTarget) string {
	cmd := `paths=$(pm path ` + t.Package + `); rc=$?
printf '%s\n' "$paths"
[ "$rc" = 0 ] && [ -n "$paths" ] || exit "$rc"
echo "pid: $(pidof ` + t.Package + `)"`
	if t.Activity == "" {
		cmd += "\n" + ForegroundTopScript
	}
	return cmd
}

// parseAppPid reads the "pid:" line of appProbeScript: running when it lists pids; ok=false when the line is missing
// or holds something that is no pid list (adb or the shell failed).
func parseAppPid(out string) (running, ok bool) {
	for _, line := range contract.OutputLines(out) {
		v, found := strings.CutPrefix(strings.TrimSpace(line), "pid:")
		if !found {
			continue
		}
		fields := strings.Fields(v)
		for _, f := range fields {
			for _, r := range f {
				if r < '0' || r > '9' {
					return false, false
				}
			}
		}
		return len(fields) > 0, true
	}
	return false, false
}

// Launch opens t in the guest and waits for it to be in front. It never returns an error: a failure is the result.
func Launch(ctx context.Context, g Guest, t AppTarget) *AppLaunch {
	if g.Timeout <= 0 {
		g.Timeout = AppLaunchTimeout
	}
	start := time.Now()
	res := &AppLaunch{Package: t.Package}
	fail := func(code, msg, advice string) *AppLaunch {
		res.OK, res.Code, res.Message, res.Advice = false, code, msg, advice
		res.Seconds = time.Since(start).Seconds()
		if ctx.Err() != nil {
			res.Code, res.Message, res.Advice, res.Output = errs.Canceled, "已取消", "", ""
		}
		return res
	}

	// pm path is exact (pm list packages matches by prefix) and prints nothing for a package that is not there.
	probe := g.Shell(ctx, appProbeScript(t), 20*time.Second)
	// A slow optional dumpsys can time out the entire command, losing
	// even the package line. Retry only the required read in that case.
	if installed, _ := parsePmPath(probe); probe.Code == -1 && !installed && ctx.Err() == nil {
		probe = g.Shell(ctx, "pm path "+t.Package, 10*time.Second)
	}
	if ctx.Err() != nil {
		return fail(errs.Canceled, "已取消", "")
	}
	switch installed, ok := parsePmPath(probe); {
	case installed:
	case ok:
		return fail(errs.AppNotInstalled, fmt.Sprintf("实例里没有安装应用 %s", t.Package),
			"先装上这个应用（modavd install <i> <apk>，或在实例里自己装），再用 --launch 打开")
	default:
		res.Output = fmt.Sprintf("exit %d: %s", probe.Code, contract.Tail(probe.Out, 200))
		return fail(errs.AppLaunchFailed, fmt.Sprintf("无法确认实例是否安装了应用 %s", t.Package), "")
	}

	// An unreadable PID counts as a cold start so callers wait for the app to load.
	running, _ := parseAppPid(probe.Out)
	component := ""
	if t.Activity != "" {
		component = t.Package + "/" + t.Activity
	} else {
		// A package already in front needs no launcher entry.
		alreadyRunning := func() *AppLaunch {
			res.OK, res.State = true, AppAlreadyRunning
			res.Seconds = time.Since(start).Seconds()
			return res
		}
		front, known := launchForeground(probe.Out)
		if known && front == t.Package {
			return alreadyRunning()
		}
		out := g.Shell(ctx, "cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER "+
			t.Package, 20*time.Second)
		c, ok := ParseLauncherComponent(t.Package, out.Out)
		if !ok {
			// The combined probe can lose the optional dumpsys output.
			// Only recheck if a missing entry would otherwise end the launch.
			if !known && ctx.Err() == nil {
				check := g.Shell(ctx, ForegroundTopScript, 10*time.Second)
				if pkg, valid := launchForeground(check.Out); ctx.Err() == nil && valid && pkg == t.Package {
					return alreadyRunning()
				}
			}
			res.Output = fmt.Sprintf("exit %d: %s", out.Code, contract.Tail(out.Out, 200))
			return fail(errs.AppLaunchFailed, fmt.Sprintf("未找到应用 %s 的桌面启动入口", t.Package),
				"如果应用确实已安装，请在实例里手动打开")
		}
		component = c
	}
	res.Component = component
	state := AppLaunched
	if running {
		state = AppResumed
	}

	if failed, why := amStartFailed(g.Shell(ctx, "am start -n "+component, 30*time.Second)); failed {
		res.Output = why
		return fail(errs.AppLaunchFailed, fmt.Sprintf("实例未能打开应用 %s，没能识别原因", t.Package), "")
	}

	// One deadline for the whole wait, and every look carries it: a look that hangs ends with it, and what comes back
	// after the deadline or a cancel is not taken as the app being in front.
	dctx, stop := context.WithTimeout(ctx, g.Timeout)
	defer stop()
	var regularRetry time.Time
	front := ""
	for dctx.Err() == nil {
		probe := g.Shell(dctx, ForegroundTopScript, 10*time.Second)
		if dctx.Err() != nil {
			break
		}
		if pkg, known := launchForeground(probe.Out); known && pkg != "" {
			front = pkg
			if pkg == t.Package {
				res.OK, res.State = true, state
				res.Seconds = time.Since(start).Seconds()
				return res
			}
		}
		// am can return just before the foreground switches. Fit one early
		// check in the first normal pause, including the time it takes.
		poll := g.Poll
		if poll <= 0 {
			poll = appPollEvery
			if regularRetry.IsZero() {
				regularRetry = time.Now().Add(appPollEvery)
				poll = 100 * time.Millisecond
			} else if remaining := time.Until(regularRetry); remaining > 0 {
				poll = remaining
			}
		}
		pause := time.NewTimer(poll)
		select {
		case <-dctx.Done():
		case <-pause.C:
		}
		pause.Stop()
	}
	if front == "" {
		front = "读不出来"
	}
	return fail(errs.Timeout, fmt.Sprintf("已发出打开 %s 的请求，但 %.0f 秒内它没有到前台（前台是：%s）",
		component, g.Timeout.Seconds(), front),
		"请查看实例中是否有等待处理的提示")
}

// parsePmPath reads `pm path <pkg>`: installed when a "package:" line is there; ok=false when the output is neither
// that nor empty (adb or pm itself failed).
func parsePmPath(r adb.Result) (installed, ok bool) {
	text := strings.TrimSpace(r.Out)
	for _, line := range contract.OutputLines(text) {
		if strings.HasPrefix(strings.TrimSpace(line), "package:") {
			return true, true
		}
	}
	return false, text == ""
}

// ParseLauncherComponent reads the last line of `cmd package resolve-activity --brief`: "<pkg>/<class>". The guest
// printed it, so it is checked like a name from the command line before it is put in a command.
func ParseLauncherComponent(pkg, out string) (string, bool) {
	var last string
	for _, line := range contract.OutputLines(out) {
		if l := strings.TrimSpace(line); l != "" {
			last = l
		}
	}
	p, class, found := strings.Cut(last, "/")
	if !found || p != pkg || !validAppActivity(class) {
		return "", false
	}
	return last, true
}

// amStartFailed: `am start` printed an error (it does not always exit non-zero). Only the diagnostic lines count
// ("Error: ...", "Error type N", "Exception occurred while executing ...", a SecurityException, "Permission Denial"):
// the "Starting: Intent { cmp=... }" line echoes the activity name, which may well contain a word like Exception, and
// the "Warning: Activity not started, its current task has been brought to the front" of an app that was running
// already is no failure.
func amStartFailed(r adb.Result) (bool, string) {
	text := strings.TrimSpace(r.Out)
	for _, line := range contract.OutputLines(text) {
		l := strings.TrimSpace(line)
		for _, prefix := range []string{"Error:", "Error type ", "Exception occurred", "java.lang.SecurityException", "Permission Denial"} {
			if strings.HasPrefix(l, prefix) {
				return true, contract.Tail(text, 300)
			}
		}
	}
	if r.Code != 0 {
		if text == "" {
			text = fmt.Sprintf("am start 退出码 %d", r.Code)
		}
		return true, contract.Tail(text, 300)
	}
	return false, ""
}

// LaunchResult is what `modavd launch` returns: the instance and what became of the app.
type LaunchResult struct {
	Instance int        `json:"instance"`
	App      *AppLaunch `json:"app"`
}

// LaunchService opens apps on running instances, checking instance readiness and locks through callbacks.
type LaunchService struct {
	Log          *logx.Logger
	CheckTarget  func(i int) error
	Stopping     func(i int) bool
	LockHeld     func(i int, kind string) bool
	BridgeTaskLk string
	Running      func(i int) (bool, error)
	NotCreated   func(i int, action string) error
	GuestOf      func(i int) Guest
}

func (s *LaunchService) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

// OpenApp is the end of Start with StartOptions.Launch: the instance is up, so a failure here is the result's, not
// the call's.
func (s *LaunchService) OpenApp(ctx context.Context, i int, t AppTarget) *AppLaunch {
	s.log().Infof("实例 %d 正在打开应用 %s", i, t)
	r := Launch(ctx, s.GuestOf(i), t)
	if r.OK {
		s.log().Infof("实例 %d 已打开应用 %s（%.1f 秒）", i, contract.OrText(r.Component, r.Package), r.Seconds)
	} else {
		s.log().Warnf("实例 %d 没能打开应用 %s：%s", i, t, r.Message)
		if r.Output != "" {
			s.log().Infof("%s", errs.LogText(r.Err()))
		}
	}
	return r
}

// LaunchApp opens t on a running instance (`modavd launch <i> <package>[/<activity>]`) and never boots anything.
func (s *LaunchService) LaunchApp(ctx context.Context, i int, t AppTarget) (*LaunchResult, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if err := s.CheckTarget(i); err != nil {
		return nil, err
	}
	switch {
	case s.Stopping(i):
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正在关机，不能打开应用", i),
			map[string]string{errs.Reason: "locked", errs.Lock: "stop"})
	case s.LockHeld(i, "start"):
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正在开机或做开机后设置，不能打开应用", i),
			map[string]string{errs.Reason: "locked", errs.Lock: "start"})
	case s.LockHeld(i, s.BridgeTaskLk):
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 的开机流程还没走完（在装执行桥，中间会关机再开机），不能打开应用", i).
			WithAdvice("请等当前操作完成后再打开应用"), map[string]string{errs.Reason: "locked", errs.Lock: s.BridgeTaskLk})
	case s.LockHeld(i, "bridge"):
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正在装卸执行桥、Google Play 商店或改 GLES 3.2 开关，不能打开应用", i).
			WithAdvice("请等当前操作完成后再打开应用"), map[string]string{errs.Reason: "locked", errs.Lock: "bridge"})
	}
	if running, err := s.Running(i); err != nil {
		return nil, err
	} else if !running {
		return nil, errs.Newf(errs.Unsupported, "ModAVD 实例 %d 没有在运行", i)
	}
	if err := s.NotCreated(i, "不能打开应用"); err != nil {
		return nil, err
	}
	app := s.OpenApp(ctx, i, t)
	return &LaunchResult{Instance: i, App: app}, nil
}

func validPackageName(s string) bool {
	if s == "" {
		return false
	}
	for k, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case k > 0 && (r >= '0' && r <= '9' || r == '_' || r == '.'):
		default:
			return false
		}
	}
	return true
}

var resumedMarkers = [...]string{"topResumedActivity=", "mResumedActivity:"}

// AppPresence reads the pid and top lines used by the guest launch probe.
// Missing output must not be interpreted as an exit.
func AppPresence(out string) (foreground string, process, ok bool) {
	// Multiple displays may report resumed activities. Prefer the explicit
	// top record and keep contradictory evidence from becoming an exit.
	lines := contract.OutputLines(out)
	for _, mark := range resumedMarkers {
		seen := false
		for _, line := range lines {
			top, found := strings.CutPrefix(strings.TrimSpace(line), "top:")
			if !found || !strings.Contains(top, mark) {
				continue
			}
			pkg, _, valid := resumedPackage(top)
			if !valid || (seen && pkg != foreground) {
				return "", false, false
			}
			foreground, seen = pkg, true
		}
		if seen {
			running, pidOK := parseAppPid(out)
			return foreground, running, pidOK
		}
	}
	return "", false, false
}

// An explicit null is a known empty foreground. Missing or malformed output is unknown.
func launchForeground(out string) (string, bool) {
	var top string
	for _, line := range contract.OutputLines(out) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "top:"); ok {
			top = strings.TrimSpace(v)
		}
	}
	pkg, _, known := resumedPackage(top)
	return pkg, known
}

func resumedPackage(line string) (pkg string, none, ok bool) {
	for _, mark := range resumedMarkers {
		k := strings.Index(line, mark)
		if k < 0 {
			continue
		}
		v := strings.TrimSpace(line[k+len(mark):])
		if v == "null" {
			return "", true, true
		}
		if p, ok := componentPackage(v); ok {
			return p, false, true
		}
		return "", false, false
	}
	return "", false, false
}

func componentPackage(s string) (string, bool) {
	for _, f := range strings.Fields(s) {
		f = strings.Trim(f, "{}")
		pkg, _, found := strings.Cut(f, "/")
		if !found {
			continue
		}
		return pkg, validPackageName(pkg)
	}
	return "", false
}
