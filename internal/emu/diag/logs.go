package diag

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// ManagedLogPatterns and BootDiagDirPattern identify managed log entries in the logs directory.
var (
	ManagedLogPatterns = []*regexp.Regexp{
		regexp.MustCompile(`^mas_\d+-.+\.log$`),
		regexp.MustCompile(`^logcat-mas_\d+-.+\.txt$`),
		regexp.MustCompile(`^modavd-bridge-\d+-[0-9]{8}-[0-9]{6}\.log$`),
	}
	BootDiagDirPattern = regexp.MustCompile(`^mas_\d+-[0-9]{8}-[0-9]{6}` + BootDiagSuffix + `$`)
)

// LogFile describes one managed log file or failed-boot directory snapshot.
type LogFile struct {
	Info  fs.FileInfo // identity selected for deletion; never rebind a candidate after a path replacement
	Path  string
	Name  string
	Mtime time.Time
	Size  int64 // a directory's: its files together
	Dir   bool  // a failed boot's directory
}

// PruneLogs deletes old logs before a new one is created.
func (s *Service) PruneLogs(i int) {
	removed, freed, err := s.CleanupDiagnostics(context.Background(), i)
	if err != nil {
		s.log().Warnf("实例 %d 清理旧日志失败: %v", i, err)
	}
	if removed > 0 {
		s.log().Infof("实例 %d 建新日志前清理旧日志 %d 份，释放 %.1f MB（%s）", i, removed, float64(freed)/1024/1024, s.Root.LogsDir())
	}
}

// PruneLogDir is the ordinary-policy entry used by filesystem regression tests.
func PruneLogDir(dir string, i, keep int, maxBytes int64, log *logx.Logger) (int, int64, error) {
	files, err := ManagedLogFiles(dir)
	if err != nil {
		return 0, 0, err
	}
	plan := PlanCleanup(ClosedLogs(files), i, keep, maxBytes, nil, false, time.Now())
	removed, freed, err := ApplyCleanup(plan, log)
	if removed > 0 {
		log.Infof("实例 %d 建新日志前清理旧日志 %d 份，释放 %.1f MB（%s）", i, removed, float64(freed)/1024/1024, dir)
	}
	return removed, freed, err
}

// ManagedLogFiles lists the managed regular files and failed-boot directories (no symlinks).
func ManagedLogFiles(dir string) ([]LogFile, error) {
	return managedLogFiles(dir, "", "")
}

func managedLogFiles(dir, prefix, suffix string) ([]LogFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var files []LogFile
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), prefix) || !strings.HasSuffix(e.Name(), suffix) {
			continue
		}
		isDir := e.IsDir() && BootDiagDirPattern.MatchString(e.Name())
		if !isDir && (!IsManagedLog(e.Name()) || !e.Type().IsRegular()) {
			continue
		}
		info, err := snapshotLog(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() != isDir {
			continue
		}
		f := LogFile{Path: filepath.Join(dir, e.Name()), Name: e.Name(), Mtime: info.ModTime(), Size: info.Size(), Dir: isDir, Info: info}
		if isDir {
			f.Size = DirSize(f.Path)
		}
		files = append(files, f)
	}
	return files, nil
}

// DirSize sums the sizes of regular files directly in dir.
func DirSize(dir string) int64 {
	entries, _ := os.ReadDir(dir)
	var n int64
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if info, err := e.Info(); err == nil {
			n += info.Size()
		}
	}
	return n
}

// sidecarPattern: the logs an instance has one of. They rotate by themselves and are not emulator logs.
var sidecarPattern = regexp.MustCompile(`^mas_\d+-(?:(?:boot|shutdown)-timing|fps)\.log(?:\.1)?$`)

// IsManagedLog reports whether name matches a managed log file pattern.
func IsManagedLog(name string) bool {
	if sidecarPattern.MatchString(name) {
		return false
	}
	for _, p := range ManagedLogPatterns {
		if p.MatchString(name) {
			return true
		}
	}
	return false
}

// SortLogFiles orders files by (Mtime, Name), newest first when desc.
func SortLogFiles(files []LogFile, desc bool) {
	sort.SliceStable(files, func(a, b int) bool {
		if desc {
			a, b = b, a
		}
		fa, fb := files[a], files[b]
		if !fa.Mtime.Equal(fb.Mtime) {
			return fa.Mtime.Before(fb.Mtime)
		}
		return fa.Name < fb.Name
	})
}

// UnlinkResult classifies a managed-log removal attempt.
type UnlinkResult int

const (
	UnlinkRemoved UnlinkResult = iota
	UnlinkFailed               // still there (open in another process)
	UnlinkGone                 // not there any more (someone else deleted it)
)

// RemoveLog removes f: TryUnlink for a file, the whole tree for a failed-boot directory.
func RemoveLog(f LogFile, log *logx.Logger) UnlinkResult {
	if f.Info != nil {
		return unlinkRetained(f, log)
	}
	if !f.Dir {
		return TryUnlink(f.Path, log)
	}
	if _, err := os.Lstat(f.Path); errors.Is(err, fs.ErrNotExist) {
		return UnlinkGone
	}
	if err := os.RemoveAll(f.Path); err != nil {
		log.Debugf("旧的开机失败现场 %s 删不掉，跳过: %v", f.Name, err)
		return UnlinkFailed
	}
	return UnlinkRemoved
}

