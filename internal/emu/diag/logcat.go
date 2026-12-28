package diag

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// LogcatCaptureArg is routed by the root's console executable before normal command parsing.
const LogcatCaptureArg = "__logcat"

// LogcatSegmentBytes rotates at the first newline at or beyond 256 MiB, so a record never spans two files.
const LogcatSegmentBytes int64 = 256 << 20

// CapturePollInterval controls how frequently the logcat helper polls policy and adb server changes.
const CapturePollInterval = 2 * time.Second

// ErrLogcatPresent signals that another logcat capture is already running for the instance.
var ErrLogcatPresent = errors.New("已有其它 logcat 采集，保持外部采集")

// LogcatWriter owns the only host output handle. adb keeps writing to the same pipe during every rotation.
type LogcatWriter struct {
	dir       string
	i         int
	limit     int64
	file      *os.File
	size      int64
	lineStart bool
	nextStamp time.Time
	prune     func()
}

// NewLogcatWriter opens a rotating logcat output writer in dir for instance i.
func NewLogcatWriter(dir string, i int, limit int64, prune func()) (*LogcatWriter, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("logcat segment size must be positive")
	}
	w := &LogcatWriter{dir: dir, i: i, limit: limit, nextStamp: time.Now().Truncate(time.Second), prune: prune}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	prefix := "logcat-" + root.AvdName(i) + "-"
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), prefix) || !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		stamp, err := time.ParseInLocation("20060102-150405", strings.TrimSuffix(strings.TrimPrefix(e.Name(), prefix), ".txt"), time.Local)
		if err == nil && !stamp.Before(w.nextStamp) {
			w.nextStamp = stamp.Add(time.Second)
		}
	}
	if err := w.rotate(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *LogcatWriter) rotate() error {
	stamp := time.Now().Truncate(time.Second)
	if stamp.Before(w.nextStamp) {
		stamp = w.nextStamp
	}
	var next *os.File
	for {
		path := filepath.Join(w.dir, "logcat-"+root.AvdName(w.i)+"-"+stamp.Format("20060102-150405")+".txt")
		var err error
		next, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			stamp = stamp.Add(time.Second)
			continue
		}
		if err != nil {
			return err
		}
		break
	}
	old := w.file
	w.file, w.size, w.lineStart, w.nextStamp = next, 0, true, stamp.Add(time.Second)
	if old != nil {
		if err := old.Close(); err != nil {
			return err
		}
	}
	if w.prune != nil {
		w.prune()
	}
	return nil
}

