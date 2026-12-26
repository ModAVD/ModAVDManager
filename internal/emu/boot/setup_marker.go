// Package bootsetup stores the recoverable state of unfinished boot setup.
package boot

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

// ServiceExpectation stores what the current boot was launched with.
type ServiceExpectation struct {
	Proxy   bool `json:"proxy,omitempty"`
	Cleanup bool `json:"cleanup,omitempty"`
}

type SetupStore struct {
	Root        *root.Root
	Log         *logx.Logger
	WriteAtomic func(string, []byte, string) error
}

func (m SetupStore) Path(i int) string {
	return filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+".setup")
}

// Advice is added to the error of a start that ended after launching qemu (or adopting an unfinished boot). It
// names the marker's deadline (until; zero when unknown) as local time and the rules of the guest library fixes'
// zygote restart (owedMountGate), so nobody expects the next start to restart zygote under a running game or install, or to
// still finish the setup after the deadline (that start adopts the boot as an ordinary running instance).
func Advice(until, now time.Time) string {
	const fix = "挂这些补丁要重启 zygote，只在前台没有应用、也没有安装正在进行时才挂（不然就留到之后再启动一次，或下次开机）"
	switch {
	case until.IsZero():
		return "模拟器没有关：再启动一次这个实例，就会接着做完这次开机后的设置，其中包括客体库补丁；" + fix
	case !now.Before(until):
		return "模拟器没有关；这次开机接着做设置的期限（" + ClockText(until, now) + "）已过，客体库补丁等下次开机再挂"
	}
	return "模拟器没有关：在 " + ClockText(until, now) + " 前再启动一次这个实例，就会接着做完这次开机后的设置，" +
		"过了这个时间客体库补丁就等下次开机再挂；" + fix
}

// ClockText is t as local time for the messages: "15:04" on now's day, else with the date ("10 月 29 日 00:05"; a
// timeout_s near its maximum gives a deadline past midnight). Seconds are cut, so the time named is never later than
// t. "" for a zero t.
func ClockText(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t, now = t.Local(), now.Local()
	if ty, tm, td := t.Date(); ty != now.Year() || tm != now.Month() || td != now.Day() {
		return fmt.Sprintf("%d 月 %d 日 %s", int(tm), td, t.Format("15:04"))
	}
	return t.Format("15:04")
}

// WithAdvice adds advice (Advice) to err (a copy; the cause is kept). Not for LaunchFailed and
// InsufficientMemory: the emulator is gone.
func WithAdvice(err error, advice string) error {
	e := errs.As(err)
	if e == nil || e.Code == errs.LaunchFailed || e.Code == errs.InsufficientMemory {
		return err
	}
	c := *e
	if c.Advice == "" {
		c.Advice = advice
	} else {
		c.Advice += "；" + advice
	}
	return &c
}

// SetupMarker is the content of Path: the boot whose after-boot setup is not finished. Written as soon
// as emulator.exe runs (qemu is not there yet, and a cancel can come first), completed with qemu once the boot wait
// finds it. Process identity is PID plus creation time, so a reused PID never matches.
type SetupMarker struct {
	QemuPID         uint32              `json:"qemu_pid,omitempty"`
	QemuCreated     uint64              `json:"qemu_created,omitempty"`
	EmulatorPID     uint32              `json:"emulator_pid,omitempty"`
	EmulatorCreated uint64              `json:"emulator_created,omitempty"`
	LogFile         string              `json:"log_file,omitempty"`         // the emulator output of that boot
	ClickedRotation *int                `json:"clicked_rotation,omitempty"` // Android quarter-turn supplied by the title bar
	Orientation     string              `json:"orientation,omitempty"`      // launch setting; config.ini may already describe the next boot
	NextServices    *ServiceExpectation `json:"next_services,omitempty"`
	// ValidUntil (Unix seconds) is the deadline set by the start that launched the boot: qemu's start plus
	// Window of that start's boot timeout. 0 in markers of an older modavd (SetupMarkerMaxAge then).
	ValidUntil int64 `json:"valid_until,omitempty"`
	// AliveMS (host.MonotonicMS): the last time a start working on this boot said so (written at the launch or the take-over
	// and refreshed during the boot wait). While no ready record of the boot exists, the marker holds status at starting
	// only for bootSetupCap after it (bootready.go). 0: not held.
	AliveMS int64 `json:"alive_ms,omitempty"`
	// Round: the start attempt that works on this boot (overlay.go, "The round"); written before that start's boot screen is
	// started. Status reads the setup record of this round only while that start holds the lock.
	Round string `json:"round,omitempty"`
}

// until is ValidUntil as a time; zero when unset.
func (s SetupMarker) Until() time.Time {
	if s.ValidUntil == 0 {
		return time.Time{}
	}
	return time.Unix(s.ValidUntil, 0)
}

