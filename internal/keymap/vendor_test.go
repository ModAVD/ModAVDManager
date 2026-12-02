package keymap

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var ldReference = Viewport{Width: 1280, Height: 720}

func readVendorTestFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestVendorPreviewLDPlayer(t *testing.T) {
	data := readVendorTestFixture(t, "ldplayer-ordinary-click.kmp")
	result, err := PreviewVendor(bytes.NewReader(data), VendorOptions{Source: VendorLDPlayer, Viewport: ldReference, KeyboardLayout: VendorUSQWERTY})
	if err != nil || result.Candidate == nil || !result.Partial || len(result.Rows) != 2 ||
		!result.Rows[0].Supported || result.Rows[1].Reason != VendorUnsupportedAction {
		t.Fatalf("unexpected preview: %+v, %v", result, err)
	}
	opts, err := ParseVendorOptions("ldplayer", "", "", "0", "us-qwerty")
	if err != nil {
		t.Fatal(err)
	}
	derived, err := PreviewVendor(bytes.NewReader(data), opts)
	if err != nil || !reflect.DeepEqual(derived, result) || derived.Viewport == nil || *derived.Viewport != ldReference {
		t.Fatalf("file reference differs from explicit reference: %+v, %v", derived, err)
	}
	if _, err := ParseVendorOptions("ldplayer", "1280", "", "0", "us-qwerty"); err == nil {
		t.Fatal("partial override was accepted")
	}
	if _, err := ParseVendorOptions("mumu", "", "", "0", ""); err == nil {
		t.Fatal("MuMu preview did not require explicit dimensions")
	}
	opts.KeyboardLayout = ""
	layoutPreview, err := PreviewVendor(bytes.NewReader(data), opts)
	if err != nil || layoutPreview.Candidate != nil || layoutPreview.Rows[0].Reason != VendorLayoutRequired {
		t.Fatalf("VK was converted without a layout confirmation: %+v, %v", layoutPreview, err)
	}
	spaceInput := strings.Replace(string(data), `"key": 49`, `"key": 32`, 1)
	spaceResult, err := PreviewVendor(strings.NewReader(spaceInput), opts)
	if err != nil || spaceResult.Candidate == nil ||
		spaceResult.Candidate.Profiles[0].Bindings[0].Trigger.Code != "Space" {
		t.Fatalf("Space required a positional layout: %+v, %v", spaceResult, err)
	}
	if _, err := result.Importable(false); err == nil {
		t.Fatal("a partial preview applied without consent")
	}
	exchange, err := result.Importable(true)
	if err != nil {
		t.Fatal(err)
	}
	profile := exchange.Profiles[0]
	binding := profile.Bindings[0]
	if binding.Trigger.Code != "Digit1" || binding.Action.Type != "hold" || binding.Action.DurationMS != 0 ||
		!slices.Equal(binding.Action.Point, []float64{0.25, 0.70}) || profile.Application.PackageName != "org.example.game" {
		t.Fatalf("stationary curve lost semantics: %+v %+v", binding, profile.Application)
	}
	if profile.VendorOrigin == nil || !slices.Equal(profile.VendorOrigin.Omitted,
		[]VendorOmission{{Row: 2, Reason: VendorUnsupportedAction}}) {
		t.Fatalf("missing durable omissions: %+v", profile.VendorOrigin)
	}
	buf, err := json.Marshal(exchange)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(buf, []byte("touch 120 350")) {
		t.Fatal("the exchange file contains a source macro")
	}
	if _, err := DecodeExchange(bytes.NewReader(buf)); err != nil {
		t.Fatal(err)
	}
}

func TestVendorPreviewRejectsAmbiguity(t *testing.T) {
	input := string(readVendorTestFixture(t, "ldplayer-ordinary-click.kmp"))
	opts := VendorOptions{Source: VendorLDPlayer, Viewport: ldReference, KeyboardLayout: VendorUSQWERTY}
	for _, example := range []struct{ name, before, after string }{
		{"bad point", `"x": 2500`, `"x": 25000`},
		{"missing point", `"timing": 15`, `"unrecognized": 15`},
		{"null point", `"x": 2500`, `"x": null`},
		{"null second key", `"secondKey": 0`, `"secondKey": null`},
		{"duplicate root key", `"configInfo":`, `"configInfo": {}, "configInfo":`},
		{"another KMP version", `"version": 0`, `"version": 1`},
		{"width mismatch", `"width": 1280`, `"width": 1600`},
	} {
		t.Run(example.name, func(t *testing.T) {
			data := strings.Replace(input, example.before, example.after, 1)
			if data == input {
				t.Fatal("fixture change did not match")
			}
			if result, err := PreviewVendor(strings.NewReader(data), opts); err == nil || result.Candidate != nil {
				t.Fatalf("ambiguous scheme accepted: %+v, %v", result, err)
			}
		})
	}
	for _, example := range []struct {
		name, before, after string
		reason              VendorReason
	}{
		{"moving curve", `"y": 7000`, `"y": 7001`, VendorUnsupportedAction},
		{"combo", `"secondKey": 0`, `"secondKey": 17`, VendorUnsupportedOptions},
		{"shared key", `"key": 50`, `"key": 49`, VendorTriggerConflict},
		{"mouse mode", `"mouseScrollType": 0`, `"mouseScrollType": 1`, VendorUnsupportedOptions},
		{"unknown mode", `"mouseScrollType": 0`, `"mouseScrollType": 0, "gestureOverride": true`, VendorUnsupportedOptions},
		{"unknown profile option", `"version": 0`, `"version": 0, "modifierMode": 1`, VendorUnsupportedOptions},
		{"search filter", `"version": 0`, `"version": 0, "search": "alternate"`, VendorUnsupportedOptions},
		{"unsupported VK", `"key": 49`, `"key": 112`, VendorUnsupportedTrigger},
		{"unrecognized row option", `"secondKey": 0`, `"secondKey": 0, "loop": true`, VendorUnsupportedOptions},
	} {
		t.Run(example.name, func(t *testing.T) {
			data := strings.Replace(input, example.before, example.after, 1)
			if data == input {
				t.Fatal("fixture change did not match")
			}
			result, err := PreviewVendor(strings.NewReader(data), opts)
			if err != nil || result.Candidate != nil || result.Rows[0].Reason != example.reason {
				t.Fatalf("unsupported scheme: %+v, %v", result, err)
			}
		})
	}
}

func TestVendorPreviewMuMuRecognizedControls(t *testing.T) {
	input := readVendorTestFixture(t, "mumu-click-and-macro.json")
	opts := VendorOptions{Source: VendorMuMu, Viewport: ldReference}
	result, err := PreviewVendor(bytes.NewReader(input), opts)
	if err != nil || result.Family != FamilyMuMuJSON || result.Candidate != nil ||
		len(result.Rows) != 2 || result.Rows[0].Reason != VendorUnverifiedBehavior ||
		result.Rows[1].Reason != VendorUnsupportedAction {
		t.Fatalf("unexpected MuMu preview: %+v, %v", result, err)
	}
	if _, err := result.Importable(true); err == nil {
		t.Fatal("unverified mappings can be imported")
	}
	conflicting := strings.Replace(string(input), `"scan_code": 16`, `"scan_code": 18`, 1)
	result, err = PreviewVendor(strings.NewReader(conflicting), opts)
	if err != nil || result.Rows[0].Reason != VendorUnsupportedTrigger {
		t.Fatalf("contradictory scan code accepted: %+v, %v", result, err)
	}
}
