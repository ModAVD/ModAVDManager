package provision

import (
	"fmt"
	"time"

	"modavd/internal/emu/contract"
)

// ProgressTrace records changes and elapsed time while a single create attempt
// advances. It does not limit progress publication or touch the emulator log.
type ProgressTrace struct {
	Index int
	Line  func(string)

	stage string
	began time.Time
}

func (p *ProgressTrace) Observe(now time.Time, ev contract.Progress) {
	changed := p.stage != ev.Step
	if changed {
		p.Finish(now)
		p.stage, p.began = ev.Step, now
	}
	// Keep boot heartbeats in the progress store, not in the setup log.
	if ev.Step != "boot" || changed || ev.BootComplete {
		p.Line(fmt.Sprintf("create instance %d [%s] %s", p.Index, ev.Step, ev.Message))
	}
}

func (p *ProgressTrace) Finish(now time.Time) {
	if p.stage != "" && p.stage != "done" {
		p.Line(fmt.Sprintf("create instance %d [%s] elapsed=%s", p.Index, p.stage, now.Sub(p.began).Round(time.Millisecond)))
	}
}
