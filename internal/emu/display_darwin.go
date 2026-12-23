//go:build darwin && arm64 && cgo

package emu

import (
	"context"
	"errors"
	"os"
	"time"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/macos"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

func windowFailure(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return errs.Wrap(errs.Canceled, err, "已取消")
	}
	reason := "window_control_failed"
	for _, e := range []error{macos.ErrDisplayBinding, macos.ErrDisplayPeer, macos.ErrDisplayPath, macos.ErrDisplayLength, macos.ErrStaleSession} {
		if errors.Is(err, e) {
			reason = e.Error()
			break
		}
	}
	return errs.WithDetail(errs.New(errs.LaunchFailed, "未能确认 macOS 独立窗口，请检查窗口程序和本地签名配置"), errs.Reason, reason)
}

func (m *Manager) readNextDisplay(i int) (windowRecord, bool) {
	data, err := macos.ReadWindowRecord(windowrec.Path(m.Root, i))
	if err != nil {
		return windowRecord{}, false
	}
	return windowrec.DecodeNext(data)
}

func displayProcess(rec windowRecord) host.Process {
	return host.Process{PID: rec.PID, Created: rec.Created}
}

func displayMatches(rec windowRecord, l root.NextLease) bool {
	return rec.Protocol == macos.DisplayProtocol && rec.Engine == string(engine.Next) &&
		rec.LaunchID == l.LaunchID && rec.BootID == l.BootID && isUUID(rec.BootID) &&
		rec.QemuPID == l.QEMU.PID && rec.QemuCreated == l.QEMU.Created &&
		rec.PID != 0 && rec.Created != 0 && rec.GrantRequestID != "" && rec.WindowSessionID != "" &&
		(rec.State == "pending" || rec.State == "granted" || rec.State == "active")
}

func displayCommand(ctx context.Context, d macos.Display, rec windowRecord, command string, offer *macos.DisplayOffer) (string, error) {
	id := rec.GrantRequestID
	if command != "Commit" && command != "Attach" {
		id = macos.DisplayID()
	}
	target := macos.DisplayTarget{Session: rec.WindowSessionID, Launch: rec.LaunchID, Boot: rec.BootID}
	return d.Call(ctx, displayProcess(rec), rec.Rendezvous, target, id, command, offer)
}

// A lost reply is not a failed transaction. Ask the same holder, even
// across CLI restarts. Only the original caller can send Attach. Commit
// is repeatable with its recorded grant request, never new credentials.
type displayGrant struct {
	call    func(string) (string, error)
	publish func(string) error
}

func (g displayGrant) run(ctx context.Context, fresh bool, phase, reveal string) error {
	initial := "Status"
	if fresh {
		initial = "Attach"
	}
	state, err := g.call(initial)
	for attempts := 0; ; attempts++ {
		if err != nil || state == "Preparing" {
			if errors.Is(err, macos.ErrStaleSession) || errors.Is(err, macos.ErrDisplayPeer) {
				return err
			}
			for retry := 0; retry < 25; retry++ {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				state, err = g.call("Status")
				if err == nil && state != "Preparing" || errors.Is(err, macos.ErrStaleSession) || errors.Is(err, macos.ErrDisplayPeer) {
					break
				}
				if !sleepOrDone(ctx, 100*time.Millisecond) {
					return ctx.Err()
				}
			}
			if err != nil {
				return err
			}
		}
		if state == "Active" {
			if phase == "pending" {
				return macos.ErrStaleSession
			}
			if !fresh {
				state, err = g.call(reveal)
				if err != nil {
					return err
				}
				if state != "Active" {
					return macos.ErrDisplayControl
				}
			}
			return g.publish("active")
		}
		if state != "Ready" || phase == "active" || attempts == 2 {
			return macos.ErrDisplayControl
		}
		if err = g.publish("granted"); err != nil {
			return err
		}
		phase = "granted"
		if ctx.Err() != nil {
			return ctx.Err()
		}
		state, err = g.call("Commit")
		if err == nil && state == "Active" {
			return g.publish("active")
		}
	}
}

