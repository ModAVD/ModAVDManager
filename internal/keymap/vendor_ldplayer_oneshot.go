package keymap

import (
	"slices"
	"sort"

	"modavd/internal/engine"
)

func ldPlayerOneShotConfig(config vendorObject) bool {
	// LDPlayer 14.0.39.0 kept fixed holds and immediate Escape pulses
	// across these variants. An omitted hireslatency changed tap timing,
	// so this check must not authorize timed macros.
	scroll, ok := config.integer("mouseScrollType")
	if !ok || (scroll != 0 && scroll != 2) || !ldPlayerCommonConfig(config) {
		return false
	}
	if latency, ok := config.integer("hireslatency"); config.has("hireslatency") && (!ok || latency != 0) {
		return false
	}
	if raw, found := config["advertising"]; found && string(raw) != "true" && string(raw) != "false" {
		return false
	}
	if duration, ok := config.integer("advertiseDuration"); config.has("advertiseDuration") && (!ok || duration < 0) {
		return false
	}
	if _, ok := config.text("advertiseText"); config.has("advertiseText") && !ok {
		return false
	}
	return (!config.has("mouseCenter") || ldPlayerPair(config, "mouseCenter", 5000, 5000)) &&
		(!config.has("cancelPoint") || ldPlayerPair(config, "cancelPoint", 0, 0))
}

func ldPlayerControlFields(data vendorObject, extraData string, allowed ...string) bool {
	second, secondOK := data.integer("secondKey")
	extra, extraOK := data.text("extraData")
	if !secondOK || second != 0 || !extraOK || extra != extraData || !ldPlayerHints(data) {
		return false
	}
	for name := range data {
		switch name {
		case "key", "secondKey", "extraData", "hintVisible", "hintOffset":
		case "description", "moreDescription":
			if _, ok := data.text(name); !ok {
				return false
			}
		default:
			if !slices.Contains(allowed, name) {
				return false
			}
		}
	}
	return true
}

func ldPlayerPosition(data vendorObject, field string) ([]float64, bool) {
	position, ok := data.object(field)
	x, xOK := position.integer("x")
	y, yOK := position.integer("y")
	if !ok || len(position) != 2 || !xOK || !yOK || x < 0 || x > 10000 || y < 0 || y > 10000 {
		return nil, false
	}
	return []float64{float64(x) / 10000, float64(y) / 10000}, true
}

func ldPlayerFixedPoint(data vendorObject, standard bool, key string, layout VendorKeyboardLayout) (*Action, VendorReason) {
	mode, ok := data.integer("type")
	if !ok || mode != 0 {
		return nil, VendorUnsupportedAction
	}
	if !standard || !ldPlayerControlFields(data, "", "point", "type", "downDuration", "upDuration", "downDurationEx", "upDurationEx") {
		return nil, VendorUnsupportedOptions
	}
	for _, field := range []string{"downDuration", "upDuration", "downDurationEx", "upDurationEx"} {
		if value, ok := data.integer(field); !ok || value != 0 {
			return nil, VendorUnsupportedOptions
		}
	}
	position, ok := ldPlayerPosition(data, "point")
	if !ok {
		return nil, VendorInvalidGeometry
	}
	if key == "" {
		return nil, VendorUnsupportedTrigger
	}
	if key != "Space" && layout != VendorUSQWERTY {
		return nil, VendorLayoutRequired
	}
	return &Action{Type: "hold", Point: position}, ""
}

type ldMacroControl struct {
	program      ldProgram
	requirement  VendorDiagnostic
	optionsIssue VendorReason
	triggerIssue VendorReason
}

func readLDMacroControl(data vendorObject, standard bool, key string, layout VendorKeyboardLayout) *ldMacroControl {
	source, _ := data.text("macros")
	control := &ldMacroControl{program: parseLDMacro(source)}
	control.requirement = control.program.inputRequirement()
	if !standard || !ldPlayerControlFields(data, "", "origin", "macros") {
		control.optionsIssue = VendorUnsupportedOptions
	} else if _, ok := ldPlayerPosition(data, "origin"); !ok {
		control.optionsIssue = VendorInvalidGeometry
	}
	if key == "" {
		control.triggerIssue = VendorUnsupportedTrigger
	} else if key != "Space" && layout != VendorUSQWERTY {
		control.triggerIssue = VendorLayoutRequired
	}
	return control
}

