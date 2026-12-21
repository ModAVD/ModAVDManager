package keymap

import (
	"fmt"
	"slices"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/i18n"
)

// Native waits start at lift-off. The sample uses 2 ms per tap, leaving
// the rest of the source interval for the wait. Re-entry is not equivalent.
func (pair ldTwoTap) draft(view Viewport) *Action {
	const tapMS = 2
	if !duration(pair.wait - tapMS) {
		return nil
	}
	// The window maps 1.0 to the last pixel, including when picking in the editor.
	tap := func(p [2]int) Step {
		return Step{Type: "tap", DurationMS: tapMS, Point: []float64{
			float64(p[0]) / float64(max(1, view.Width-1)), float64(p[1]) / float64(max(1, view.Height-1)),
		}}
	}
	return &Action{Type: "sequence", Steps: []Step{
		tap(pair.start), {Type: "wait", DurationMS: pair.wait - tapMS}, tap(pair.end),
	}}
}

func (p VendorPreview) checkedDraftRows(reviewed string, rows []int) (map[int]bool, error) {
	if reviewed == "" || len(rows) == 0 || len(rows) > len(p.Rows) {
		return nil, invalid("rewrite", "请先预览并选择要改写的操作")
	}
	if p.DraftHash != reviewed || p.Viewport == nil {
		return nil, errs.New(errs.Busy, "源方案或改写选项已变化，请重新预览")
	}
	chosen := make(map[int]bool, len(rows))
	for _, n := range rows {
		if n < 1 || n > len(p.Rows) || chosen[n] || p.Rows[n-1].Rewrite == nil {
			return nil, invalid("rewrite", "请选择可改写的操作，每项只能选择一次")
		}
		chosen[n] = true
	}
	return chosen, nil
}

// DraftExchange creates a separate exchange file. The compatible candidate
// and the source rows stay unchanged, even on a failed or repeated export.
func (p VendorPreview) DraftExchange(reviewed string, rows []int, allowPartial bool) (Exchange, error) {
	chosen, err := p.checkedDraftRows(reviewed, rows)
	if err != nil {
		return Exchange{}, err
	}
	profile := Profile{
		ID: "ldplayer-draft", Name: i18n.T("雷电（已改写，行为有差异）"),
		Viewport: *p.Viewport, Application: p.draftApplication,
	}
	if p.Candidate != nil {
		profile.Bindings = slices.Clone(p.Candidate.Profiles[0].Bindings)
	}
	origin := VendorOrigin{Source: p.Source, Family: p.Family}
	for _, row := range p.Rows {
		if chosen[row.Row] {
			profile.Bindings = append(profile.Bindings, Binding{
				ID:      fmt.Sprintf("rewrite-%d", row.Row),
				Trigger: Trigger{Type: "button", Device: "keyboard", Code: row.Key},
				Action:  *row.Rewrite,
			})
		} else if !row.Supported {
			origin.Omitted = append(origin.Omitted, row.omission())
		}
	}
	if len(origin.Omitted) > 0 {
		if !allowPartial {
			return Exchange{}, invalid("allowPartial", "请确认省略未转换且未选择改写的操作")
		}
		profile.VendorOrigin = &origin
	}
	x := Exchange{Format: ExchangeFormat, SchemaVersion: SchemaVersion, Profiles: []Profile{profile}}
	if err := validateProfiles(x.Profiles, false); err != nil {
		return Exchange{}, err
	}
	return x, nil
}

// DraftMacros exports only explicitly selected tap sequences. The caller
// confirms omission of every other source row, including compatible keys.
func (p VendorPreview) DraftMacros(reviewed string, rows []int, allowPartial bool) (Exchange, error) {
	chosen, err := p.checkedDraftRows(reviewed, rows)
	if err != nil {
		return Exchange{}, err
	}
	if !p.MacroDraft {
		return Exchange{}, invalid("rewrite", "当前窗口未确认支持单次宏")
	}
	if len(rows) < len(p.Rows) && !allowPartial {
		return Exchange{}, invalid("allowPartial", "请确认只另存选中的宏并省略其他操作")
	}
	x := Exchange{Format: MacroFormat, SchemaVersion: MacroVersion}
	for _, row := range p.Rows {
		if !chosen[row.Row] {
			continue
		}
		if row.Rewrite == nil || row.Rewrite.Type != "sequence" {
			return Exchange{}, invalid("rewrite", "只能将可改写的连续点按另存为宏")
		}
		key := strings.TrimPrefix(strings.TrimPrefix(row.Key, "Key"), "Digit")
		m := Macro{ID: fmt.Sprintf("ldplayer-%d", row.Row),
			Name:     fmt.Sprintf(i18n.T("雷电 %s（改写，执行中忽略重按）"), key),
			Viewport: *p.Viewport, Mode: "once", Reentry: "ignore"}
		for _, step := range row.Rewrite.Steps {
			s := MacroStep{Op: step.Type, DurationMS: new(step.DurationMS)}
			if step.Type == "tap" {
				s.Slot, s.Point = new(0), slices.Clone(step.Point)
			}
			m.OnPress = append(m.OnPress, s)
		}
		x.Macros = append(x.Macros, m)
	}
	if err := validateLibrary(MacroVersion, x.Macros, nil, true); err != nil {
		return Exchange{}, err
	}
	return x, nil
}
