package watch

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/jsonord"
)

const SmartMemoryKey = "smartMemoryOptimization"

const (
	smartMemoryInterval      = 2 * time.Minute
	smartMemoryPoll          = 5 * time.Second
	smartMemoryFreshBoot     = 90 // seconds of guest uptime; no boot GC when enabling on an existing session
	SmartMemoryWorkingSetMin = 512 << 20
)

func SmartMemoryEnabled(meta *jsonord.Obj) bool {
	if meta == nil {
		return false
	}
	on, ok := meta.Get(SmartMemoryKey).BoolVal()
	return ok && on
}

type smartMemorySchedule struct {
	boot      string
	next      time.Time
	coldAfter int
}

func (s *smartMemorySchedule) due(now time.Time, boot string) (bootCheck, periodic bool) {
	if !contract.IsBootID(boot) {
		return false, false
	}
	if boot != s.boot {
		s.boot, s.next, s.coldAfter = boot, now.Add(smartMemoryInterval), 0
		return true, false
	}
	if now.Before(s.next) {
		return false, false
	}
	s.next = now.Add(smartMemoryInterval)
	return false, true
}

// SmartMemory tracks one instance. The host verifies the same process and
// window on each check, including after a potentially slow idle sample.
type SmartMemory struct {
	Active     func() bool
	Background func() bool
	Shell      func(cmd string, timeout time.Duration) string
	Trim       func(gcDone bool)
	schedule   smartMemorySchedule
}

// Run polls immediately and then every five seconds. An empty boot ID skips
// the sample when the user opted out or the guest is not ready.
func (m *SmartMemory) Run(ctx context.Context, currentBoot func() string) {
	ticker := time.NewTicker(smartMemoryPoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		id := currentBoot()
		m.Tick(time.Now(), id)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Tick runs at most one startup or periodic check for this guest boot.
func (m *SmartMemory) Tick(now time.Time, id string) {
	boot, periodic := m.schedule.due(now, id)
	if !boot && !periodic {
		return
	}
	if !m.Active() {
		return
	}
	if !boot {
		if !m.Background() || m.shell("modavd_reclaim_quiet && echo smart-idle", 9*time.Second) != "smart-idle" {
			return
		}
		// Recheck after the five-second sample.
		if !m.Active() || !m.Background() {
			return
		}
	}
	n, didGC, ok := smartMemoryGCResult(m.shell(smartMemoryGCAction(boot, m.schedule.coldAfter), 12*time.Second))
	if !ok {
		return
	}
	if didGC {
		m.schedule.coldAfter = n
	}
	// Still trim an idle host working set when Android has too little cold
	// cache to justify GC. No trim on guest/root/telemetry errors.
	if m.Active() && m.Background() {
		m.Trim(didGC)
	}
}

func smartMemoryGCAction(boot bool, coldAfter int) string {
	if boot {
		// Do not force startup GC by enabling the option on an old guest.
		return fmt.Sprintf(`
read -r uptime _ < /proc/uptime || exit 1
[ "${uptime%%%%.*}" -le %d ] || exit 0
[ -w /proc/sys/vm/drop_caches ] || exit 1
echo 1 > /proc/sys/vm/drop_caches || exit 1
after=$(modavd_reclaim_cold_kib) || after=0
printf 'smart-gc %%s\n' "$after"
`, smartMemoryFreshBoot)
	}
	return fmt.Sprintf(`
[ -w /proc/sys/vm/drop_caches ] || exit 1
cold=$(modavd_reclaim_cold_kib) || exit 1
if [ "$cold" -lt %d ]; then
  printf 'smart-gc-skip %%s\n' "$cold"
  exit 0
fi
echo 1 > /proc/sys/vm/drop_caches || exit 1
after=$(modavd_reclaim_cold_kib) || after=$cold
printf 'smart-gc %%s\n' "$after"
`, max(524288, coldAfter+262144))
}

func smartMemoryGCResult(s string) (cold int, didGC, ok bool) {
	f := strings.Fields(s)
	if len(f) != 2 || (f[0] != "smart-gc" && f[0] != "smart-gc-skip") {
		return 0, false, false
	}
	n, err := strconv.Atoi(f[1])
	return n, f[0] == "smart-gc", err == nil && n >= 0 && n <= 64<<20
}

func (m *SmartMemory) shell(body string, timeout time.Duration) string {
	boot := m.schedule.boot
	if !contract.IsBootID(boot) {
		return ""
	}
	// Verify the guest boot again in the command: an ADB serial can be
	// reused if this instance exits while a probe is starting.
	check := "[ \"$(getprop sys.boot_completed)\" = 1 ] && [ \"$(cat /proc/sys/kernel/random/boot_id)\" = " + boot + " ] || exit 1\n"
	cmd := "su 0 sh -c '" + strings.ReplaceAll(check+smartMemoryGuestChecks+"\n"+body, "'", "'\\''") + "'"
	return m.Shell(cmd, timeout)
}
