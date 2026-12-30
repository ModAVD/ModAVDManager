package keymap

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A release phase runs only on a matching physical release. Never discard
// an unsupported phase, instruction or field to make an import fit.
const PressReleaseFeature = "macro.pressRelease.v2"
const MacroControlsFeature = "macro.controls.v2"

type Macro struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	Viewport       Viewport    `json:"viewport"`
	Mode           string      `json:"mode"`
	Reentry        string      `json:"reentry"`
	LoopIntervalMS *int        `json:"loopIntervalMs,omitempty"`
	LoopCount      *int        `json:"loopCount,omitempty"`
	LoopDurationMS *int        `json:"loopDurationMs,omitempty"`
	OnPress        []MacroStep `json:"onPress"`
	OnRelease      []MacroStep `json:"onRelease,omitzero"`
}

type MacroStep struct {
	Op         string    `json:"op"`
	Key        *string   `json:"key,omitempty"`
	Slot       *int      `json:"slot,omitempty"`
	Point      []float64 `json:"point,omitempty"`
	From       []float64 `json:"from,omitempty"`
	To         []float64 `json:"to,omitempty"`
	DurationMS *int      `json:"durationMs,omitempty"`
}

func validateLibrary(version int, macros []Macro, profiles []Profile, uniqueNames bool) error {
	switch version {
	case SchemaVersion:
		if macros != nil {
			return invalid("macros", "v1 方案不能包含宏库")
		}
	case MacroVersion:
		if macros == nil || len(macros) > maxMacros {
			return invalid("macros", "需要宏列表，上限为 128 个")
		}
	default:
		return invalid("schemaVersion", "不支持此按键映射格式版本")
	}
	ids := make(map[string]bool, len(macros))
	for i, macro := range macros {
		field := fmt.Sprintf("macros[%d]", i)
		if !idPattern.MatchString(macro.ID) || ids[macro.ID] {
			return invalid(field+".id", "标识无效或重复")
		}
		ids[macro.ID] = true
		if macro.Name == "" || strings.TrimSpace(macro.Name) != macro.Name || utf8.RuneCountInString(macro.Name) > maxName ||
			strings.ContainsFunc(macro.Name, unicode.IsControl) {
			return invalid(field+".name", "名称为空、过长或包含控制字符")
		}
		if uniqueNames && slices.ContainsFunc(macros[:i], func(m Macro) bool { return strings.EqualFold(m.Name, macro.Name) }) {
			return invalid(field+".name", "宏名称重复")
		}
		if !validViewport(macro.Viewport) {
			return invalid(field+".viewport", "参考画面尺寸、显示器或旋转角度无效")
		}
		twoPhases := macro.Mode == "pressRelease"
		loop := macro.Mode == "holdLoop" || macro.Mode == "toggleLoop"
		if (!twoPhases && !loop && macro.Mode != "once") || twoPhases != (macro.OnRelease != nil) {
			return invalid(field+".mode", "宏的运行方式与松开阶段不匹配")
		}
		if macro.Reentry != "ignore" && !(macro.Mode == "once" && macro.Reentry == "restart") {
			return invalid(field+".reentry", "只有单次宏可以在重按时重新开始")
		}
		if !loop && (macro.LoopIntervalMS != nil || macro.LoopCount != nil || macro.LoopDurationMS != nil) {
			return invalid(field+".mode", "只有循环宏可以设置循环参数")
		}
		if loop && (macro.LoopIntervalMS == nil || *macro.LoopIntervalMS < 20 || *macro.LoopIntervalMS > 10000) {
			return invalid(field+".loopIntervalMs", "循环间隔须为 20 至 10000 毫秒")
		}
		if n := macro.LoopCount; n != nil && (*n < 1 || *n > 10000 || macro.LoopDurationMS != nil) {
			return invalid(field+".loopCount", "循环次数须为 1 至 10000，不能同时设置总时长")
		}
		if ms := macro.LoopDurationMS; ms != nil && (*ms < 1 || *ms > 86400000) {
			return invalid(field+".loopDurationMs", "循环总时长须为 1 至 86400000 毫秒")
		}
		if len(macro.OnPress)+len(macro.OnRelease) > 256 {
			return invalid(field, "宏的步骤合计不能超过 256 步")
		}
		total := 0
		if err := validateMacroSteps(macro.OnPress, field+".onPress", twoPhases, &total); err != nil {
			return err
		}
		if twoPhases {
			if err := validateMacroSteps(macro.OnRelease, field+".onRelease", false, &total); err != nil {
				return err
			}
		}
	}
	return validateReferences(profiles, macros)
}

