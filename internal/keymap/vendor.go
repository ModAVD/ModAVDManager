package keymap

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
)

type VendorSource string

const (
	VendorMuMu     VendorSource = "mumu"
	VendorLDPlayer VendorSource = "ldplayer"
)

type VendorFamily string

const (
	FamilyMuMuJSON    VendorFamily = "mumu-keymaps-json"
	FamilyLDPlayerKMP VendorFamily = "ldplayer-keyboard-mappings-json"
)

type VendorReason string

const (
	VendorUnsupportedAction  VendorReason = "unsupported_action"
	VendorUnsupportedTrigger VendorReason = "unsupported_trigger"
	VendorUnsupportedOptions VendorReason = "unsupported_options"
	VendorTriggerConflict    VendorReason = "trigger_conflict"
	VendorUnverifiedBehavior VendorReason = "unverified_behavior"
)

type VendorOptions struct {
	Source   VendorSource
	Viewport Viewport
}

func ParseVendorOptions(source, width, height, rotation string) (VendorOptions, error) {
	w, widthErr := strconv.Atoi(width)
	h, heightErr := strconv.Atoi(height)
	deg, rotationErr := strconv.Atoi(rotation)
	viewport := Viewport{Width: w, Height: h, Rotation: deg}
	if widthErr != nil || heightErr != nil || rotationErr != nil || !validViewport(viewport) {
		return VendorOptions{}, invalid("viewport", "请提供有效的源方案参考画面")
	}
	return VendorOptions{Source: VendorSource(source), Viewport: viewport}, nil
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
	Row       int          `json:"row"`
	Kind      string       `json:"kind"`
	Key       string       `json:"key,omitempty"`
	Supported bool         `json:"supported"`
	Reason    VendorReason `json:"reason,omitempty"`
}

type VendorPreview struct {
	Source        VendorSource `json:"source"`
	Family        VendorFamily `json:"family"`
	SourceVersion string       `json:"sourceVersion"`
	Rows          []VendorRow  `json:"rows"`
	Candidate     *Exchange    `json:"candidate,omitempty"`
	Partial       bool         `json:"partial"`
}

type vendorControl struct {
	kind   string
	key    string
	action *Action
	reason VendorReason
}

// PreviewVendor converts only controls whose trigger and action semantics are known.
func PreviewVendor(r io.Reader, opts VendorOptions) (VendorPreview, error) {
	family := vendorFamily(opts.Source)
	if family == "" {
		return VendorPreview{}, invalid("vendor", "不支持此厂商格式")
	}
	if !validViewport(opts.Viewport) {
		return VendorPreview{}, invalid("viewport", "请提供有效的源方案参考画面")
	}
	var body vendorObject
	if err := decode(r, &body); err != nil {
		return VendorPreview{}, err
	}
	var controls []vendorControl
	var app *Application
	var err error
	switch opts.Source {
	case VendorMuMu:
		controls, err = parseMuMu(body)
	case VendorLDPlayer:
		controls, app, err = parseLDPlayer(body, opts.Viewport)
	}
	if err != nil {
		return VendorPreview{}, err
	}
	return buildVendorPreview(opts, family, app, controls)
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

func buildVendorPreview(opts VendorOptions, family VendorFamily, app *Application, controls []vendorControl) (VendorPreview, error) {
	result := VendorPreview{Source: opts.Source, Family: family, SourceVersion: "unknown", Rows: make([]VendorRow, 0, len(controls))}
	origin := VendorOrigin{Source: opts.Source, Family: family}
	profile := Profile{ID: "vendor-import", Name: vendorName(opts.Source), Application: app, Viewport: opts.Viewport, Bindings: []Binding{}}
	counts := make(map[string]int)
	for _, control := range controls {
		if control.key != "" {
			counts[control.key]++
		}
	}
	for i, control := range controls {
		row := VendorRow{Row: i + 1, Kind: control.kind, Key: control.key, Reason: control.reason}
		if control.action != nil {
			if counts[control.key] > 1 {
				row.Reason = VendorTriggerConflict
			} else {
				row.Supported = true
				profile.Bindings = append(profile.Bindings, Binding{
					ID:      fmt.Sprintf("vendor-%d", row.Row),
					Trigger: Trigger{Type: "button", Device: "keyboard", Code: control.key},
					Action:  *control.action,
				})
			}
		}
		if !row.Supported {
			origin.Omitted = append(origin.Omitted, VendorOmission{Row: row.Row, Reason: row.Reason})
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
		case VendorUnsupportedAction, VendorUnsupportedTrigger, VendorUnsupportedOptions, VendorTriggerConflict, VendorUnverifiedBehavior:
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
