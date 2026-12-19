package keymap

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
)

type VendorSource string

const (
	VendorMuMu     VendorSource = "mumu"
	VendorLDPlayer VendorSource = "ldplayer"
)

type VendorFamily string

const (
	FamilyMuMuJSON      VendorFamily = "mumu-keymaps-json"
	FamilyLDPlayerKMP   VendorFamily = "ldplayer-keyboard-mappings-json"
	FamilyLDPlayerMacro VendorFamily = "ldplayer-macro-text"
)

type VendorReason string

const (
	VendorUnsupportedAction         VendorReason = "unsupported_action"
	VendorUnsupportedTrigger        VendorReason = "unsupported_trigger"
	VendorUnsupportedOptions        VendorReason = "unsupported_options"
	VendorTriggerConflict           VendorReason = "trigger_conflict"
	VendorUnverifiedBehavior        VendorReason = "unverified_behavior"
	VendorIncompatibleRetrigger     VendorReason = "incompatible_retrigger"
	VendorIncompatibleSharedTouch   VendorReason = "incompatible_shared_touch"
	VendorIncompatibleKeyCancel     VendorReason = "incompatible_key_cancel"
	VendorIncompatibleKeyOutput     VendorReason = "incompatible_key_output"
	VendorRuntimeCapabilityRequired VendorReason = "runtime_capability_required"
	VendorLayoutRequired            VendorReason = "keyboard_layout_required"
	VendorInvalidGeometry           VendorReason = "invalid_geometry"
)

type VendorKeyboardLayout string

const VendorUSQWERTY VendorKeyboardLayout = "us-qwerty"

type VendorOptions struct {
	Source         VendorSource
	Viewport       Viewport
	KeyboardLayout VendorKeyboardLayout
	Capabilities   Capabilities
	OfferDrafts    bool
}

func ParseVendorOptions(source, width, height, rotation, layout string) (VendorOptions, error) {
	deg, err := strconv.Atoi(rotation)
	if err != nil || !validRotation(deg) {
		return VendorOptions{}, invalid("viewport", "请提供有效的源方案参考画面")
	}
	opts := VendorOptions{Source: VendorSource(source), Viewport: Viewport{Rotation: deg}, KeyboardLayout: VendorKeyboardLayout(layout)}
	if !validVendorLayout(opts) {
		return VendorOptions{}, invalid("keyboardLayout", "不支持此厂商方案的键盘布局")
	}
	if opts.Source == VendorLDPlayer && width == "" && height == "" {
		return opts, nil
	}
	w, widthErr := strconv.Atoi(width)
	h, heightErr := strconv.Atoi(height)
	opts.Viewport.Width, opts.Viewport.Height = w, h
	if widthErr != nil || heightErr != nil || !validViewport(opts.Viewport) {
		return VendorOptions{}, invalid("viewport", "请提供有效的源方案参考画面")
	}
	return opts, nil
}

type VendorOmission struct {
	Row    int          `json:"row"`
	Reason VendorReason `json:"reason"`
}

type VendorOrigin struct {
	Source  VendorSource     `json:"source"`
	Family  VendorFamily     `json:"family"`
	Omitted []VendorOmission `json:"omitted"`
}

type VendorRow struct {
	Row           int                `json:"row"`
	Kind          string             `json:"kind"`
	Key           string             `json:"key,omitempty"`
	SecondKey     string             `json:"secondKey,omitempty"`
	Keys          []string           `json:"keys,omitempty"`
	Supported     bool               `json:"supported"`
	Reason        VendorReason       `json:"reason,omitempty"`
	Features      []string           `json:"features,omitempty"`
	References    []VendorReference  `json:"references,omitempty"`
	Diagnostics   []VendorDiagnostic `json:"diagnostics,omitempty"`
	MacroBasis    *Viewport          `json:"macroBasis,omitempty"`
	SourcePoint   *[2]int            `json:"sourcePoint,omitempty"`
	MacroTimeline []VendorMacroStep  `json:"macroTimeline,omitempty"`
	Rewrite       *Action            `json:"rewrite,omitempty"`
}

// OffsetMS counts explicit waits before this instruction within its phase.
// It makes no claim about dispatch latency, contact duration or re-entry.
// From, To and TouchTimeMS are source arguments, not native action parameters.
type VendorMacroStep struct {
	Line        int     `json:"line"`
	Phase       string  `json:"phase"`
	OffsetMS    int     `json:"offsetMs"`
	Op          string  `json:"op"`
	Key         string  `json:"key,omitempty"`
	Slot        int     `json:"slot,omitempty"`
	WaitMS      int     `json:"waitMs,omitempty"`
	From        *[2]int `json:"from,omitempty"`
	To          *[2]int `json:"to,omitempty"`
	TouchTimeMS int     `json:"touchTimeMs,omitempty"`
	TargetRow   int     `json:"targetRow,omitempty"`
}

