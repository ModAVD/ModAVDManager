package window

// The manager's window program for the new engine (ENGINE-DESIGN §7.7, B6).
// QEMU always boots headless (-no-window). For a window, Linux starts the
// separate Fishtank component under ui/fishtank. Windows starts:
//
//	fishtank.exe @mas_<i> -fishtank <console port> -adb-server-port <root adb server port> -verbose
//
// It gets the same environment as the engine (the per-root LOCALAPPDATA / ANDROID_TMP included, so it
// finds the engine's registration) plus the keymap context. Closing its window shuts the guest down
// safely; Detach ends the program instead and leaves the engine running headless.
//
// Its PID is recorded in <root>\avd\.mas_<i>.window (PID, creation time, engine) and it is only ever
// taken and ended by that PID (plus creation time), never by name. After a manager restart the
// record is verified again against the process: our window program's path, @mas_<i> and
// -fishtank <console> in its command line, and a start not before the engine's.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/diag"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/emu/watch"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/keymap"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/windowfps"
	"modavd/internal/windowrec"
)

const windowProgramName = windowrec.ProgramName

func IsProgramName(name string) bool {
	if root.CurrentPlatform().Linux() {
		return filepath.Base(name) == root.LinuxWindowProgramName
	}
	return strings.EqualFold(filepath.Base(name), windowProgramName)
}

// ProcessOps provides replaceable process and window calls; zero fields use host defaults.
type ProcessOps struct {
	Find     func(uint32) (host.Process, bool)
	Image    func(host.Process) (string, error)
	Command  func(host.Process) ([]string, error)
	Wait     func(host.Process, time.Duration) bool
	Kill     func(host.Process) error
	Exited   func(host.Process, time.Duration) bool
	ExitCode func(host.Process) (uint32, bool)
	Alive    func(host.Process) bool
	Spawn    func(string, []string, host.StartOptions) (host.Process, error)
	Shown    func(uint32) (bool, int, error)
}

func (p *ProcessOps) useDefaults() {
	if p.Find == nil {
		p.Find = host.ProcessIdentity
	}
	if p.Image == nil {
		p.Image = host.Process.ImagePath
	}
	if p.Command == nil {
		p.Command = host.Process.CommandLine
	}
	if p.Wait == nil {
		p.Wait = host.Process.Wait
	}
	if p.Kill == nil {
		p.Kill = host.KillTree
	}
	if p.Exited == nil {
		p.Exited = host.Process.Wait
	}
	if p.ExitCode == nil {
		p.ExitCode = host.Process.ExitCode
	}
	if p.Alive == nil {
		p.Alive = host.Process.Alive
	}
	if p.Spawn == nil {
		p.Spawn = host.StartOrphan
	}
	if p.Shown == nil {
		p.Shown = host.WindowProgramWindowsShown
	}
}

const (
	DefaultStartWait   = 1500 * time.Millisecond
	DefaultWindowGrace = 15 * time.Second
	ExitWait           = 10 * time.Second
	ShowWait           = 3 * time.Second
	killWait           = 5 * time.Second
	startSlack         = 2 * time.Second
	lockWait           = 10 * time.Second
)

// Dependencies are the per-instance operations shared with the engine lifecycle.
type Dependencies struct {
	Root         *root.Root
	Log          *logx.Logger
	EngineEnv    func(int) ([]string, error)
	LockWindow   func(context.Context, int, time.Duration) (*host.FileLock, error)
	BootIdentity func(int, host.Process) windowrec.Record
	WriteAtomic  func(string, []byte, string) error
}

type ProcService struct {
	Dependencies
	process                ProcessOps
	startWait, windowGrace time.Duration
}

func NewProc(d Dependencies, p ProcessOps, startWait, windowGrace time.Duration) *ProcService {
	p.useDefaults()
	return &ProcService{Dependencies: d, process: p, startWait: startWait, windowGrace: windowGrace}
}

