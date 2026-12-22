// Package uicli contains the host process transport for the manager's bundled
// CLI. It starts the console CLI only; all actual emulator operations are
// performed through the CLI's emu facade. JSON and progress stay in the UI.
package uicli

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
)

func FindRootCLI(rootDir string) string {
	var candidates []string
	if runtime.GOOS == "windows" {
		candidates = []string{
			filepath.Join(rootDir, "tools", "modavd.exe"),
			filepath.Join(rootDir, "modavd.exe"),
		}
	} else {
		candidates = []string{
			filepath.Join(rootDir, "modavd"),
			filepath.Join(rootDir, "tools", "modavd"),
		}
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// Run streams stderr to the caller while collecting stdout and preserving the
// child exit error separately from process setup failures. Cancellation closes
// the private EOF pipe first, giving the CLI time to clean up owned resources.
func Run(ctx context.Context, path string, args []string, waitDelay, cancelKillGrace time.Duration, onStderr func(string)) ([]byte, []string, error, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = waitDelay
	cmd.Env = append(os.Environ(), "MODAVD_CANCEL_ON_EOF=1")
	host.HideConsoleCmd(cmd)

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, errs.Wrap(errs.Internal, err, "创建命令行输入管道失败")
	}
	var closeStdinOnce sync.Once
	closeStdin := func() {
		closeStdinOnce.Do(func() {
			_ = stdinPipe.Close()
		})
	}
	defer closeStdin()

	var (
		killMu    sync.Mutex
		killTimer *time.Timer
		waitDone  atomic.Bool
	)
	cmd.Cancel = func() error {
		closeStdin()
		killMu.Lock()
		if !waitDone.Load() && killTimer == nil {
			killTimer = time.AfterFunc(cancelKillGrace, func() {
				if p := cmd.Process; p != nil {
					_ = p.Kill()
				}
			})
		}
		killMu.Unlock()
		return nil
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, errs.Wrap(errs.Internal, err, "创建命令行输出管道失败")
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, nil, nil, errs.Wrap(errs.Internal, err, "创建命令行错误管道失败")
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil, nil, nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		}
		return nil, nil, nil, errs.Wrap(errs.LaunchFailed, err, "启动命令行工具失败: "+path)
	}

	var stdout bytes.Buffer
	var stderrLines []string
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(&stdout, stdoutPipe)
	}()
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stderrPipe)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := sc.Text()
			stderrLines = append(stderrLines, line)
			if onStderr != nil {
				onStderr(line)
			}
		}
	}()

	wg.Wait()
	waitErr := cmd.Wait()
	killMu.Lock()
	waitDone.Store(true)
	if killTimer != nil {
		killTimer.Stop()
	}
	killMu.Unlock()

	return stdout.Bytes(), stderrLines, waitErr, nil
}

// VersionOutput probes the private UI backend ABI without opening a console.
func VersionOutput(ctx context.Context, path string, waitDelay time.Duration) ([]byte, error) {
	cmd := exec.CommandContext(ctx, path, "--json", "version", "--ui-backend")
	cmd.WaitDelay = waitDelay
	host.HideConsoleCmd(cmd)
	return cmd.Output()
}
