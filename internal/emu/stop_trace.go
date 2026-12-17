package emu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/root"
)

type shutdownTraceKey struct{}
type stopOriginKey struct{}

func stopOriginFrom(ctx context.Context) string {
	origin, _ := ctx.Value(stopOriginKey{}).(string)
	return origin
}

func shutdownOrigin(opt StopOptions, interruptedCreate bool) string {
	if opt.traceOrigin != "" {
		return opt.traceOrigin
	}
	if interruptedCreate {
		return "cancel-create"
	}
	if opt.creating {
		return "create-other"
	}
	return "ordinary"
}

// Capture timing at the existing observations. No extra ADB, process probes, or filesystem I/O
// during the shutdown budget. Fields are metadata only; never record guest output or property values.
type shutdownTrace struct {
	started      time.Time
	origin       string
	lines        strings.Builder
	syncAttempts int
	sawExit      bool
	sawProperty  bool
}

func (t *shutdownTrace) mark(phase, detail string) {
	if t == nil {
		return
	}
	now := time.Now()
	fmt.Fprintf(&t.lines, "%s elapsed_ms=%d stop=%s phase=%s %s\n", now.Format(time.RFC3339Nano),
		now.Sub(t.started).Milliseconds(), t.origin, phase, detail)
}

func (t *shutdownTrace) runSync(run func() adb.Result) adb.Result {
	if t == nil {
		return run()
	}
	t.syncAttempts++
	t.mark("sync", fmt.Sprintf("send attempt=%d", t.syncAttempts))
	res := run()
	t.mark("sync", fmt.Sprintf("return attempt=%d rc=%d", t.syncAttempts, res.Code))
	return res
}

func (t *shutdownTrace) observeExit() {
	if t == nil || t.sawExit {
		return
	}
	t.sawExit = true
	t.mark("qemu-exit", "observed")
}

func (t *shutdownTrace) probe(sign string, rc int) {
	switch {
	case strings.HasPrefix(sign, "sys.shutdown.requested="):
		t.sawProperty = true
		t.mark("shutdown-property", "observed name=sys.shutdown.requested")
	case strings.HasPrefix(sign, "sys.powerctl="):
		t.sawProperty = true
		t.mark("shutdown-property", "observed name=sys.powerctl")
	case sign == "":
		t.mark("shutdown-property", "not-set")
	default:
		t.mark("shutdown-property", fmt.Sprintf("probe-inconclusive rc=%d", rc))
	}
}

func (t *shutdownTrace) finish(method string, err error) {
	if t == nil {
		return
	}
	if !t.sawProperty {
		t.mark("shutdown-property", "not-observed")
	}
	if !t.sawExit {
		t.mark("qemu-exit", "not-observed")
	}
	t.mark("stop", fmt.Sprintf("return method=%s ok=%t", method, err == nil))
}

// Each instance's stop lock still serializes appends during this deferred best-effort save.
// Keep one current log and one backup. Do not spend the stop budget on diagnostic I/O.
func (t *shutdownTrace) save(dir string, i int) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return
	}
	path := filepath.Join(dir, root.AvdName(i)+"-shutdown-timing.log")
	const max = 256 << 10
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
		return
	}
	rotateLog(path, max-int64(t.lines.Len()))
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
