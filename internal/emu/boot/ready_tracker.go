package boot

import (
	"encoding/json"
	"os"
	"strconv"
	"sync"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/host"
)

// Tracker is the writer of the record, owned by the start that does a boot's setup. A nil tracker does nothing.
type Tracker struct {
	m ReadyStore
	i int

	mu  sync.Mutex
	rec Record

	timer  *time.Timer
	closed bool
}

// Begin deletes the record of the earlier boot, writes the record of the setup that begins now for qemu q
// (bootID: the guest's boot_id, "" if unknown; round: this start attempt's) and arms the cap's log line. nil when the
// record cannot be written: that is warned about, the setup is then not tracked and status does not wait for it (the
// setup marker's heartbeat is stopped too, which would otherwise hold it for a while).
func (m ReadyStore) Begin(i int, q host.Process, bootID, round string) *Tracker {
	m.Remove(i)
	t := &Tracker{m: m, i: i, rec: Record{QemuPID: q.PID, QemuCreated: q.Created, BootID: bootID, Round: round,
		DeadlineMS: m.ClockMS() + m.Cap.Milliseconds(), Step: contract.ReadyStepBoot}}
	if me, ok := host.FindProcess(uint32(os.Getpid())); ok {
		t.rec.OwnerPID, t.rec.OwnerCreated = me.PID, me.Created
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.write(); err != nil {
		m.Log.Warnf("实例 %d 记不下开机调优进度（%v）：状态不再等调优，安卓一开完就报在线", i, err)
		m.Remove(i)
		m.ReleaseHeartbeat(i)
		return nil
	}
	t.arm()
	return t
}

// write stores the record (t.mu held).
func (t *Tracker) write() error {
	b, err := json.Marshal(t.rec)
	if err == nil {
		err = t.m.Write(t.m.Path(t.i), b, strconv.Itoa(os.Getpid()))
	}
	if err != nil {
		t.m.Log.Debugf("实例 %d 记不下开机调优进度: %v", t.i, err)
	}
	return err
}

// arm sets the timer for the record's deadline (t.mu held); capPassed looks at the counter again when it fires.
func (t *Tracker) arm() {
	left := time.Duration(t.rec.DeadlineMS-t.m.ClockMS()) * time.Millisecond
	t.timer = time.AfterFunc(max(left, 0), t.capPassed)
}

// capPassed is the timer: the setup is still going on when status stopped waiting for it. It goes by the same deadline
// as the readers (a timer that fires before the counter reaches it, because the counter was set back, waits again).
func (t *Tracker) capPassed() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.rec.Done {
		return
	}
	if left := t.rec.DeadlineMS - t.m.ClockMS(); left > 0 && left <= t.m.Cap.Milliseconds() {
		t.timer = time.AfterFunc(time.Duration(left)*time.Millisecond, t.capPassed)
		return
	}
	t.m.Log.Warnf("实例 %d 开机后调优超过 %.0f 秒还没做完（正在做：%s，约 %d%%）：状态已经先报在线，调优接着做", t.i,
		t.m.Cap.Seconds(), contract.ReadyStepText(t.rec.Step), t.rec.Percent)
}

// step records the step the setup is at (from the progress events); "" keeps the one it had.
func (t *Tracker) Step(step string) {
	if t == nil || step == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.rec.Done || t.rec.Step == step {
		return
	}
	t.rec.Step = step
	t.write()
}

// percent records that done of total steps of afterBoot are done; only ever up.
func (t *Tracker) Percent(done, total int) {
	if t == nil || total <= 0 {
		return
	}
	t.setPercent(min(done, total) * AfterBootMax / total)
}

// sdcard records that the wait for /sdcard begins.
func (t *Tracker) Sdcard() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.rec.Step = contract.ReadyStepSDCard
	t.mu.Unlock()
	t.setPercent(SDCardFrom)
}

func (t *Tracker) setPercent(p int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.rec.Done || p <= t.rec.Percent {
		return
	}
	t.rec.Percent = min(p, 99)
	t.write()
}

// finish records the setup as done: from now on the readers report online.
func (t *Tracker) Finish() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.rec.Done {
		return
	}
	t.rec.Done, t.rec.Percent = true, 100
	if err := t.write(); err != nil {
		// "done" cannot be written, so the readers would go on reading the step before it until the start is gone. Take
		// the record away and stop the marker's heartbeat: with neither, readers (status, the overlay) read the boot as
		// set up now. Whatever fails here, the start returning (its lock released) is the release all the same.
		t.m.Log.Warnf("实例 %d 记不下「调优做完」（%v）：状态直接按做完处理", t.i, err)
		t.m.Remove(t.i)
		t.m.ReleaseHeartbeat(t.i)
	}
	if t.timer != nil {
		t.timer.Stop()
	}
}

// close ends the tracker (the start returns): a setup that is not done stays as it is, which the readers take for
// abandoned once the start lock is released.
func (t *Tracker) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if t.timer != nil {
		t.timer.Stop()
	}
}
