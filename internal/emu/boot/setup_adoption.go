package boot

import (
	"time"

	"modavd/internal/host"
)

const readyHeartbeatEvery = 5 * time.Second

type Adoption struct {
	Pending   *SetupMarker
	Published bool
	Services  *ServiceExpectation
}

// Adopt processes a saved marker for the already matched process. Expired
// ordinary setup may be discarded, but a same-process pending proxy receipt is
// kept until the existing verifier writes its record.
func (m SetupStore) Adopt(i int, p host.Process, round string, clockMS func() int64) Adoption {
	var out Adoption
	mk, ok := m.Read(i)
	if ok && mk.Matches(p) {
		// The receipt requirement is not subject to the deadline on
		// resuming ordinary boot tuning.
		out.Services = mk.NextServices
	}
	now := time.Now()
	switch use, stale := Use(mk, ok, p, now); {
	case use:
		m.Log.Infof("实例 %d 这次开机后的设置还没做完（拉起它的那次启动被取消或超时了），这次接着做完", i)
		if mk.QemuPID == 0 {
			// matched by its parent emulator.exe: from now on by qemu itself
			mk.QemuPID, mk.QemuCreated = p.PID, p.Created
		}
		if mk.ValidUntil == 0 {
			// written by an older modavd: keep the deadline it was just judged by, so the messages can name it
			mk.ValidUntil = mk.Deadline(p).Unix()
		}
		// this start works on the boot now: what status waits for until the setup's record comes (bootready.go)
		mk.AliveMS = clockMS()
		mk.Round = round
		out.Published = m.Write(i, mk) == nil
		out.Pending = &mk
	case stale:
		// this boot has run long enough to be in use; the interrupted start is long past
		why := "读不出这次开机的时间"
		if d := mk.Deadline(p); !d.IsZero() {
			why = "接着做设置的期限 " + ClockText(d, now) + " 已过"
		}
		m.Log.Infof("实例 %d 的开机设置标记已过期（%s），按已在运行的实例处理，客体库补丁等下次开机再挂", i, why)
		// Keep the only copy of a pending proxy requirement until
		// the service record has been written successfully.
		if out.Services == nil || !out.Services.Proxy {
			m.Remove(i)
		}
	default:
		// absent, unreadable or naming another process (that boot is over): an ordinary adopt
		m.Remove(i)
	}
	return out
}

// ReleaseHeartbeat stops the heartbeat of the instance's setup marker (the readers then do not wait for a record
// that will not come); best effort.
func (m SetupStore) ReleaseHeartbeat(i int) {
	if mk, ok := m.Read(i); ok && mk.AliveMS != 0 {
		mk.AliveMS = 0
		m.Write(i, mk)
	}
}

// heartbeatDue: the boot wait refreshes the setup marker's AliveMS (last: when it did, now: the counter), at most this\n// often.
func heartbeatDue(last, now int64) bool {
	return now-last >= readyHeartbeatEvery.Milliseconds() || now < last
}

func (m SetupStore) Observe(i int, marker *SetupMarker, q host.Process, launched bool, window time.Duration, clockMS func() int64) {
	if marker == nil {
		return
	}
	if marker.QemuPID == 0 && q.Created != 0 {
		marker.QemuPID, marker.QemuCreated = q.PID, q.Created
		if started := q.StartedAt(); launched && !started.IsZero() {
			marker.ValidUntil = started.Add(window).Unix()
		}
		marker.AliveMS = clockMS()
		m.Write(i, *marker)
	} else if now := clockMS(); heartbeatDue(marker.AliveMS, now) {
		marker.AliveMS = now
		m.Write(i, *marker)
	}
}
