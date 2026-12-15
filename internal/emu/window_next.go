package emu

// The manager's window program for the new engine (ENGINE-DESIGN §7.7, B6). The new engine always
// boots headless (-no-window); when a window is wanted, the manager starts fishtank.exe next to the
// classic engine:
//
//	fishtank.exe @mas_<i> -fishtank <console port> -adb-server-port <root adb server port> -verbose
//
// It gets the same environment as the engine (the per-root LOCALAPPDATA / ANDROID_TMP included, so it
// finds the engine's registration) plus the keymap context. Closing its window shuts the guest down
// safely; there is no "close the window, keep the engine" use.
//
// Its PID is recorded in <root>\avd\.mas_<i>.window (PID, creation time, engine) and it is only ever
// taken and ended by that PID (plus creation time), never by name. After a manager restart the
// record is verified again against the process: our window program's path, @mas_<i> and
// -fishtank <console> in its command line, and a start not before the engine's.

import (
	"context"
	"encoding/json"
	"io"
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
	"modavd/internal/host"
	"modavd/internal/keymap"
	"modavd/internal/root"
)

const windowProgramName = "fishtank.exe"

// isWindowProgramName: name is the manager's window program (Windows names are case-insensitive).
func isWindowProgramName(name string) bool {
	return strings.EqualFold(filepath.Base(name), windowProgramName)
}

// windowRecord is the content of windowRecordPath.
type windowRecord struct {
	PID     uint32 `json:"pid"`
	Created uint64 `json:"created"`
	Engine  string `json:"engine"`
	// The engine boot it belongs to, named as the setup marker (start.go) names one: qemu's
	// identity, or the launcher's before qemu is known. A record of another boot is not this
	// round's: windowProgramWindowClosing drops it instead of taking it for a close.
	QemuPID         uint32 `json:"qemu_pid,omitempty"`
	QemuCreated     uint64 `json:"qemu_created,omitempty"`
	EmulatorPID     uint32 `json:"emulator_pid,omitempty"`
	EmulatorCreated uint64 `json:"emulator_created,omitempty"`
}

// namesBoot: q is the engine process of the boot this record belongs to, by the same identity
// the setup marker uses (setupMarker.matches): qemu's PID and creation time, or the launcher's
// with q as its child. A record without that identity (one written before it was kept) names
// no boot.
func (r windowRecord) namesBoot(q host.Process) bool {
	if r.QemuPID == 0 && r.EmulatorPID == 0 {
		return false
	}
	return setupMarker{QemuPID: r.QemuPID, QemuCreated: r.QemuCreated,
		EmulatorPID: r.EmulatorPID, EmulatorCreated: r.EmulatorCreated}.matches(q)
}

// windowBootIdentity is what a window program of engine process q is recorded as belonging
// to: the setup marker's identity when it names q (the launcher the window was started next
// to, or qemu itself), else q's own (when a running instance is adopted or its window
// attached, q is the qemu startFindQemu handed over).
func (m *Manager) windowBootIdentity(i int, q host.Process) setupMarker {
	if mk, ok := m.readSetupMarker(i); ok {
		sameLauncher := mk.EmulatorPID != 0 && mk.EmulatorPID == q.PID && mk.EmulatorCreated == q.Created
		if sameLauncher || mk.matches(q) {
			return setupMarker{QemuPID: mk.QemuPID, QemuCreated: mk.QemuCreated,
				EmulatorPID: mk.EmulatorPID, EmulatorCreated: mk.EmulatorCreated}
		}
	}
	return setupMarker{QemuPID: q.PID, QemuCreated: q.Created}
}