func (c *ldMacroControl) reason(macro ldMacro, view Viewport) VendorReason {
	pair := macro.twoTap
	if macro.aliasKey == "" && macro.pulseKey == "" && macro.sourcePoint == nil && pair == nil {
		return VendorUnsupportedAction
	}
	if c.optionsIssue != "" {
		return c.optionsIssue
	}
	if pair != nil {
		if pair.width != view.Width || pair.height != view.Height {
			return VendorUnsupportedOptions
		}
		if pair.start[0] >= view.Width || pair.start[1] >= view.Height || pair.end[0] >= view.Width || pair.end[1] >= view.Height {
			return VendorInvalidGeometry
		}
		if !duration(pair.wait) {
			return VendorUnsupportedOptions
		}
	}
	if c.triggerIssue == VendorUnsupportedTrigger {
		return VendorUnsupportedTrigger
	}
	// LDPlayer preserved presses received during the measured two-point macros.
	if pair != nil && pair.start != pair.end && (pair.wait == 12 || pair.wait == 30 || pair.wait == 163) {
		return VendorIncompatibleRetrigger
	}
	if c.triggerIssue != "" {
		return c.triggerIssue
	}
	if pair != nil || macro.sourcePoint != nil {
		return VendorUnverifiedBehavior
	}
	return ""
}

// Resolve against the original rows so neither row order nor another lowered macro
// can turn a missing or unsupported target into a native action.
func (c *ldMacroControl) preview(row *VendorRow, view Viewport, keys vendorKeyIndex, controls []vendorControl, capabilities Capabilities, offerDrafts bool) *Action {
	m := analyzeLDMacro(c.program, view)
	for _, feature := range row.Features {
		m.feature(feature)
	}
	row.Features = m.features
	row.MacroTimeline = m.timeline
	row.MacroBasis = m.basis
	for i := range row.MacroTimeline {
		step := &row.MacroTimeline[i]
		if step.Key != "" && step.Key != "MouseLeft" && keys.counts[step.Key] == 1 && keys.ownerRows[step.Key] != row.Row {
			step.TargetRow = keys.ownerRows[step.Key]
		}
	}
	row.Reason = c.reason(m, view)
	row.Diagnostics = m.diagnostics
	if offerDrafts && row.Reason == VendorIncompatibleRetrigger && c.triggerIssue == "" &&
		len(m.diagnostics) == 0 && keys.counts[row.Key] == 1 {
		row.Rewrite = m.twoTap.draft(view)
	}
	if c.requirement.Code != "" {
		row.Diagnostics = append(row.Diagnostics, c.requirement)
	}
	if m.singleTap != nil && row.Reason == VendorUnverifiedBehavior {
		row.SourcePoint = m.sourcePoint
		code := "unmapped_tap_retrigger"
		if m.singleTap.durationMS != nil {
			code = "unmapped_touch_time"
		}
		row.Diagnostics = append(row.Diagnostics, VendorDiagnostic{Line: m.singleTap.line, Code: code})
	}
	referenceEligible := row.Reason == ""
	if referenceEligible {
		row.Reason = VendorUnsupportedAction
		if keys.counts[row.Key] > 1 {
			row.Reason = VendorTriggerConflict
		}
	}
	var action *Action
	for i, key := range m.references {
		ref := VendorReference{Key: key}
		var code string
		if keys.counts[key] > 1 {
			code = "ambiguous_target"
		} else {
			ref.Row = keys.ownerRows[key]
			switch ref.Row {
			case 0:
				code = "missing_target"
			case row.Row:
				code = "self_reference"
			default:
				target := controls[ref.Row-1]
				switch {
				case target.key == key && target.escapeTarget && key == m.pulseKey:
					if referenceEligible && row.Reason != VendorTriggerConflict {
						pulse := &Action{Type: "guestKey", Key: guestKeyEscape, Mode: "pulse"}
						switch {
						case !capabilities.canSaveGuestKey(guestKeyEscape):
							row.Reason = VendorRuntimeCapabilityRequired
						case capabilities.target.Engine == engine.Next:
							// The source app receives Android Esc. The same scan code
							// reaches the Next guest as Android Back.
							row.Reason = VendorIncompatibleKeyOutput
							if offerDrafts {
								row.Rewrite = pulse
							}
						default:
							row.Reason = ""
							action = pulse
						}
					}
				case target.key == key && keys.cyclic[ref.Row]:
					code = "cyclic_reference"
				case target.key == key && target.macro != nil && target.macro.requirement.Code != "":
					code = target.macro.requirement.Code
				case target.key != key || target.kind != "ClassKeyboardPoint" || target.action == nil || target.action.Type != "hold":
					code = "unsupported_target"
				case key == m.aliasKey && referenceEligible:
					// The source aliases one contact. Native holds own separate contacts.
					code = string(VendorIncompatibleSharedTouch)
					if row.Reason != VendorTriggerConflict {
						row.Reason = VendorIncompatibleSharedTouch
					}
				}
			}
		}
		row.References = append(row.References, ref)
		if code != "" {
			row.Diagnostics = append(row.Diagnostics, VendorDiagnostic{Line: m.refLines[i], Code: code})
		}
	}
	sort.SliceStable(row.Diagnostics, func(i, j int) bool { return row.Diagnostics[i].Line < row.Diagnostics[j].Line })
	return action
}
