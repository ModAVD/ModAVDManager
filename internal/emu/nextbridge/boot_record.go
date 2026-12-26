package nextbridge

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// Kept separately from the transient setup/ready markers and from .boot (a
// completed start). An interrupted or failed Start must not erase the proxy
// requirement. No settings from the next cold launch are part of this record.
type BootRecord struct {
	QemuPID     uint32 `json:"qemu_pid"`
	QemuCreated uint64 `json:"qemu_created"`
	BootID      string `json:"boot_id,omitempty"`
	Expect      Expect `json:"expect"`
	Verified    bool   `json:"verified,omitempty"`
}

func (r BootRecord) Names(q host.Process) bool {
	return r.QemuPID != 0 && r.QemuCreated != 0 && r.QemuPID == q.PID && r.QemuCreated == q.Created
}

func (s Service) BootPath(i int) string {
	return filepath.Join(s.Root.AvdHome(), "."+root.AvdName(i)+".next-services")
}

func (s Service) ReadBoot(i int) (BootRecord, error) {
	var r BootRecord
	data, err := os.ReadFile(s.BootPath(i))
	if err == nil {
		err = json.Unmarshal(data, &r)
		if err == nil && (r.QemuPID == 0 || r.QemuCreated == 0) {
			err = errors.New("invalid QEMU identity")
		}
	}
	return r, err
}

func (s Service) WriteBoot(i int, r BootRecord) error {
	b, err := json.Marshal(r)
	if err == nil {
		err = s.WriteAtomic(s.BootPath(i), b, strconv.Itoa(os.Getpid()))
	}
	if err != nil {
		return errs.Wrap(errs.NotReady, err, "未能保存新引擎开机服务的核对要求")
	}
	return nil
}

// Start holds its lock throughout. A new QEMU uses the launch snapshot; a
// guest reboot inside the same QEMU still has the same kernel command line,
// but must produce a receipt for its new boot ID, not reuse its old success.
func (s Service) TrackBoot(i int, q host.Process, bootID string, launch *Expect) (*BootRecord, error) {
	saved, err := s.ReadBoot(i)
	if err == nil && saved.Names(q) {
		// A retry may be canceled before it checks anything. Invalidate
		// this same-boot success only when we start checking the receipt.
		if saved.Verified && contract.IsBootID(bootID) && bootID == saved.BootID {
			return &saved, nil
		}
		launch = &saved.Expect
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		// A corrupt cache must not block every adoption. Keep any launch
		// intent from the matching setup marker; do not infer it from
		// preferences for the next cold launch.
		s.Log.Warnf("实例 %d 的新引擎开机服务回执要求无法读取，已忽略这条记录: %v", i, err)
	}
	if launch == nil {
		return nil, nil
	} // plain adopt with no launch intent of ours
	if q.PID == 0 || q.Created == 0 {
		if launch.Proxy {
			return nil, ProxyBootError()
		}
		return nil, nil
	}
	if !contract.IsBootID(bootID) {
		bootID = ""
	}
	rec := BootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: bootID, Expect: *launch}
	if err := s.WriteBoot(i, rec); err != nil {
		if launch.Proxy {
			return nil, err
		}
		s.Log.Warnf("%v", err)
	}
	return &rec, nil
}

func (s Service) ProxyPending(i int, q host.Process, guestBootID func() string) bool {
	rec, err := s.ReadBoot(i)
	if err == nil && rec.Names(q) {
		return rec.Expect.Proxy && (!rec.Verified || !contract.IsBootID(rec.BootID) || rec.BootID != guestBootID())
	}
	// Cancellation or a failed first write may leave only the original
	// intent. It outlives the setup heartbeat, lock and resumption window.
	if s.ReadSetupMarker == nil {
		return false
	}
	mk, ok := s.ReadSetupMarker(i)
	return ok && mk.Matches(q) && mk.NextServices != nil && mk.NextServices.Proxy
}
