package emu

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/guestime"
	"modavd/internal/emu/layerfps"
	"modavd/internal/emu/livetouch"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/typing"
)

// adb for callers: one guest shell command (MCP tool) and the `modavd adb <i> ...` passthrough. Both go to the
// private server only (AUTO-MAS AvdHostAdb), never 5037.

const passthroughServerWait = 20 * time.Second

// LayerFPSResult is a single read-only foreground measurement.
type LayerFPSResult = layerfps.Result

// MeasureLayerFPS uses the existing manager transport for one read-only sample.
// The transport can include commands and guest data in errors. Never forward
// or wrap those errors, including on CLI runs with --verbose.
func MeasureLayerFPS(ctx context.Context, i int, shell func(context.Context, int, string, time.Duration) (*ShellResult, error)) (*LayerFPSResult, error) {
	result, err := layerfps.Measure(ctx, func(probe context.Context, command string, timeout time.Duration) (string, error) {
		if err := probe.Err(); err != nil {
			return "", err
		}
		reply, err := shell(probe, i, command, timeout)
		if canceled := probe.Err(); canceled != nil {
			return "", canceled
		}
		if err != nil || reply == nil || reply.ExitCode != 0 {
			return "", layerfps.ErrUnavailable
		}
		return reply.Output, nil
	})
	if canceled := ctxErr(ctx); canceled != nil {
		return nil, canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, errs.New(errs.Timeout, "测量前台图层帧率超时")
	}
	if err != nil {
		return nil, errs.New(errs.NotReady, "无法测量前台图层帧率。请确认实例正在运行，保持单个应用全屏显示并重试。")
	}
	return &result, nil
}

// Shell runs one guest shell command on the private server (MCP tool).
func (m *Manager) Shell(ctx context.Context, i int, command string, timeout time.Duration) (*ShellResult, error) {
	if _, err := m.instance(i); err != nil {
		return nil, err
	}
	if strings.TrimSpace(command) == "" {
		return nil, errs.New(errs.InvalidArgument, "要执行的命令是空的")
	}
	if _, ok, err := m.qemuOf(i); err != nil {
		return nil, err
	} else if !ok {
		return nil, errs.Newf(errs.Unsupported, "ModAVD 实例 %d 没有在运行", i)
	}
	// User-supplied shell output must never trigger a daemon retry.
	res := m.ADB.Run(ctx, adb.RunOptions{Serial: m.Root.Ports().Serial(i), Timeout: shellTimeout(timeout), Reregister: true}, "shell", command)
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	return &ShellResult{ExitCode: res.Code, Output: res.Out}, nil
}

// The details[Reason] of Type's error.
const (
	TypeNoField = "no_field"   // no text field in Android has the focus
	TypeInUse   = "ime_in_use" // the instance's window has the host IME
)

// Type puts text, in any language, and a few keys into the field that has the focus, through the host IME of a new
// engine's instance that runs without a window. The connection stays for what is typed next: TypingDone, a window that
// opens, a stop or some seconds without typing end it. The text is in no log and no error.
func (m *Manager) Type(ctx context.Context, i int, ops []typing.Op) error {
	if _, err := m.instance(i); err != nil {
		return err
	}
	if !m.typing.Has(i) { // finding the process takes longer than all the rest
		if _, ok, err := m.qemuOf(i); err != nil {
			return err
		} else if !ok {
			return errs.Newf(errs.Unsupported, "ModAVD 实例 %d 没有在运行", i)
		}
	}
	err := m.typing.Send(ctx, i, m.Root.AdbServerPort(), m.Root.Ports().Serial(i), ops)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, guestime.ErrNoField):
		return errs.WithDetail(errs.New(errs.Busy, "安卓里没有点中输入框"), errs.Reason, TypeNoField)
	case errors.Is(err, guestime.ErrInUse):
		return errs.WithDetail(errs.New(errs.Busy, "实例窗口正在使用电脑输入法"), errs.Reason, TypeInUse)
	}
	return errs.Wrap(errs.Unsupported, err, "未能使用电脑输入法").WithOutput(err.Error())
}

// TypingDone lets go of the host IME of instance i, so that a window can have it at once. Without a connection it does
// nothing.
func (m *Manager) TypingDone(i int) {
	m.typing.Close(i)
}

// Finger is one that is on the screen (Touch).
type Finger = livetouch.Finger

// CanTouch covers the ordinary console. An isolated Mac needs a verified
// custom engine and uses its own authenticated connection.
func CanTouch(engineName string) bool {
	return engineName == string(engine.Next) && !engine.Next.Runtime().UsesDisplaySession()
}

