package emu

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

type nextServiceBootKey struct{}

// Kept separately from the transient setup/ready markers and from .boot (a
// completed start). An interrupted or failed Start must not erase the proxy
// requirement. No settings from the next cold launch are part of this record.
type nextServiceBootRecord struct {
	QemuPID     uint32            `json:"qemu_pid"`
	QemuCreated uint64            `json:"qemu_created"`
	BootID      string            `json:"boot_id,omitempty"`
	Expect      nextServiceExpect `json:"expect"`
	Verified    bool              `json:"verified,omitempty"`
}

func (r nextServiceBootRecord) names(q host.Process) bool {
	return r.QemuPID != 0 && r.QemuCreated != 0 && r.QemuPID == q.PID && r.QemuCreated == q.Created
}

func (m *Manager) nextServiceBootPath(i int) string {
	return filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+".next-services")
}

func (m *Manager) readNextServiceBoot(i int) (nextServiceBootRecord, error) {
	var r nextServiceBootRecord
	data, err := os.ReadFile(m.nextServiceBootPath(i))
	if err == nil {
		err = json.Unmarshal(data, &r)
		if err == nil && (r.QemuPID == 0 || r.QemuCreated == 0) {
			err = errors.New("invalid QEMU identity")
		}
	}
	return r, err
}

func (m *Manager) writeNextServiceBoot(i int, r nextServiceBootRecord) error {
	b, err := json.Marshal(r)
	if err == nil {
		err = writeFileReplace(m.nextServiceBootPath(i), b, strconv.Itoa(os.Getpid()))
	}
	if err != nil {
		return errs.Wrap(errs.NotReady, err, "新引擎开机服务回执要求未能保存")
	}
	return nil
}

// Start holds its lock throughout. A new QEMU uses the launch snapshot; a
// guest reboot inside the same QEMU still has the same kernel command line,
// but must produce a receipt for its new boot ID, not reuse its old success.
func (m *Manager) trackNextServiceBoot(i int, q host.Process, bootID string, launch *nextServiceExpect) (*nextServiceBootRecord, error) {
	saved, err := m.readNextServiceBoot(i)
	if err == nil && saved.names(q) {
		// A retry may be canceled before it checks anything. Invalidate
		// this same-boot success only when we start checking the receipt.
		if saved.Verified && isUUID(bootID) && bootID == saved.BootID {
			return &saved, nil
		}
		launch = &saved.Expect
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		// A corrupt cache must not block every adoption. Keep any launch
		// intent from the matching setup marker; do not infer it from
		// preferences for the next cold launch.
		m.Log.Warnf("实例 %d 的新引擎开机服务回执要求无法读取，已忽略这条记录: %v", i, err)
	}
	if launch == nil {
		return nil, nil
	} // plain adopt with no launch intent of ours
	if q.PID == 0 || q.Created == 0 {
		if launch.Proxy {
			return nil, nextProxyBootError()
		}
		return nil, nil
	}
	if !isUUID(bootID) {
		bootID = ""
	}
	rec := nextServiceBootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: bootID, Expect: *launch}
	if err := m.writeNextServiceBoot(i, rec); err != nil {
		if launch.Proxy {
			return nil, err
		}
		m.Log.Warnf("%v", err)
	}
	return &rec, nil
}

func (m *Manager) nextBootProxyPending(i int, q host.Process, guestBootID func() string) bool {
	rec, err := m.readNextServiceBoot(i)
	if err == nil && rec.names(q) {
		return rec.Expect.Proxy && (!rec.Verified || !isUUID(rec.BootID) || rec.BootID != guestBootID())
	}
	// Cancellation or a failed first write may leave only the original
	// intent. It outlives the setup heartbeat, lock and resumption window.
	mk, ok := m.readSetupMarker(i)
	return ok && mk.matches(q) && mk.NextServices != nil && mk.NextServices.Proxy
}
