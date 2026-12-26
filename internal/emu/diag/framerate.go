package diag

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/framerate"
	"modavd/internal/host"
	"modavd/internal/root"
)

const (
	// FrameRateInterval is how often the capture helper writes down the frame rate.
	FrameRateInterval = time.Minute
	// FrameRateLogMax starts a new log at about four days of running; one older log is kept.
	FrameRateLogMax  = 1 << 20
	frameRateTimeout = 10 * time.Second
)

// recordFrameRate runs in the capture helper for as long as qemu q does.
func (s *Service) recordFrameRate(ctx context.Context, i int, q host.Process) {
	ticker := time.NewTicker(FrameRateInterval)
	defer ticker.Stop()
	s.RecordFrameRate(ctx, i, q, func(ctx context.Context, command string) (string, error) {
		return s.frameRateShell(ctx, i, command)
	}, ticker.C)
}

// frameRateShell is one adb client, like the capture's own. The manager's adb functions repair what fails (register the
// device again, start a server); a background reading must leave that to whoever is starting or stopping the instance.
func (s *Service) frameRateShell(ctx context.Context, i int, command string) (string, error) {
	if s.serverProcess().PID == 0 { // adb would start one
		return "", errors.New("adb server 没在运行")
	}
	ctx, cancel := context.WithTimeout(ctx, frameRateTimeout)
	defer cancel()
	exe := s.Root.AdbExe()
	cmd := exec.CommandContext(ctx, exe, "-P", strconv.Itoa(s.Root.AdbServerPort()), "-s", s.Root.Ports().Serial(i), "shell", command)
	cmd.Dir, cmd.Env, cmd.WaitDelay = filepath.Dir(exe), s.ADB.Env(), time.Second
	host.HideConsoleCmd(cmd)
	out, err := cmd.Output()
	return string(out), err
}

// RecordFrameRate appends a framerate.Sample to the instance's log at every tick until ctx ends. A tick the guest does
// not answer writes nothing: its timestats go on, and the next line covers that time too (window_s says how much). The
// log's time says from the start on that a recording runs (framerate.Recording).
func (s *Service) RecordFrameRate(ctx context.Context, i int, q host.Process, shell func(ctx context.Context, command string) (string, error),
	ticks <-chan time.Time) {
	dir, avd := s.Root.LogsDir(), root.AvdName(i)
	path, lockPath := filepath.Join(dir, framerate.LogName(avd)), framerate.LockPath(dir, avd)
	touchFrameRate(path)
	last := time.Now()
	if lock, free, err := host.TryLock(lockPath); err == nil && free { // else the first tick starts it
		if _, err := shell(ctx, framerate.StartCommand); err != nil {
			s.log().Debugf("实例 %d 的帧率记录没有马上开始，下一分钟再试: %v", i, err)
		}
		lock.Unlock()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticks:
			touchFrameRate(path)
			lock, free, err := host.TryLock(lockPath)
			if err != nil || !free { // the problem report is taking its own sample
				continue
			}
			out, err := shell(ctx, framerate.RecordCommand)
			lock.Unlock()
			if err != nil {
				continue
			}
			sample, ok := framerate.NewSample(out, now, q.PID, now.Sub(last))
			if !ok {
				continue
			}
			last = now
			if err := appendFrameRate(path, sample); err != nil {
				s.log().Debugf("实例 %d 的帧率记不下来: %v", i, err)
			}
		}
	}
}

// touchFrameRate gives the log the current time, creating it empty. Failing that, appending will say why.
func touchFrameRate(path string) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755) // the capture may not have made it yet
	if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.Close()
		now := time.Now()
		_ = os.Chtimes(path, now, now)
	}
}

func appendFrameRate(path string, sample framerate.Sample) error {
	b, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	contract.RotateLog(path, FrameRateLogMax)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}