// The process side of the window program, replaceable by tests (which use a fake process table
// instead of starting anything).
var (
	windowProgramFind        = host.FindProcess
	windowProgramImagePath   = func(p host.Process) (string, error) { return p.ImagePath() }
	windowProgramCommandLine = func(p host.Process) ([]string, error) { return p.CommandLine() }
	windowProgramWaited      = func(p host.Process, d time.Duration) bool { return p.Wait(d) }
	windowProgramKill        = host.KillTree
	windowProgramExited      = func(p host.Process, d time.Duration) bool { return p.Wait(d) }
	windowProgramExitCode    = func(p host.Process) (uint32, bool) { return p.ExitCode() }
	windowProgramAlive       = func(p host.Process) bool { return p.Alive() }
)

// windowProgramSpawn starts the window program (a variable for the tests).
var windowProgramSpawn = func(exe string, args []string, opt host.StartOptions) (host.Process, error) {
	return host.StartOrphan(exe, args, opt)
}

var (
	// windowProgramStartWait: how long a start waits after spawning it to see whether it exits at once.
	windowProgramStartWait = 1500 * time.Millisecond
	// windowProgramExitWait: how long a stop waits for it to exit after the engine, before ending it by PID.
	windowProgramExitWait = 10 * time.Second
	// windowProgramKillWait: how long the kill is waited for.
	windowProgramKillWait = 5 * time.Second
	// windowLockWait: how long starting / settling a window program waits for another one's operation.
	windowLockWait = 10 * time.Second
	// windowProgramWindowGrace: after its start, a window program without a window yet is not
	// taken for a closed one.
	windowProgramWindowGrace = 15 * time.Second
	// windowProgramShowWait: how long window show waits for a freshly started window program's
	// window before counting the windows.
	windowProgramShowWait = 3 * time.Second
	// windowProgramStartSlack: how much older than the engine a window program may look
	// (qemu is created a moment after the launcher the window program starts next to).
	windowProgramStartSlack = 2 * time.Second
)

// windowRecordPath is <root>\avd\.mas_<i>.window.
func (m *Manager) windowRecordPath(i int) string {
	return filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+".window")
}

// windowLogPath is <root>\logs\mas_<i>-window.log, the window program's output.
func (m *Manager) windowLogPath(i int) string {
	return filepath.Join(m.Root.LogsDir(), root.AvdName(i)+"-window.log")
}

func (m *Manager) readWindowRecord(i int) (windowRecord, bool) {
	f, err := root.OpenShared(m.windowRecordPath(i))
	if err != nil {
		return windowRecord{}, false
	}
	defer f.Close()
	const maxBytes = 1024
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	var rec windowRecord
	if err != nil || len(b) > maxBytes || json.Unmarshal(b, &rec) != nil || rec.PID == 0 {
		return windowRecord{}, false
	}
	return rec, true
}

func (m *Manager) writeWindowRecord(i int, rec windowRecord) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return writeFileReplace(m.windowRecordPath(i), b, "window")
}

// removeWindowRecordIf deletes the record when it is still rec's (a newer window program may have
// replaced it meanwhile).
func (m *Manager) removeWindowRecordIf(i int, rec windowRecord) {
	if cur, ok := m.readWindowRecord(i); ok && cur.PID == rec.PID && cur.Created == rec.Created {
		os.Remove(m.windowRecordPath(i))
	}
}

// removeWindowRecord deletes instance i's record (one of a boot that is over). Best effort, like
// the other leftovers under avd.
func (m *Manager) removeWindowRecord(i int) {
	os.Remove(m.windowRecordPath(i))
}

// windowProgramDir is <sdk>\emulator: the classic engine's directory, where the window program ships
// (next to emulator.exe), not the new engine's (ENGINE-DESIGN §7.7).
func windowProgramDir(r *root.Root) string {
	return filepath.Join(r.RuntimeSDK(), "emulator")
}

// windowProgramExe is <sdk>\emulator\fishtank.exe.
func windowProgramExe(r *root.Root) string {
	return filepath.Join(windowProgramDir(r), windowProgramName)
}