// NamesBoot checks the same recorded PID/creation data as the engine's setup marker.
func NamesBoot(r windowrec.Record, q host.Process) bool {
	return windowrec.NamesBoot(r.QemuPID, r.QemuCreated, r.EmulatorPID, r.EmulatorCreated, q)
}

// recordPath is <root>\avd\.mas_<i>.window.
func (m *ProcService) recordPath(i int) string {
	return windowrec.Path(m.Root, i)
}

// LogPath is <root>\logs\mas_<i>-window.log, the window program's output.
func (m *ProcService) LogPath(i int) string {
	return filepath.Join(m.Root.LogsDir(), root.AvdName(i)+"-window.log")
}

func (m *ProcService) Read(i int) (windowrec.Record, bool) {
	return windowrec.Read(m.Root, i)
}

func (m *ProcService) Write(i int, rec windowrec.Record) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return m.WriteAtomic(m.recordPath(i), b, "window")
}

// removeIf deletes the record when it is still rec's (a newer window program may have
// replaced it meanwhile).
func (m *ProcService) removeIf(i int, rec windowrec.Record) {
	if cur, ok := m.Read(i); ok && cur.PID == rec.PID && cur.Created == rec.Created {
		os.Remove(m.recordPath(i))
	}
}

// Remove deletes instance i's record (one of a boot that is over). Best effort, like
// the other leftovers under avd.
func (m *ProcService) Remove(i int) {
	os.Remove(m.recordPath(i))
}

// Dir and Exe use the same installed layout as
// the component check and the recorded-process identity check.
func Dir(r *root.Root) string { return r.WindowProgramLayout().Dir }
func Exe(r *root.Root) string { return windowrec.Exe(r) }

func Problem(r *root.Root) error {
	layout := r.WindowProgramLayout()
	missing := layout.MissingFiles()
	if len(missing) > 0 && missing[0] == filepath.Base(layout.Exe()) {
		if layout.Linux {
			return errs.New(errs.NotReady, "Linux 窗口程序未安装或无法运行").WithOutput(layout.Exe()).WithAdvice("请安装窗口组件，或选择后台启动")
		}
		return errs.New(errs.NotReady, "这套 ModAVD 缺少窗口程序").WithOutput(layout.Exe())
	}
	if len(missing) > 0 {
		return errs.New(errs.NotReady, "窗口程序缺少运行所需的文件").WithOutput(strings.Join(missing, "、"))
	}
	return nil
}

// Args is the window program's argument list.
func Args(avdName string, console, adbServerPort int) []string {
	if root.CurrentPlatform().Linux() {
		return []string{"@" + avdName, "-fishtank", strconv.Itoa(console), "-no-metrics", "-no-snapshot", "-no-audio"}
	}
	return []string{"@" + avdName, "-fishtank", strconv.Itoa(console),
		"-adb-server-port", strconv.Itoa(adbServerPort), "-verbose"}
}

// console is the console port the window program of instance i is started for: the one the
// running engine names in its runtime file when it can be read, else the root's plan.
func (m *ProcService) Console(i int, q *host.Process) int {
	if q != nil && q.PID != 0 {
		if rt, ok := adb.NextRuntimeOf(m.Root, *q, i); ok && rt.Console > 0 {
			return rt.Console
		}
	}
	return m.Root.Ports().Console(i)
}

// argsMatch: args name instance i's window program: @mas_<i> and -fishtank <console>.
func argsMatch(args []string, i, console int) bool {
	if !windowrec.NamesInstance(args, i) {
		return false
	}
	wantConsole := strconv.Itoa(console)
	for k, a := range args {
		if a == "-fishtank" && k+1 < len(args) && args[k+1] == wantConsole {
			return true
		}
	}
	return false
}

// Find returns the window program recorded for instance i when the record still names
// that process: same PID and creation time, our window program's path, @mas_<i> and
// -fishtank <console> in its command line and (when the engine process q is known) a start not
// before the engine's. Anything that cannot be verified counts as no window program, and nothing is
// acted on then.
func (m *ProcService) Find(i int, q *host.Process) (host.Process, bool) {
	p, _, err := m.Check(i, q)
	return p, err == nil
}

