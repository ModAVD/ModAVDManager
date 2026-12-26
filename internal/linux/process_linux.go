//go:build linux && amd64

// Package linux implements the Linux x86-64 backend for host.
package linux

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"modavd/internal/errs"
)

// Created, as on macOS, is a Unix timestamp in microseconds. Use the kernel's
// boot epoch, not time.Now()-uptime: independent CLI invocations must agree on
// the same identity. btime has second precision; time alone is not ownership.
type Process struct {
	PID     uint32
	PPID    uint32
	Name    string
	Created uint64
}

type StartOptions struct {
	Dir            string
	Env            []string
	Output         *os.File
	OutputPath     string
	NoErrorDialogs bool // Windows only
}

var bootSeconds = sync.OnceValues(func() (uint64, error) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(b)) {
		if s, ok := strings.CutPrefix(line, "btime "); ok {
			boot, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
			if err != nil || boot == 0 {
				return 0, os.ErrInvalid
			}
			return boot, nil
		}
	}
	return 0, os.ErrInvalid
})

type procStat struct {
	Process
	dead bool
	cpu  time.Duration
}

func procFile(pid uint32, name string) string {
	return "/proc/" + strconv.FormatUint(uint64(pid), 10) + "/" + name
}

// The parenthesized comm field may contain spaces, line breaks and ')'. After
// its final ')' the fields start at #3 (state). Linux x86-64 USER_HZ is 100.
func parseProcStat(raw string, boot uint64) (procStat, error) {
	id, rest, ok := strings.Cut(raw, " (")
	end := strings.LastIndexByte(rest, ')')
	if !ok || end < 0 {
		return procStat{}, os.ErrInvalid
	}
	f := strings.Fields(rest[end+1:])
	if len(f) < 20 || len(f[0]) != 1 {
		return procStat{}, os.ErrInvalid
	}
	pid, e1 := strconv.ParseUint(id, 10, 31)
	ppid, e2 := strconv.ParseUint(f[1], 10, 31)
	user, e3 := strconv.ParseUint(f[11], 10, 64)
	system, e4 := strconv.ParseUint(f[12], 10, 64)
	start, e5 := strconv.ParseUint(f[19], 10, 64)
	if pid == 0 || boot == 0 || e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil {
		return procStat{}, os.ErrInvalid
	}
	const tick = time.Second / 100
	return procStat{
		Process: Process{PID: uint32(pid), PPID: uint32(ppid), Name: rest[:end],
			Created: boot*1_000_000 + start*uint64(tick/time.Microsecond)},
		dead: f[0] == "Z" || f[0] == "X" || f[0] == "x",
		cpu:  time.Duration(user+system) * tick,
	}, nil
}

func readProcStat(pid uint32) (procStat, error) {
	boot, err := bootSeconds()
	if err != nil {
		return procStat{}, err
	}
	b, err := os.ReadFile(procFile(pid, "stat"))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH) {
		return procStat{}, os.ErrProcessDone
	}
	if err != nil {
		return procStat{}, err
	}
	return parseProcStat(string(b), boot)
}

func (p Process) checkedStat() (procStat, error) {
	if p.PID == 0 || p.Created == 0 {
		return procStat{}, os.ErrInvalid
	}
	s, err := readProcStat(p.PID)
	if err == nil && (s.dead || s.Created != p.Created) {
		return procStat{}, os.ErrProcessDone
	}
	return s, err
}

func FindProcess(pid uint32) (Process, bool) {
	s, err := readProcStat(pid)
	if err != nil || s.dead {
		return Process{}, false
	}
	// comm is truncated to 15 bytes (too short for qemu-system-x86_64).
	if path, err := os.Readlink(procFile(pid, "exe")); err == nil {
		s.Name = filepath.Base(path)
		if _, err := s.checkedStat(); err != nil {
			return Process{}, false
		}
	}
	return s.Process, true
}