func (w *LogcatWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		if w.size >= w.limit && w.lineStart {
			if err := w.rotate(); err != nil {
				return written, err
			}
		}
		n := len(p)
		if room := w.limit - w.size; room > 0 {
			if int64(n) > room {
				n = int(room)
			}
		} else if end := bytes.IndexByte(p, '\n'); end >= 0 {
			n = end + 1
		}
		got, err := w.file.Write(p[:n])
		w.size += int64(got)
		written += got
		if got > 0 {
			w.lineStart = p[got-1] == '\n'
		}
		p = p[got:]
		if err != nil {
			return written, err
		}
		if got != n {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}

// Close closes the active logcat file.
func (w *LogcatWriter) Close() error { return w.file.Close() }

// RunLogcatCapture runs the orphaned host logcat capture helper using the default segment limit.
func RunLogcatCapture(args []string, stderr io.Writer, newSvc func(*root.Root, *logx.Logger) *Service) int {
	return RunLogcatCaptureWithLimit(args, stderr, LogcatSegmentBytes, newSvc)
}

// RunLogcatCaptureWithLimit runs the orphaned host logcat capture helper with a custom segment limit.
func RunLogcatCaptureWithLimit(args []string, stderr io.Writer, limit int64, newSvc func(*root.Root, *logx.Logger) *Service) int {
	if len(args) != 4 && len(args) != 5 {
		return 2
	}
	i, err := strconv.Atoi(args[1])
	pid, pidErr := strconv.ParseUint(args[2], 10, 32)
	created, createdErr := strconv.ParseUint(args[3], 10, 64)
	if errors.Join(err, pidErr, createdErr) != nil || !root.ValidIndex(i) || pid == 0 || created == 0 {
		return 2
	}
	r, err := root.New(args[0])
	if err != nil {
		return 1
	}
	var applied *bufferReceipt
	if len(args) == 5 {
		r, err = captureRuntimeFromToken(r, args[4], &applied)
	} else {
		r, err = r.SnapshotRuntime()
	}
	if err != nil {
		fmt.Fprintf(stderr, "无法确认日志采集的 SDK/adb 目标，不猜默认配置: %v\n", err)
		return 1
	}
	s := newSvc(r, logx.New(logx.JSONSink(stderr, logx.Info)))
	l, free, err := host.Lock(s.LockPath(i, "logcat"), 5*time.Second)
	if err != nil || !free {
		return 1
	}
	defer l.Unlock()
	q := host.Process{PID: uint32(pid), Created: created}
	if !q.Alive() {
		return 0
	}
	verified, found, err := s.FindQemu(i)
	if err != nil || !found || verified.PID != q.PID || verified.Created != q.Created {
		fmt.Fprintln(stderr, "日志采集的 qemu 身份、端口或根目录归属不匹配")
		return 1
	}
	defer os.Remove(s.CaptureStatePath(i))
	inst, _ := s.instanceOf(i)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// This helper is a separate process. Opt into the same private
	// shell for buffer setup here. The logcat stream still uses adb.
	setupCtx := ctx
	if inst != nil && inst.Engine.Runtime().Process == engine.WindowsNextProcess {
		setupCtx = adb.WithSetupShell(ctx)
	}
	go func() {
		for !q.Wait(100 * time.Millisecond) {
			if ctx.Err() != nil {
				return
			}
		}
		cancel()
	}()
	fpsDone := make(chan struct{})
	go func() {
		defer close(fpsDone)
		s.recordFrameRate(ctx, i, q)
	}()
	defer func() {
		cancel()
		<-fpsDone
	}()
	for ctx.Err() == nil {
		if err := s.LogcatStartGuard(i); err != nil {
			s.log().Warnf("实例 %d 不起重复采集: %v", i, err)
			return 0
		}
		policy, policyErr := s.EffectiveDiagnosticPolicy(i, inst, &q)
		next := inst != nil && inst.Engine == engine.Next
		configured := next && policyErr == nil && applied.matches(i, q, policy)
		applied = nil
		if !configured && (!next || s.NextDiagnosticsAvailable(inst, &q)) {
			if _, err := s.ApplyDiagnosticGuest(setupCtx, i); err != nil {
				s.log().Warnf("实例 %d 客体日志缓冲区设置失败: %v", i, err)
			}
		}
		w, err := NewLogcatWriter(r.LogsDir(), i, limit, nil)
		if err != nil {
			return 1
		}
		w.prune = func() { s.PruneLogs(i) }
		if policy.Enabled {
			dmesg := s.Su(ctx, i, "dmesg", 5*time.Second)
			if dmesg.Code == 0 {
				if _, err := w.Write([]byte("=== dmesg ===\n" + dmesg.Out + "\n=== logcat ===\n")); err != nil {
					w.prune()
					w.Close()
					return 1
				}
			}
		}
		captureCtx, stopCapture := context.WithCancel(ctx)
		server := s.serverProcess()
		watchDone := make(chan struct{})
		go func() {
			observedServer := server
			ticker := time.NewTicker(CapturePollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-watchDone:
					return
				case <-captureCtx.Done():
					return
				case <-ticker.C:
					current, _ := s.EffectiveDiagnosticPolicy(i, inst, &q)
					if current.Enabled != policy.Enabled || current.Since != policy.Since || CaptureServerChanged(&observedServer, s.serverProcess()) {
						stopCapture()
						return
					}
				}
			}
		}()
		// Publish the client before walking old logs. Keep draining its pipe
		// during cleanup and join before closing the file or restarting.
		var cleanup sync.WaitGroup
		pruneInitial := sync.OnceFunc(func() { cleanup.Go(w.prune) })
		publish := s.CaptureStarted(i, q, policy, server)
		err = CaptureLogcatStarted(captureCtx, r.AdbExe(), DiagnosticLogcatArgs(r.AdbServerPort(), r.Ports().Serial(i), policy.Enabled),
			s.ADB.Env(), w, func() error { return s.LogcatStartGuard(i) }, func(pid int) error {
				err := publish(pid)
				pruneInitial()
				return err
			})
		stoppedForChange := captureCtx.Err() != nil
		close(watchDone)
		stopCapture()
		pruneInitial() // also clean up when adb could not be started
		cleanup.Wait()
		w.Close()
		os.Remove(s.CaptureStatePath(i))
		if ctx.Err() != nil {
			break
		}
		if !stoppedForChange {
			if errors.Is(err, ErrLogcatPresent) {
				return 0
			}
			if err != nil {
				s.log().Warnf("实例 %d 客体日志采集已结束: %v", i, err)
				return 1
			}
			return 0
		}
	}
	return 0
}

// CaptureLogcat runs adb logcat into output without pre-start or started hooks.
func CaptureLogcat(ctx context.Context, exe string, args, env []string, output io.Writer) error {
	return CaptureLogcatStarted(ctx, exe, args, env, output, nil, nil)
}

// LogcatStartGuard fails with ErrLogcatPresent when another capture already exists for instance i.
func (s *Service) LogcatStartGuard(i int) error {
	processes, err := s.FindLogcatProcesses(s.Root.Ports().Serial(i))
	if err != nil {
		return err
	}
	if len(processes) > 0 {
		return ErrLogcatPresent
	}
	return nil
}

// CaptureLogcatStarted spawns adb logcat and pipes combined output into output.
func CaptureLogcatStarted(ctx context.Context, exe string, args, env []string, output io.Writer, beforeStart func() error, started func(int) error) error {
	r, pipe, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = filepath.Dir(exe), env, pipe, pipe
	host.HideConsoleCmd(cmd)
	if beforeStart != nil {
		if err := beforeStart(); err != nil {
			pipe.Close()
			return err
		}
	}
	if err := cmd.Start(); err != nil {
		pipe.Close()
		return err
	}
	pipe.Close()
	if started != nil {
		if err := started(cmd.Process.Pid); err != nil {
			cmd.Process.Kill()
			cmd.Wait()
			return err
		}
	}
	_, copyErr := io.Copy(output, r)
	if copyErr != nil {
		cmd.Process.Kill()
	}
	return errors.Join(copyErr, cmd.Wait())
}