func CanTouchInstance(r *root.Root, name string) bool {
	return CanTouch(name) || name == string(engine.Next) && r != nil && r.DarwinSharedVideo()
}

// Touch says which fingers of source are on the screen of instance i now (livetouch.Screens.Set); none lifts them all.
// Who has fingers on it says so again within a second, else they are lifted. Places are on the screen as the hardware
// has it, not turned.
func (m *Manager) Touch(ctx context.Context, i int, source string, fingers []livetouch.Finger) error {
	if !m.touch.Has(i) { // with a connection all this has been looked at, and it takes longer than the rest
		in, err := m.instance(i)
		if err != nil {
			return err
		}
		if !CanTouchInstance(m.Root, string(in.Engine)) {
			return errs.New(errs.Unsupported, "这台实例不支持实时触摸")
		}
		if len(fingers) == 0 {
			return nil
		}
		if _, ok, err := m.qemuOf(i); err != nil {
			return err
		} else if !ok {
			return errs.Newf(errs.Unsupported, "ModAVD 实例 %d 没有在运行", i)
		}
	}
	if err := m.touch.Set(ctx, i, m.Root.Ports().Console(i), source, fingers); errors.Is(err, livetouch.ErrTooMany) {
		return errs.Newf(errs.InvalidArgument, "最多同时按住 %d 根手指", livetouch.MaxFingers)
	} else if err != nil {
		return errs.Wrap(errs.Internal, err, "触摸未能发送到实例").WithOutput(err.Error())
	}
	return nil
}

// AdbPassthrough runs `adb -P <private port> -s <serial> args...` with the given stdio and returns adb's exit code
// (`modavd adb <i> ...`).
func (m *Manager) AdbPassthrough(ctx context.Context, i int, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	if _, err := m.instance(i); err != nil {
		return 1, err
	}
	// The server must not be spawned by the adb client below: it would inherit our stdio (see package adb).
	up, err := m.ADB.EnsureServer(ctx, passthroughServerWait)
	if err != nil {
		return 1, err
	}
	if !up {
		return 1, errs.Newf(errs.Internal, "私有 adb server（端口 %d）%.0f 秒内没起来", m.Root.AdbServerPort(), passthroughServerWait.Seconds())
	}
	serial := m.Root.Ports().Serial(i)
	// What adb.Run does on "device not found": bring a running instance back onto a restarted private server.
	if _, running, err := m.qemuOf(i); err != nil {
		return 1, err
	} else if running && m.ADB.GetState(ctx, serial, statusAdbTimeout) != "device" {
		m.ADB.Reregister(ctx, serial)
	}

	argv := append([]string{"-P", strconv.Itoa(m.Root.AdbServerPort()), "-s", serial}, args...)
	cmd := exec.CommandContext(ctx, m.Root.AdbExe(), argv...)
	cmd.Env = m.ADB.Env()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	if !hasConsole() {
		// Without a console of ours a console child would get a new, visible one.
		host.HideConsoleCmd(cmd)
	}
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if cerr := ctxErr(ctx); cerr != nil {
			return exitErr.ExitCode(), cerr
		}
		return exitErr.ExitCode(), nil
	}
	if cerr := ctxErr(ctx); cerr != nil {
		return 1, cerr
	}
	return 1, errs.Wrap(errs.Internal, err, "未能运行安卓连接命令").WithOutput(err.Error())
}

// hasConsole: this process is attached to a console (a child then shares it and opens no window of its own).
func hasConsole() bool {
	return host.GetConsoleWindow() != 0
}

// Waits for the servers to listen, as in AUTO-MAS ensure_adb_server / ensure_script_adb_server.
const (
	privateServerWait = 20 * time.Second
	scriptServerWait  = 10 * time.Second
)

