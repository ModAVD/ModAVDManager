//go:build darwin || linux

package posix

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// OpenDiagnostic walks from an already selected root directory, rejecting links
// at every child component. Parent directory descriptors pin the walk even if a
// path is renamed concurrently. O_NONBLOCK prevents a FIFO from hanging a read.
func OpenDiagnostic(rootDir, relative string, directory bool) (*os.File, error) {
	if !filepath.IsLocal(relative) {
		return nil, errors.New("诊断路径不在所选目录内")
	}
	fd, err := unix.Open(rootDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(filepath.Clean(relative), string(filepath.Separator))
	for n, part := range parts {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
		if n < len(parts)-1 || directory {
			flags |= unix.O_DIRECTORY
		}
		next, openErr := unix.Openat(fd, part, flags, 0)
		unix.Close(fd)
		if openErr != nil {
			return nil, &fs.PathError{Op: "open", Path: relative, Err: openErr}
		}
		fd = next
	}
	file := os.NewFile(uintptr(fd), relative)
	info, err := file.Stat()
	if err != nil || (!directory && !info.Mode().IsRegular()) || (directory && !info.IsDir()) {
		file.Close()
		return nil, errors.New("诊断源不是预期的常规文件或目录")
	}
	return file, nil
}

// DiagnosticResult is the bounded output of a read-only diagnostic command.
type DiagnosticResult struct {
	Stdout, Stderr []byte
	ExitCode       int
	TimedOut       bool
}

type diagnosticBuffer struct{ bytes.Buffer }

func (b *diagnosticBuffer) Write(p []byte) (int, error) {
	const limit = 1 << 20
	if len(p) > limit-b.Len() {
		return 0, errors.New("诊断命令输出超过 1 MiB")
	}
	return b.Buffer.Write(p)
}

// RunDiagnostic never invokes a shell. Output and process lifetime are bounded;
// a child retaining the output pipes cannot hold a report open indefinitely.
func RunDiagnostic(ctx context.Context, exe string, args []string, timeout time.Duration) (DiagnosticResult, error) {
	return RunDiagnosticEnv(ctx, exe, args, timeout, nil)
}

func RunDiagnosticEnv(ctx context.Context, exe string, args []string, timeout time.Duration, env []string) (DiagnosticResult, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = env
	cmd.WaitDelay = time.Second
	var stdout, stderr diagnosticBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	result := DiagnosticResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	if cctx.Err() != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		result.TimedOut = true
		return result, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		result.ExitCode = exit.ExitCode()
		return result, nil
	}
	return result, err
}
