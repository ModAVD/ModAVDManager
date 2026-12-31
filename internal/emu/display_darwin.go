//go:build darwin && arm64 && cgo

package emu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"modavd/internal/adb"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/guestime"
	emuwindow "modavd/internal/emu/window"
	"modavd/internal/host"
	"modavd/internal/macos"
	"modavd/internal/root"
	"modavd/internal/windowfps"
	"modavd/internal/windowrec"
)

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

func (m *Manager) displayLease(i int, q host.Process) (root.NextLease, bool) {
	l, err := m.Root.ReadNextLease(i)
	return l, err == nil && l.Phase == "ready" && isUUID(l.BootID) && l.QEMU == emuboot.NextProcess(q)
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
			if !emuwindow.DisplayMatches(rec, l) {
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
	if emuwindow.DisplayMatches(rec, l) {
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
		return r, emuboot.NextLeaseBusy(l.Instance)
	}
	stream, err := guest.Heartbeat(ctx, l.BootID)
	if err != nil {
		return r, err
	}
	var input *os.File
	if m.Root != nil && m.Root.DarwinSharedVideo() && guestime.DarwinAPK() != "" {
		m.TypingDone(l.Instance)
		input, _ = guestime.DisplayRelay(m.Root, l)
	}
	r.offer = &macos.DisplayOffer{IME: input,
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
			r.offer.CloseStreams()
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
	r.rec = emuwindow.PendingDisplay(l)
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
	r.offer.CloseStreams()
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
		return none, emuboot.NextLeaseBusy(i)
	}
	if _, verified := adb.NextRuntimeOf(m.Root, q, i); !verified {
		return none, emuboot.NextLeaseBusy(i)
	}

	inst, err := m.instance(i)
	if err != nil {
		return none, err
	}
	if err := emuwindow.CheckNextDisplay(inst, true); err != nil {
		return none, err
	}
	d.ShowFPS = windowfps.Enabled(m.Root.InstanceMeta(i))
	r, err := m.reserveDisplay(ctx, l, func() (displayGuest, error) {
		return m.ADB.NextSession(ctx, i, q)
	}, d.Launch)
	if err != nil {
		if ctx.Err() != nil {
			return none, emuwindow.DisplayFailure(ctx.Err())
		}
		if reveal == "Reveal" && errors.Is(err, macos.ErrDisplayBinding) {
			return none, emuwindow.DisplayUnavailable()
		}
		if r.offer == nil && !errors.Is(err, macos.ErrStaleSession) {
			return none, err
		}
		return none, emuwindow.DisplayFailure(err)
	}
	defer m.releaseDisplay(i, r)
	// A new window was checked at launch. For show on a live holder
	// verify the same binding here, before sending any command.
	if reveal == "Reveal" && r.offer == nil && !d.Valid() {
		return none, emuwindow.DisplayUnavailable()
	}
	rec := r.rec
	grant := emuwindow.DisplayGrant{
		Call: func(cmd string) (string, error) {
			if !m.currentDisplay(l, rec) {
				return "", macos.ErrStaleSession
			}
			if cmd == "Attach" {
				return displayCommand(ctx, d, rec, cmd, r.offer)
			}
			return displayCommand(ctx, d, rec, cmd, nil)
		},
		Publish: func(state string) error {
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
	if err = grant.Run(ctx, r.offer != nil, rec.State, reveal); err != nil {
		return none, emuwindow.DisplayFailure(err)
	}
	return displayProcess(rec), nil
}

func (m *Manager) nextDisplayTarget(i int, q host.Process) (host.Process, bool, bool) {
	rec, ok := m.readNextDisplay(i)
	if !ok || !displayProcess(rec).Alive() {
		return host.Process{}, false, true
	}
	l, ok := m.displayLease(i, q)
	if !ok || !emuwindow.DisplayMatches(rec, l) || rec.State == "pending" {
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
		m.Log.Warnf("实例 %d 未能确认独立窗口撤权（%s），将继续核验并同步客体数据", l.Instance, emuwindow.DisplayReason(err))
	}
}

// A display which missed Revoke can outlive QEMU by a few frames while
// draining input. Stop still owns the verified lease. Give this exact
// process a bounded grace period without holding the window lock.
// Use only the remaining time to reacquire it for cleanup.
func (m *Manager) retireExitedDisplay(ctx context.Context, l root.NextLease) {
	rec, ok := m.readNextDisplay(l.Instance)
	if !ok || !emuwindow.DisplayMatches(rec, l) {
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
	if !ok || !emuwindow.DisplayMatches(rec, l) {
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
		return nil, emuwindow.DisplayUnavailable()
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
			return nil, emuwindow.DisplayUnavailable()
		}
		return res, err
	}
	if res.Visible {
		// Serialize with start --window through the entire handoff. Stop
		// remains independent and can revoke even a pending attachment.
		lock, err := m.lock(ctx, i, "start", startLockWait, "正在打开窗口")
		if err != nil {
			return nil, emuwindow.DisplayFailure(err)
		}
		defer lock.Unlock()
		if _, err = m.openNextDisplay(ctx, i, q, d, cmd); err != nil {
			return nil, err
		}
		res.Windows = 1
	} else {
		l, ok := m.displayLease(i, q)
		if !ok {
			return nil, emuboot.NextLeaseBusy(i)
		}
		had, err := m.endNextDisplay(ctx, l, cmd, &d)
		if err != nil {
			return nil, emuwindow.DisplayFailure(err)
		}
		if had {
			res.Detached = cmd == "Detach"
			res.Windows = 1
		}
	}
	return res, nil
}

// Reuse a verified handle for each active screen. A new QEMU must hold this
// workspace's current lease before requesting the mapping by console port.
type darwinFrames struct {
	r       *root.Root
	mu      sync.Mutex
	screens map[string]darwinFrame
}

type darwinFrame struct {
	process root.NextProcess
	frame   *macos.ExtrasFrame
}

func DarwinFrames(r *root.Root) *darwinFrames {
	if r == nil || !r.DarwinSharedVideo() || !macos.ExtrasAvailable() {
		return nil
	}
	return &darwinFrames{r: r, screens: make(map[string]darwinFrame)}
}

func (f *darwinFrames) Source() *FrameSource {
	library, digest := macos.ExtrasFile()
	return &FrameSource{API: 5, Library: library, SHA256: digest,
		Producer: filepath.Join(f.r.EngineEmulatorDir(), root.DarwinNextQEMU)}
}

func (m *Manager) FrameSource() *FrameSource {
	if frames := DarwinFrames(m.Root); frames != nil {
		return frames.Source()
	}
	return nil
}

func (f *darwinFrames) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, binding := range f.screens {
		binding.frame.Close()
	}
	f.screens = nil
}

var errFrameUnavailable = errors.New("shared frame unavailable")

type readDarwinFrame func(uint32, []byte) (int32, int32, int32, uint32, uint64, int32)

func (f *darwinFrames) Acquire(serial string) (readDarwinFrame, func(), error) {
	f.mu.Lock()
	if f.screens == nil {
		f.mu.Unlock()
		return nil, nil, errFrameUnavailable
	}
	binding, ok := f.screens[serial]
	if ok {
		if p, found := host.ProcessIdentity(binding.process.PID); found && p.Created == binding.process.Created {
			return binding.frame.Read, f.mu.Unlock, nil
		}
		binding.frame.Close()
		delete(f.screens, serial)
	}
	binding, ok = f.open(serial)
	if !ok {
		f.mu.Unlock()
		return nil, nil, errFrameUnavailable
	}
	f.screens[serial] = binding
	return binding.frame.Read, f.mu.Unlock, nil
}

func (f *darwinFrames) open(serial string) (darwinFrame, bool) {
	port, ok := consolePortOfSerial(serial)
	if !ok {
		return darwinFrame{}, false
	}
	i, ok := f.r.Ports().IndexOfConsole(port)
	if !ok || f.r.Ports().Serial(i) != serial {
		return darwinFrame{}, false
	}
	lease, err := f.r.ReadNextLease(i)
	if err != nil || lease.Phase != "ready" || lease.Console != port {
		return darwinFrame{}, false
	}
	q, ok := host.ProcessIdentity(lease.QEMU.PID)
	if !ok || q.Created != lease.QEMU.Created {
		return darwinFrame{}, false
	}
	if _, ok := adb.NextRuntimeOf(f.r, q, i); !ok {
		return darwinFrame{}, false
	}
	frame := macos.OpenExtrasFrame(filepath.Join(lease.Program, root.DarwinNextQEMU), port)
	if frame == nil {
		return darwinFrame{}, false
	}
	return darwinFrame{lease.QEMU, frame}, true
}
