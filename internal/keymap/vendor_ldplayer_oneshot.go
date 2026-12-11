package keymap

import (
	"slices"
	"sort"
)

func ldPlayerOneShotConfig(config vendorObject) bool {
	if ldPlayerStandard(config) {
		mouseCenter := !config.has("mouseCenter") || ldPlayerPair(config, "mouseCenter", 5000, 5000)
		cancelPoint := !config.has("cancelPoint") || ldPlayerPair(config, "cancelPoint", 0, 0)
		advertiseDuration, durationOK := config.integer("advertiseDuration")
		advertiseText, textOK := config.text("advertiseText")
		return mouseCenter && cancelPoint &&
			(!config.has("advertiseDuration") || durationOK && advertiseDuration == 5000) &&
			(!config.has("advertiseText") || textOK && advertiseText == "")
	}
	// These settings occur together in the KMP used for the fixed-point and
	// single-run macro tests. Other converters retain their own defaults.
	scroll, scrollOK := config.integer("mouseScrollType")
	latency, latencyOK := config.integer("hireslatency")
	cursor, cursorOK := config.text("cursor")
	if !scrollOK || scroll != 2 || !latencyOK || latency != 0 || !cursorOK || cursor != "lolCursor" ||
		string(config["advertising"]) != "true" || len(config) != 12 {
		return false
	}
	ordinary := make(vendorObject, len(config)-1)
	for field, value := range config {
		ordinary[field] = value
	}
	delete(ordinary, "hireslatency")
	ordinary["mouseScrollType"] = []byte("0")
	ordinary["advertising"] = []byte("false")
	return ldPlayerStandard(ordinary) && ldPlayerWheelDefaults(ordinary)
}

func ldPlayerOneShotFields(data vendorObject, allowed ...string) bool {
	second, secondOK := data.integer("secondKey")
	extra, extraOK := data.text("extraData")
	if !secondOK || second != 0 || !extraOK || extra != "" || !ldPlayerHints(data) {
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
	if !standard || !ldPlayerOneShotFields(data, "point", "type", "downDuration", "upDuration", "downDurationEx", "upDurationEx") {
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

func ldMacroReason(data vendorObject, macro ldMacro, view Viewport, standard bool, key string, layout VendorKeyboardLayout) VendorReason {
	pair := macro.twoTap
	if macro.aliasKey == "" && macro.sourcePoint == nil && pair == nil {
		return VendorUnsupportedAction
	}
	if !standard || !ldPlayerOneShotFields(data, "origin", "macros") {
		return VendorUnsupportedOptions
	}
	if _, ok := ldPlayerPosition(data, "origin"); !ok {
		return VendorInvalidGeometry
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
	if key == "" {
		return VendorUnsupportedTrigger
	}
	// LDPlayer preserved presses received during the measured two-point macros.
	if pair != nil && pair.start != pair.end && (pair.wait == 12 || pair.wait == 30 || pair.wait == 163) {
		return VendorIncompatibleRetrigger
	}
	if key != "Space" && layout != VendorUSQWERTY {
		return VendorLayoutRequired
	}
	if pair != nil || macro.sourcePoint != nil {
		return VendorUnverifiedBehavior
	}
	return ""
}

// Resolve against the original rows so neither row order nor another lowered macro
// can turn a missing or unsupported target into a native action.
func lowerLDMacro(source vendorControl, sourceRow int, keys vendorKeyIndex, controls []vendorControl) (VendorReason, []VendorDiagnostic) {
	m := source.macro
	reason := source.reason
	if reason == "" {
		reason = VendorUnsupportedAction
		if keys.counts[source.key] > 1 {
			reason = VendorTriggerConflict
		}
	}
	diagnostics := slices.Clone(m.diagnostics)
	for i, key := range m.references {
		row := keys.ownerRows[key]
		var code string
		switch {
		case keys.counts[key] > 1:
			code = "ambiguous_target"
		case row == 0:
			code = "missing_target"
		case row == sourceRow:
			code = "self_reference"
		default:
			control := controls[row-1]
			if control.key != key || control.kind != "ClassKeyboardPoint" || control.action == nil || control.action.Type != "hold" {
				code = "unsupported_target"
			} else if key == m.aliasKey && source.reason == "" {
				// LDPlayer releases the shared contact when either key is released.
				// Native holds allocate independent contacts for the two bindings.
				code = string(VendorIncompatibleSharedTouch)
				if reason != VendorTriggerConflict {
					reason = VendorIncompatibleSharedTouch
				}
			}
		}
		if code != "" {
			diagnostics = append(diagnostics, VendorDiagnostic{Line: m.refLines[i], Code: code})
		}
	}
	sort.SliceStable(diagnostics, func(i, j int) bool { return diagnostics[i].Line < diagnostics[j].Line })
	return reason, diagnostics
}
