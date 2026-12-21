package provision

import (
	"fmt"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

type Timing struct {
	keys      []string
	completed []int64 // cumulative planned milliseconds at each stage boundary
	measured  *jsonord.Value
	pos       int
	since     time.Time
	eta       contract.CreateETA
}

// Repeated launches and bridge rounds have different costs. Match by occurrence
// so an optional install or missing stage cannot shift all later measurements.
func NewTiming(r *root.Root, kind engine.Kind, plan []Stage, now time.Time, limit time.Duration) *Timing {
	prior := r.MetadataLoose().Obj().Get("createStageMs").Obj().Get(string(kind)).Obj()
	t := &Timing{since: now, measured: jsonord.NewObject(), completed: make([]int64, len(plan)+1)}
	seen := make(map[string]int)
	for i, s := range plan {
		seen[s.Step]++
		key := fmt.Sprintf("%s.%d", s.Step, seen[s.Step])
		t.keys = append(t.keys, key)
		ms, ok := prior.Get(key).Int()
		if !ok || ms <= 0 || ms > limit.Milliseconds() {
			ms = int64(s.Seconds * 1000)
		}
		plan[i].Seconds = float64(ms) / 1000
		t.eta.TotalMS += ms
		t.completed[i+1] = t.eta.TotalMS
	}
	t.eta.EndMS = now.UnixMilli() + t.eta.TotalMS
	return t
}

func (t *Timing) Update(ev *contract.Progress, pos int, now time.Time) {
	if pos > t.pos {
		t.measured.Obj().Set(t.keys[t.pos], jsonord.NewInt(max(1, now.Sub(t.since).Milliseconds())))
		t.since, t.pos = now, pos
		// Finishing early can shorten the estimate. Never extend the deadline.
		left := t.eta.TotalMS - t.completed[pos]
		t.eta.EndMS = min(t.eta.EndMS, now.UnixMilli()+left)
	}
	if ev.Step == "done" {
		return
	}
	ev.CreateETA = t.eta
	left := max(0, t.eta.EndMS-now.UnixMilli())
	ev.Remaining = float64(left) / 1000
	elapsed := int((t.eta.TotalMS - left) * int64(ev.Total) / t.eta.TotalMS)
	ev.Done = min(ev.Total*95/100, max(ev.Done, elapsed))
}

// SaveTiming publishes samples only after a completed create.
func SaveTiming(r *root.Root, kind engine.Kind, t *Timing) error {
	return r.UpdateMetadata(func(o *jsonord.Obj) error {
		all := o.Get("createStageMs").Clone()
		if all == nil || all.Kind() != jsonord.Object {
			all = jsonord.NewObject()
		}
		all.Obj().Set(string(kind), t.measured)
		o.Set("createStageMs", all)
		return nil
	})
}

func (t *Timing) Estimate() contract.CreateETA { return t.eta }