// Check is Find with the record and the reason it does not name the
// window program, for callers that report the mismatch (the rotation callback).
func (m *ProcService) Check(i int, q *host.Process) (host.Process, windowrec.Record, error) {
	rec, ok := m.Read(i)
	if !ok {
		return host.Process{}, windowrec.Record{}, errs.New(errs.NotReady, "窗口程序的启动记录不存在")
	}
	p, found := m.process.Find(rec.PID)
	if !found {
		return host.Process{}, rec, errs.New(errs.NotReady, "窗口程序已经退出").WithOutput(fmt.Sprintf("pid %d", rec.PID))
	}
	console := m.Console(i, q)
	res := windowrec.CheckResult(m.Root, i, rec, true, p,
		windowrec.Queries{Image: m.process.Image, Command: m.process.Command},
		func(args []string) bool { return argsMatch(args, i, console) })
	switch res.Step {
	case windowrec.StepMatch:
		// Every record and process check passed; the start time follows below.
	case windowrec.StepEngine:
		return host.Process{}, rec, errs.Newf(errs.NotReady, "窗口程序的记录属于引擎 %q，不是新引擎", rec.Engine)
	case windowrec.StepRecordCreated:
		return host.Process{}, rec, errs.New(errs.NotReady, "窗口程序的记录没有创建时间")
	case windowrec.StepProcess:
		return host.Process{}, rec, errs.New(errs.NotReady, "当前窗口程序与启动记录不符").WithOutput(fmt.Sprintf("pid %d, process mismatch", rec.PID))
	case windowrec.StepProcessCreated:
		return host.Process{}, rec, errs.New(errs.NotReady, "当前窗口程序与启动记录不符").WithOutput(fmt.Sprintf("pid %d, creation time mismatch", rec.PID))
	case windowrec.StepImageRead:
		return host.Process{}, rec, errs.New(errs.NotReady, "未能确认窗口程序来自哪套 ModAVD").WithOutput(fmt.Sprintf("pid %d, image query: %v", p.PID, res.Err))
	case windowrec.StepImageSame:
		return host.Process{}, rec, errs.New(errs.NotReady, "窗口程序不属于这套 ModAVD").WithOutput(fmt.Sprintf("image %s, expected %s", res.Path, Exe(m.Root)))
	case windowrec.StepImageUnknown:
		return host.Process{}, rec, errs.New(errs.NotReady, "未能确认窗口程序属于这套 ModAVD").WithOutput(fmt.Sprintf("image %s, expected %s", res.Path, Exe(m.Root)))
	case windowrec.StepCommandRead:
		return host.Process{}, rec, errs.New(errs.NotReady, "无法读取窗口程序的启动参数").WithOutput(fmt.Sprintf("pid %d, command line: %v", p.PID, res.Err))
	case windowrec.StepArgs:
		return host.Process{}, rec, errs.Newf(errs.NotReady, "窗口程序不是为实例 %d 启动的", i).WithOutput(fmt.Sprintf("expected @%s -fishtank %d", root.AvdName(i), console))
	}
	if q != nil && q.PID != 0 {
		// Check the exact QEMU boot even on an immediate restart.
		if root.CurrentPlatform().Linux() && !NamesBoot(rec, *q) {
			return host.Process{}, rec, errs.New(errs.NotReady, "窗口程序不属于这次开机").WithOutput(fmt.Sprintf("pid %d, boot identity mismatch", p.PID))
		}
		started, engineStarted := p.StartedAt(), q.StartedAt()
		// qemu may be created a moment after the launcher the window program was started
		// next to: only a clearly older process is a reused PID.
		if !started.IsZero() && !engineStarted.IsZero() && started.Add(startSlack).Before(engineStarted) {
			return host.Process{}, rec, errs.New(errs.NotReady, "窗口程序不是在这次开机时启动的").WithOutput(fmt.Sprintf("pid %d predates engine", p.PID))
		}
	}
	return p, rec, nil
}

