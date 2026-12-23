//go:build darwin && arm64 && cgo

package emu

import (
	"context"
	"errors"
	"os"
	"time"

	"modavd/internal/adb"
	"modavd/internal/displayproto"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/macos"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

func windowReason(err error) string {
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

func windowFailure(err error) error {
	reason := windowReason(err)
	switch reason {
	case errs.Timeout:
		return errs.Wrap(errs.Timeout, err, "等待 macOS 独立窗口响应超时")
	case errs.Canceled:
		return errs.Wrap(errs.Canceled, err, "已取消")
	}
	return errs.WithDetail(errs.New(errs.LaunchFailed, "未能确认 macOS 独立窗口，请检查窗口程序和本地签名配置"), errs.Reason, reason)
}

func displayUnavailable() error {
	return errs.WithDetail(errs.New(errs.Unsupported, "未绑定 NextDisplay.app 或签名校验失败，请检查窗口程序和本地签名配置"), errs.Reason, macos.ErrDisplayBinding.Error())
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
	return rec.Protocol == displayproto.Version && rec.Engine == string(engine.Next) &&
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
	state, err := d.Call(ctx, displayProcess(rec), rec.Rendezvous, target, id, command, offer)
	if err != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	return state, err
}

// A lost reply is not a failed transaction. Ask the same holder, even
// across CLI restarts. Only the original caller can send Attach. Commit
// is repeatable with its recorded grant request, never new credentials.
type displayGrant struct {
	call    func(string) (string, error)
	publish func(string) error
}

func (g displayGrant) run(ctx context.Context, fresh bool, phase, reveal string) error {
	cmd := "Status"
	if fresh {
		cmd = "Attach"
	}
	commits, failures := 0, 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		state, err := g.call(cmd)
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
					active, err := g.call(reveal)
					if err != nil {
						return err
					}
					if active != "Active" {
						return macos.ErrDisplayControl
					}
				}
				return g.publish("active")
			case "Ready":
				if phase == "active" || commits >= 2 {
					return macos.ErrDisplayControl
				}
				if err := g.publish("granted"); err != nil {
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
		if !sleepOrDone(ctx, 100*time.Millisecond) {
			return ctx.Err()
		}
	}
}

func (m *Manager) displayLease(i int, q host.Process) (root.NextLease, bool) {
	l, err := m.Root.ReadNextLease(i)
	return l, err == nil && l.Phase == "ready" && isUUID(l.BootID) && l.QEMU == nextProcess(q)
}

// The caller holds the start lock throughout the handoff. The window lock
// only protects journal mutations. A slow ADB or Launch Services call must
// never prevent Stop from finding and revoking an existing holder.
func (m *Manager) displayHolder(l root.NextLease) (windowRecord, error) {
	i := l.Instance
	if current, err := m.Root.ReadNextLease(i); err != nil || current != l || m.stopping(i) {
		return windowRecord{}, macos.ErrStaleSession
	}
	if rec, ok := m.readNextDisplay(i); ok {
		if displayProcess(rec).Alive() {
			if !displayMatches(rec, l) {
				return windowRecord{}, macos.ErrStaleSession
			}
			return rec, nil
		}
	} else if _, err := os.Lstat(windowrec.Path(m.Root, i)); !errors.Is(err, os.ErrNotExist) {
		// A damaged record cannot prove absence of an input holder.
		return windowRecord{}, macos.ErrStaleSession
	}
	return windowRecord{}, nil
}

type displayReservation struct {
	rec     windowRecord
	offer   *macos.DisplayOffer
	release func(bool)
}

type displayGuest interface {
	GuestID(context.Context) (string, error)
	Heartbeat(context.Context, string) (*os.File, error)
	DisplayCredential() (int, []byte, error)
}

type launchDisplay func(context.Context, string) (host.Process, func(bool), error)

// Only a matching lease identifies the files of a dead window.
func retireDisplay(rec windowRecord, l root.NextLease) {
	if displayMatches(rec, l) {
		macos.RetireDisplay(displayProcess(rec), host.Process{PID: l.QEMU.PID, Created: l.QEMU.Created}, rec.Rendezvous)
	}
}

func (m *Manager) reserveDisplay(ctx context.Context, l root.NextLease, session func() (displayGuest, error), launch launchDisplay) (r displayReservation, err error) {
	if r.rec, err = m.displayHolder(l); err != nil || r.rec.PID != 0 {
		return
	}
	// No new process or pending journal until all guest probes have passed.
	guest, err := session()
	if err != nil {
		return r, err
	}
	if id, err := guest.GuestID(ctx); err != nil || id != l.BootID {
		return r, nextLeaseBusy(l.Instance)
	}
	stream, err := guest.Heartbeat(ctx, l.BootID)
	if err != nil {
		return r, err
	}
	r.offer = &macos.DisplayOffer{
		QEMU: host.Process{PID: l.QEMU.PID, Created: l.QEMU.Created}, Heartbeat: stream,
		Credential: func() (int, []byte, error) {
			if !m.currentDisplay(l, r.rec) {
				return 0, nil, macos.ErrStaleSession
			}
			return guest.DisplayCredential()
		},
	}
	defer func() {
		if err != nil {
			r.offer.Heartbeat.Close()
			if r.release != nil {
				r.release(true)
			}
		}
	}()
	if err = ctx.Err(); err != nil {
		return
	}
	if m.stopping(l.Instance) {
		return r, macos.ErrStaleSession
	}
	r.rec = windowRecord{Engine: string(engine.Next), Protocol: displayproto.Version,
		QemuPID: l.QEMU.PID, QemuCreated: l.QEMU.Created, LaunchID: l.LaunchID, BootID: l.BootID,
		Rendezvous: macos.DisplayID()[:16], WindowSessionID: macos.DisplayID(), GrantRequestID: macos.DisplayID(), State: "pending"}
	var p host.Process
	p, r.release, err = launch(ctx, r.rec.Rendezvous)
	if err != nil {
		return
	}
	r.rec.PID, r.rec.Created = p.PID, p.Created
	lock, err := m.lock(ctx, l.Instance, "window", 2*time.Second, "正在打开窗口")
	if err != nil {
		return
	}
	defer lock.Unlock()
	if err = ctx.Err(); err != nil {
		return
	}
	current, err := m.displayHolder(l)
	if err != nil {
		return
	}
	if current.PID != 0 {
		return r, macos.ErrStaleSession
	}
	if old, ok := m.readNextDisplay(l.Instance); ok {
		retireDisplay(old, l)
	}
	if err = windowrec.WriteNext(m.Root, l.Instance, r.rec); err != nil {
		// Rename may have succeeded even when the directory sync failed.
		m.removePendingDisplay(l.Instance, r.rec)
	}
	return
}

// Only discard our own unoffered record, under the window lock.
func (m *Manager) removePendingDisplay(i int, rec windowRecord) {
	if current, ok := m.readNextDisplay(i); ok && current == rec && rec.State == "pending" {
		_ = os.Remove(windowrec.Path(m.Root, i))
	}
}

func (m *Manager) releaseDisplay(i int, r displayReservation) {
	if r.offer == nil {
		return
	}
	r.offer.Heartbeat.Close()
	r.release(!r.offer.Sent)
	if !r.offer.Sent {
		if lock, ok, err := m.tryOperationLock(i, "window"); err == nil && ok {
			defer lock.Unlock()
			m.removePendingDisplay(i, r.rec)
		}
	}
}

func (m *Manager) currentDisplay(l root.NextLease, rec windowRecord) bool {
	current, err := m.Root.ReadNextLease(l.Instance)
	r, ok := m.readNextDisplay(l.Instance)
	return err == nil && current == l && ok && r == rec && !m.stopping(l.Instance) && displayProcess(rec).Alive()
}

type nextDisplay = macos.Display

func configuredNextDisplay() *nextDisplay {
	d, err := macos.ConfiguredDisplay()
	if err != nil {
		return nil
	}
	return &d
}

func (m *Manager) openNextDisplay(ctx context.Context, i int, q host.Process, d nextDisplay, reveal string) (host.Process, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var none host.Process
	l, ok := m.displayLease(i, q)
	if !ok {
		return none, nextLeaseBusy(i)
	}
	if _, verified := adb.NextRuntimeOf(m.Root, q, i); !verified {
		return none, nextLeaseBusy(i)
	}

	r, err := m.reserveDisplay(ctx, l, func() (displayGuest, error) {
		return m.ADB.NextSession(ctx, i, q)
	}, d.Launch)
	if err != nil {
		if ctx.Err() != nil {
			return none, windowFailure(ctx.Err())
		}
		if reveal == "Reveal" && errors.Is(err, macos.ErrDisplayBinding) {
			return none, displayUnavailable()
		}
		if r.offer == nil && !errors.Is(err, macos.ErrStaleSession) {
			return none, err
		}
		return none, windowFailure(err)
	}
	defer m.releaseDisplay(i, r)
	// A new window was checked at launch. For show on a live holder
	// verify the same binding here, before sending any command.
	if reveal == "Reveal" && r.offer == nil && !d.Valid() {
		return none, displayUnavailable()
	}
	rec := r.rec
	grant := displayGrant{
		call: func(cmd string) (string, error) {
			if !m.currentDisplay(l, rec) {
				return "", macos.ErrStaleSession
			}
			if cmd == "Attach" {
				return displayCommand(ctx, d, rec, cmd, r.offer)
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
			next := rec
			next.State = state
			if err := windowrec.WriteNext(m.Root, i, next); err != nil {
				return err
			}
			rec = next
			return nil
		},
	}
	if err = grant.run(ctx, r.offer != nil, rec.State, reveal); err != nil {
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
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	state, err := macos.DisplayStatus(ctx, displayProcess(rec), rec.Rendezvous, macos.DisplayTarget{Session: rec.WindowSessionID, Launch: rec.LaunchID, Boot: rec.BootID})
	if err != nil || state != "Active" {
		return host.Process{}, false, err == nil
	}
	return displayProcess(rec), true, true
}

// The stop and lease locks are held here. Only log stable reason codes.
// A missing or unreachable display must never bypass guest sync.
func (m *Manager) revokeNextDisplay(ctx context.Context, l root.NextLease) {
	if _, err := m.endNextDisplay(ctx, l, "Revoke", nil); err != nil {
		m.Log.Warnf("实例 %d 未能确认独立窗口撤权（%s），将继续核验并同步客体数据", l.Instance, windowReason(err))
	}
}

// A display which missed Revoke can outlive QEMU by a few frames while
// draining input. Stop still owns the verified lease. Give this exact
// process a bounded grace period without holding the window lock.
// Use only the remaining time to reacquire it for cleanup.
func (m *Manager) retireExitedDisplay(ctx context.Context, l root.NextLease) {
	rec, ok := m.readNextDisplay(l.Instance)
	if !ok || !displayMatches(rec, l) {
		return
	}
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	p := displayProcess(rec)
	for p.Alive() {
		if !sleepOrDone(wait, 20*time.Millisecond) {
			return
		}
	}
	lock, err := m.lock(wait, l.Instance, "window", time.Second, "正在打开窗口")
	if err != nil {
		return
	}
	defer lock.Unlock()
	if current, ok := m.readNextDisplay(l.Instance); !ok || current != rec {
		return
	}
	if err := m.clearExitedDisplay(rec, l); err != nil {
		m.Log.Warnf("实例 %d 的独立窗口已退出，未能清理窗口记录", l.Instance)
	}
}

// The window lock is held and the recorded process is gone. Check the
// journal again after endpoint cleanup before removing it.
func (m *Manager) clearExitedDisplay(rec windowRecord, l root.NextLease) error {
	retireDisplay(rec, l)
	if current, ok := m.readNextDisplay(l.Instance); ok && current == rec {
		return os.Remove(windowrec.Path(m.Root, l.Instance))
	}
	return nil
}

func (m *Manager) endNextDisplay(ctx context.Context, l root.NextLease, cmd string, d *nextDisplay) (bool, error) {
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
	var revokeErr error
	if had {
		if d == nil {
			d = configuredNextDisplay()
		}
		if d == nil {
			return false, macos.ErrDisplayBinding
		}
		state, err := displayCommand(ctx, *d, rec, cmd, nil)
		if err == nil && (cmd == "Hide" && state != "Active" || cmd != "Hide" && state != "Closed") {
			err = macos.ErrDisplayControl
		}
		if cmd == "Hide" {
			return state == "Active", err
		}
		wait := 2 * time.Second
		if err != nil {
			if cmd == "Revoke" {
				revokeErr = err
			}
			wait = 250 * time.Millisecond
		}
		deadline, _ := ctx.Deadline()
		if !p.Wait(max(0, min(wait, time.Until(deadline)))) {
			if err != nil {
				return false, err
			}
			return false, macos.ErrDisplayControl
		}
	}
	if err := m.clearExitedDisplay(rec, l); err != nil {
		return had, err
	}
	return had, revokeErr
}

func (m *Manager) nextDisplayVisible(ctx context.Context, i int, cmd string) (*WindowResult, error) {
	d, err := macos.DisplayBinding()
	if err != nil || cmd != "Reveal" && !d.Valid() {
		return nil, displayUnavailable()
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
		if err == nil && res.Visible && !d.Valid() {
			return nil, displayUnavailable()
		}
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
		if _, err = m.openNextDisplay(ctx, i, q, d, cmd); err != nil {
			return nil, err
		}
		res.Windows = 1
	} else {
		l, ok := m.displayLease(i, q)
		if !ok {
			return nil, nextLeaseBusy(i)
		}
		had, err := m.endNextDisplay(ctx, l, cmd, &d)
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
