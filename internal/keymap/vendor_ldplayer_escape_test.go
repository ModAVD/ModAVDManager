package keymap

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const escapeCurve = `{"class":"ClassKeyboardCurve","data":{"key":77,"secondKey":0,"extraData":"SendRawKey 27",
	"curve":[{"x":9000,"y":700,"timing":0},{"x":9000,"y":700,"timing":73}],
	"description":"","hintVisible":false,"hintOffset":{"x":0,"y":0}}}`

const escapeMacro = `{"class":"ClassKeyboardMacros","data":{"key":72,"secondKey":0,"extraData":"",
	"origin":{"x":8000,"y":700},"macros":"key-down m\rkey-up M","description":""}}`

func escapeFixture(t *testing.T, extraRows ...string) []byte {
	t.Helper()
	var body vendorObject
	if err := json.Unmarshal(readVendorTestFixture(t, "ldplayer-point-and-macros.kmp"), &body); err != nil {
		t.Fatal(err)
	}
	var mappings []json.RawMessage
	if err := json.Unmarshal(body["keyboardMappings"], &mappings); err != nil {
		t.Fatal(err)
	}
	for _, row := range extraRows {
		mappings = append(mappings, json.RawMessage(row))
	}
	var err error
	body["keyboardMappings"], err = json.Marshal(mappings)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func escapeCapabilities() Capabilities {
	return Capabilities{Protocol: 1, Execute: []string{guestKeyV1}, Edit: []string{guestKeyV1}, GuestKeys: []string{guestKeyEscape}}
}

func TestLDPlayerEscapePulseRequiresTargetCapabilities(t *testing.T) {
	feature := []string{guestKeyV1}
	keys := []string{guestKeyEscape}
	for _, tc := range []struct {
		name      string
		caps      Capabilities
		supported bool
	}{
		{name: "unspecified"},
		{name: "unknown", caps: Capabilities{Source: "unknown"}},
		{name: "missing protocol", caps: Capabilities{Execute: feature, Edit: feature, GuestKeys: keys}},
		{name: "newer identifier", caps: Capabilities{Protocol: 1, Execute: []string{"guestKey.v2"}, Edit: []string{"guestKey.v2"}, GuestKeys: keys}},
		{name: "execute only", caps: Capabilities{Protocol: 1, Execute: feature, Edit: []string{}, GuestKeys: keys}},
		{name: "edit only", caps: Capabilities{Protocol: 1, Execute: []string{}, Edit: feature, GuestKeys: keys}},
		{name: "missing table", caps: Capabilities{Protocol: 1, Execute: feature, Edit: feature}},
		{name: "empty table", caps: Capabilities{Protocol: 1, Execute: feature, Edit: feature, GuestKeys: []string{}}},
		{name: "another key", caps: Capabilities{Protocol: 1, Execute: feature, Edit: feature, GuestKeys: []string{"HOME"}}},
		{name: "both", caps: escapeCapabilities(), supported: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, rows := range [][]string{{escapeMacro, escapeCurve}, {escapeCurve, escapeMacro}} {
				opts := VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY, Capabilities: tc.caps}
				preview, err := PreviewVendor(bytes.NewReader(escapeFixture(t, rows...)), opts)
				if err != nil || len(preview.Rows) != 11 || !preview.Partial {
					t.Fatalf("preview rejected: %+v, %v", preview, err)
				}
				if _, err := preview.Importable(false); err == nil {
					t.Fatal("omissions accepted without consent")
				}
				pulse, raw := preview.Rows[9], preview.Rows[10]
				if rows[0] == escapeCurve {
					pulse, raw = raw, pulse
				}
				wantReason, wantBindings := VendorRuntimeCapabilityRequired, 3
				if tc.supported {
					wantReason, wantBindings = "", 4
				}
				if pulse.Key != "KeyH" || pulse.Supported != tc.supported || pulse.Reason != wantReason || len(pulse.Diagnostics) != 0 ||
					!slices.Equal(pulse.References, []VendorReference{{Key: "KeyM", Row: raw.Row}}) {
					t.Fatalf("unexpected pulse row: %+v", pulse)
				}
				if raw.Key != "KeyM" || raw.Supported || raw.Reason != VendorIncompatibleKeyCancel {
					t.Fatalf("unexpected raw row: %+v", raw)
				}
				exchange, err := preview.Importable(true)
				if err != nil {
					t.Fatal(err)
				}
				data, err := json.Marshal(exchange)
				if err != nil {
					t.Fatal(err)
				}
				decoded, err := DecodeExchange(bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				profile := decoded.Profiles[0]
				if len(profile.Bindings) != wantBindings {
					t.Fatalf("unexpected candidate size: %+v", profile.Bindings)
				}
				if tc.supported {
					binding := profile.Bindings[3]
					if binding.Trigger.Code != "KeyH" || !reflect.DeepEqual(binding.Action, Action{Type: "guestKey", Key: "ESCAPE", Mode: "pulse"}) {
						t.Fatalf("unexpected guest action: %+v", binding)
					}
				}
				for _, row := range []VendorRow{raw, pulse} {
					omitted := slices.Contains(profile.VendorOrigin.Omitted, VendorOmission{Row: row.Row, Reason: VendorUnsupportedAction})
					if omitted == row.Supported {
						t.Fatalf("unexpected persisted omission for %+v: %+v", row, profile.VendorOrigin.Omitted)
					}
				}
			}
		})
	}
}

