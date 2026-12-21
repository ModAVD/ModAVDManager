package keymap

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestLDPlayerMacroCycles(t *testing.T) {
	// F -> G -> H -> G, I -> 1. A release phase can introduce a cycle.
	for _, first := range []bool{false, true} {
		data := macroFixture(t, []string{"key-down g", "key-down h", "onup\nkey-up g", "key-down 1\nonup\nkey-up 1"}, first)
		p, err := PreviewVendor(bytes.NewReader(data), VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY})
		if err != nil {
			t.Fatal(err)
		}
		x, err := p.Importable(true)
		if err != nil || len(x.Profiles[0].Bindings) != 1 || x.Profiles[0].Bindings[0].Trigger.Code != "Digit1" {
			t.Fatalf("cycle changed independent binding: %+v %v", x, err)
		}
		for _, row := range p.Rows {
			switch row.Key {
			case "KeyF", "KeyG", "KeyH":
				line := 1
				if row.Key == "KeyH" {
					line = 2
				}
				if row.Supported || row.Rewrite != nil || !slices.Contains(row.Diagnostics, VendorDiagnostic{Line: line, Code: "cyclic_reference"}) {
					t.Fatalf("cycle not explained at source line: %+v", row)
				}
			case "KeyI":
				if row.Reason != VendorIncompatibleSharedTouch {
					t.Fatalf("unrelated alias: %+v", row)
				}
			}
		}
	}
}

func TestLDPlayerMacroTextIsReadOnly(t *testing.T) {
	p, err := PreviewLDPlayerMacro(strings.NewReader("\ufeffsize 1280 720\r\ntouch 20 40\rwait 30\ntouch 80 80\nonup\nkey-up x"))
	if err != nil || p.Family != FamilyLDPlayerMacro || len(p.Rows) != 1 || p.Viewport == nil || p.Viewport.Width != 1280 {
		t.Fatalf("text: %+v %v", p, err)
	}
	row := p.Rows[0]
	if row.Supported || row.Rewrite != nil || len(row.MacroTimeline) != 4 || row.MacroTimeline[2].OffsetMS != 30 ||
		row.MacroTimeline[3].Phase != "up" || row.MacroTimeline[3].OffsetMS != 0 ||
		!slices.Contains(row.Diagnostics, VendorDiagnostic{Line: 6, Code: "missing_target"}) {
		t.Fatalf("lost diagnostics: %+v", row)
	}
	if _, err := p.Importable(true); err == nil {
		t.Fatal("pasted text can run")
	}
	for _, text := range []string{"", " \r\t", "\xff", "key a\x00", strings.Repeat("x", 65537)} {
		if _, err := PreviewLDPlayerMacro(strings.NewReader(text)); err == nil {
			t.Fatal("accepted invalid macro text")
		}
	}
}
