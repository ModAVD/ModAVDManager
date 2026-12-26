//go:build darwin && arm64 && cgo

package window

import (
	"context"
	"errors"
	"time"

	"modavd/internal/displayproto"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/macos"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

// DisplayReason returns a stable error code without private session details.
func DisplayReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return errs.Timeout
	case errors.Is(err, context.Canceled):
		return errs.Canceled
	}
	for _, e := range []error{macos.ErrDisplayBinding, macos.ErrDisplayPeer, macos.ErrDisplayPath, macos.ErrDisplayLength, macos.ErrStaleSession} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return macos.ErrDisplayControl.Error()
}

// DisplayFailure maps a control failure to a public error.
func DisplayFailure(err error) error {
	reason := DisplayReason(err)
	switch reason {
	case errs.Timeout:
		return errs.Wrap(errs.Timeout, err, "等待 macOS 独立窗口响应超时")
	case errs.Canceled:
		return errs.Wrap(errs.Canceled, err, "已取消")
	}
	return errs.WithDetail(errs.New(errs.LaunchFailed, "未能确认 macOS 独立窗口，请检查窗口程序和本地签名配置"), errs.Reason, reason)
}

// DisplayUnavailable reports an unbound or unverified helper.
func DisplayUnavailable() error {
	return errs.WithDetail(errs.New(errs.Unsupported, "未绑定 NextDisplay.app 或签名校验失败，请检查窗口程序和本地签名配置"), errs.Reason, macos.ErrDisplayBinding.Error())
}

// PendingDisplay creates the grant IDs for one macOS Next window launch.
// The caller fills in the process identity before publishing the record.
func PendingDisplay(l root.NextLease) windowrec.Record {
	return windowrec.Record{Engine: string(engine.Next), Protocol: displayproto.Version,
		QemuPID: l.QEMU.PID, QemuCreated: l.QEMU.Created, LaunchID: l.LaunchID, BootID: l.BootID,
		Rendezvous: macos.DisplayID()[:16], WindowSessionID: macos.DisplayID(), GrantRequestID: macos.DisplayID(), State: "pending"}
}

// DisplayMatches checks whether the recorded holder belongs to this boot.
func DisplayMatches(rec windowrec.Record, l root.NextLease) bool {
	return rec.Protocol == displayproto.Version && rec.Engine == string(engine.Next) &&
		rec.LaunchID == l.LaunchID && rec.BootID == l.BootID && contract.IsBootID(rec.BootID) &&
		rec.QemuPID == l.QEMU.PID && rec.QemuCreated == l.QEMU.Created &&
		rec.PID != 0 && rec.Created != 0 && rec.GrantRequestID != "" && rec.WindowSessionID != "" &&
		(rec.State == "pending" || rec.State == "granted" || rec.State == "active")
}

// DisplayGrant reconciles lost replies with the same holder, even
// across CLI restarts. Only the original caller can send Attach. Commit
// is repeatable with its recorded grant request, never new credentials.
type DisplayGrant struct {
	Call    func(string) (string, error)
	Publish func(string) error
}

// Run records the grant before committing the handoff.
func (g DisplayGrant) Run(ctx context.Context, fresh bool, phase, reveal string) error {
	cmd := "Status"
	if fresh {
		cmd = "Attach"
	}
	commits, failures := 0, 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		state, err := g.Call(cmd)
		if done := ctx.Err(); done != nil {
			return done
		}
		if err != nil {
			failures++
			if errors.Is(err, macos.ErrStaleSession) || errors.Is(err, macos.ErrDisplayPeer) || failures >= 3 {
				return err
			}
		} else {
			failures = 0
			switch state {
			case "Active":
				if phase == "pending" {
					return macos.ErrStaleSession
				}
				if !fresh && commits == 0 {
					active, err := g.Call(reveal)
					if err != nil {
						return err
					}
					if active != "Active" {
						return macos.ErrDisplayControl
					}
				}
				return g.Publish("active")
			case "Ready":
				if phase == "active" || commits >= 2 {
					return macos.ErrDisplayControl
				}
				if err := g.Publish("granted"); err != nil {
					return err
				}
				phase, cmd = "granted", "Commit"
				commits++
				continue
			case "Preparing":
				// Healthy preparation uses the operation deadline, not a
				// retry count. A lost receipt always reconciles via Status.
			default:
				return macos.ErrDisplayControl
			}
		}
		cmd = "Status"
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