type VendorDiagnostic struct {
	Line int    `json:"line"`
	Code string `json:"code"`
}

type VendorReference struct {
	Key string `json:"key"`
	Row int    `json:"row,omitempty"`
}

type VendorPreview struct {
	Source        VendorSource `json:"source"`
	Family        VendorFamily `json:"family"`
	SourceVersion string       `json:"sourceVersion"`
	SourceHash    string       `json:"sourceHash,omitempty"`
	CandidateHash string       `json:"candidateHash,omitempty"`
	DraftHash     string       `json:"draftHash,omitempty"`
	MacroDraft    bool         `json:"macroDraft,omitempty"`
	Viewport      *Viewport    `json:"viewport,omitempty"`
	Rows          []VendorRow  `json:"rows"`
	Candidate     *Exchange    `json:"candidate,omitempty"`
	Partial       bool         `json:"partial"`
	// A file containing only draft choices has no candidate profile.
	draftApplication *Application
}

type vendorProfile struct {
	viewport    Viewport
	application *Application
	controls    []vendorControl
	offerDrafts bool
}

type vendorControl struct {
	kind          string
	key           string
	secondKey     string
	directionKeys []string
	action        *Action
	reason        VendorReason
	features      []string
	macro         *ldMacroControl
	escapeTarget  bool
}

// PreviewVendor converts only controls whose trigger and action semantics are known.
func PreviewVendor(r io.Reader, opts VendorOptions) (VendorPreview, error) {
	family := vendorFamily(opts.Source)
	if family == "" {
		return VendorPreview{}, invalid("vendor", "不支持此厂商格式")
	}
	if !validVendorLayout(opts) {
		return VendorPreview{}, invalid("keyboardLayout", "不支持此厂商方案的键盘布局")
	}
	v := opts.Viewport
	derive := opts.Source == VendorLDPlayer && v.Width == 0 && v.Height == 0 &&
		v.DisplayID == 0 && validRotation(v.Rotation)
	if !derive && !validViewport(v) {
		return VendorPreview{}, invalid("viewport", "请提供有效的源方案参考画面")
	}
	var body vendorObject
	if err := decode(r, &body); err != nil {
		return VendorPreview{}, err
	}
	profile := vendorProfile{viewport: opts.Viewport}
	var err error
	switch opts.Source {
	case VendorMuMu:
		profile.controls, err = parseMuMu(body)
	case VendorLDPlayer:
		profile, err = parseLDPlayer(body, opts)
	}
	if err != nil {
		return VendorPreview{}, err
	}
	return buildVendorPreview(opts.Source, family, profile, opts.Capabilities)
}

func validVendorLayout(opts VendorOptions) bool {
	return opts.KeyboardLayout == "" || (opts.Source == VendorLDPlayer && opts.KeyboardLayout == VendorUSQWERTY)
}

func vendorFamily(source VendorSource) VendorFamily {
	switch source {
	case VendorMuMu:
		return FamilyMuMuJSON
	case VendorLDPlayer:
		return FamilyLDPlayerKMP
	default:
		return ""
	}
}

type vendorKeyIndex struct {
	counts    map[string]int
	ownerRows map[string]int
	cyclic    map[int]bool
}

func indexVendorKeys(controls []vendorControl) vendorKeyIndex {
	counts := make(map[string]int)
	ownerRows := make(map[string]int)
	record := func(key string, row int) {
		counts[key]++
		ownerRows[key] = row
	}
	for i, control := range controls {
		if control.key != "" {
			record(control.key, i+1)
		}
		if control.secondKey != "" && control.secondKey != control.key {
			record(control.secondKey, i+1)
		}
		for _, key := range control.directionKeys {
			if key != control.key && key != control.secondKey {
				record(key, i+1)
			}
		}
	}
	keys := vendorKeyIndex{counts: counts, ownerRows: ownerRows}
	keys.cyclic = keys.macroCycles(controls)
	return keys
}