func ListProcesses() ([]Process, error) {
	// A disappearing PID is normal. Without either the boot clock or the
	// process table, identity checks are unavailable for the entire host.
	// scanQemuOf treats ordinary errors as a best-effort empty snapshot.
	var entries []os.DirEntry
	_, err := bootSeconds()
	if err == nil {
		entries, err = os.ReadDir("/proc")
	}
	if err != nil {
		return nil, errs.Wrap(errs.Unsupported, err, "无法确认正在运行的程序身份，暂不能安全操作").WithOutput(err.Error()).WithAdvice("请检查当前用户能否读取 /proc 中的进程信息")
	}
	var out []Process
	for _, ent := range entries {
		if pid, err := strconv.ParseUint(ent.Name(), 10, 31); err == nil {
			if p, ok := FindProcess(uint32(pid)); ok {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

func ProcessName(pid uint32) string {
	p, _ := FindProcess(pid)
	return p.Name
}

func (p Process) StartedAt() time.Time {
	if p.Created == 0 {
		return time.Time{}
	}
	return time.UnixMicro(int64(p.Created))
}

func (p Process) CPUTime() (time.Duration, bool) {
	s, err := p.checkedStat()
	return s.cpu, err == nil
}

// Check both sides of PID-based reads. Never return another incarnation's data.
func (p Process) ImagePath() (string, error) {
	if _, err := p.checkedStat(); err != nil {
		return "", err
	}
	path, err := os.Readlink(procFile(p.PID, "exe"))
	if err != nil {
		return "", err
	}
	if _, err := p.checkedStat(); err != nil {
		return "", err
	}
	return path, nil
}

func (p Process) readStrings(name string) ([]string, error) {
	if _, err := p.checkedStat(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(procFile(p.PID, name))
	if err != nil {
		return nil, err
	}
	if _, err := p.checkedStat(); err != nil {
		return nil, err
	}
	if len(data) == 0 && name == "environ" {
		return nil, nil
	}
	values, ok := strings.CutSuffix(string(data), "\x00")
	if !ok {
		return nil, os.ErrInvalid
	}
	return strings.Split(values, "\x00"), nil // keep even a trailing empty argument
}

func (p Process) CommandLine() ([]string, error) { return p.readStrings("cmdline") }

// Environment returns only the launch fields used to attribute an emulator or
// private adb server. Never include environment contents in an error.
func (p Process) Environment() (map[string]string, error) {
	entries, err := p.readStrings("environ")
	if err != nil {
		return nil, err
	}
	env := make(map[string]string)
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			return nil, os.ErrInvalid
		}
		switch key {
		case "ANDROID_AVD_HOME", "ANDROID_SDK_ROOT", "ANDROID_EMULATOR_HOME",
			"ANDROID_PREFS_ROOT", "ANDROID_SDK_HOME", "ANDROID_USER_HOME", "ANDROID_ADB_SERVER_PORT",
			"ADB_LOCAL_TRANSPORT_MAX_PORT", "HOME", "USER", "XDG_RUNTIME_DIR":
			if _, duplicate := env[key]; duplicate {
				return nil, os.ErrInvalid
			}
			env[key] = value
		}
	}
	return env, nil
}

func (p Process) Alive() bool {
	_, err := p.checkedStat()
	// A permission failure is not proof that a known process has exited.
	return p.PID != 0 && p.Created != 0 && !errors.Is(err, os.ErrProcessDone)
}

// Exactly one goroutine reaps each direct child, even after a timed-out Wait.
// Keep results briefly for callers that reconstruct a Process from its identity.
type childResult struct {
	done  chan struct{}
	code  uint32
	known bool
}

type childID struct {
	pid     uint32
	created uint64
}

var children sync.Map // childID -> *childResult

func (p Process) remember(cmd *exec.Cmd) {
	key := childID{p.PID, p.Created}
	r := &childResult{done: make(chan struct{})}
	children.Store(key, r)
	go func() {
		_ = cmd.Wait()
		if s := cmd.ProcessState; s != nil {
			status := s.Sys().(syscall.WaitStatus)
			switch {
			case status.Exited():
				r.code, r.known = uint32(status.ExitStatus()), true
			case status.Signaled():
				r.code, r.known = uint32(128+status.Signal()), true
			}
		}
		close(r.done)
		time.AfterFunc(10*time.Minute, func() { children.CompareAndDelete(key, r) })
	}()
}

func (p Process) ExitCode() (uint32, bool) {
	if v, ok := children.Load(childID{p.PID, p.Created}); ok {
		r := v.(*childResult)
		select {
		case <-r.done:
			return r.code, r.known
		default:
		}
	}
	return 0, false // no historical exit status for an orphan or unrelated process
}

func (p Process) Wait(timeout time.Duration) bool {
	if v, ok := children.Load(childID{p.PID, p.Created}); ok {
		done := v.(*childResult).done
		select {
		case <-done:
			return true
		default:
		}
		select {
		case <-done:
			return true
		case <-time.After(timeout):
			return false
		}
	}
	deadline := time.Now().Add(timeout)
	for p.Alive() {
		if left := time.Until(deadline); left > 0 {
			time.Sleep(min(20*time.Millisecond, left))
		} else {
			return false
		}
	}
	return true
}

// Pin the process before checking its identity. Never fall back to signalling
// a numeric PID: a different process could reuse it after the check.
func (p Process) kill(ancestors []Process) error {
	if p.PID <= 1 || p.PID == uint32(os.Getpid()) || p.Created == 0 {
		return os.ErrInvalid
	}
	fd, err := unix.PidfdOpen(int(p.PID), 0)
	if err == unix.ESRCH {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	for i := len(ancestors); i >= 0; i-- {
		current, err := p.checkedStat()
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		if err != nil {
			return err
		}
		if i > 0 {
			p = ancestors[i-1]
			if current.PPID != p.PID || current.Created < p.Created {
				return nil
			}
		}
	}
	if err = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err == unix.ESRCH {
		return nil
	}
	return err
}

func (p Process) Kill() error { return p.kill(nil) }

// KillTree visits children before parents. The snapshot is not atomic; kill
// rechecks the complete chain before signalling each individual process.
func KillTree(root Process) error {
	if root.PID <= 1 || root.PID == uint32(os.Getpid()) || root.Created == 0 {
		return os.ErrInvalid
	}
	if _, err := root.checkedStat(); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		return err
	}
	all, err := ListProcesses()
	if err != nil {
		return err
	}
	byParent := make(map[uint32][]Process)
	for _, p := range all {
		byParent[p.PPID] = append(byParent[p.PPID], p)
	}
	seen := make(map[uint32]bool)
	var visit func(Process, []Process) error
	visit = func(p Process, ancestors []Process) error {
		seen[p.PID] = true
		var first error
		for _, child := range byParent[p.PID] {
			if !seen[child.PID] && child.Created >= p.Created {
				if err := visit(child, append(ancestors, p)); err != nil && first == nil {
					first = err
				}
			}
		}
		if err := p.kill(ancestors); err != nil {
			return err
		}
		return first
	}
	return visit(root, nil)
}

func launchError(exe string, err error) error {
	return errs.Wrap(errs.LaunchFailed, err, "无法启动所需的程序").WithOutput(fmt.Sprintf("启动 %s 失败: %v", filepath.Base(exe), err))
}

// StartDetached owns a direct child in its own session. Default nil stdio
// goes to /dev/null; no caller pipe is inherited for the emulator's lifetime.
func StartDetached(exe string, args []string, opt StartOptions) (Process, error) {
	path, err := exec.LookPath(exe)
	if err != nil {
		return Process{}, launchError(exe, err)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return Process{}, launchError(exe, err)
	}
	cmd := exec.Command(path, args...)
	cmd.Dir, cmd.Env = opt.Dir, opt.Env
	if cmd.Dir == "" {
		cmd.Dir = filepath.Dir(path)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if opt.Output != nil {
		cmd.Stdout, cmd.Stderr = opt.Output, opt.Output
	} else if opt.OutputPath != "" {
		if err := os.MkdirAll(filepath.Dir(opt.OutputPath), 0o755); err != nil {
			return Process{}, launchError(exe, err)
		}
		f, err := os.OpenFile(opt.OutputPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return Process{}, launchError(exe, err)
		}
		defer f.Close()
		cmd.Stdout, cmd.Stderr = f, f
	}
	if err := cmd.Start(); err != nil {
		return Process{}, launchError(exe, err)
	}
	// Even a short-lived child retains its PID until we reap it. Capture the
	// identity before starting Wait and allow a zombie only on this path.
	s, err := readProcStat(uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return Process{}, launchError(exe, err)
	}
	s.Name = filepath.Base(path)
	s.remember(cmd)
	return s.Process, nil
}

const SpawnHelperArg = "__spawn"

var orphanHelper atomic.Value

func SetOrphanHelper(path string) { orphanHelper.Store(path) }

type spawnRequest struct {
	Exe        string   `json:"exe"`
	Args       []string `json:"args"`
	Dir        string   `json:"dir,omitempty"`
	OutputPath string   `json:"output_path,omitempty"`
}

type spawnReply struct {
	PID     uint32 `json:"pid,omitempty"`
	Created uint64 `json:"created,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Use the CLI's __spawn protocol: setsid alone would leave the emulator in
// the MCP client's process tree. Wait for the relay to exit before returning.
// Linux may reparent to a subreaper instead of PID 1.
func StartOrphan(exe string, args []string, opt StartOptions) (Process, error) {
	if opt.Output != nil {
		return Process{}, errs.New(errs.Internal, "StartOrphan 只能用 OutputPath 指定输出文件")
	}
	helper, _ := orphanHelper.Load().(string)
	if helper == "" {
		return StartDetached(exe, args, opt)
	}
	path, err := exec.LookPath(exe)
	if err != nil {
		return Process{}, launchError(exe, err)
	}
	request, err := json.Marshal(spawnRequest{path, args, opt.Dir, opt.OutputPath})
	if err != nil {
		return Process{}, launchError(exe, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, helper, SpawnHelperArg, string(request))
	cmd.Env, cmd.WaitDelay = opt.Env, time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, runErr := cmd.Output()
	var reply spawnReply
	parseErr := json.Unmarshal(out, &reply)
	if parseErr == nil && reply.Error != "" {
		return Process{}, errs.New(errs.LaunchFailed, "后台程序报告启动失败").WithOutput(reply.Error)
	}
	if runErr != nil {
		return Process{}, launchError(exe, runErr)
	}
	if parseErr != nil || reply.PID <= 1 || reply.PID == uint32(os.Getpid()) || reply.PID == uint32(cmd.Process.Pid) || reply.Created == 0 {
		return Process{}, launchError(exe, errors.New("中转进程没有正常回报"))
	}
	p := Process{PID: reply.PID, Name: filepath.Base(path), Created: reply.Created}
	if s, err := p.checkedStat(); err == nil {
		p.PPID = s.PPID
	} else if !errors.Is(err, os.ErrProcessDone) {
		return Process{}, launchError(exe, err)
	}
	return p, nil
}

// SpawnHelperMain sends only the target's identity, never its logs, to stdout.
func SpawnHelperMain(args []string, stdout *os.File) int {
	var req spawnRequest
	reply := json.NewEncoder(stdout)
	if len(args) != 1 || json.Unmarshal([]byte(args[0]), &req) != nil || req.Exe == "" {
		_ = reply.Encode(spawnReply{Error: "中转进程的 JSON 参数无效或没有要启动的程序"})
		return 1
	}
	p, err := StartDetached(req.Exe, req.Args, StartOptions{Dir: req.Dir, OutputPath: req.OutputPath})
	if err != nil {
		_ = reply.Encode(spawnReply{Error: errs.As(err).Message})
		return 1
	}
	if err := reply.Encode(spawnReply{PID: p.PID, Created: p.Created}); err != nil {
		_ = p.Kill()
		return 1
	}
	return 0
}