// Environment is the window program's environment: the engine's (per-root LOCALAPPDATA and
// ANDROID_TMP, the private adb server port among them), the selected layout's Qt locations
// (RuntimeEnv), and the keymap context. A keymap that cannot be handed over is a
// warning, not a reason not to open the window.
func (m *ProcService) Environment(i int) ([]string, string, error) {
	env, err := m.EngineEnv(i)
	if err != nil {
		return nil, "", err
	}
	meta := m.Root.InstanceMeta(i)
	env = windowfps.Environment(env, windowfps.Enabled(meta))
	env = framegen.Environment(env, m.frameGeneration(i, framegen.FromMeta(meta)))
	if layout := m.Root.WindowProgramLayout(); layout.Linux {
		return linuxPlayerEnv(m.Root, layout.Dir, i, env), "", nil
	}
	env = RuntimeEnv(m.Root, env)
	if !root.CurrentPlatform().Windows() {
		return env, "", nil
	}
	settings, _ := instsettings.Load(avd.Dir(m.Root, i), nil)
	env = append(env, settings.NextWindowEnv()...)
	lock, err := m.Root.LockInstanceConfig(i)
	if err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的按键映射没交给窗口程序（%v），窗口照常打开", i, err)
		return env, "", nil
	}
	defer lock.Unlock()
	legacy, err := keymap.CheckNextLaunch(m.Root, i)
	if err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的按键映射没交给窗口程序（%v），窗口照常打开", i, err)
		return env, "", nil
	}
	extra, session := hostlaunch.NextKeymapEnv(m.Root, i, legacy)
	return append(env, extra...), session, nil
}

// frameGeneration is what of the instance's choice the window program can be started with. What it cannot do is left out
// with a warning: the window opens as usual.
func (m *ProcService) frameGeneration(i int, s framegen.Settings) framegen.Settings {
	off := framegen.Settings{Backend: framegen.Off, Upscale: framegen.Off}
	if s.Backend == framegen.Off && s.Upscale == framegen.Off {
		return off
	}
	if exe := Exe(m.Root); !framegen.Supported(exe) {
		m.Log.Warnf("实例 %d 的补帧和超分辨率未开启：窗口程序不支持，请更新 ModAVD", i)
		return off
	}
	if s.Backend == framegen.Off {
		return s
	}
	if err := framegen.Place(m.Root.SDK(), Dir(m.Root), s.Backend); err != nil {
		r, _ := framegen.RuntimeOf(s.Backend)
		if errors.Is(err, framegen.ErrMissing) {
			m.Log.Warnf("实例 %d 的补帧未开启：尚未下载 %s 组件", i, r.Name)
		} else {
			m.Log.Warnf("实例 %d 的补帧未开启：无法准备 %s 组件", i, r.Name)
			m.Log.Infof("%v", err)
		}
		s.Backend = framegen.Off
	}
	return s
}

// The player shares the engine's SDK, AVD home and private adb server, but
// loads its own Qt libraries. Keep the SDK launcher and manager environments clean.
func linuxPlayerEnv(r *root.Root, dir string, i int, env []string) []string {
	lib := filepath.Join(dir, "lib64")
	qt := filepath.Join(lib, "qt")
	env = append(slices.Clone(env),
		"MODAVD_FISHTANK_ROOT="+r.Dir,
		"MODAVD_INSTANCE_INDEX="+strconv.Itoa(i),
		"ANDROID_FISHTANK_DISCOVERY_TIMEOUT_SECS=60",
		"LD_LIBRARY_PATH="+lib+":"+filepath.Join(qt, "lib"),
		"QT_PLUGIN_PATH="+filepath.Join(qt, "plugins"),
		"QT_QPA_PLATFORM_PLUGIN_PATH="+filepath.Join(qt, "plugins", "platforms"),
		"QT_QPA_PLATFORM=xcb")
	if _, err := os.Stat(filepath.Join(dir, "fonts.conf")); err == nil {
		env = append(env, "FONTCONFIG_FILE="+filepath.Join(dir, "fonts.conf"))
	}
	return env
}