// windowProgramLib is one DLL fishtank.exe imports directly, with where the classic engine keeps
// it (relative to the engine directory; "" is its root).
type windowProgramLib struct {
	Name string
	Dir  string
}

// windowProgramLibs: the non-system DLLs fishtank.exe imports directly, where the shipped classic
// engine keeps them (the self-contained window build keeps the Qt ones next to the exe; the classic
// engine has them in lib64\qt\lib, which is why PATH gets that directory). Windows' own DLLs
// (kernel32, api-ms-win-crt-*, d3d9, ...) are not listed: the system provides them.
var windowProgramLibs = []windowProgramLib{
	{"libabseil_dll.dll", ""},
	{"libandroid-emu-agents.dll", ""},
	{"libandroid-emu-base-logging.dll", ""},
	{"libandroid-emu-curl.dll", ""},
	{"libandroid-emu-metrics.dll", ""},
	{"libandroid-emu-protos.dll", ""},
	{"liblibprotobuf.dll", ""},
	{"MSVCP140.dll", ""},
	{"VCRUNTIME140.dll", ""},
	{"VCRUNTIME140_1.dll", ""},
	{"Qt6CoreAndroidEmu.dll", filepath.Join("lib64", "qt", "lib")},
	{"Qt6GuiAndroidEmu.dll", filepath.Join("lib64", "qt", "lib")},
	{"Qt6NetworkAndroidEmu.dll", filepath.Join("lib64", "qt", "lib")},
	{"Qt6SvgAndroidEmu.dll", filepath.Join("lib64", "qt", "lib")},
	{"Qt6SvgWidgetsAndroidEmu.dll", filepath.Join("lib64", "qt", "lib")},
	{"Qt6WebChannelAndroidEmu.dll", filepath.Join("lib64", "qt", "lib")},
	{"Qt6WebEngineCoreAndroidEmu.dll", filepath.Join("lib64", "qt", "lib")},
	{"Qt6WebEngineWidgetsAndroidEmu.dll", filepath.Join("lib64", "qt", "lib")},
	{"Qt6WebSocketsAndroidEmu.dll", filepath.Join("lib64", "qt", "lib")},
	{"Qt6WidgetsAndroidEmu.dll", filepath.Join("lib64", "qt", "lib")},
}

// windowProgramProblem is what this installation still lacks for the window program: nil when it can
// run. The executable has to be there, and every DLL it imports directly has to be where the classic
// engine keeps it; Windows would otherwise show its own "DLL not found" box instead of the program.
func windowProgramProblem(r *root.Root) error {
	dir := windowProgramDir(r)
	if st, err := os.Stat(filepath.Join(dir, windowProgramName)); err != nil || st.IsDir() {
		return errs.Newf(errs.NotReady, "这个安装里没有窗口程序（%s 不存在）", filepath.Join(dir, windowProgramName))
	}
	var missing []string
	for _, lib := range windowProgramLibs {
		rel := filepath.Join(lib.Dir, lib.Name)
		if st, err := os.Stat(filepath.Join(dir, rel)); err != nil || st.IsDir() {
			missing = append(missing, rel)
		}
	}
	if len(missing) > 0 {
		return errs.Newf(errs.NotReady, "窗口程序缺库：%s", strings.Join(missing, "、"))
	}
	return nil
}

// windowProgramArgs is the window program's argument list.
func windowProgramArgs(avdName string, console, adbServerPort int) []string {
	return []string{"@" + avdName, "-fishtank", strconv.Itoa(console),
		"-adb-server-port", strconv.Itoa(adbServerPort), "-verbose"}
}

// windowConsole is the console port the window program of instance i is started for: the one the
// running engine names in its runtime file when it can be read, else the root's plan.
func (m *Manager) windowConsole(i int, q *host.Process) int {
	if q != nil && q.PID != 0 {
		if rt, ok := adb.NextRuntimeOf(m.Root, *q, i); ok && rt.Console > 0 {
			return rt.Console
		}
	}
	return m.Root.Ports().Console(i)
}