func TestLDPlayerEscapePulsePhaseDeclarations(t *testing.T) {
	opts := VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY,
		Capabilities: escapeCapabilities()}
	preview := func(prefix string) VendorPreview {
		t.Helper()
		macro := strings.Replace(escapeMacro, "key-down m", prefix+"key-down m", 1)
		p, err := PreviewVendor(bytes.NewReader(escapeFixture(t, escapeCurve, macro)), opts)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	want := preview("")
	for _, prefix := range []string{`ondown\r`, `size 800 600\r`, `size 800 600\rondown\r`} {
		got := preview(prefix)
		last := got.Rows[len(got.Rows)-1]
		if !last.Supported || len(last.Diagnostics) != 0 || !reflect.DeepEqual(got.Candidate, want.Candidate) {
			t.Errorf("prefix %q changed the Escape pulse: %+v", prefix, last)
		}
	}
}

func TestLDPlayerEscapePulseRequiresVerifiedInput(t *testing.T) {
	const simpleProgram = `key-down m\rkey-up M`
	for _, tc := range []struct {
		name, old, replacement string
		wantReason             VendorReason
		wantDiagnostic         string
	}{
		{"ordinary long curve", "SendRawKey 27", "", VendorUnsupportedAction, "unsupported_target"},
		{"another raw key", "SendRawKey 27", "SendRawKey 4", VendorUnsupportedAction, "unsupported_target"},
		{"same extra field on another class", `"class":"ClassKeyboardCurve","data":{"key":77`, `"class":"ClassKeyboardPoint","data":{"key":77`, VendorUnsupportedAction, "unsupported_target"},
		{"command suffix", "SendRawKey 27", `SendRawKey 27\rSendRawKey 4`, VendorUnsupportedAction, "unsupported_target"},
		{"moving target", `"x":9000,"y":700,"timing":73`, `"x":9001,"y":700,"timing":73`, VendorUnsupportedAction, "unsupported_target"},
		{"three target points", `"timing":73}`, `"timing":73},{"x":9000,"y":700,"timing":74}`, VendorUnsupportedAction, "unsupported_target"},
		{"target chord", `"key":77,"secondKey":0`, `"key":77,"secondKey":75`, VendorUnsupportedAction, "unsupported_target"},
		{"target appears only as a chord", `"key":77,"secondKey":0`, `"key":68,"secondKey":77`, VendorUnsupportedAction, "unsupported_target"},
		{"target trigger is ambiguous", `"key":74,"secondKey":0`, `"key":74,"secondKey":77`, VendorUnsupportedAction, "ambiguous_target"},
		{"target has unrecognized option", `"hintVisible":false`, `"hintVisible":false,"repeat":true`, VendorUnsupportedAction, "unsupported_target"},
		{"macro chord", `"key":72,"secondKey":0,"extraData":"","origin":{"x":8000`, `"key":72,"secondKey":75,"extraData":"","origin":{"x":8000`, VendorUnsupportedOptions, ""},
		{"macro trigger conflict", `"key":72,"secondKey":0,"extraData":"","origin":{"x":8000`, `"key":68,"secondKey":0,"extraData":"","origin":{"x":8000`, VendorTriggerConflict, ""},
		{"malformed hints", `"description":""`, `"description":true`, VendorUnsupportedAction, "unsupported_target"},
		{"unexpected config option", `"hireslatency":0`, `"hireslatency":1`, VendorUnsupportedOptions, "unsupported_target"},
		{"uncertain viewport", `"resolutionType":1`, `"resolutionType":0`, VendorUnsupportedOptions, "unsupported_target"},
		{"different target", simpleProgram, `key-down m\rkey-up 1`, VendorUnsupportedAction, "unsupported_target"},
		{"extra instruction", simpleProgram, `key-down m\rwait 1\rkey-up m`, VendorUnsupportedAction, "unsupported_target"},
		{"release phase", simpleProgram, `key-down m\ronup\rkey-up m`, VendorUnsupportedAction, "unsupported_target"},
		{"misplaced size", simpleProgram, `ondown\rsize 800 600\rkey-down m\rkey-up m`, VendorUnsupportedAction, "misplaced_size"},
		{"repeated press phase", simpleProgram, `ondown\rondown\rkey-down m\rkey-up m`, VendorUnsupportedAction, "misplaced_ondown"},
		{"ordinary point target", simpleProgram, `key-down 1\rkey-up 1`, VendorUnsupportedAction, ""},
		{"existing macro target", simpleProgram, `key-down r\rkey-up r`, VendorUnsupportedAction, "unsupported_target"},
		{"self-reference", simpleProgram, `key-down h\rkey-up h`, VendorUnsupportedAction, "self_reference"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := escapeFixture(t, escapeCurve, escapeMacro)
			altered := bytes.Replace(body, []byte(tc.old), []byte(tc.replacement), 1)
			if bytes.Equal(body, altered) {
				t.Fatal("mutation did not change the fixture")
			}
			opts := VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY,
				Capabilities: escapeCapabilities()}
			preview, err := PreviewVendor(bytes.NewReader(altered), opts)
			if err != nil {
				t.Fatal(err)
			}
			row := preview.Rows[10]
			if row.Supported || row.Reason != tc.wantReason || tc.wantDiagnostic != "" && !slices.ContainsFunc(row.Diagnostics,
				func(d VendorDiagnostic) bool { return d.Code == tc.wantDiagnostic }) {
				t.Fatalf("unexpected pulse decision: %+v", row)
			}
		})
	}
	for _, tc := range []struct {
		name, macro string
		layout      VendorKeyboardLayout
		wantReason  VendorReason
	}{
		{"layout required", escapeMacro, "", VendorLayoutRequired},
		{"only target needs layout", strings.Replace(escapeMacro, `"key":72`, `"key":32`, 1), "", VendorUnsupportedAction},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := VendorOptions{Source: VendorLDPlayer, KeyboardLayout: tc.layout,
				Capabilities: escapeCapabilities()}
			body := escapeFixture(t, escapeCurve, tc.macro)
			// Free Space for the macro to exercise the target layout gate independently.
			body = bytes.Replace(body, []byte(`"key":32`), []byte(`"key":65`), 1)
			preview, err := PreviewVendor(bytes.NewReader(body), opts)
			if err != nil || preview.Rows[10].Supported || preview.Rows[10].Reason != tc.wantReason || preview.Rows[9].Reason != VendorLayoutRequired {
				t.Fatalf("layout gate failed: %+v, %v", preview, err)
			}
		})
	}
}