func buildVendorPreview(source VendorSource, family VendorFamily, input vendorProfile, capabilities Capabilities) (VendorPreview, error) {
	result := VendorPreview{Source: source, Family: family, SourceVersion: "unknown", Rows: make([]VendorRow, 0, len(input.controls))}
	if input.offerDrafts {
		result.draftApplication = input.application
	}
	if validViewport(input.viewport) {
		result.Viewport = &input.viewport
	}
	origin := VendorOrigin{Source: source, Family: family}
	profile := Profile{ID: "vendor-import", Name: vendorName(source), Application: input.application, Viewport: input.viewport, Bindings: []Binding{}}
	keys := indexVendorKeys(input.controls)
	for i, control := range input.controls {
		row := VendorRow{Row: i + 1, Kind: control.kind, Key: control.key, SecondKey: control.secondKey,
			Keys: control.directionKeys, Reason: control.reason, Features: control.features}
		if control.macro != nil {
			control.action = control.macro.preview(&row, input.viewport, keys, input.controls, capabilities, input.offerDrafts)
		}
		if control.action != nil || control.escapeTarget {
			if keys.counts[control.key] > 1 || slices.ContainsFunc(control.directionKeys, func(key string) bool { return keys.counts[key] > 1 }) {
				row.Reason = VendorTriggerConflict
			} else if control.escapeTarget && input.offerDrafts && capabilities.canSaveGuestKey(guestKeyEscape) {
				row.Rewrite = &Action{Type: "guestKey", Key: guestKeyEscape, Mode: "hold"}
			} else if control.action != nil {
				row.Supported = true
				trigger := Trigger{Type: "button", Device: "keyboard", Code: control.key}
				if control.action.Type == ldPlayerJoystickAction {
					keys := control.directionKeys
					trigger = Trigger{Type: "directional", Up: keys[0], Down: keys[1], Left: keys[2], Right: keys[3]}
				}
				profile.Bindings = append(profile.Bindings, Binding{ID: fmt.Sprintf("vendor-%d", row.Row), Trigger: trigger, Action: *control.action})
			}
		}
		if !row.Supported {
			origin.Omitted = append(origin.Omitted, row.omission())
		}
		result.Rows = append(result.Rows, row)
	}
	result.Partial = len(origin.Omitted) > 0
	if len(profile.Bindings) > 0 {
		if result.Partial {
			profile.VendorOrigin = &origin
		}
		profiles := []Profile{profile}
		if err := validateProfiles(profiles, false); err != nil {
			return VendorPreview{}, err
		}
		result.Candidate = &Exchange{Format: ExchangeFormat, SchemaVersion: SchemaVersion, Profiles: profiles}
	}
	return result, nil
}

func (row VendorRow) omission() VendorOmission {
	reason := row.Reason
	switch reason {
	case VendorInvalidGeometry:
		reason = VendorUnsupportedOptions
	case VendorIncompatibleRetrigger, VendorIncompatibleSharedTouch, VendorIncompatibleKeyCancel, VendorIncompatibleKeyOutput, VendorRuntimeCapabilityRequired:
		reason = VendorUnsupportedAction
	}
	return VendorOmission{Row: row.Row, Reason: reason}
}

func vendorName(source VendorSource) string {
	if source == VendorMuMu {
		return "MuMu"
	}
	return "LDPlayer"
}

// Importable requires explicit consent whenever the source contains omitted rows.
func (p VendorPreview) Importable(allowPartial bool) (Exchange, error) {
	if p.Candidate == nil {
		return Exchange{}, invalid("vendor", "没有可转换的操作")
	}
	if p.Partial && !allowPartial {
		return Exchange{}, invalid("allowPartial", "存在无法转换的操作，需确认仅导入可用项")
	}
	return *p.Candidate, nil
}

func (o VendorOrigin) valid() bool {
	if family := vendorFamily(o.Source); family == "" || family != o.Family ||
		len(o.Omitted) == 0 || len(o.Omitted) > maxBindings {
		return false
	}
	previous := 0
	for _, omission := range o.Omitted {
		if omission.Row <= previous || omission.Row > maxBindings {
			return false
		}
		previous = omission.Row
		switch omission.Reason {
		case VendorUnsupportedAction, VendorUnsupportedTrigger, VendorUnsupportedOptions, VendorTriggerConflict,
			VendorUnverifiedBehavior, VendorLayoutRequired:
		default:
			return false
		}
	}
	return true
}

type vendorObject map[string]json.RawMessage

func (o vendorObject) has(fields ...string) bool {
	for _, field := range fields {
		if _, found := o[field]; !found {
			return false
		}
	}
	return true
}

func (o vendorObject) arrays(field string) ([]vendorObject, bool) {
	var rows []vendorObject
	err := json.Unmarshal(o[field], &rows)
	return rows, err == nil && len(rows) > 0 && len(rows) <= maxBindings
}

func (o vendorObject) object(field string) (vendorObject, bool) {
	var value vendorObject
	err := json.Unmarshal(o[field], &value)
	return value, err == nil && value != nil
}

func (o vendorObject) text(field string) (string, bool) {
	var value string
	err := json.Unmarshal(o[field], &value)
	return value, err == nil
}

func (o vendorObject) integer(field string) (int, bool) {
	var value int
	err := json.Unmarshal(o[field], &value)
	return value, err == nil
}