// sameWindowPath: a and b name the same executable. Compared case-insensitively (Windows); when
// that fails, by file identity (the root may be reached through a junction).
func sameWindowPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
		return true
	}
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}

// windowArgsMatch: args name instance i's window program: @mas_<i> and -fishtank <console>.
func windowArgsMatch(args []string, i, console int) bool {
	wantAvd, wantConsole := "@"+root.AvdName(i), strconv.Itoa(console)
	hasAvd, hasConsole := false, false
	for k, a := range args {
		if a == wantAvd {
			hasAvd = true
		}
		if a == "-fishtank" && k+1 < len(args) && args[k+1] == wantConsole {
			hasConsole = true
		}
	}
	return hasAvd && hasConsole
}

// windowProgramOf returns the window program recorded for instance i when the record still names
// that process: same PID and creation time, our window program's path, @mas_<i> and
// -fishtank <console> in its command line and (when the engine process q is known) a start not
// before the engine's. Anything that cannot be verified counts as no window program, and nothing is
// acted on then.
func (m *Manager) windowProgramOf(i int, q *host.Process) (host.Process, bool) {
	p, _, err := m.windowProgramCheck(i, q)
	return p, err == nil
}

// windowProgramCheck is windowProgramOf with the record and the reason it does not name the
// window program, for callers that report the mismatch (the rotation callback).
func (m *Manager) windowProgramCheck(i int, q *host.Process) (host.Process, windowRecord, error) {
	rec, ok := m.readWindowRecord(i)
	if !ok {
		return host.Process{}, windowRecord{}, errs.New(errs.NotReady, "窗口程序的启动记录不存在")
	}
	if rec.Engine != string(engine.Next) {
		return host.Process{}, rec, errs.Newf(errs.NotReady, "窗口程序的记录属于引擎 %q，不是新引擎", rec.Engine)
	}
	if rec.Created == 0 {
		return host.Process{}, rec, errs.New(errs.NotReady, "窗口程序的记录没有创建时间")
	}
	p, ok := windowProgramFind(rec.PID)
	if !ok {
		return host.Process{}, rec, errs.Newf(errs.NotReady, "窗口程序（PID %d）已经退出", rec.PID)
	}
	if p.Created == 0 || p.Created != rec.Created {
		return host.Process{}, rec, errs.Newf(errs.NotReady, "窗口程序（PID %d）的记录不是现在的进程（创建时间对不上）", rec.PID)
	}
	exe, err := windowProgramImagePath(p)
	if err != nil {
		return host.Process{}, rec, errs.Newf(errs.NotReady, "读不到窗口程序（PID %d）的映像路径: %v", p.PID, err)
	}
	if !sameWindowPath(exe, windowProgramExe(m.Root)) {
		return host.Process{}, rec, errs.Newf(errs.NotReady, "窗口程序的映像 %s 不是这个安装的 %s", exe, windowProgramExe(m.Root))
	}
	console := m.windowConsole(i, q)
	args, err := windowProgramCommandLine(p)
	if err != nil {
		return host.Process{}, rec, errs.Newf(errs.NotReady, "读不到窗口程序（PID %d）的命令行: %v", p.PID, err)
	}
	if !windowArgsMatch(args, i, console) {
		return host.Process{}, rec, errs.Newf(errs.NotReady, "窗口程序的命令行不是实例 %d 的（@%s -fishtank %d）", i, root.AvdName(i), console)
	}
	if q != nil && q.PID != 0 {
		started, engineStarted := p.StartedAt(), q.StartedAt()
		// qemu may be created a moment after the launcher the window program was started
		// next to: only a clearly older process is a reused PID.
		if !started.IsZero() && !engineStarted.IsZero() && started.Add(windowProgramStartSlack).Before(engineStarted) {
			return host.Process{}, rec, errs.Newf(errs.NotReady, "窗口程序（PID %d）比引擎启动得还早", p.PID)
		}
	}
	return p, rec, nil
}