// TryUnlink attempts to remove a single log file.
func TryUnlink(path string, log *logx.Logger) UnlinkResult {
	err := os.Remove(path)
	if err == nil {
		return UnlinkRemoved
	}
	if errors.Is(err, fs.ErrNotExist) {
		return UnlinkGone
	}
	if _, lerr := os.Lstat(path); errors.Is(lerr, fs.ErrNotExist) {
		return UnlinkGone
	}
	log.Debugf("旧日志 %s 删不掉，跳过: %v", filepath.Base(path), err)
	return UnlinkFailed
}

// FileInUse checks whether path is currently open by another process.
func FileInUse(path string) (busy, vanished bool) {
	return platformFileInUse(path)
}

// LogcatArgs returns the ordinary capture adb command line.
func LogcatArgs(serverPort int, serial string) []string {
	return []string{"-P", strconv.Itoa(serverPort), "-s", serial, "logcat", "-v", "threadtime", "-b",
		"main,system,crash,events"}
}

// LogcatCmdlineMatches checks whether cmdline contains "-P <port>", "-s <serial>", and "logcat".
func LogcatCmdlineMatches(cmdline []string, port, serial string) bool {
	hasPort, hasSerial, hasLogcat := false, false, false
	for k, a := range cmdline {
		if a == "logcat" {
			hasLogcat = true
		}
		if k+1 < len(cmdline) {
			switch {
			case a == "-P" && cmdline[k+1] == port:
				hasPort = true
			case a == "-s" && cmdline[k+1] == serial:
				hasSerial = true
			}
		}
	}
	return hasPort && hasSerial && hasLogcat
}

// LogcatListProcesses lists host processes for logcat detection; tests replace it.
var LogcatListProcesses = host.ListProcessesMatching

// FindLogcatProcesses recognizes any matching adb capture, including external watchdog clients.
func (s *Service) FindLogcatProcesses(serial string) ([]host.Process, error) {
	adbName := root.CurrentPlatform().ADB
	procs, err := LogcatListProcesses(func(name string) bool { return strings.EqualFold(name, adbName) })
	if err != nil {
		return nil, err
	}
	port := strconv.Itoa(s.Root.AdbServerPort())
	var found []host.Process
	for _, p := range procs {
		cmdline, err := p.CommandLine()
		if err != nil {
			continue
		}
		if LogcatCmdlineMatches(cmdline, port, serial) {
			found = append(found, p)
		}
	}
	return found, nil
}

var logcatMu sync.Mutex

// EnsureLogcat starts an orphaned logcat capture helper unless one already runs for instance i.
func (s *Service) EnsureLogcat(ctx context.Context, i int) string {
	r, err := s.Root.SnapshotRuntime()
	if err != nil {
		s.log().Warnf("实例 %d 无法确认日志采集的 SDK/adb 目标，本次不新起采集: %v", i, err)
		return ""
	}
	return s.withRuntime(r).EnsureLogcatRuntime(ctx, i, nil)
}