func validateReferences(profiles []Profile, macros []Macro) error {
	library := make(map[string]Macro, len(macros))
	for _, m := range macros {
		library[m.ID] = m
	}
	for i, p := range profiles {
		for j, b := range p.Bindings {
			if b.Action.Type != "macroRef" {
				continue
			}
			macro, ok := library[b.Action.MacroID]
			if !ok || p.Viewport != macro.Viewport {
				return invalid(fmt.Sprintf("profiles[%d].bindings[%d].action.macroId", i, j), "找不到引用的宏或参考画面与方案不一致")
			}
			if wheelCode(b.Trigger.Code) && (macro.Mode == "holdLoop" || macro.Mode == "pressRelease") {
				return invalid(fmt.Sprintf("profiles[%d].bindings[%d].trigger", i, j), "滚轮不能触发按住循环或两段宏")
			}
			if tr := b.Trigger; tr.Type == "modifier" && (macro.Mode == "pressRelease" ||
				(tr.Mode == "immediateHold") != (macro.Mode == "holdLoop")) {
				return invalid(fmt.Sprintf("profiles[%d].bindings[%d].trigger", i, j), "单独按修饰键时，按住循环须用立即按住，单次和切换循环须用单独轻按，两段宏请用普通按键")
			}
		}
	}
	return nil
}

func validateMacroSteps(steps []MacroStep, field string, allowHeld bool, total *int) error {
	if len(steps) == 0 {
		return invalid(field, "宏的每个阶段都需要触摸或系统按键动作")
	}
	// Store start+1 so zero is an unoccupied logical finger.
	var held [8]int
	at, active := 0, 0
	hasAction := false
	for i, s := range steps {
		where := fmt.Sprintf("%s[%d]", field, i)
		timed := s.Op == "wait" || s.Op == "tap" || s.Op == "hold" || s.Op == "swipe"
		if timed != (s.DurationMS != nil) || timed && (!duration(*s.DurationMS) || *total+at+*s.DurationMS > maxSequenceDurationMS) {
			return invalid(where+".durationMs", "宏中定时步骤须为 1 到 10000 毫秒，总计不超过 60000 毫秒")
		}
		position := s.Op == "touchDown" || s.Op == "touchMove" || s.Op == "tap" || s.Op == "hold"
		if position != (s.Point != nil) || position && !point(s.Point) ||
			s.Op != "swipe" && (s.From != nil || s.To != nil) ||
			s.Op == "swipe" && (!point(s.From) || !point(s.To) || slices.Equal(s.From, s.To)) {
			return invalid(where, "宏步骤的坐标无效或与动作不匹配")
		}
		if s.Op == "systemKey" || s.Key != nil {
			if s.Op != "systemKey" || s.Key == nil || (*s.Key != "BACK" && *s.Key != "HOME") || s.Slot != nil || active != 0 {
				return invalid(where, "系统按键仅支持 BACK 和 HOME，执行前须松开全部指位")
			}
			hasAction = true
			continue
		}
		if s.Op == "wait" || s.Op == "releaseMacroTouches" {
			if s.Slot != nil {
				return invalid(where+".slot", "此宏步骤不能指定指位")
			}
			if s.Op == "wait" {
				at += *s.DurationMS
				continue
			}
			if active == 0 || slices.Contains(held[:], at+1) {
				return invalid(where, "宏只能释放已按住至少 1 毫秒的触点")
			}
			clear(held[:])
			active = 0
			continue
		}
		if s.Slot == nil || *s.Slot < 0 || *s.Slot >= len(held) {
			return invalid(where+".slot", "宏指位必须为 0 到 7 的整数")
		}
		slot := *s.Slot
		switch s.Op {
		case "touchDown", "tap", "hold", "swipe":
			if held[slot] != 0 {
				return invalid(where, "该宏指位已按下")
			}
			hasAction = true
			if timed {
				at += *s.DurationMS
			} else {
				held[slot] = at + 1
				active++
			}
		case "touchUp", "touchMove":
			if held[slot] == 0 || held[slot] > at {
				return invalid(where, "移动或抬起前须先按住该指位至少 1 毫秒")
			}
			if s.Op == "touchUp" {
				held[slot] = 0
				active--
			}
		default:
			return invalid(where+".op", "不支持此宏动作")
		}
	}
	if !hasAction {
		return invalid(field, "宏的每个阶段都需要触摸或系统按键动作")
	}
	if !allowHeld && active != 0 {
		return invalid(field, "单次宏、循环宏和松开阶段结束时必须松开全部指位")
	}
	*total += at
	return nil
}