// windowProgramEnv is the window program's environment: the engine's (per-root LOCALAPPDATA and
// ANDROID_TMP, the private adb server port among them), what reusing the classic engine's Qt needs
// (windowProgramRuntimeEnv), and the keymap context. A keymap that cannot be handed over is a
// warning, not a reason not to open the window.
func (m *Manager) windowProgramEnv(i int) ([]string, error) {
	env, err := m.emulatorEnv(engine.Next, i, m.Root.ShaderCacheDir())
	if err != nil {
		return nil, err
	}
	env = windowProgramRuntimeEnv(m.Root, env)
	if !root.CurrentPlatform().Windows() {
		return env, nil
	}
	lock, err := m.Root.LockInstanceConfig(i)
	if err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的按键映射没交给窗口程序（%v），窗口照常打开", i, err)
		return env, nil
	}
	defer lock.Unlock()
	attach, err := keymap.CheckLaunch(m.Root, i, m.Root.EmulatorExe())
	if err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的按键映射没交给窗口程序（%v），窗口照常打开", i, err)
		attach = false
	}
	return append(env, keymapLaunchEnv(m.Root, i, attach)...), nil
}

// windowProgramRuntimeEnv is env with the classic engine's Qt runtime made findable by the window
// program: the engine directory, lib64 and lib64\qt\lib in front of PATH (the Qt DLLs are in
// lib64\qt\lib there), and the plugin / WebEngine lookups pointed at the classic engine's layout.
// Comparing the self-contained window build that runs on the machine with the shipped classic
// engine: plugins are in lib64\qt\plugins in both; QtWebEngineProcess.exe in lib64\qt\bin in both;
// the WebEngine resources and qtwebengine_locales are the ones under lib64\qt in both (the build
// also duplicates them next to the process, the classic engine does not).
func windowProgramRuntimeEnv(r *root.Root, env []string) []string {
	dir := windowProgramDir(r)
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

// startWindowProgram starts instance i's window program after its engine process q (launched or
// adopted). It returns the running window program; an existing one is never started twice. A
// failure only warns: the instance stays up headless.
func (m *Manager) startWindowProgram(ctx context.Context, in *avd.Instance, q host.Process) (host.Process, bool) {
	i := in.Index
	if p, ok := m.windowProgramOf(i, &q); ok {
		return p, true
	}
	lock, err := m.lock(ctx, i, "window", windowLockWait, "正在打开窗口")
	if err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的窗口程序没起来（%v），实例照常无头运行", i, err)
		return host.Process{}, false
	}
	defer lock.Unlock()
	if p, ok := m.windowProgramOf(i, &q); ok { // another caller started it while we waited
		return p, true
	}
	if err := ctxErr(ctx); err != nil {
		return host.Process{}, false
	}
	exe := windowProgramExe(m.Root)
	if err := windowProgramProblem(m.Root); err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的窗口程序没起来（%v），实例照常无头运行", i, err)
		return host.Process{}, false
	}
	env, err := m.windowProgramEnv(i)
	if err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的窗口程序没起来（%v），实例照常无头运行", i, err)
		return host.Process{}, false
	}
	logPath := m.windowLogPath(i)
	rotateLog(logPath, bootWatchLogMax)
	// What the file holds before this launch: the start's own output starts at
	// this offset, so an old log is never quoted for a failure that wrote none.
	logOffset := logSize(logPath)
	args := windowProgramArgs(in.Name, m.windowConsole(i, &q), m.Root.AdbServerPort())
	// NoErrorDialogs: a DLL the check above cannot see (an indirect one) must not pop up Windows' own box.
	p, err := windowProgramSpawn(exe, args, host.StartOptions{Dir: windowProgramDir(m.Root), Env: env,
		OutputPath: logPath, NoErrorDialogs: true})
	if err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的窗口程序没起来（%v），实例照常无头运行", i, err)
		return host.Process{}, false
	}
	if windowProgramStartWait > 0 && windowProgramExited(p, windowProgramStartWait) {
		code := "未知"
		if c, ok := windowProgramExitCode(p); ok {
			code = strconv.FormatUint(uint64(c), 10)
		}
		if tail := logTailFrom(logPath, logOffset, 4); tail != "" {
			m.Log.Warnf("ModAVD 实例 %d 的窗口程序起来后马上退出了（退出码 %s），实例照常无头运行：%s",
				i, code, tail)
		} else {
			m.Log.Warnf("ModAVD 实例 %d 的窗口程序起来后马上退出了（退出码 %s），实例照常无头运行：窗口程序没有留下输出",
				i, code)
		}
		return host.Process{}, false
	}
	boot := m.windowBootIdentity(i, q)
	rec := windowRecord{PID: p.PID, Created: p.Created, Engine: string(engine.Next),
		QemuPID: boot.QemuPID, QemuCreated: boot.QemuCreated,
		EmulatorPID: boot.EmulatorPID, EmulatorCreated: boot.EmulatorCreated}
	if err := m.writeWindowRecord(i, rec); err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的窗口程序已启动（pid %d），但 PID 没记下来（%v），之后可能认不出它", i, p.PID, err)
		return p, true
	}
	m.Log.Infof("ModAVD 实例 %d 的窗口程序已启动（pid %d）", i, p.PID)
	return p, true
}

