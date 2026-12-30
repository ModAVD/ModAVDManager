package keymap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/root"
)

// Recordings have their own revision. Saving a long gesture must not reload
// the active profile or overwrite edits to a mapping.
type RecordingLibrary struct {
	Format        string      `json:"format"`
	SchemaVersion int         `json:"schemaVersion"`
	Revision      int64       `json:"revision"`
	Recordings    []Recording `json:"recordings"`
}

type Recording struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Viewport Viewport        `json:"viewport"`
	Playback Playback        `json:"playback"`
	Events   []RecordedEvent `json:"events"`
}

type Playback struct {
	Speed    float64 `json:"speed"`
	LoopMode string  `json:"loopMode"`
	Count    int     `json:"loopCount,omitempty"`
	Duration int     `json:"loopDurationMs,omitempty"`
	Interval int     `json:"loopIntervalMs"`
}

type RecordedEvent struct {
	At    *int      `json:"atMs"`
	Op    string    `json:"op"`
	Slot  *int      `json:"slot,omitempty"`
	Point []float64 `json:"point,omitempty"`
	Key   string    `json:"key,omitempty"`
}

func (p Playback) valid() bool {
	if !(p.Speed >= 0.5 && p.Speed <= 4) || p.Interval < 20 || p.Interval > 60000 {
		return false
	}
	switch p.LoopMode {
	case "count":
		return p.Count >= 1 && p.Count <= 10000 && p.Duration == 0
	case "duration":
		return p.Duration >= 1 && p.Duration <= 86400000 && p.Count == 0
	case "manual":
		return p.Count == 0 && p.Duration == 0
	}
	return false
}

func (lib RecordingLibrary) validate() error {
	if lib.Format != "modavd-record" || lib.SchemaVersion != 1 || lib.Revision < 0 || lib.Revision > MaxRevision || lib.Recordings == nil || len(lib.Recordings) > 128 {
		return invalid("recordings", "录制库格式、版本或数量无效")
	}
	seen := map[string]bool{}
	for i, rec := range lib.Recordings {
		field := fmt.Sprintf("recordings[%d]", i)
		if !idPattern.MatchString(rec.ID) || seen[rec.ID] || rec.Name == "" || strings.TrimSpace(rec.Name) != rec.Name || utf8.RuneCountInString(rec.Name) > maxName || strings.ContainsFunc(rec.Name, unicode.IsControl) {
			return invalid(field, "录制标识重复或名称无效")
		}
		seen[rec.ID] = true
		if !validViewport(rec.Viewport) || !rec.Playback.valid() || len(rec.Events) < 1 || len(rec.Events) > 60000 {
			return invalid(field, "参考画面、回放选项或事件数无效")
		}
		var held [8]bool
		last := 0
		for j, e := range rec.Events {
			path := fmt.Sprintf("%s.events[%d]", field, j)
			if e.At == nil || *e.At < last || *e.At > 3600000 {
				return invalid(path, "事件时间无效")
			}
			last = *e.At
			if e.Op == "systemKey" {
				if (e.Key != "BACK" && e.Key != "HOME") || e.Point != nil || e.Slot != nil {
					return invalid(path, "只允许返回或主页")
				}
				continue
			}
			if e.Slot == nil || *e.Slot < 0 || *e.Slot >= len(held) || !point(e.Point) || e.Key != "" {
				return invalid(path, "指位或位置无效")
			}
			slot := *e.Slot
			switch e.Op {
			case "touchDown":
				if held[slot] {
					return invalid(path, "指位已按下")
				}
				held[slot] = true
			case "touchMove", "touchUp":
				if !held[slot] {
					return invalid(path, "指位尚未按下")
				}
				held[slot] = e.Op != "touchUp"
			default:
				return invalid(path, "不支持此录制事件")
			}
		}
		if held != [8]bool{} {
			return invalid(field, "存在未抬起的指位")
		}
	}
	return nil
}

func DecodeRecordings(r io.Reader) (RecordingLibrary, error) {
	var lib RecordingLibrary
	wire := struct {
		*RecordingLibrary
		Revision *int64 `json:"revision"`
	}{RecordingLibrary: &lib}
	if err := decode(r, &wire); err != nil {
		return RecordingLibrary{}, err
	}
	if wire.Revision == nil {
		return RecordingLibrary{}, invalid("revision", "录制库版本无效")
	}
	lib.Revision = *wire.Revision
	if err := lib.validate(); err != nil {
		return RecordingLibrary{}, err
	}
	return lib, nil
}

