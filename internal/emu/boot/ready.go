package boot

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const (
	DefaultCap   = 60 * time.Second
	AfterBootMax = 90
	SDCardFrom   = 95
)

// ReadyMarker is the part of a validated launch marker visible to readiness.
type ReadyMarker struct {
	Round   string
	AliveMS int64
}

// ReadyStore owns one readiness file per instance, independent of how a guest boots.
// ReadyMarker returns only a marker matched to the current process and time.
type ReadyStore struct {
	AvdHome          string
	Log              *logx.Logger
	Cap              time.Duration
	ClockMS          func() int64
	Write            func(path string, data []byte, tag string) error
	Marker           func(int, host.Process, time.Time) (ReadyMarker, bool)
	ReleaseHeartbeat func(int)
}

// Record is the content of Path.
type Record struct {
	QemuPID     uint32 `json:"qemu_pid"`
	QemuCreated uint64 `json:"qemu_created"`
	// OwnerPID and OwnerCreated: the process whose start wrote the record (0: unknown).
	OwnerPID     uint32 `json:"owner_pid,omitempty"`
	OwnerCreated uint64 `json:"owner_created,omitempty"`
	BootID       string `json:"boot_id,omitempty"`
	// Round: the start attempt that wrote the record (overlay.go, "The round"); "" in records of an older modavd.
	Round string `json:"round,omitempty"`
	// DeadlineMS (host.MonotonicMS): when the wait for this setup ends, fixed when it began.
	DeadlineMS int64  `json:"deadline_ms"`
	Step       string `json:"step"`
	Percent    int    `json:"percent"`
	Done       bool   `json:"done"`
}

// names: q is the qemu process this record was written for.
func (r Record) Names(q host.Process) bool {
	return r.QemuPID != 0 && r.QemuCreated != 0 && r.QemuPID == q.PID && r.QemuCreated == q.Created
}

// ownerGone: the process that wrote the record has exited.
func (r Record) OwnerGone() bool {
	return r.OwnerPID != 0 && r.OwnerCreated != 0 && !(host.Process{PID: r.OwnerPID, Created: r.OwnerCreated}).Alive()
}

// expired: now (readyClockMS) is at or past the deadline, or so far before it that the counter cannot be the one the
// deadline was set on (the computer restarted, or the record is damaged): the wait is over.
func (r Record) expired(now int64, cap time.Duration) bool {
	left := r.DeadlineMS - now
	return left <= 0 || left > cap.Milliseconds()
}

// Path is <root>\avd\.mas_<i>.ready.
func (m ReadyStore) Path(i int) string {
	return filepath.Join(m.AvdHome, "."+root.AvdName(i)+".ready")
}

// Read: ok=false when there is none or it cannot be parsed (a torn write counts as none).
func (m ReadyStore) Read(i int) (Record, bool) {
	var r Record
	b, err := os.ReadFile(m.Path(i))
	if err != nil || json.Unmarshal(b, &r) != nil {
		return Record{}, false
	}
	return r, r.QemuPID != 0
}

// Remove deletes the record of instance i (after Delete, and before a launch: the boot it named is over); best
// effort.
func (m ReadyStore) Remove(i int) {
	if err := os.Remove(m.Path(i)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.Log.Debugf("实例 %d 删不掉开机调优记录: %v", i, err)
	}
}

// State is the state of the setup of the boot of qemu q of instance i, at now. startHeld: some modavd process
// holds the instance's start lock right now (a start is running). guestBootID reads the guest's boot_id; it is called
// only when a record that is not done would hold the instance, and may be nil (the overlay passes a cached read: it
// must not wait for adb). Android has booted already when this is asked.
//
// round: only a record of that round counts ("" for status: the round of the start that holds the lock, as its setup
// marker names it, when there is one; any record otherwise). A record of another round, which is what an earlier boot
// of the same qemu left, is no record: it never reads as this round's done.
func (m ReadyStore) State(i int, q host.Process, startHeld bool, now time.Time, guestBootID func() string, round string) contract.BootSetupState {
	clock := m.ClockMS()
	var marker ReadyMarker
	var mkUse bool
	if startHeld {
		marker, mkUse = m.Marker(i, q, now)
	}
	want := round
	if want == "" && mkUse {
		want = marker.Round
	}
	if rec, ok := m.Read(i); ok && rec.Names(q) && (want == "" || rec.Round == want) {
		if rec.Done || !startHeld || rec.OwnerGone() {
			// done, or the start that was doing it is gone (cancelled, killed, failed): nobody will finish it
			return contract.BootSetupState{Ready: true}
		}
		if rec.expired(clock, m.Cap) {
			return contract.BootSetupState{Ready: true, Unfinished: rec.Step}
		}
		same := true
		if rec.BootID != "" && guestBootID != nil {
			if id := guestBootID(); id != "" && id != rec.BootID {
				same = false // the guest restarted since: the record is of the boot before
			}
		}
		if same {
			return contract.BootSetupState{Step: rec.Step, Progress: rec.Percent}
		}
	}
	// No record of this boot yet. A start that launched it (or took over an unfinished boot) left the setup marker,
	// refreshes its AliveMS during the boot wait and writes the record within seconds of Android's boot; any other
	// qemu has no setup to wait for, and a marker nobody refreshed for bootSetupCap is not waited for either.
	if startHeld && mkUse && marker.AliveMS != 0 && (round == "" || marker.Round == round) {
		if age := clock - marker.AliveMS; age >= 0 && age < m.Cap.Milliseconds() {
			return contract.BootSetupState{Step: contract.ReadyStepBoot}
		}
	}
	return contract.BootSetupState{Ready: true}
}