// settleWindowProgram ends the window program recorded for instance i after its engine q is gone:
// it is given wait to exit by itself, and ended by the recorded PID when it does not. Only that
// process is touched. Nothing happens when no valid record is there.
func (m *Manager) settleWindowProgram(i int, q host.Process, wait time.Duration) {
	rec, ok := m.readWindowRecord(i)
	if !ok {
		return
	}
	var engineProc *host.Process
	if q.PID != 0 {
		engineProc = &q
	}
	p, ok := m.windowProgramOf(i, engineProc)
	if !ok {
		// The process behind the record is gone (or is another one now): drop the record, touch nothing.
		if other, found := windowProgramFind(rec.PID); !found || other.Created != rec.Created {
			m.removeWindowRecordIf(i, rec)
		}
		return
	}
	if wait > 0 && windowProgramWaited(p, wait) {
		m.removeWindowRecordIf(i, rec)
		return
	}
	m.Log.Warnf("ModAVD 实例 %d 的窗口程序（pid %d）在引擎退出后 %.0f 秒内没有自己退出，按记下的 PID 结束它",
		i, p.PID, wait.Seconds())
	if err := windowProgramKill(p); err != nil {
		m.Log.Warnf("ModAVD 实例 %d 的窗口程序（pid %d）没能结束：%v", i, p.PID, err)
		return
	}
	windowProgramWaited(p, windowProgramKillWait)
	m.removeWindowRecordIf(i, rec)
}

// windowProgramExit: the recorded window program's exit code for the messages ("未知" when
// unreadable), and whether it is the normal exit (code 0) that ends the safe shutdown a window
// close starts. A crash, a missing library or an unreadable code is not a close.
func windowProgramExit(p host.Process) (text string, normal bool) {
	code, ok := windowProgramExitCode(p)
	if !ok {
		return "未知", false
	}
	return strconv.FormatUint(uint64(code), 10), code == 0
}