// RecordingMacro exports one pass at the recorded timestamps. Speed and
// loop settings belong to playback, not to the recorded gesture.
func RecordingMacro(lib RecordingLibrary) (Exchange, error) {
	if err := lib.validate(); err != nil {
		return Exchange{}, err
	}
	if len(lib.Recordings) != 1 {
		return Exchange{}, invalid("recordings", "请只选择一条录制转换为宏")
	}
	rec := lib.Recordings[0]
	m := Macro{ID: rec.ID, Name: rec.Name, Viewport: rec.Viewport, Mode: "once", Reentry: "ignore"}
	var points [8][]float64
	last := 0
	// A macro frame sends moves, then lifts, then presses. Reject simultaneous
	// samples that would change the contact sequence during conversion.
	const (
		move = iota
		lift
		press
	)
	order := move
	for _, e := range rec.Events {
		if *e.At != last {
			order = move
		}
		for last < *e.At {
			wait := min(*e.At-last, 10000)
			m.OnPress = append(m.OnPress, MacroStep{Op: "wait", DurationMS: &wait})
			last += wait
		}
		step := MacroStep{Op: e.Op, Slot: e.Slot}
		first, final := move, move
		switch e.Op {
		case "systemKey":
			order = move // navigation ends the current frame
			step.Key = &e.Key
		case "touchUp":
			first, final = lift, lift
			// A macro lifts at the last position. Preserve a distinct final sample.
			if !slices.Equal(points[*e.Slot], e.Point) {
				first = move
				m.OnPress = append(m.OnPress, MacroStep{Op: "touchMove", Slot: e.Slot, Point: e.Point})
			}
		default:
			if e.Op == "touchDown" {
				first, final = press, press
			}
			points[*e.Slot] = e.Point
			step.Point = e.Point
		}
		if first < order {
			return Exchange{}, invalid("events", "同一毫秒内的触摸顺序无法保留，请调整间隔")
		}
		order = final
		m.OnPress = append(m.OnPress, step)
		if len(m.OnPress) > 256 {
			break
		}
	}
	doc := Document{SchemaVersion: 2, Macros: []Macro{m}}
	if err := validateLibrary(2, doc.Macros, nil, true); err != nil {
		return Exchange{}, err
	}
	return ExportMacro(doc, m.ID)
}

func recordingsPath(r *root.Root, index int) string {
	return filepath.Join(avd.Dir(r, index), "modavd-recordings", "library.json")
}

func LoadRecordings(r *root.Root, index int) (RecordingLibrary, error) {
	if _, err := avd.Get(r, index); err != nil {
		return RecordingLibrary{}, err
	}
	f, err := root.OpenShared(recordingsPath(r, index))
	if errors.Is(err, fs.ErrNotExist) {
		return RecordingLibrary{Format: "modavd-record", SchemaVersion: 1, Recordings: []Recording{}}, nil
	}
	if err != nil {
		return RecordingLibrary{}, errs.Wrap(errs.Internal, err, "无法读取操作录制")
	}
	defer f.Close()
	return DecodeRecordings(f)
}

func SaveRecordings(ctx context.Context, r *root.Root, index int, expected int64, next RecordingLibrary) (RecordingLibrary, error) {
	if err := ctx.Err(); err != nil {
		return RecordingLibrary{}, err
	}
	if err := next.validate(); err != nil {
		return RecordingLibrary{}, err
	}
	if next.Revision != expected || expected >= MaxRevision {
		return RecordingLibrary{}, invalid("revision", "录制库版本无效")
	}
	lock, err := r.LockInstanceConfig(index)
	if err != nil {
		return RecordingLibrary{}, err
	}
	defer lock.Unlock()
	current, err := LoadRecordings(r, index)
	if err != nil {
		return RecordingLibrary{}, err
	}
	if current.Revision != expected {
		return RecordingLibrary{}, errs.WithDetail(errs.New(errs.Busy, "录制库已更新，请重新加载"), errs.Reason, "revision_conflict")
	}
	next.Revision++
	data, err := json.Marshal(next)
	if err != nil || len(data) > MaxBytes {
		return RecordingLibrary{}, invalid("recordings", "录制库超过 8 MiB 或无法编码")
	}
	path := recordingsPath(r, index)
	if err = os.MkdirAll(filepath.Dir(path), 0755); err == nil {
		err = writeKeymapFile(ctx, path, data)
	}
	if err != nil {
		return RecordingLibrary{}, errs.Wrap(errs.Internal, err, "无法保存操作录制")
	}
	return next, nil
}