// RuntimeEnv points Qt and WebEngine at the chosen window
// layout only. Classic Qt DLLs are in lib64\qt\lib; standalone Qt DLLs
// sit next to the executable. Both keep plugins, WebEngine resources and
// the WebEngine child under lib64\qt.
func RuntimeEnv(r *root.Root, env []string) []string {
	dir := Dir(r)
	lib64 := filepath.Join(dir, "lib64")
	qt := filepath.Join(lib64, "qt")
	env = prependPath(env, dir, lib64, filepath.Join(qt, "lib"))
	return append(env,
		"QT_PLUGIN_PATH="+filepath.Join(qt, "plugins"),
		"QT_QPA_PLATFORM_PLUGIN_PATH="+filepath.Join(qt, "plugins", "platforms"),
		"QTWEBENGINEPROCESS_PATH="+filepath.Join(qt, "bin", "QtWebEngineProcess.exe"),
		"QTWEBENGINE_RESOURCES_PATH="+filepath.Join(qt, "resources"),
		"QTWEBENGINE_LOCALES_PATH="+filepath.Join(qt, "translations", "qtwebengine_locales"),
	)
}

// prependPath puts dirs in front of PATH: the last PATH entry (the one Windows uses when there are
// several), or a new one when env has none. Other names and entries are left alone.
func prependPath(env []string, dirs ...string) []string {
	prefix := strings.Join(dirs, string(os.PathListSeparator))
	env = slices.Clone(env)
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && strings.EqualFold(k, "PATH") {
			env[i] = "PATH=" + prefix + string(os.PathListSeparator) + v
			return env
		}
	}
	return append(env, "PATH="+prefix)
}