// EnsureLogcatRuntime starts or locates logcat capture under a snapshotted runtime config.
func (s *Service) EnsureLogcatRuntime(ctx context.Context, i int, applied *bufferReceipt) string {
	logcatMu.Lock()
	defer logcatMu.Unlock()
	serial := s.Root.Ports().Serial(i)
	running, err := s.FindLogcatProcesses(serial)
	for deadline := time.Now().Add(5 * time.Second); err == nil && len(running) == 0 && s.LockHeld(i, "logcat"); {
		if ctx.Err() != nil || time.Now().After(deadline) {
			return ""
		}
		time.Sleep(20 * time.Millisecond)
		running, err = s.FindLogcatProcesses(serial)
	}
	if err != nil {
		s.log().Warnf("实例 %d 读不出宿主进程表，这次不起客体日志落盘（免得起两份）: %v", i, err)
		return ""
	}
	if len(running) > 0 {
		state, _ := s.ReadCaptureState(i)
		if _, ours := s.OwnedCapture(i, state); !ours {
			inst, _ := s.instanceOf(i)
			var qp *host.Process
			if inst != nil && inst.Engine == engine.Next {
				if q, ok, qerr := s.qemuOf(i); qerr == nil && ok {
					qp = &q
				}
			}
			policy, _ := s.EffectiveDiagnosticPolicy(i, inst, qp)
			s.WarnExternalCapture(i, policy)
		}
		return OpenLogFile(s.Root.LogsDir(), "logcat-"+root.AvdName(i)+"-", ".txt")
	}
	if ctx.Err() != nil {
		return ""
	}
	q, found, err := s.QemuOf(i)
	if err != nil || !found || q.Created == 0 || !q.Alive() {
		s.log().Warnf("实例 %d 找不到仍在运行的 qemu，这次不起客体日志采集", i)
		return ""
	}
	exe := filepath.Join(s.Root.Dir, "tools", root.CurrentPlatform().CLI())
	token, err := captureRuntimeToken(s.Root, applied)
	if err != nil {
		return ""
	}
	p, err := host.StartOrphan(exe, []string{LogcatCaptureArg, s.Root.Dir, strconv.Itoa(i),
		strconv.FormatUint(uint64(q.PID), 10), strconv.FormatUint(q.Created, 10), token}, host.StartOptions{Env: s.ADB.Env()})
	if err != nil {
		s.log().Warnf("实例 %d 客体日志落盘没起来: %v", i, err)
		return ""
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		if clients, err := s.FindOwnedLogcatProcesses(serial); err == nil && len(clients) > 0 {
			if path := OpenLogFile(s.Root.LogsDir(), "logcat-"+root.AvdName(i)+"-", ".txt"); path != "" {
				s.log().Infof("实例 %d 客体日志 → %s", i, path)
				return path
			}
		}
		if !p.Alive() || ctx.Err() != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if clients, err := s.FindLogcatProcesses(serial); err == nil && len(clients) > 0 {
		inst, _ := s.instanceOf(i)
		policy, _ := s.EffectiveDiagnosticPolicy(i, inst, &q)
		s.WarnExternalCapture(i, policy)
		return ""
	}
	s.log().Warnf("实例 %d 客体日志采集没有就绪", i)
	return ""
}

// OpenLogFile returns the newest <prefix>*<suffix> in dir that some process holds open, or "".
func OpenLogFile(dir, prefix, suffix string) string {
	mine, err := managedLogFiles(dir, prefix, suffix)
	if err != nil {
		return ""
	}
	SortLogFiles(mine, true)
	for _, f := range mine {
		if busy, _ := FileInUse(f.Path); busy {
			return f.Path
		}
	}
	return ""
}

// LogcatAfterReregister reapplies the latest guest policy and waits for the owned helper's new server connection.
func (s *Service) LogcatAfterReregister(serial string) {
	port, ok := contract.ConsolePortOfSerial(serial)
	if !ok {
		return
	}
	i, ok := s.Root.Ports().IndexOfConsole(port)
	if !ok || !root.ValidIndex(i) {
		return
	}
	in, err := avd.Get(s.Root, i)
	if err != nil {
		return
	}
	if spec, supported := engine.For(in.Engine); !supported || spec.Setup == engine.SetupStock {
		return
	}
	applyGuest := true
	if in.Engine == engine.Next {
		var qp *host.Process
		if q, ok, qerr := s.qemuOf(i); qerr == nil && ok {
			qp = &q
		}
		applyGuest = s.NextDiagnosticsAvailable(in, qp)
	}
	if applyGuest {
		if _, err := s.ApplyDiagnosticGuest(context.Background(), i); err != nil {
			s.log().Warnf("实例 %d 重新登记后恢复日志缓冲区失败: %v", i, err)
		}
	}
	s.EnsureLogcat(context.Background(), i)
	if err := s.WaitDiagnosticCapture(context.Background(), i, 10*time.Second); err != nil {
		s.log().Warnf("实例 %d 重新登记后日志采集尚未恢复: %v", i, err)
	}
}

// PrivateServerProcess returns the adb server listening on r's private port, or zero if none/unknown.
func PrivateServerProcess(r *root.Root) host.Process {
	pid, ok, err := host.ListenerPID(r.AdbServerPort())
	if err != nil || !ok {
		return host.Process{}
	}
	p, ok := host.ProcessIdentity(pid)
	if !ok || !strings.EqualFold(p.Name, root.CurrentPlatform().ADB) {
		return host.Process{}
	}
	return p
}

// NewestEmulatorLog is the newest logs\mas_<i>-*.log written at or after since ("" when none).
func NewestEmulatorLog(logsDir string, i int, since time.Time) string {
	files, err := ManagedLogFiles(logsDir)
	if err != nil {
		return ""
	}
	prefix := fmt.Sprintf("mas_%d-", i)
	best := LogFile{}
	for _, f := range files {
		if strings.HasPrefix(f.Name, prefix) && strings.HasSuffix(f.Name, ".log") && !f.Mtime.Before(since) &&
			f.Mtime.After(best.Mtime) {
			best = f
		}
	}
	if best.Path == "" {
		return ""
	}
	return filepath.Clean(best.Path)
}

// AppendEmulatorLog puts post-boot diagnostics in the emulator log too. The CLI's logger ends with the command,
// while the emulator log remains in the root and is included in a later problem package.
func AppendEmulatorLog(path, msg string) {
	AppendEmulatorLogText(path, EmulatorLogLine(msg))
}

// Format at event time, even when a CLI create writes the trace after shutdown.
func EmulatorLogLine(msg string) string {
	return time.Now().Format("2006-01-02 15:04:05.000") + " [ModAVD] " + msg + "\r\n"
}

func AppendEmulatorLogText(path, text string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(text)
}