// windowProgramWindowClosing: instance i's window program was closed by the user: its window is
// gone while it still runs, or it exited normally (code 0) after the safe shutdown a close starts.
// A window program that crashed or could not start is not a close: the engine's boot goes on
// headless, its warning names the window program, and the setup marker is kept. false when none
// was recorded, or when the record cannot be verified (nothing is claimed then).
func (m *Manager) windowProgramWindowClosing(i int, q host.Process) bool {
	rec, ok := m.readWindowRecord(i)
	if !ok {
		return false
	}
	if q.PID == 0 || q.Created == 0 {
		return false // no engine process to compare with: claim nothing, drop nothing
	}
	if !rec.namesBoot(q) {
		// Another boot's record (the last boot's window finished its shutdown itself, without
		// the manager's cleanup): it says nothing about this round. Dropping it keeps it from
		// passing for this round's close.
		m.removeWindowRecordIf(i, rec)
		return false
	}
	p, ok := m.windowProgramOf(i, &q)
	if ok {
		if !windowProgramAlive(p) {
			_, normal := windowProgramExit(p)
			return normal
		}
		_, n, err := windowProgramWindowsShown(p.PID)
		if err != nil || n != 0 {
			return false
		}
		// Right after the launch the window may not be created yet: only a window that stayed
		// away counts as a close.
		if started := p.StartedAt(); !started.IsZero() && time.Since(started) < windowProgramWindowGrace {
			return false
		}
		return true
	}
	// The process behind the record is gone, or cannot be verified as ours. Only a confirmed
	// close counts; a failed window program leaves the boot running headless.
	other, found := windowProgramFind(rec.PID)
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
		m.removeWindowRecordIf(i, rec)
		return false
	default:
		gone := host.Process{PID: rec.PID, Created: rec.Created}
		text, normal := windowProgramExit(gone)
		if normal {
			return true
		}
		m.Log.Warnf("ModAVD 实例 %d 的窗口程序没起来或已经退出（退出码 %s），实例照常无头运行", i, text)
		m.removeWindowRecordIf(i, rec)
		return false
	}
}

// bootWindowClosingFor: bootWindowClosing of the engine's window for instance i. The classic engine's
// qemu window keeps its own event; the new engine's window belongs to the window program.
func (m *Manager) bootWindowClosingFor(i int, q host.Process) bool {
	if k, ok := instanceEngine(m.Root, i); ok && k == engine.Next {
		return m.windowProgramWindowClosing(i, q)
	}
	return bootWindowClosing(q)
}

// attachWindow starts the window program of running instance i when it has none (a no-op when it
// already has one or the engine is not the new one). It returns the window program process when one
// runs afterwards.
func (m *Manager) attachWindow(ctx context.Context, in *avd.Instance, q host.Process) (host.Process, bool) {
	if in.Engine != engine.Next {
		return host.Process{}, false
	}
	return m.startWindowProgram(ctx, in, q)
}

// windowTargetOf is the process whose windows belong to instance i running qemu p: qemu itself for
// the classic engine, the window program for the new one. windowed: it has a window now. known=false
// when that cannot be told.
func (m *Manager) windowTargetOf(i int, p host.Process) (pid uint32, windowed, known bool) {
	if k, ok := instanceEngine(m.Root, i); ok && k == engine.Next {
		wp, ok := m.windowProgramOf(i, &p)
		return wp.PID, ok, true
	}
	w, known := qemuWindowed(p)
	return p.PID, w, known
}

// windowsShownOf / setWindowsVisibleOf: the window API of instance i's target process.
func (m *Manager) windowsShownOf(i int, pid uint32) (bool, int, error) {
	if k, ok := instanceEngine(m.Root, i); ok && k == engine.Next {
		return windowProgramWindowsShown(pid)
	}
	return emulatorWindowsShown(pid)
}

func (m *Manager) setWindowsVisibleOf(i int, pid uint32, visible bool) (int, error) {
	if k, ok := instanceEngine(m.Root, i); ok && k == engine.Next {
		return setWindowProgramWindowsVisible(pid, visible)
	}
	return setEmulatorWindowsVisible(pid, visible)
}

// The window APIs above, replaceable by tests.
var (
	windowProgramWindowsShown      = host.WindowProgramWindowsShown
	setWindowProgramWindowsVisible = host.SetWindowProgramWindowsVisible
)