// Start starts instance i's window program after its engine process q (launched or
// adopted). It returns the running window program; an existing one is never started twice. A
// failure only warns: the instance stays up headless.
func (m *ProcService) Start(ctx context.Context, in *avd.Instance, q host.Process,
	present ...*hostlaunch.PresentPipePair) (host.Process, bool) {
	i := in.Index
	if p, ok := m.Find(i, &q); ok {
		return p, true
	}
	lock, err := m.LockWindow(ctx, i, lockWait)
	if err != nil {
		m.Log.Warnf("实例 %d 的窗口未能打开，实例仍在后台运行", i)
		m.Log.Infof("%s", errs.LogText(err))
		return host.Process{}, false
	}
	defer lock.Unlock()
	if p, ok := m.Find(i, &q); ok { // another caller started it while we waited
		return p, true
	}
	if err := ctx.Err(); err != nil {
		return host.Process{}, false
	}
	exe := Exe(m.Root)
	if err := Problem(m.Root); err != nil {
		m.Log.Warnf("实例 %d 的窗口未能打开，实例仍在后台运行：%s", i, errs.As(err).Message)
		m.Log.Infof("%s", errs.LogText(err))
		return host.Process{}, false
	}
	env, session, err := m.Environment(i)
	if err != nil {
		m.Log.Warnf("实例 %d 的窗口未能打开，实例仍在后台运行", i)
		m.Log.Infof("%s", errs.LogText(err))
		return host.Process{}, false
	}
	release, err := prepareWindowRegistration(m.Root, in)
	if err != nil {
		m.Log.Warnf("实例 %d 的窗口无法读取外部实例登记，请检查存放位置中的同名 INI 文件", i)
		m.Log.Infof("%s", errs.LogText(err))
		return host.Process{}, false
	}
	if release != nil {
		defer func() {
			if err := release(); err != nil {
				m.Log.Warnf("实例 %d 的窗口临时登记未清理，请检查存放位置中的同名 INI 文件", i)
				m.Log.Infof("%s", errs.LogText(err))
			}
		}()
	}
	logPath := m.LogPath(i)
	contract.RotateLog(logPath, watch.LogMax)
	// What the file holds before this launch: the start's own output starts at
	// this offset, so an old log is never quoted for a failure that wrote none.
	logOffset := diag.LogSize(logPath)
	console := m.Console(i, &q)
	args := Args(in.Name, console, m.Root.AdbServerPort())
	env = bindWindowEngine(env, q, console)
	// NoErrorDialogs: a DLL the check above cannot see (an indirect one) must not pop up Windows' own box.
	options := host.StartOptions{Dir: Dir(m.Root), Env: hostlaunch.StripPresentPipeEnv(env),
		OutputPath: logPath, NoErrorDialogs: true}
	if len(present) == 1 && present[0] != nil {
		present[0].Window(&options)
	}
	p, err := m.process.Spawn(exe, args, options)
	if len(present) == 1 && present[0] != nil {
		present[0].Close()
	}
	if err != nil {
		m.Log.Warnf("实例 %d 的窗口未能打开，实例仍在后台运行", i)
		m.Log.Infof("%s", errs.LogText(err))
		return host.Process{}, false
	}
	if m.startWait > 0 && m.process.Exited(p, m.startWait) {
		code := "未知"
		if c, ok := m.process.ExitCode(p); ok {
			code = strconv.FormatUint(uint64(c), 10)
		}
		m.Log.Warnf("实例 %d 的窗口打开后立即退出，实例仍在后台运行", i)
		tail := diag.LogTailFrom(logPath, logOffset, 4)
		if tail == "" {
			tail = "(no output from this launch)"
		}
		m.Log.Infof("window exit %s: %s", code, tail)
		return host.Process{}, false
	}
	if release != nil {
		// Fishtank may spend 15 seconds waiting for engine discovery before
		// reading its INI. An early-exit probe alone is not a readiness signal.
		m.waitWindowRegistration(ctx, p)
	}
	boot := m.BootIdentity(i, q)
	rec := windowrec.Record{PID: p.PID, Created: p.Created, Engine: string(engine.Next),
		KeymapSession: session,
		QemuPID:       boot.QemuPID, QemuCreated: boot.QemuCreated,
		EmulatorPID: boot.EmulatorPID, EmulatorCreated: boot.EmulatorCreated}
	if err := m.Write(i, rec); err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的窗口程序已启动（pid %d），但 PID 没记下来（%v），之后可能认不出它", i, p.PID, err)
		return p, true
	}
	m.Log.Infof("ModAVD 实例 %d 的窗口程序已启动（pid %d）", i, p.PID)
	return p, true
}

func (m *ProcService) waitWindowRegistration(ctx context.Context, p host.Process) {
	deadline := time.NewTimer(DefaultWindowGrace + ShowWait)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for m.process.Alive(p) {
		if _, n, err := m.process.Shown(p.PID); err == nil && n > 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-tick.C:
		}
	}
}

// Detach ends the window program of instance i and leaves its engine q running. It is ended, not closed: a close asks
// the guest to shut down. ended is false when the instance has no window program.
func (m *ProcService) Detach(ctx context.Context, i int, q host.Process) (ended bool, err error) {
	lock, err := m.LockWindow(ctx, i, lockWait)
	if err != nil {
		return false, err
	}
	defer lock.Unlock()
	p, rec, err := m.Check(i, &q)
	if err != nil {
		return false, nil // no window program that is ours: nothing to end
	}
	if err := m.process.Kill(p); err != nil {
		return false, errs.Wrap(errs.Internal, err, "未能关闭实例窗口").WithOutput(err.Error())
	}
	m.process.Wait(p, killWait)
	m.removeIf(i, rec)
	m.Log.Infof("ModAVD 实例 %d 的窗口程序（pid %d）已结束，实例继续无头运行", i, p.PID)
	return true, nil
}

