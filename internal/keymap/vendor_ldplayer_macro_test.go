package keymap

import (
	"slices"
	"strings"
	"testing"
)

func TestParseLDMacroKeyReferences(t *testing.T) {
	view := Viewport{Width: 1280, Height: 720}
	m := parseLDMacro("\rsize 1024 768\r\nkey-down\tSpAcE\nonup\rkey-up space\r", view)
	if m.aliasKey != "Space" || m.basis == nil || m.basis.Width != 1024 || m.basis.Height != 768 || len(m.diagnostics) != 0 ||
		!slices.Equal(m.references, []string{"Space"}) || !slices.Equal(m.refLines, []int{3}) {
		t.Fatalf("unexpected hold alias: %+v", m)
	}
	m = parseLDMacro("key a\nkey A\nkey-down LBUTTON\nkey [\nkey ]\nkey 0", view)
	if m.aliasKey != "" || !slices.Equal(m.references, []string{"KeyA", "BracketLeft", "BracketRight", "Digit0"}) ||
		!slices.Equal(m.refLines, []int{1, 4, 5, 6}) || !slices.Equal(m.features, []string{"key_reference", "mouse_input"}) {
		t.Fatalf("unexpected references: %+v", m)
	}
	for _, script := range []string{
		"key-down 0\nkey-up 0",
		"key-down a\nonup\nkey-up b",
		"key-down a\nonup\nkey-up a\nwait 10",
		"key-down lbutton\nonup\nkey-up LBUTTON",
		"key-down a\nonup\nunknown\nkey-up a",
	} {
		if m := parseLDMacro(script, view); m.aliasKey != "" {
			t.Errorf("unexpected executable alias for %q", script)
		}
	}
}

func TestParseLDMacroDiagnostics(t *testing.T) {
	view := Viewport{Width: 1280, Height: 720}
	for _, tc := range []struct {
		script string
		want   []VendorDiagnostic
	}{
		{"key\u00a0a\r\nkey ſpace\nwait +2", []VendorDiagnostic{{Line: 1, Code: "unknown_instruction"}, {Line: 2, Code: "unknown_key"}, {Line: 3, Code: "invalid_arguments"}}},
		{"touch 21 35\nsize 10 10\nsize 20 20\nonup\nonup", []VendorDiagnostic{{Line: 1, Code: "missing_size"}, {Line: 2, Code: "misplaced_size"}, {Line: 3, Code: "duplicate_size"}, {Line: 5, Code: "duplicate_onup"}}},
		{"ondown\nondown", []VendorDiagnostic{{Line: 2, Code: "misplaced_ondown"}}},
		{"size 0 720\ntouch 3 4", []VendorDiagnostic{{Line: 1, Code: "invalid_size"}}},
		{"size 2560 1440\ntouch 30 00 15", []VendorDiagnostic{{Line: 2, Code: "unverified_size"}}},
		{"size 800 600\ntouch 1 2 800 20 48", []VendorDiagnostic{{Line: 2, Code: "unverified_aspect_ratio"}, {Line: 2, Code: "invalid_geometry"}}},
		{"size 1280 720\nwait 10001\npress-2 10 721\ntouch 1 2 3 4 5 6", []VendorDiagnostic{{Line: 2, Code: "invalid_duration"}, {Line: 3, Code: "invalid_geometry"}, {Line: 4, Code: "invalid_arguments"}}},
	} {
		got := parseLDMacro(tc.script, view)
		if !slices.Equal(got.diagnostics, tc.want) || got.aliasKey != "" {
			t.Errorf("parseLDMacro(%q): %+v, want diagnostics %+v", tc.script, got, tc.want)
		}
	}
}

func TestLDMacroSourcePoint(t *testing.T) {
	view := Viewport{Width: 2560, Height: 1440}
	for _, program := range []string{"size 1280 960\ntouch 320 320", "size 1280 720\ntouch 320 240"} {
		m := parseLDMacro(program, view)
		if m.sourcePoint == nil || *m.sourcePoint != [2]int{640, 480} || len(m.diagnostics) != 0 {
			t.Fatalf("unexpected projection: %+v", m)
		}
	}
	for _, program := range []string{"touch 320 320", "size 1280 960\ntouch 1280 320", "size 1280 960\ntouch 320 320\nwait 1"} {
		if m := parseLDMacro(program, view); m.sourcePoint != nil {
			t.Fatalf("unexpected point for %q", program)
		}
	}
	m := parseLDMacro("size 1280 720\nondown bogus\ntouch 300 140\nwait 12\ntouch 400 210", view)
	if m.twoTap != nil || len(m.diagnostics) == 0 {
		t.Fatalf("invalid ondown accepted: %+v", m)
	}
}

func TestParseLDMacroTwoTapShape(t *testing.T) {
	view := Viewport{Width: 1280, Height: 720}
	m := parseLDMacro("size 1280 720\ntouch 7 9\nwait 0\ntouch 1280 0", view)
	want := ldTwoTap{width: 1280, height: 720, start: [2]int{7, 9}, end: [2]int{1280, 0}, wait: 0}
	if m.twoTap == nil || *m.twoTap != want || len(m.diagnostics) != 2 {
		t.Fatalf("legacy shape or boundary diagnostics lost: %+v", m)
	}
	m = parseLDMacro("size 1280 720\ntouch 7 9 21 23\nwait 12\ntouch 5 2", view)
	if m.twoTap != nil {
		t.Fatal("swipe recognized as a point tap")
	}
	m = parseLDMacro("key "+strings.Repeat("1 ", 65536)+"\nkey-down 1\nonup\nkey-up 1", view)
	if m.aliasKey != "" || len(m.diagnostics) != 1 || m.diagnostics[0].Code != "invalid_arguments" ||
		!slices.Equal(m.references, []string{"Digit1"}) {
		t.Fatalf("unexpected long-line result: %+v", m)
	}
	m = parseLDMacro(strings.Repeat("key 1\n", maxSequenceSteps+1), view)
	if len(m.diagnostics) != 1 || m.diagnostics[0].Code != "too_many_instructions" || len(m.references) != 1 {
		t.Fatalf("oversized macro not bounded: %+v", m)
	}
}
