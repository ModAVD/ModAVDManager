package keymap

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func ldPreviewForTest(text string, view Viewport) ldMacro {
	return analyzeLDMacro(parseLDMacro(text), view)
}

func TestLDPlayerPreviewCumulativeWaits(t *testing.T) {
	programs := []string{
		"size 1280 720\r\nondown\nkey-down 1\nwait 12\n\nwait 7\nkey-up 1\nonup\npress-3 10 20\nwait 24\nrelease\nwait 2",
		"size 1280 720\ntouch 10 20 40\nwait 47\ntouch 30 40\nwait 83\ntouch 50 60",
		"wait 10\nunknown\nwait 5",
		"wait 0\nkey 1",
		"key-down 1\nkey-up 1\nonup",
	}
	preview, err := PreviewVendor(bytes.NewReader(macroFixture(t, programs, false)), VendorOptions{
		Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []VendorMacroStep{
		{Line: 3, Phase: "down", Op: "key-down", Key: "Digit1", TargetRow: 6},
		{Line: 4, Phase: "down", Op: "wait", WaitMS: 12},
		{Line: 6, Phase: "down", Op: "wait", OffsetMS: 12, WaitMS: 7},
		{Line: 7, Phase: "down", Op: "key-up", OffsetMS: 19, Key: "Digit1", TargetRow: 6},
		{Line: 9, Phase: "up", Op: "press-N", Slot: 3, From: &[2]int{10, 20}},
		{Line: 10, Phase: "up", Op: "wait", WaitMS: 24},
		{Line: 11, Phase: "up", Op: "release", OffsetMS: 24},
		{Line: 12, Phase: "up", Op: "wait", OffsetMS: 24, WaitMS: 2},
	}
	if got := preview.Rows[0].MacroTimeline; !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected phase timing: %+v", got)
	}
	if got := preview.Rows[1].MacroTimeline; len(got) != 5 || got[2].OffsetMS != 47 || got[4].OffsetMS != 130 {
		t.Fatalf("only explicit waits advance the clock: %+v", got)
	}
	for _, row := range preview.Rows[2:4] {
		if len(row.MacroTimeline) != 0 || len(row.Diagnostics) == 0 {
			t.Fatalf("malformed program exposed partial timing: %+v", row)
		}
	}
	for _, row := range preview.Rows[:len(programs)] {
		if row.Supported {
			t.Fatalf("timing preview enabled a binding: %+v", row)
		}
	}
}

func TestLDPlayerTimelineUsesDeclaredCoordinates(t *testing.T) {
	programs := []string{
		"size 640 480\nmouse-move 0 0\ntouch 10 20 30 40 50\nwait 25\ntouch 640 480",
		"size 1280 720\ntouch 80 90 40",
		"key f\nkey h\nkey z\nkey lbutton",
		"type=lbutton",
		"size 640 480\ntouch 30 40\nwait 0",
	}
	for _, first := range []bool{false, true} {
		preview, err := PreviewVendor(bytes.NewReader(macroFixture(t, programs, first)), VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY})
		if err != nil {
			t.Fatal(err)
		}
		rows, target := preview.Rows, 1
		if first {
			rows, target = rows[1:], 2
		}
		want := []VendorMacroStep{
			{Line: 2, Phase: "down", Op: "mouse-move", From: &[2]int{0, 0}},
			{Line: 3, Phase: "down", Op: "touch", From: &[2]int{10, 20}, To: &[2]int{30, 40}, TouchTimeMS: 50},
			{Line: 4, Phase: "down", Op: "wait", WaitMS: 25},
			{Line: 5, Phase: "down", Op: "touch", From: &[2]int{640, 480}, OffsetMS: 25},
		}
		r := rows[0]
		if !reflect.DeepEqual(r.MacroTimeline, want) || r.MacroBasis == nil || r.MacroBasis.Width != 640 || r.SourcePoint != nil ||
			!slices.Contains(r.Diagnostics, VendorDiagnostic{Line: 5, Code: "invalid_geometry"}) {
			t.Fatalf("source parameters must not be clipped or projected: %+v", r)
		}
		if s := rows[1].MacroTimeline; len(s) != 1 || s[0].TouchTimeMS != 40 || s[0].To != nil || s[0].WaitMS != 0 {
			t.Fatalf("unexpected touch argument: %+v", s)
		}
		if s := rows[2].MacroTimeline; len(s) != 4 || s[0].TargetRow != target || s[1].TargetRow != 0 || s[2].TargetRow != 0 || s[3].TargetRow != 0 {
			t.Fatalf("only unique external references should have a target: %+v", s)
		}
		if s := rows[3].MacroTimeline; len(s) != 1 || s[0].Op != "type=lbutton" {
			t.Fatalf("missing single instruction: %+v", s)
		}
		if r := rows[4]; len(r.MacroTimeline) != 0 || r.MacroBasis == nil || r.MacroBasis.Height != 480 {
			t.Fatalf("invalid instructions lost the declared size: %+v", r)
		}
		if got := preview.Candidate.Profiles[0].Bindings; len(got) != 1 || got[0].Trigger.Code != "Digit1" {
			t.Fatalf("preview changed conversion: %+v", got)
		}
	}
}