// Settle ends the window program recorded for instance i after its engine q is gone:
// it is given wait to exit by itself, and ended by the recorded PID when it does not. Only that
// process is touched. onVerified runs before waiting on a verified window, if any.
func (m *ProcService) Settle(i int, q host.Process, wait time.Duration, onVerified func()) {
	rec, ok := m.Read(i)
	if !ok {
		return
	}
	var engineProc *host.Process
	if q.PID != 0 {
		engineProc = &q
	}
	p, ok := m.Find(i, engineProc)
	if !ok {
		// The process behind the record is gone (or is another one now): drop the record, touch nothing.
		if other, found := m.process.Find(rec.PID); !found || other.Created != rec.Created {
			m.removeIf(i, rec)
		}
		return
	}
	if onVerified != nil {
		onVerified()
	}
	if wait > 0 && m.process.Wait(p, wait) {
		m.removeIf(i, rec)
		return
	}
	m.Log.Warnf("ModAVD 实例 %d 的窗口程序（pid %d）在引擎退出后 %.0f 秒内没有自己退出，按记下的 PID 结束它",
		i, p.PID, wait.Seconds())
	if err := m.process.Kill(p); err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的窗口程序（pid %d）没能结束：%v", i, p.PID, err)
		return
	}
	m.process.Wait(p, killWait)
	m.removeIf(i, rec)
}

// windowProgramExit: the recorded window program's exit code for the messages ("未知" when
// unreadable), and whether it is the normal exit (code 0) that ends the safe shutdown a window
// close starts. A crash, a missing library or an unreadable code is not a close.
func (m *ProcService) exit(p host.Process) (text string, normal bool) {
	code, ok := m.process.ExitCode(p)
	if !ok {
		return "未知", false
	}
	return strconv.FormatUint(uint64(code), 10), code == 0
}

// Closing: instance i's window program was closed by the user: its window is
// gone while it still runs, or it exited normally (code 0) after the safe shutdown a close starts.
// A window program that crashed or could not start is not a close: the engine's boot goes on
// headless, its warning names the window program, and the setup marker is kept. false when none
// was recorded, or when the record cannot be verified (nothing is claimed then).
func (m *ProcService) Closing(i int, q host.Process) bool {
	rec, ok := m.Read(i)
	if !ok {
		return false
	}
	if q.PID == 0 || q.Created == 0 {
		return false // no engine process to compare with: claim nothing, drop nothing
	}
	if !NamesBoot(rec, q) {
		// Another boot's record (the last boot's window finished its shutdown itself, without
		// the manager's cleanup): it says nothing about this round. Dropping it keeps it from
		// passing for this round's close.
		m.removeIf(i, rec)
		return false
	}
	p, ok := m.Find(i, &q)
	if ok {
		if !m.process.Alive(p) {
			_, normal := m.exit(p)
			return normal
		}
		_, n, err := m.process.Shown(p.PID)
		if err != nil || n != 0 {
			return false
		}
		// Right after the launch the window may not be created yet: only a window that stayed
		// away counts as a close.
		if started := p.StartedAt(); !started.IsZero() && time.Since(started) < m.windowGrace {
			return false
		}
		return true
	}
	// The process behind the record is gone, or cannot be verified as ours. Only a confirmed
	// close counts; a failed window program leaves the boot running headless.
	other, found := m.process.Find(rec.PID)
	switch {
	case found && other.Created == rec.Created:
		// It is there, just not verifiable as ours (path, arguments): claim nothing, touch nothing.
		return false
	case rec.Created == 0:
		// An old record without an identity: nothing can be confirmed, and nothing is touched.
		return false
	case found:
		// The PID names another process now: the window program is gone and its exit code
		// cannot be read from this one.
		m.Log.Warnf("ModAVD 实例 %d 的窗口程序没起来或已经退出（pid %d 已被别的进程复用），实例照常无头运行", i, rec.PID)
		m.removeIf(i, rec)
		return false
	default:
		gone := host.Process{PID: rec.PID, Created: rec.Created}
		text, normal := m.exit(gone)
		if normal {
			return true
		}
		m.Log.Warnf("ModAVD 实例 %d 的窗口程序没起来或已经退出（退出码 %s），实例照常无头运行", i, text)
		m.removeIf(i, rec)
		return false
	}
}