func (m *Manager) displayLease(i int, q host.Process) (root.NextLease, bool) {
	l, err := m.Root.ReadNextLease(i)
	return l, err == nil && l.Phase == "ready" && isUUID(l.BootID) && l.QEMU == nextProcess(q)
}

func (m *Manager) reserveDisplay(ctx context.Context, d macos.Display, l root.NextLease) (windowRecord, bool, error) {
	i := l.Instance
	lock, err := m.lock(ctx, i, "window", 12*time.Second, "正在打开窗口")
	if err != nil {
		return windowRecord{}, false, err
	}
	defer lock.Unlock()
	if current, err := m.Root.ReadNextLease(i); err != nil || current != l || m.stopping(i) {
		return windowRecord{}, false, macos.ErrStaleSession
	}
	if rec, ok := m.readNextDisplay(i); ok {
		if displayProcess(rec).Alive() {
			if !displayMatches(rec, l) {
				return windowRecord{}, false, macos.ErrStaleSession
			}
			return rec, false, nil
		}
	} else if _, err := os.Lstat(windowrec.Path(m.Root, i)); !errors.Is(err, os.ErrNotExist) {
		// A damaged record cannot prove absence of an input holder.
		return windowRecord{}, false, macos.ErrStaleSession
	}
	rec := windowRecord{Engine: string(engine.Next), Protocol: macos.DisplayProtocol,
		QemuPID: l.QEMU.PID, QemuCreated: l.QEMU.Created, LaunchID: l.LaunchID, BootID: l.BootID,
		Rendezvous: macos.DisplayID()[:16], WindowSessionID: macos.DisplayID(), GrantRequestID: macos.DisplayID(), State: "pending"}
	p, err := d.Launch(ctx, rec.Rendezvous)
	if err != nil {
		return windowRecord{}, false, err
	}
	rec.PID, rec.Created = p.PID, p.Created
	if err = windowrec.WriteNext(m.Root, i, rec); err != nil {
		return windowRecord{}, false, err
	}
	return rec, true, nil
}

func (m *Manager) currentDisplay(l root.NextLease, rec windowRecord) bool {
	current, err := m.Root.ReadNextLease(l.Instance)
	r, ok := m.readNextDisplay(l.Instance)
	return err == nil && current == l && ok && r == rec && !m.stopping(l.Instance) && displayProcess(rec).Alive()
}

func (m *Manager) openNextDisplay(ctx context.Context, i int, q host.Process, reveal string) (host.Process, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	var none host.Process
	d, err := macos.ConfiguredDisplay()
	if err != nil {
		return none, windowFailure(err)
	}
	l, ok := m.displayLease(i, q)
	if !ok {
		return none, nextLeaseBusy(i)
	}
	if _, verified := adb.NextRuntimeOf(m.Root, q, i); !verified {
		return none, nextLeaseBusy(i)
	}
	rec, fresh, err := m.reserveDisplay(ctx, d, l)
	if err != nil {
		return none, windowFailure(err)
	}
	var offer *macos.DisplayOffer
	if fresh {
		session, err := m.ADB.NextSession(ctx, i, q)
		if err != nil {
			return none, err
		}
		if id, err := session.GuestID(ctx); err != nil || id != l.BootID {
			return none, nextLeaseBusy(i)
		}
		stream, err := session.Heartbeat(ctx, l.BootID)
		if err != nil {
			return none, err
		}
		defer stream.Close()
		offer = &macos.DisplayOffer{QEMU: q, Heartbeat: stream, Credential: func() (int, []byte, error) {
			if !m.currentDisplay(l, rec) {
				return 0, nil, macos.ErrStaleSession
			}
			return session.DisplayCredential()
		}}
	}
	grant := displayGrant{
		call: func(cmd string) (string, error) {
			if !m.currentDisplay(l, rec) {
				return "", macos.ErrStaleSession
			}
			if cmd == "Attach" {
				return displayCommand(ctx, d, rec, cmd, offer)
			}
			return displayCommand(ctx, d, rec, cmd, nil)
		},
		publish: func(state string) error {
			lock, err := m.lock(ctx, i, "window", 2*time.Second, "正在打开窗口")
			if err != nil {
				return err
			}
			defer lock.Unlock()
			if !m.currentDisplay(l, rec) {
				return macos.ErrStaleSession
			}
			if rec.State == state {
				return nil
			}
			if _, valid := adb.NextRuntimeOf(m.Root, q, i); !valid {
				return macos.ErrStaleSession
			}
			rec.State = state
			return windowrec.WriteNext(m.Root, i, rec)
		},
	}
	if err = grant.run(ctx, fresh, rec.State, reveal); err != nil {
		return none, windowFailure(err)
	}
	return displayProcess(rec), nil
}

