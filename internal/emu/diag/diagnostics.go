// Copyright 2026 Ji Mao Cai
package diag

import (
	"context"
	"fmt"
	"modavd/internal/emu/contract"
	"sync"
	"time"

	"modavd/internal/avd"
	"modavd/internal/diagnostics"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
)

// DiagnosticsCleanup reports removed diagnostic log files and freed bytes.
type DiagnosticsCleanup struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// DiagnosticsPreview reports the closed-file cleanup plan for an instance.
type DiagnosticsPreview struct {
	Index int `json:"index"`
	DiagnosticsCleanup
}

// OperationalReader guards once-per-failure warnings when diagnostics metadata is temporarily unreadable.
type OperationalReader struct {
	mu     sync.Mutex
	failed bool
}

// ReadOperationalDiagnostics reads diagnostics policy metadata; tests replace it.
var ReadOperationalDiagnostics = diagnostics.Read

// DiagnosticPolicy reads the current diagnostics policy for instance i (zero/off on error).
func (s *Service) DiagnosticPolicy(i int) diagnostics.State {
	st, _ := s.ReadDiagnosticPolicy(i)
	return st
}

// ReadDiagnosticPolicy is DiagnosticPolicy that also reports whether metadata could be read.
func (s *Service) ReadDiagnosticPolicy(i int) (diagnostics.State, error) {
	states, err := ReadOperationalDiagnostics(s.Root)
	r := s.Reader
	if r == nil {
		r = &OperationalReader{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		if !r.failed {
			s.log().Warnf("诊断策略读不了，日志采集和客体缓冲区暂按关闭处理，历史日志不删除: %v", err)
		}
		r.failed = true
		return diagnostics.State{}, err
	}
	r.failed = false
	return states[i], nil
}

// PreviewDiagnostics reports the same closed-file plan off will apply, without changing settings or deleting files.
func (s *Service) PreviewDiagnostics(ctx context.Context, i int) (*DiagnosticsPreview, error) {
	if err := s.RequireWindows(); err != nil {
		return nil, err
	}
	if _, err := s.Instance(i); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l, err := s.RetentionLock()
	if err != nil {
		return nil, err
	}
	defer l.Unlock()
	plan, err := s.DiagnosticCleanup(i, true)
	if err != nil {
		return nil, err
	}
	return &DiagnosticsPreview{Index: i, DiagnosticsCleanup: DiagnosticsCleanup{Files: len(plan.Files), Bytes: plan.Bytes}}, nil
}

// SetDiagnostics persists desired state first. Repeating off always retries cleanup and guest restoration.
func (s *Service) SetDiagnostics(ctx context.Context, i int, enabled bool) (*DiagnosticsCleanup, error) {
	if err := s.RequireWindows(); err != nil {
		return nil, err
	}
	in, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	spec, err := s.StrictEngine(in)
	if err != nil {
		return nil, err
	}
	if err := s.RequireFeature(spec, spec.Features.Diagnostics, "诊断模式"); err != nil {
		return nil, err
	}
	if err := s.RequireNextSvcs(in, enabled); err != nil {
		return nil, err
	}
	cleanup, err := s.PersistDiagnostics(ctx, i, enabled)
	if err != nil {
		return cleanup, err
	}
	if !enabled {
		if err := s.WaitCrashArchiveStopped(ctx, i); err != nil {
			return cleanup, errs.Wrap(errs.Internal, err, "诊断模式已关闭，但后台仍在复制故障记录").WithAdvice("重试关闭诊断模式，完成剩余清理")
		}
		files, bytes, err := s.CleanupDiagnostics(ctx, i)
		cleanup.Files += files
		cleanup.Bytes += bytes
		if err != nil {
			return cleanup, err
		}
	}
	running, err := s.ApplyDiagnosticGuest(ctx, i)
	if err != nil {
		return cleanup, errs.Wrap(errs.Internal, err, "诊断设置已保存，但安卓中的日志设置尚未完成").
			WithAdvice("请再次应用相同的诊断设置；如果实例已关闭，下次开机时会重试")
	}
	if running {
		if err := s.WaitDiagnosticCapture(ctx, i, 10*time.Second); err != nil {
			return cleanup, err
		}
	}
	return cleanup, nil
}

// PersistDiagnostics saves diagnostics metadata and runs cleanup when turning off.
func (s *Service) PersistDiagnostics(ctx context.Context, i int, enabled bool) (*DiagnosticsCleanup, error) {
	l, err := s.Root.LockInstanceConfig(i)
	if err != nil {
		return nil, err
	}
	defer l.Unlock()
	if _, err := s.Instance(i); err != nil {
		return nil, err
	}
	if _, err := diagnostics.Read(s.Root); err != nil {
		return nil, err
	}
	retention, err := s.RetentionLock()
	if err != nil {
		return nil, err
	}
	err = diagnostics.Set(s.Root, i, enabled, time.Now())
	retention.Unlock()
	if err != nil {
		return nil, err
	}
	result := &DiagnosticsCleanup{}
	if enabled {
		s.log().Infof("实例 %d 诊断模式已打开：最多多用约 4 GiB 磁盘和 48 MiB 客体内存；日志可能含账号信息，只存本机", i)
		return result, nil
	}
	result.Files, result.Bytes, err = s.CleanupDiagnostics(ctx, i)
	s.log().Infof("实例 %d 诊断模式已关闭，清理 %d 份日志，释放 %d 字节", i, result.Files, result.Bytes)
	if err != nil {
		return result, errs.Wrap(errs.Internal, err, "诊断模式已关闭，但日志尚未清理完成").WithAdvice("重试关闭诊断模式，继续完成清理")
	}
	return result, nil
}

// ApplyDiagnosticGuest is shared by set, after-boot and re-registration.
func (s *Service) ApplyDiagnosticGuest(ctx context.Context, i int) (bool, error) {
	r, err := s.Root.SnapshotRuntime()
	if err != nil {
		s.log().Warnf("实例 %d 无法确认 SDK/adb 目标，本次不改客体缓冲区: %v", i, err)
		return false, nil
	}
	return s.withRuntime(r).ApplyDiagnosticGuestRuntime(ctx, i)
}

// NextDiagnosticsAvailable reports whether live diagnostics can run on a Next instance.
func (s *Service) NextDiagnosticsAvailable(in *avd.Instance, q *host.Process) bool {
	if in == nil || s.NextSvcsAvail == nil || !s.NextSvcsAvail(in) {
		return false
	}
	if q != nil && s.ReadBootRecord != nil {
		if rec, ok := s.ReadBootRecord(in.Index); ok && rec.Names(*q) && rec.NextRootOff {
			return false
		}
	}
	return true
}

// EffectiveDiagnosticPolicy returns the runtime diagnostics policy for host capture
// and post-reregister recovery. A Next instance without KernelSU/Play diagnostics
// support still runs ordinary host logcat capture even if stale diagnostics metadata
// remains in mas-avd.json.
func (s *Service) EffectiveDiagnosticPolicy(i int, in *avd.Instance, q *host.Process) (diagnostics.State, error) {
	policy, err := s.ReadDiagnosticPolicy(i)
	if err != nil {
		return diagnostics.State{}, err
	}
	if in != nil && in.Engine == engine.Next && !s.NextDiagnosticsAvailable(in, q) {
		policy.Enabled = false
		policy.Since = ""
	}
	return policy, nil
}

// ApplyDiagnosticGuestRuntime applies logd buffer sizing inside the running guest.
func (s *Service) ApplyDiagnosticGuestRuntime(ctx context.Context, i int) (bool, error) {
	return s.applyBuffer(ctx, i, nil)
}

// PrepareBootLogcat keeps the buffer and the new reader on the same runtime
// snapshot. A failed buffer setup still allows the helper to retry.
func (s *Service) PrepareBootLogcat(ctx context.Context, i int) (func() string, error) {
	r, err := s.Root.SnapshotRuntime()
	if err != nil {
		return func() string { return s.EnsureLogcat(ctx, i) }, err
	}
	svc := s.withRuntime(r)
	var applied *bufferReceipt
	_, err = svc.applyBuffer(ctx, i, &applied)
	return func() string { return svc.EnsureLogcatRuntime(ctx, i, applied) }, err
}

func (s *Service) applyBuffer(ctx context.Context, i int, applied **bufferReceipt) (bool, error) {
	l, err := s.Root.LockInstanceConfig(i)
	if err != nil {
		return false, err
	}
	defer l.Unlock()
	in, err := s.Instance(i)
	if err != nil {
		return false, err
	}
	policy, policyErr := s.ReadDiagnosticPolicy(i)
	q, running, err := s.QemuOf(i)
	if err != nil || !running {
		return running, err
	}
	script := DiagnosticBufferScript(policy.Enabled)
	if in.Engine == engine.Next {
		if !s.NextDiagnosticsAvailable(in, &q) {
			if policy.Enabled {
				return false, errs.New(errs.Unsupported, "新引擎诊断模式需要启用 KernelSU")
			}
			return false, nil
		}
		script = s.NextBufferScript(policy.Enabled)
	}
	res := s.Su(ctx, i, script, 10*time.Second)
	if res.Code != 0 {
		output := fmt.Sprintf("exit %d: %s", res.Code, contract.Tail(res.Out, 400))
		s.log().Infof("logcat (instance %d): %s", i, output)
		return true, errs.New(errs.Internal, "无法调整安卓日志的存储空间").WithOutput(output)
	}
	if applied != nil && policyErr == nil && in.Engine == engine.Next && in.Engine.Runtime().Process == engine.WindowsNextProcess {
		*applied = &bufferReceipt{Index: i, PID: q.PID, Created: q.Created, Enabled: policy.Enabled, Since: policy.Since}
	}
	return true, nil
}

// DiagnosticBufferScript builds the shell command configuring classic guest logd buffer sizes.
func DiagnosticBufferScript(enabled bool) string {
	script := `set -e; setprop persist.logd.size 16M; ` +
		`for b in main system kernel; do setprop persist.logd.size.$b ""; done; ` +
		`logcat -b all -G 16M`
	if enabled {
		script += `; for b in main system kernel; do setprop persist.logd.size.$b 32M; logcat -b "$b" -G 32M; done`
	}
	return script
}