// EnsureServers starts the private adb server and the scripts' adb server (detached) when not running.
//
// Both are started by us, detached: a server that a script's adb client spawns inherits that client's output pipe,
// and whoever reads the pipe then waits until the server exits. A port held by something that is not adb is
// errs.PortConflict (change adbServerPort / scriptAdbServerPort in mas-avd.json).
func (m *Manager) EnsureServers(ctx context.Context) (*ServersResult, error) {
	res := &ServersResult{AdbServerPort: m.Root.AdbServerPort(), ScriptAdbServerPort: m.Root.ScriptAdbServerPort()}
	up, err := m.ADB.EnsureServer(ctx, privateServerWait)
	if err != nil {
		return nil, err
	}
	res.AdbServerUp = up
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	up, err = m.ADB.EnsureScriptServer(ctx, scriptServerWait)
	if err != nil {
		return nil, err
	}
	res.ScriptAdbServerUp = up
	if !res.AdbServerUp {
		m.Log.Warnf("私有 adb server（端口 %d）%.0f 秒内没起来", res.AdbServerPort, privateServerWait.Seconds())
	}
	if !res.ScriptAdbServerUp {
		m.Log.Warnf("脚本专用 adb server（端口 %d）%.0f 秒内没起来", res.ScriptAdbServerPort, scriptServerWait.Seconds())
	}
	return res, nil
}

// bootCompleted: `getprop sys.boot_completed` says 1. reregister=false while the instance is booting (it has not
// registered with the private server yet, which is normal then).
func (m *Manager) bootCompleted(ctx context.Context, i int, timeout time.Duration, reregister bool) bool {
	booted, _ := m.bootProbe(ctx, i, timeout, reregister)
	return booted
}

// bootProbe is bootCompleted plus answered: the getprop ran in the guest at all (adb exit 0), so the device was
// reachable even when it printed nothing.
func (m *Manager) bootProbe(ctx context.Context, i int, timeout time.Duration, reregister bool) (booted, answered bool) {
	res := m.ADB.Run(ctx, adb.RunOptions{Serial: m.Root.Ports().Serial(i), Timeout: timeout, Reregister: reregister},
		"shell", "getprop", "sys.boot_completed")
	return res.Code == 0 && strings.TrimSpace(res.Out) == "1", res.Code == 0
}

// ---- guest commands ----------------------------------------------------------------------------------------------

func shellTimeout(timeout time.Duration) time.Duration {
	if timeout == 0 {
		return 30 * time.Second
	}
	return timeout
}

func (m *Manager) shell(ctx context.Context, i int, command string, timeout time.Duration) adb.Result {
	return m.ADB.Shell(ctx, m.Root.Ports().Serial(i), command, shellTimeout(timeout))
}

// su runs a guest script as root on userdebug images and on Play images with KernelSU.
// Avoid adb root, which restarts adbd and drops the scripts' own adb connections.
func (m *Manager) su(ctx context.Context, i int, script string, timeout time.Duration) adb.Result {
	if strings.Contains(script, "'") {
		return adb.Result{Code: -1, Out: "客体脚本里不能有单引号"}
	}
	return m.shell(ctx, i, "su 0 sh -c '"+script+"'", timeout)
}

// push copies a host file into the guest; a failure is logged as a warning.
func (m *Manager) push(ctx context.Context, i int, local, remote string) bool {
	res := m.ADB.Run(ctx, adb.RunOptions{Serial: m.Root.Ports().Serial(i), Timeout: 60 * time.Second, Reregister: true},
		"push", local, remote)
	if res.Code != 0 {
		m.Log.Warnf("实例 %d 推送 %s 失败: %s", i, filepath.Base(local), tail(res.Out, 300))
	}
	return res.Code == 0
}

// pushGuestScript writes an embedded guest script to a host temp file and pushes it to /data/local/tmp.
func (m *Manager) pushGuestScript(ctx context.Context, i int, name string) (string, bool) {
	local, err := guest.LocalFile(filepath.Join(os.TempDir(), "modavd-guest"), name)
	if err != nil {
		m.Log.Warnf("实例 %d 写客体脚本 %s 失败: %v", i, name, err)
		return "", false
	}
	remote := guest.Remote(name)
	return remote, m.push(ctx, i, local, remote)
}

// guestIO is how the IME step reaches the guest: `adb shell <command>` and other adb commands of one instance. The
// real one goes through Manager; tests use a fake guest.
type guestIO struct {
	shell func(command string, timeout time.Duration) adb.Result
	adb   func(timeout time.Duration, args ...string) adb.Result
}

func (m *Manager) guestIO(ctx context.Context, i int) guestIO {
	return guestIO{
		shell: func(command string, timeout time.Duration) adb.Result { return m.shell(ctx, i, command, timeout) },
		adb: func(timeout time.Duration, args ...string) adb.Result {
			return m.ADB.Run(ctx, adb.RunOptions{Serial: m.Root.Ports().Serial(i), Timeout: timeout, Reregister: true},
				args...)
		},
	}
}

const IMERelayArg = guestime.DisplayRelayArg

func RunIMERelay() int { return guestime.RunDisplayRelay() }
