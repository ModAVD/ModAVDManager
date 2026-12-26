// Copyright 2026 Ji Mao Cai
package diag

import (
	"context"
	"encoding/json"
	"fmt"
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/diagnostics"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// CaptureState names both process identities. A matching adb command line alone could be collect-info's -d call.
type CaptureState struct {
	HelperPID     uint32
	HelperCreated uint64
	ClientPID     uint32
	ClientCreated uint64
	QemuPID       uint32
	QemuCreated   uint64
	ServerPID     uint32
	ServerCreated uint64
	Enabled       bool
	Since         string
}

// CaptureStatePath is <avd>/.mas_<i>.logcat-state.json.
func (s *Service) CaptureStatePath(i int) string {
	return filepath.Join(s.Root.AvdHome(), "."+root.AvdName(i)+".logcat-state.json")
}

// ReadCaptureState reads the helper's published capture state for instance i.
func (s *Service) ReadCaptureState(i int) (CaptureState, error) {
	var state CaptureState
	b, err := root.ReadFileShared(s.CaptureStatePath(i))
	if err == nil {
		err = json.Unmarshal(b, &state)
	}
	return state, err
}

// WriteCaptureState atomically writes the helper's capture state for instance i.
func (s *Service) WriteCaptureState(i int, state CaptureState) error {
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	path := s.CaptureStatePath(i)
	tmp := path + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	defer os.Remove(tmp)
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// CapturePathMatches checks whether two process/root paths refer to the same file.
func CapturePathMatches(a, b string) bool {
	if root.CurrentPlatform().Windows() && strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
		return true
	}
	left, err := os.Stat(a)
	if err != nil {
		return false
	}
	right, err := os.Stat(b)
	return err == nil && os.SameFile(left, right)
}

// OwnsCaptureHelper reports whether state names a live capture helper owned by this root and instance.
func (s *Service) OwnsCaptureHelper(i int, state CaptureState) bool {
	helper := host.Process{PID: state.HelperPID, Created: state.HelperCreated}
	if helper.PID == 0 || helper.Created == 0 || !helper.Alive() {
		return false
	}
	image, err := helper.ImagePath()
	if err != nil || !CapturePathMatches(image, filepath.Join(s.Root.Dir, "tools", root.CurrentPlatform().CLI())) {
		return false
	}
	args, err := helper.CommandLine()
	if err != nil || (len(args) != 6 && len(args) != 7) || args[1] != LogcatCaptureArg ||
		!CapturePathMatches(args[2], s.Root.Dir) || args[3] != strconv.Itoa(i) ||
		args[4] != strconv.FormatUint(uint64(state.QemuPID), 10) || args[5] != strconv.FormatUint(state.QemuCreated, 10) {
		return false
	}
	if len(args) == 7 {
		target, err := CaptureRuntimeFromToken(s.Root, args[6])
		if err != nil {
			return false
		}
		given, _ := target.RuntimeConfig()
		current, err := s.Root.SnapshotRuntime()
		if err != nil {
			return false
		}
		want, _ := current.RuntimeConfig()
		if given != want {
			return false
		}
	}
	return true
}

// OwnedCapture validates and returns the owned adb logcat child named by state.
func (s *Service) OwnedCapture(i int, state CaptureState) (host.Process, bool) {
	helper := host.Process{PID: state.HelperPID, Created: state.HelperCreated}
	client := host.Process{PID: state.ClientPID, Created: state.ClientCreated}
	if !s.OwnsCaptureHelper(i, state) || client.PID == 0 || client.Created == 0 || !client.Alive() {
		return host.Process{}, false
	}
	p, found := host.FindProcess(client.PID)
	if !found || p.Created != client.Created || !CaptureChildOf(p, helper) {
		return host.Process{}, false
	}
	image, err := client.ImagePath()
	if err != nil || !CapturePathMatches(image, s.Root.AdbExe()) {
		return host.Process{}, false
	}
	args, err := client.CommandLine()
	if err != nil || !LogcatCmdlineMatches(args, strconv.Itoa(s.Root.AdbServerPort()), s.Root.Ports().Serial(i)) {
		return host.Process{}, false
	}
	for _, arg := range args {
		if arg == "-d" || arg == "--dump" {
			return host.Process{}, false
		}
	}
	return p, true
}

// CaptureChildOf reports whether client is a child spawned after helper started.
func CaptureChildOf(client, helper host.Process) bool {
	return client.PPID == helper.PID && client.Created != 0 && helper.Created != 0 && client.Created >= helper.Created
}

// PendingOwnedCapture identifies a newly-spawned adb child of our helper before its state file is published.
func (s *Service) PendingOwnedCapture(i int, client host.Process) bool {
	image, err := client.ImagePath()
	if err != nil || !CapturePathMatches(image, s.Root.AdbExe()) {
		return false
	}
	helper, ok := host.FindProcess(client.PPID)
	if !ok || !CaptureChildOf(client, helper) {
		return false
	}
	args, err := helper.CommandLine()
	if err != nil || (len(args) != 6 && len(args) != 7) {
		return false
	}
	qpid, pidErr := strconv.ParseUint(args[4], 10, 32)
	qcreated, createdErr := strconv.ParseUint(args[5], 10, 64)
	if pidErr != nil || createdErr != nil || qpid == 0 || qcreated == 0 {
		return false
	}
	return s.OwnsCaptureHelper(i, CaptureState{HelperPID: helper.PID, HelperCreated: helper.Created, QemuPID: uint32(qpid), QemuCreated: qcreated})
}

// FindOwnedLogcatProcesses returns the currently owned adb logcat process for serial, if any.
func (s *Service) FindOwnedLogcatProcesses(serial string) ([]host.Process, error) {
	port, ok := contract.ConsolePortOfSerial(serial)
	if !ok {
		return nil, nil
	}
	i, ok := s.Root.Ports().IndexOfConsole(port)
	if !ok {
		return nil, nil
	}
	state, err := s.ReadCaptureState(i)
	if err != nil {
		return nil, nil
	}
	if p, ok := s.OwnedCapture(i, state); ok {
		return []host.Process{p}, nil
	}
	return nil, nil
}

// WaitDiagnosticCapture waits for the host capture helper to reflect the saved diagnostics policy.
func (s *Service) WaitDiagnosticCapture(ctx context.Context, i int, timeout time.Duration) error {
	r, err := s.Root.SnapshotRuntime()
	if err != nil {
		s.log().Warnf("实例 %d 无法确认 SDK/adb 目标，本次不切换宿主采集: %v", i, err)
		return nil
	}
	return s.withRuntime(r).WaitDiagnosticCaptureRuntime(ctx, i, timeout)
}

// WaitDiagnosticCaptureRuntime polls capture ownership under a snapshotted runtime config.
func (s *Service) WaitDiagnosticCaptureRuntime(ctx context.Context, i int, timeout time.Duration) error {
	inst, _ := s.instanceOf(i)
	for deadline := time.Now().Add(timeout); ; {
		var (
			qp       *host.Process
			qChecked bool
			qRunning bool
			qErr     error
		)
		if inst != nil && inst.Engine == engine.Next {
			q, ok, err := s.qemuOf(i)
			qChecked, qRunning, qErr = true, ok, err
			if err == nil && ok {
				qp = &q
			}
		}
		policy, policyErr := s.EffectiveDiagnosticPolicy(i, inst, qp)
		state, err := s.ReadCaptureState(i)
		server := s.serverProcess()
		serverMatches := server.PID == 0 || server.Created == 0 || state.ServerPID == 0 || state.ServerCreated == 0 ||
			state.ServerPID == server.PID && state.ServerCreated == server.Created
		if policyErr == nil && err == nil && state.Enabled == policy.Enabled && state.Since == policy.Since && serverMatches {
			if _, ok := s.OwnedCapture(i, state); ok {
				return nil
			}
		}
		clients, scanErr := s.FindLogcatProcesses(s.Root.Ports().Serial(i))
		if policyErr == nil && scanErr == nil && len(clients) > 0 {
			if latest, readErr := s.ReadCaptureState(i); readErr == nil {
				state = latest
			}
			owned, ours := s.OwnedCapture(i, state)
			helperOurs := s.OwnsCaptureHelper(i, state)
			for _, client := range clients {
				image, err := client.ImagePath()
				if err != nil || !client.Alive() {
					continue
				}
				if helperOurs && CaptureChildOf(client, host.Process{PID: state.HelperPID, Created: state.HelperCreated}) &&
					CapturePathMatches(image, s.Root.AdbExe()) {
					continue
				}
				if s.PendingOwnedCapture(i, client) {
					continue
				}
				if !ours || client.PID != owned.PID || client.Created != owned.Created {
					s.WarnExternalCapture(i, policy)
					return nil
				}
			}
		}
		if !qChecked {
			_, qRunning, qErr = s.qemuOf(i)
		}
		if qErr != nil || !qRunning {
			return qErr
		}
		if ctx.Err() != nil {
			return errs.Wrap(errs.Canceled, ctx.Err(), "诊断设置已保存，等待日志采集切换时取消")
		}
		if time.Now().After(deadline) {
			return errs.New(errs.Timeout, "诊断设置已保存，但电脑上的日志采集尚未完成切换").WithAdvice("请再次应用相同的诊断设置")
		}
		if !s.LockHeld(i, "logcat") {
			s.EnsureLogcat(ctx, i)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// WarnExternalCapture warns when another process owns logcat capture while diagnostics is enabled.
func (s *Service) WarnExternalCapture(i int, policy diagnostics.State) {
	if policy.Enabled {
		s.log().Warnf("实例 %d 已有其它程序采集 logcat，诊断模式未接管宿主采集；客体缓冲区设置已应用，外部采集保持不变", i)
	}
}

// CaptureServerChanged reports whether the private adb server identity changed between two known observations.
func CaptureServerChanged(observed *host.Process, next host.Process) bool {
	if next.PID == 0 || next.Created == 0 {
		return false
	}
	changed := observed.PID != 0 && observed.Created != 0 && (next.PID != observed.PID || next.Created != observed.Created)
	*observed = next
	return changed
}

// DiagnosticLogcatArgs builds the adb logcat arguments for ordinary or diagnostic capture.
func DiagnosticLogcatArgs(server int, serial string, enabled bool) []string {
	if !enabled {
		return LogcatArgs(server, serial)
	}
	return []string{"-P", strconv.Itoa(server), "-s", serial, "shell", "su", "0", "logcat", "-v", "threadtime", "-b", "main,system,crash,events,kernel"}
}

// CaptureStarted returns the callback that publishes helper + adb child process identities.
func (s *Service) CaptureStarted(i int, q host.Process, policy diagnostics.State, server host.Process) func(int) error {
	return func(pid int) error {
		helper, ok := host.FindProcess(uint32(os.Getpid()))
		if !ok || helper.Created == 0 {
			return fmt.Errorf("读不到采集进程身份")
		}
		client, ok := host.FindProcess(uint32(pid))
		if !ok || client.Created == 0 {
			return fmt.Errorf("读不到 adb 采集进程身份")
		}
		return s.WriteCaptureState(i, CaptureState{HelperPID: helper.PID, HelperCreated: helper.Created,
			ClientPID: client.PID, ClientCreated: client.Created, QemuPID: q.PID, QemuCreated: q.Created,
			ServerPID: server.PID, ServerCreated: server.Created,
			Enabled: policy.Enabled, Since: policy.Since})
	}
}
