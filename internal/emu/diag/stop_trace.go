package diag

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/root"
)

// Capture timing at the existing observations. No extra ADB, process probes, or filesystem I/O
// during the shutdown budget. Fields are metadata only; never record guest output or property values.
type ShutdownTrace struct {
	started      time.Time
	origin       string
	lines        strings.Builder
	syncAttempts int
	sawExit      bool
	sawProperty  bool
}

func NewShutdownTrace(started time.Time, origin string) *ShutdownTrace {
	return &ShutdownTrace{started: started, origin: origin}
}

func (t *ShutdownTrace) Mark(phase, detail string) {
	if t == nil {
		return
	}
	now := time.Now()
	fmt.Fprintf(&t.lines, "%s elapsed_ms=%d stop=%s phase=%s %s\n", now.Format(time.RFC3339Nano),
		now.Sub(t.started).Milliseconds(), t.origin, phase, detail)
}

func (t *ShutdownTrace) RunSync(run func() adb.Result) adb.Result {
	if t == nil {
		return run()
	}
	t.syncAttempts++
	t.Mark("sync", fmt.Sprintf("send attempt=%d", t.syncAttempts))
	res := run()
	t.Mark("sync", fmt.Sprintf("return attempt=%d rc=%d", t.syncAttempts, res.Code))
	return res
}

func (t *ShutdownTrace) ObserveExit() {
	if t == nil || t.sawExit {
		return
	}
	t.sawExit = true
	t.Mark("qemu-exit", "observed")
}

func (t *ShutdownTrace) Probe(sign string, rc int) {
	switch {
	case strings.HasPrefix(sign, "sys.shutdown.requested="):
		t.sawProperty = true
		t.Mark("shutdown-property", "observed name=sys.shutdown.requested")
	case strings.HasPrefix(sign, "sys.powerctl="):
		t.sawProperty = true
		t.Mark("shutdown-property", "observed name=sys.powerctl")
	case sign == "":
		t.Mark("shutdown-property", "not-set")
	default:
		t.Mark("shutdown-property", fmt.Sprintf("probe-inconclusive rc=%d", rc))
	}
}

func (t *ShutdownTrace) Finish(method string, err error) {
	if t == nil {
		return
	}
	if !t.sawProperty {
		t.Mark("shutdown-property", "not-observed")
	}
	if !t.sawExit {
		t.Mark("qemu-exit", "not-observed")
	}
	t.Mark("stop", fmt.Sprintf("return method=%s ok=%t", method, err == nil))
}

// Each instance's stop lock still serializes appends during this deferred best-effort Save.
// Keep one current log and one backup. Do not spend the stop budget on diagnostic I/O.
func (t *ShutdownTrace) Save(dir string, i int) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return
	}
	path := filepath.Join(dir, root.AvdName(i)+"-shutdown-timing.log")
	const max = 256 << 10
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
		return
	}
	contract.RotateLog(path, max-int64(t.lines.Len()))
	if st, err := os.Lstat(path); err == nil && st.Size()+int64(t.lines.Len()) > max {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(t.lines.String())
}
