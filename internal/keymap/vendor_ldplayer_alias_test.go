package keymap

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func macroFixture(t *testing.T, programs []string, targetFirst bool) []byte {
	t.Helper()
	var fixture map[string]json.RawMessage
	if err := json.Unmarshal(readVendorTestFixture(t, "ldplayer-point-and-macros.kmp"), &fixture); err != nil {
		t.Fatal(err)
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(fixture["keyboardMappings"], &rows); err != nil {
		t.Fatal(err)
	}
	target := rows[2]
	aliases := []json.RawMessage{}
	for i, program := range programs {
		var alias struct {
			Class string                     `json:"class"`
			Data  map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(rows[3], &alias); err != nil {
			t.Fatal(err)
		}
		alias.Data["key"], _ = json.Marshal(int('F') + i)
		alias.Data["macros"], _ = json.Marshal(program)
		encoded, err := json.Marshal(alias)
		if err != nil {
			t.Fatal(err)
		}
		aliases = append(aliases, encoded)
	}
	combined := append(aliases, target)
	if targetFirst {
		combined = append([]json.RawMessage{target}, aliases...)
	}
	fixture["keyboardMappings"], _ = json.Marshal(combined)
	encoded, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestLDPlayerHoldAliasImportExport(t *testing.T) {
	for _, targetFirst := range []bool{false, true} {
		body := macroFixture(t, []string{"key-down 1\ronup\rkey-up 1", "size 640 480\nondown\nkey-down 1\nonup\nkey-up 1"}, targetFirst)
		opts := VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY}
		preview, err := PreviewVendor(bytes.NewReader(body), opts)
		if err != nil {
			t.Fatal(err)
		}
		if !preview.Partial || len(preview.Rows) != 3 {
			t.Fatalf("unexpected preview: %+v", preview)
		}
		if _, err := preview.Importable(false); err == nil {
			t.Fatal("aliases omitted without consent")
		}
		exchange, err := preview.Importable(true)
		if err != nil {
			t.Fatal(err)
		}

		doc, err := Import(t.Context(), keymapRoot(t), 1, 0, exchange)
		if err != nil {
			t.Fatal(err)
		}
		exported, err := Export(doc, doc.Profiles[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(exported)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := DecodeExchange(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		bindings := decoded.Profiles[0].Bindings
		if len(bindings) != 1 || bindings[0].Trigger.Code != "Digit1" || bindings[0].Action.Type != "hold" || !slices.Equal(bindings[0].Action.Point, []float64{.81, .72}) {
			t.Fatalf("unexpected retained bindings %+v", bindings)
		}
		targetRow := 3
		if targetFirst {
			targetRow = 1
		}
		for _, row := range preview.Rows {
			if row.Key == "Digit1" {
				if !row.Supported {
					t.Fatal("target point omitted")
				}
				continue
			}
			if row.Supported || row.Reason != VendorIncompatibleSharedTouch || len(row.Diagnostics) != 1 || row.Diagnostics[0].Code != string(VendorIncompatibleSharedTouch) ||
				!slices.Equal(row.References, []VendorReference{{Key: "Digit1", Row: targetRow}}) {
				t.Fatalf("incorrect alias decision: %+v", row)
			}
		}
		omitted := decoded.Profiles[0].VendorOrigin.Omitted
		if len(omitted) != 2 || omitted[0].Reason != VendorUnsupportedAction || omitted[1].Reason != VendorUnsupportedAction {
			t.Fatalf("incompatible v1 omissions: %+v", omitted)
		}

	}
}

func TestLDPlayerMacroReportsAllBrokenTargets(t *testing.T) {
	programs := []string{"key-down z\nkey-up f\nkey g\nkey 1", "key-down f\nonup\nkey-up f", "key-down 1\nkey-up 1"}
	preview, err := PreviewVendor(bytes.NewReader(macroFixture(t, programs, false)), VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY})
	if err != nil {
		t.Fatal(err)
	}
	// F also references G, whose press and release both point back to F.
	want := []VendorDiagnostic{{1, "missing_target"}, {2, "self_reference"}, {3, "cyclic_reference"}}
	if !reflect.DeepEqual(preview.Rows[0].Diagnostics, want) {
		t.Fatalf("got %+v, want %+v", preview.Rows[0].Diagnostics, want)
	}
	if !preview.Partial || len(preview.Candidate.Profiles[0].Bindings) != 1 {
		t.Fatalf("unexpected candidate %+v", preview)
	}
	if _, err := preview.Importable(false); err == nil {
		t.Fatal("partial import accepted without consent")
	}
}

func TestAliasReportsTriggerConflictAndMissingTarget(t *testing.T) {
	fixture := macroFixture(t, []string{"key-down z\nonup\nkey-up z"}, false)
	body := bytes.Replace(fixture, []byte(`"key":70`), []byte(`"key":49`), 1)
	preview, err := PreviewVendor(bytes.NewReader(body), VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY})
	if err != nil {
		t.Fatal(err)
	}
	row := preview.Rows[0]
	if row.Reason != VendorTriggerConflict || !slices.Equal(row.Diagnostics, []VendorDiagnostic{{Line: 1, Code: "missing_target"}}) || preview.Candidate != nil {
		t.Fatalf("conflict lost or candidate created: %+v", preview)
	}
}

func TestMacroReferencesDirectionalAndSecondaryKeys(t *testing.T) {
	body := readVendorTestFixture(t, "ldplayer-direction-and-companion.kmp")
	// Give the companion a secondary key K. W still belongs to the direction pad.
	body = bytes.Replace(body, []byte(`"secondKey": 0`), []byte(`"secondKey": 75`), 1)
	body = bytes.Replace(body, []byte(`"keyboardMappings": [`), []byte(`"keyboardMappings": [
      {"class":"ClassKeyboardMacros","data":{"key":70,"macros":"key w\nkey k\nkey z"}},`), 1)
	x, err := PreviewVendor(bytes.NewReader(body), VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY})
	if err != nil {
		t.Fatal(err)
	}
	row := x.Rows[0]
	refs := []VendorReference{{Key: "KeyW", Row: 2}, {Key: "KeyK", Row: 3}, {Key: "KeyZ"}}
	diag := []VendorDiagnostic{{Line: 1, Code: "unsupported_target"}, {Line: 2, Code: "unsupported_target"}, {Line: 3, Code: "missing_target"}}
	if row.Supported || !slices.Equal(row.References, refs) || !slices.Equal(row.Diagnostics, diag) {
		t.Fatalf("references %+v, diagnostics %+v", row.References, row.Diagnostics)
	}
	// A second binding using W removes its unique owner.
	body = bytes.Replace(body, []byte(`"secondKey": 75`), []byte(`"secondKey": 87`), 1)
	x, err = PreviewVendor(bytes.NewReader(body), VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY})
	if err != nil {
		t.Fatal(err)
	}
	row = x.Rows[0]
	if row.References[0].Row != 0 || row.Diagnostics[0].Code != "ambiguous_target" {
		t.Fatalf("ambiguous reference: %+v", row)
	}
}