func TestParseLDMacroKeyReferences(t *testing.T) {
	view := Viewport{Width: 1280, Height: 720}
	m := ldPreviewForTest("\rsize 1024 768\r\nkey-down\tSpAcE\nonup\rkey-up space\r", view)
	if m.aliasKey != "Space" || m.basis == nil || m.basis.Width != 1024 || m.basis.Height != 768 || len(m.diagnostics) != 0 ||
		!slices.Equal(m.references, []string{"Space"}) || !slices.Equal(m.refLines, []int{3}) {
		t.Fatalf("unexpected hold alias: %+v", m)
	}
	m = ldPreviewForTest("key a\nkey A\nkey-down LBUTTON\nkey [\nkey ]\nkey 0", view)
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
		if m := ldPreviewForTest(script, view); m.aliasKey != "" {
			t.Errorf("unexpected executable alias for %q", script)
		}
	}
}

func TestLDPlayerPreviewInputRequirements(t *testing.T) {
	data := macroFixture(t, []string{
		"key-down g\nonup\nkey-up g",
		"size 1280 720\npress-3 20 40\npress-4 80 100\nonup\nrelease",
		"key-down i\nkey-up i",
		"type=lbutton",
	}, false)
	result, err := PreviewVendor(bytes.NewReader(data), VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []VendorDiagnostic{
		{Line: 1, Code: "unmapped_contact_slots"}, {Line: 2, Code: "unmapped_contact_slots"},
		{Line: 1, Code: "unmapped_cursor_input"}, {Line: 1, Code: "unmapped_cursor_input"},
	} {
		row := result.Rows[i]
		if row.Supported || !slices.Equal(row.Diagnostics, []VendorDiagnostic{want}) {
			t.Fatalf("row %d: got %+v, want %v", row.Row, row.Diagnostics, want)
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
		got := ldPreviewForTest(tc.script, view)
		if !slices.Equal(got.diagnostics, tc.want) || got.aliasKey != "" {
			t.Errorf("ldPreviewForTest(%q): %+v, want diagnostics %+v", tc.script, got, tc.want)
		}
	}
}

func TestLDMacroSourcePoint(t *testing.T) {
	view := Viewport{Width: 2560, Height: 1440}
	for _, program := range []string{"size 1280 960\ntouch 320 320", "size 1280 720\ntouch 320 240"} {
		m := ldPreviewForTest(program, view)
		if m.sourcePoint == nil || *m.sourcePoint != [2]int{640, 480} || len(m.diagnostics) != 0 {
			t.Fatalf("unexpected projection: %+v", m)
		}
	}
	for _, program := range []string{"touch 320 320", "size 1280 960\ntouch 1280 320", "size 1280 960\ntouch 320 320\nwait 1"} {
		if m := ldPreviewForTest(program, view); m.sourcePoint != nil {
			t.Fatalf("unexpected point for %q", program)
		}
	}
	m := ldPreviewForTest("size 2560 1440\nondown\ntouch 511 342 120", view)
	if m.sourcePoint == nil || *m.sourcePoint != [2]int{511, 342} || m.singleTap == nil || m.singleTap.line != 3 || m.singleTap.durationMS == nil || *m.singleTap.durationMS != 120 {
		t.Fatalf("timed touch lost its source coordinates or time: %+v", m)
	}
	m = ldPreviewForTest("size 1280 720\nondown bogus\ntouch 300 140\nwait 12\ntouch 400 210", view)
	if m.twoTap != nil || len(m.diagnostics) == 0 {
		t.Fatalf("invalid ondown accepted: %+v", m)
	}
}

func TestParseLDMacroTwoTapShape(t *testing.T) {
	view := Viewport{Width: 1280, Height: 720}
	m := ldPreviewForTest("size 1280 720\ntouch 7 9\nwait 0\ntouch 1280 0", view)
	want := ldTwoTap{width: 1280, height: 720, start: [2]int{7, 9}, end: [2]int{1280, 0}, wait: 0}
	if m.twoTap == nil || *m.twoTap != want || len(m.diagnostics) != 2 {
		t.Fatalf("legacy shape or boundary diagnostics lost: %+v", m)
	}
	m = ldPreviewForTest("size 1280 720\ntouch 7 9 21 23\nwait 12\ntouch 5 2", view)
	if m.twoTap != nil {
		t.Fatal("swipe recognized as a point tap")
	}
	m = ldPreviewForTest("key "+strings.Repeat("1 ", 65536)+"\nkey-down 1\nonup\nkey-up 1", view)
	if m.aliasKey != "" || len(m.diagnostics) != 1 || m.diagnostics[0].Code != "invalid_arguments" ||
		!slices.Equal(m.references, []string{"Digit1"}) {
		t.Fatalf("unexpected long-line result: %+v", m)
	}
	m = ldPreviewForTest(strings.Repeat("key 1\n", maxSequenceSteps+1), view)
	if len(m.diagnostics) != 1 || m.diagnostics[0].Code != "too_many_instructions" || len(m.references) != 1 {
		t.Fatalf("oversized macro not bounded: %+v", m)
	}
}

func TestLDProgramRetainsOrderedOperands(t *testing.T) {
	source := "size 1280 720\r\nondown\r\nkey f\nkey-down LBUTTON\npress-7 11 12\npress-3 13 14\nwait 19\n\nonup\rrelease\rkey-up lbutton\rtouch 21 22 31 32 110\nmouse-move 41 42"
	p := parseLDMacro(source)
	wait, swipeTime := 19, 110
	wantDown := []ldInstruction{
		{op: "size", line: 1, size: &Viewport{Width: 1280, Height: 720}},
		{op: "ondown", line: 2},
		{op: "key", line: 3, key: "KeyF"},
		{op: "key-down", line: 4, key: "MouseLeft"},
		{op: "press-N", line: 5, slot: 7, from: &[2]int{11, 12}},
		{op: "press-N", line: 6, slot: 3, from: &[2]int{13, 14}},
		{op: "wait", line: 7, durationMS: &wait},
	}
	wantUp := []ldInstruction{
		{op: "onup", line: 9},
		{op: "release", line: 10},
		{op: "key-up", line: 11, key: "MouseLeft"},
		{op: "touch", line: 12, from: &[2]int{21, 22}, to: &[2]int{31, 32}, durationMS: &swipeTime},
		{op: "mouse-move", line: 13, from: &[2]int{41, 42}},
	}
	if len(p.diagnostics) != 0 || !reflect.DeepEqual(p.down, wantDown) || !reflect.DeepEqual(p.up, wantUp) {
		t.Fatalf("unexpected ordered program: %+v", p)
	}

}

func TestLDProgramPhaseBoundariesAndBudget(t *testing.T) {
	p := parseLDMacro("key-down d\nonup bogus\nunknown\nonup\nkey-up d")
	if len(p.down) != 3 || p.down[1].op != "onup" || !p.down[1].malformed || p.down[2].op != "unknown" ||
		len(p.up) != 2 || p.up[0].line != 4 || len(p.diagnostics) != 2 {
		t.Fatalf("malformed directive changed phase or hid an unknown action: %+v", p)
	}
	p = parseLDMacro("size 1280 720\nondown\n" + strings.Repeat("wait 1\n", maxSequenceSteps) + "onup\nkey a")
	if len(p.down) != maxSequenceSteps+2 || len(p.up) != 1 || !slices.Equal(p.diagnostics, []VendorDiagnostic{{Line: maxSequenceSteps + 4, Code: "too_many_instructions"}}) {
		t.Fatalf("budget crossed or empty release phase lost: %+v", p)
	}
}

func TestLDProgramInvalidDirectivesHaveNoEffect(t *testing.T) {
	p := parseLDMacro("key d\nondown bad\nonup bad\ntype=lbutton bad\nkey 2")
	m := analyzeLDMacro(p, Viewport{Width: 1280, Height: 720})
	if len(p.up) != 0 || len(p.down) != 5 || !slices.Equal(m.features, []string{"key_reference"}) ||
		!slices.Equal(m.diagnostics, []VendorDiagnostic{{Line: 2, Code: "invalid_arguments"}, {Line: 3, Code: "invalid_arguments"}, {Line: 4, Code: "invalid_arguments"}}) {
		t.Fatalf("malformed directives affected the program: %+v, preview %+v", p, m)
	}
	p = parseLDMacro(strings.Repeat("key 1\n", maxSequenceSteps) + "onup bogus\nkey 2")
	if len(p.down) != maxSequenceSteps || !slices.Equal(p.diagnostics, []VendorDiagnostic{{Line: maxSequenceSteps + 1, Code: "too_many_instructions"}}) {
		t.Fatalf("invalid phase marker escaped budget: %+v", p)
	}
}

func TestLDProgramCanBeAnalyzedForDifferentViews(t *testing.T) {
	p := parseLDMacro("size 800 600\ntouch 240 270")
	for _, tc := range []struct {
		view  Viewport
		point [2]int
	}{
		{Viewport{Width: 800, Height: 600}, [2]int{240, 270}},
		{Viewport{Width: 1280, Height: 720}, [2]int{384, 324}},
	} {
		m := analyzeLDMacro(p, tc.view)
		if len(m.diagnostics) != 0 || m.sourcePoint == nil || *m.sourcePoint != tc.point {
			t.Fatalf("projection into %+v: %+v", tc.view, m)
		}
	}
}

func TestSingleTouchImportBoundaries(t *testing.T) {
	programs := []string{
		"size 1280 720\ntouch 419 118 40",
		"size 1280 720\nondown\ntouch 738 221 120",
		"size 640 480\ntouch 213 117",
		"size 1280 720\ntouch 738 221 120\nwait 2",
		"size 1280 720\ntouch 409 311 700 411 120",
		"size 640 480\ntouch 100 100 40",
		"size 1280 720\ntouch 1280 118 40",
	}
	preview, err := PreviewVendor(bytes.NewReader(macroFixture(t, programs, false)), VendorOptions{Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY})
	if err != nil {
		t.Fatal(err)
	}
	if !preview.Partial || len(preview.Rows) != len(programs)+1 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	for i, tc := range []struct {
		point [2]int
		issue VendorDiagnostic
	}{
		{[2]int{419, 118}, VendorDiagnostic{Line: 2, Code: "unmapped_touch_time"}},
		{[2]int{738, 221}, VendorDiagnostic{Line: 3, Code: "unmapped_touch_time"}},
		{[2]int{426, 175}, VendorDiagnostic{Line: 2, Code: "unmapped_tap_retrigger"}},
	} {
		row := preview.Rows[i]
		if row.Supported || row.Reason != VendorUnverifiedBehavior || row.SourcePoint == nil || *row.SourcePoint != tc.point || !slices.Equal(row.Diagnostics, []VendorDiagnostic{tc.issue}) {
			t.Fatalf("unexpected timed tap preview: %+v", row)
		}
	}
	for _, row := range preview.Rows[3:len(programs)] {
		if row.Supported || row.SourcePoint != nil || slices.ContainsFunc(row.Diagnostics, func(d VendorDiagnostic) bool {
			return d.Code == "unmapped_touch_time" || d.Code == "unmapped_tap_retrigger"
		}) {
			t.Fatalf("overstated timing observation: %+v", row)
		}
	}
	if _, err := preview.Importable(false); err == nil {
		t.Fatal("partial import accepted without consent")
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
	bs := exported.Profiles[0].Bindings
	if len(bs) != 1 || bs[0].Trigger.Code != "Digit1" || bs[0].Action.Type != "hold" {
		t.Fatalf("unexpected retained bindings: %+v", bs)
	}
}