// deadline is when this marker stops being picked up for q's boot: ValidUntil, else (an older marker)
// SetupMarkerMaxAge after q started; zero when neither is known.
func (s SetupMarker) Deadline(q host.Process) time.Time {
	if u := s.Until(); !u.IsZero() {
		return u
	}
	if started := q.StartedAt(); !started.IsZero() {
		return started.Add(SetupMarkerMaxAge)
	}
	return time.Time{}
}

// matches: q is the qemu process of the boot this marker names. Recorded qemu: same PID and creation time. Only the
// emulator.exe recorded: q is its child (emulator.exe waits for the qemu it starts) and not older than it.
func (s SetupMarker) Matches(q host.Process) bool {
	return windowrec.NamesBoot(s.QemuPID, s.QemuCreated, s.EmulatorPID, s.EmulatorCreated, q)
}

// SetupMarkerGrace is what a marker's deadline gives on top of the boot timeout of the start that wrote it: the
// after-boot setup plus time to call start again. A boot older than that has most likely been put to use (a game
// launched by AUTO-MAS, a user in the window), whatever the marker says.
const SetupMarkerGrace = 10 * time.Minute

// SetupMarkerMaxAge is the window of a start with the default boot timeout, and the fallback for markers without
// ValidUntil (written by an older modavd, which always used it).
const SetupMarkerMaxAge = contract.DefaultBootTimeout + SetupMarkerGrace

// Window is how long after qemu started the marker of a start with this boot timeout is picked up. A
// start with a longer timeout gives up later, so its marker has to last longer too (with a fixed 15 minutes a 30
// minute timeout_s would leave a marker that is stale before the start that wrote it has even timed out); a shorter
// one keeps the default window, so a quick timeout does not take away the time to call start again.
func Window(timeout time.Duration) time.Duration {
	return max(timeout, contract.DefaultBootTimeout) + SetupMarkerGrace
}

// Use decides what an adopting start does with the marker it read (ok=false: none). use: the marker names
// q's boot and now is before its deadline (SetupMarker.deadline), so the setup is finished as on a fresh boot.
// stale: it names q's boot but the deadline has passed (or is unknown). It can be discarded unless it still
// carries this boot's proxy requirement.
func Use(mk SetupMarker, ok bool, q host.Process, now time.Time) (use, stale bool) {
	if !ok || !mk.Matches(q) {
		return false, false
	}
	until := mk.Deadline(q)
	if until.IsZero() || !now.Before(until) {
		return false, true
	}
	return true, false
}

// Read reads the marker of instance i; ok=false when there is none or it cannot be parsed (a torn write
// counts as none: the start that wrote it cannot be matched any more).
func (m SetupStore) Read(i int) (SetupMarker, bool) {
	var s SetupMarker
	// Shared for deletion as well: Remove may come at the same moment.
	b, err := root.ReadFileShared(m.Path(i))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return SetupMarker{}, false
	}
	return s, s.QemuPID != 0 || s.EmulatorPID != 0
}

// Write replaces the marker under the start lock (temp file + rename). A failure costs only the "finish it next time" path: a warning.
func (m SetupStore) Write(i int, s SetupMarker) error {
	lock, err := m.Root.LockInstanceConfig(i)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	// A heartbeat or PID update may have started before the click.
	if old, ok := m.Read(i); ok && old.ClickedRotation != nil {
		sameQemu := s.QemuPID != 0 && s.QemuPID == old.QemuPID && s.QemuCreated == old.QemuCreated
		sameLauncher := s.EmulatorPID != 0 && s.EmulatorPID == old.EmulatorPID && s.EmulatorCreated == old.EmulatorCreated
		if sameQemu || sameLauncher {
			s.Orientation, s.ClickedRotation = old.Orientation, old.ClickedRotation
		}
	}
	return m.WriteLocked(i, s)
}

func (m SetupStore) WriteLocked(i int, s SetupMarker) error {
	b, err := json.Marshal(s)
	if err == nil {
		err = m.WriteAtomic(m.Path(i), b, strconv.Itoa(os.Getpid()))
	}
	if err != nil {
		m.Log.Warnf("实例 %d 记不下「这次开机后的设置还没做完」（%v）：这次启动要是被打断，再启动一次补不上客体库补丁", i, err)
	}
	return err
}

// Remove deletes the marker of instance i. A marker left behind after a finished setup would make the
// next start of this boot run the one-time parts again (harmless while the guest library fixes are mounted: the
// script finds the mounts; otherwise only with no app in the foreground, no install running and before its deadline), so a failure
// is a warning.
func (m SetupStore) Remove(i int) {
	lock, err := m.Root.LockInstanceConfig(i)
	if err != nil {
		m.Log.Warnf("实例 %d 删不掉开机设置标记 %s: %v", i, m.Path(i), err)
		return
	}
	defer lock.Unlock()
	path := m.Path(i)
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.Log.Warnf("实例 %d 删不掉开机设置标记 %s: %v", i, path, err)
	}
}