func (m *Manager) nextDisplayTarget(i int, q host.Process) (host.Process, bool, bool) {
	rec, ok := m.readNextDisplay(i)
	if !ok || !displayProcess(rec).Alive() {
		return host.Process{}, false, true
	}
	l, ok := m.displayLease(i, q)
	if !ok || !displayMatches(rec, l) || rec.State == "pending" {
		return host.Process{}, false, false
	}
	d, err := macos.ConfiguredDisplay()
	if err != nil {
		return host.Process{}, false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	state, err := displayCommand(ctx, d, rec, "Status", nil)
	if err != nil || state != "Active" {
		return host.Process{}, false, err == nil
	}
	return displayProcess(rec), true, true
}

// Stop owns the stop and lease locks. A missing, newer or unreachable
// display is never a reason to signal a PID or to bypass guest sync.
func (m *Manager) endNextDisplay(ctx context.Context, l root.NextLease, cmd string) (bool, error) {
	i := l.Instance
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	lock, err := m.lock(ctx, i, "window", time.Second, "正在打开窗口")
	if err != nil {
		return false, err
	}
	defer lock.Unlock()
	rec, ok := m.readNextDisplay(i)
	if !ok || !displayMatches(rec, l) {
		return false, nil
	}
	if current, err := m.Root.ReadNextLease(i); err != nil || current != l {
		return false, macos.ErrStaleSession
	}
	p := displayProcess(rec)
	had := p.Alive()
	if had {
		d, err := macos.ConfiguredDisplay()
		if err != nil {
			return false, err
		}
		state, err := displayCommand(ctx, d, rec, cmd, nil)
		if cmd == "Hide" {
			return state == "Active", err
		}
		if err != nil && !p.Wait(250*time.Millisecond) {
			return false, err
		}
		if !p.Wait(2 * time.Second) {
			return false, macos.ErrDisplayControl
		}
	}
	if current, ok := m.readNextDisplay(i); ok && rec == current {
		if err := os.Remove(windowrec.Path(m.Root, i)); err != nil {
			return had, err
		}
	}
	return had, nil
}

func (m *Manager) nextDisplayVisible(ctx context.Context, i int, cmd string) (*WindowResult, error) {
	if engine.Next.Runtime().Window != engine.WindowManager {
		return nil, errs.New(errs.Unsupported, "当前平台暂不支持此操作")
	}
	if _, err := m.instance(i); err != nil {
		return nil, err
	}
	snapshot, err := m.Root.SnapshotRuntime()
	if err != nil {
		return nil, err
	}
	m = m.withRuntime(snapshot)
	res := &WindowResult{Index: i, Visible: cmd == "Reveal"}
	q, ok, err := m.qemuOf(i)
	if err != nil || !ok {
		return res, err
	}
	if res.Visible {
		// Serialize with start --window through the entire handoff. Stop
		// remains independent and can revoke even a pending attachment.
		lock, err := m.lock(ctx, i, "start", startLockWait, "正在打开窗口")
		if err != nil {
			return nil, windowFailure(err)
		}
		defer lock.Unlock()
		if _, err = m.openNextDisplay(ctx, i, q, cmd); err != nil {
			return nil, err
		}
		res.Windows = 1
	} else {
		l, ok := m.displayLease(i, q)
		if !ok {
			return nil, nextLeaseBusy(i)
		}
		had, err := m.endNextDisplay(ctx, l, cmd)
		if err != nil {
			return nil, windowFailure(err)
		}
		if had {
			res.Detached = cmd == "Detach"
			res.Windows = 1
		}
	}
	return res, nil
}
