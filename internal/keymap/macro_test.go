package keymap

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"modavd/internal/errs"
)

func macroFile(t *testing.T) Exchange {
	t.Helper()
	return readMacroFile(t, "two-fingers")
}

func readMacroFile(t *testing.T, name string) Exchange {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".modavd-macro.json")
	if err != nil {
		t.Fatal(err)
	}
	x, err := DecodeExchange(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestExportEmptyLibraryAsV1(t *testing.T) {
	_, basic := fixture(t)
	doc := Document{SchemaVersion: MacroVersion, Profiles: basic.Profiles, Macros: []Macro{}}
	for _, id := range []string{"", doc.Profiles[0].ID} {
		x, err := Export(doc, id)
		if err != nil || x.SchemaVersion != SchemaVersion || x.Macros != nil {
			t.Fatalf("export %q: %+v, %v", id, x, err)
		}
		data, err := json.Marshal(x)
		if err != nil || bytes.Contains(data, []byte(`"macros"`)) {
			t.Fatalf("v1 output contains a macro library: %s, %v", data, err)
		}
		got, err := DecodeExchange(bytes.NewReader(data))
		if err != nil || !reflect.DeepEqual(got.Profiles, basic.Profiles) {
			t.Fatalf("round trip: %+v, %v", got, err)
		}
	}
	if doc.Macros == nil || doc.SchemaVersion != MacroVersion {
		t.Fatal("export changed the stored format")
	}
	doc.Macros = macroFile(t).Macros
	if x, err := Export(doc, ""); err != nil || x.SchemaVersion != MacroVersion || !reflect.DeepEqual(x.Macros, doc.Macros) {
		t.Fatalf("lost unbound macros: %+v, %v", x, err)
	}
}

func TestBackupMacroSelection(t *testing.T) {
	r := keymapRoot(t)
	path := Path(r, 1)
	macros := macroFile(t).Macros
	old := Document{SchemaVersion: 2, Profiles: []Profile{macroProfile(macros[0])}, Macros: macros}
	for _, n := range []int64{2, 10} {
		old.Revision = n
		if err := saveMigrationBackup(t.Context(), path, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".v1-r1.json", ".v2-r0.json", ".v2-r03.json", ".v2-r9.json.tmp", ".v2-r9007199254740992.json"} {
		if err := os.WriteFile(path+name, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(path+".v2-r11.json", 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := MacroBackups(r, 1); err != nil || !slices.Equal(got, []int64{10, 2}) {
		t.Fatalf("revisions: %v, %v", got, err)
	}
	if got, err := MacroBackups(r, 2); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("other instance: %v, %v", got, err)
	}
	for _, revision := range []string{"", "0", "-1", "+2", "02", "9007199254740992", "../2"} {
		if _, err := ExportBackupMacros(r, 1, revision, ""); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("accepted revision %q: %v", revision, err)
		}
	}
	for _, id := range []string{"", macros[0].ID} {
		x, err := ExportBackupMacros(r, 1, "2", id)
		if err != nil || x.Format != MacroFormat || x.Profiles != nil || !reflect.DeepEqual(x.Macros, macros) {
			t.Fatalf("retrieved %+v, %v", x, err)
		}
	}
	if _, err := ExportBackupMacros(r, 1, "10", "missing"); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("unknown macro: %v", err)
	}
	if _, err := ExportBackupMacros(r, 2, "2", ""); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("other instance: %v", err)
	}
	wrongRevision, _ := json.Marshal(old)
	v1 := emptyDocument()
	v1.Revision = 2
	wrongSchema, _ := json.Marshal(v1)
	for _, data := range [][]byte{wrongRevision, wrongSchema, []byte("{"), bytes.Repeat([]byte(" "), MaxBytes+1)} {
		if err := os.WriteFile(path+".v2-r2.json", data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ExportBackupMacros(r, 1, "2", ""); errs.CodeOf(err) != errs.NotReady {
			t.Fatalf("bad backup: %v", err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("browsing backups created a keymap")
	}
}

func TestMacroExchange(t *testing.T) {
	x := macroFile(t)
	b, _ := json.Marshal(x)
	got, err := DecodeExchange(bytes.NewReader(b))
	if err != nil || !reflect.DeepEqual(x, got) || x.Profiles != nil || len(x.Macros) != 1 {
		t.Fatalf("round trip %s: %v", b, err)
	}
	for _, tc := range []struct{ from, to string }{
		{`"schemaVersion":2`, `"schemaVersion":1`},
		{`"once"`, `"toggle"`}, {`"ignore"`, `"queue"`},
		{`"slot":0,`, ``}, {`"slot":0`, `"slot":8`}, {`"slot":1`, `"slot":0`},
		{`"touchDown"`, `"touchMove"`}, {`"touchUp"`, `"touchMove"`},
		{`"durationMs":40`, `"durationMs":0`}, {`"durationMs":40`, `"slot":0,"durationMs":40`},
		{`"macros":`, `"profiles":[],"macros":`}, {`"onPress":`, `"onRelease":[],"onPress":`},
		{`"slot":0`, `"slot":0,"Slot":0`}, {`"point":[0.3`, `"point":[1.01`},
	} {
		input := strings.Replace(string(b), tc.from, tc.to, 1)
		if input == string(b) {
			t.Fatalf("fixture lacks %s", tc.from)
		}
		if _, err := DecodeExchange(strings.NewReader(input)); err == nil {
			t.Errorf("accepted %s -> %s", tc.from, tc.to)
		}
	}
	steps := []MacroStep{{Op: "tap", Slot: new(0), Point: []float64{0, 1}, DurationMS: new(10000)},
		{Op: "swipe", Slot: new(1), From: []float64{0, 0}, To: []float64{1, 1}, DurationMS: new(10000)}}
	for len(steps) < 6 {
		steps = append(steps, MacroStep{Op: "wait", DurationMS: new(10000)})
	}
	if err := validateMacroSteps(steps, "test", false, new(int)); err != nil {
		t.Fatal(err)
	}
	if validateMacroSteps(append(steps, MacroStep{Op: "wait", DurationMS: new(1)}), "test", false, new(int)) == nil {
		t.Fatal("allowed a macro over 60 seconds")
	}
}

func macroProfile(m Macro) Profile {
	return Profile{ID: "profile", Name: "Profile", Viewport: m.Viewport, Bindings: []Binding{
		{ID: "one", Trigger: Trigger{Type: "button", Device: "keyboard", Code: "KeyG"}, Action: Action{Type: "macroRef", MacroID: m.ID}},
		{ID: "two", Trigger: Trigger{Type: "button", Device: "mouse", Code: "MouseBack"}, Action: Action{Type: "macroRef", MacroID: m.ID}},
	}}
}

func TestPressReleasePhases(t *testing.T) {
	x := readMacroFile(t, "press-release")
	original := x.Macros[0]
	check := func(m Macro, ok bool) {
		t.Helper()
		x.Macros[0] = m
		b, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeExchange(bytes.NewReader(b))
		if ok != (err == nil) || ok && !reflect.DeepEqual(x, got) {
			t.Fatalf("press=%d release=%d mode=%s: valid=%v error=%v", len(m.OnPress), len(m.OnRelease), m.Mode, ok, err)
		}
	}
	check(original, true)
	m := original
	m.Mode = "once"
	check(m, false)
	m = original
	for _, steps := range [][]MacroStep{nil, {}, original.OnPress, {{Op: "touchUp", Slot: new(0)}},
		{{Op: "wait", DurationMS: new(10)}}, {{Op: "releaseMacroTouches"}}} {
		m.OnRelease = steps
		check(m, false)
	}
	m = original
	m.OnPress = original.OnPress[:1:1]
	check(m, true)
	for len(m.OnPress) < 255 {
		m.OnPress = append(m.OnPress, MacroStep{Op: "wait", DurationMS: new(1)})
	}
	check(m, true)
	m.OnPress = append(m.OnPress, MacroStep{Op: "wait", DurationMS: new(1)})
	check(m, false)
	m.OnPress = original.OnPress[:1:1]
	for range 5 {
		m.OnPress = append(m.OnPress, MacroStep{Op: "wait", DurationMS: new(10000)})
	}
	m.OnPress = append(m.OnPress, MacroStep{Op: "wait", DurationMS: new(9960)})
	check(m, true)
	m.OnPress[6].DurationMS = new(9961)
	check(m, false)
}

func TestMacroReferenceValidation(t *testing.T) {
	x := macroFile(t)
	x.Format, x.Profiles = ExchangeFormat, []Profile{macroProfile(x.Macros[0])}
	encode := func() string {
		b, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if _, err := DecodeExchange(strings.NewReader(encode())); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ from, to string }{
		{`"macroId":"two-fingers"`, `"macroId":"unknown"`},
		{`"macroId":"two-fingers"`, `"macroId":"two-fingers","durationMs":0`},
		{`"width":1280`, `"width":1281`},
		{`"type":"button","device":"keyboard","code":"KeyG"`, `"type":"modifier","key":"Control","mode":"immediateHold"`},
	} {
		if _, err := DecodeExchange(strings.NewReader(strings.Replace(encode(), item.from, item.to, 1))); err == nil {
			t.Errorf("accepted %s", item.to)
		}
	}
}

func TestMacroControls(t *testing.T) {
	x := macroFile(t)
	x.Format = ExchangeFormat
	x.Profiles = []Profile{macroProfile(x.Macros[0])}
	m := &x.Macros[0]
	check := func(ok bool) {
		t.Helper()
		raw, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeExchange(bytes.NewReader(raw))
		if ok && (err != nil || !reflect.DeepEqual(got, x)) || !ok && err == nil {
			t.Fatalf("want valid=%v, got %v for %s", ok, err, raw)
		}
	}
	m.Reentry = "restart"
	check(true)
	m.Mode = "holdLoop"
	m.LoopIntervalMS = new(100)
	check(false)
	m.Reentry = "ignore"
	check(true)
	for _, ms := range []int{0, 19, 20, 10000, 10001} {
		m.LoopIntervalMS = new(ms)
		check(ms >= 20 && ms <= 10000)
	}
	m.LoopIntervalMS = new(20)
	m.LoopCount = new(10000)
	check(true)
	m.LoopCount = new(0)
	check(false)
	m.LoopCount = new(1)
	m.LoopDurationMS = new(500)
	check(false)
	m.LoopCount = nil
	check(true)
	m.LoopDurationMS = new(86400001)
	check(false)
	m.LoopDurationMS = nil
	tr := &x.Profiles[0].Bindings[0].Trigger
	*tr = Trigger{Type: "modifier", Key: "Shift", Mode: "immediateHold"}
	check(true)
	x.Profiles[0].Bindings[1].Trigger.Modifiers = []string{"Shift"}
	check(false)
	x.Profiles[0].Bindings[1].Trigger.Modifiers = nil
	m.Mode = "toggleLoop"
	check(false)
	tr.Mode = "isolatedTap"
	check(true)
	m.Mode = "once"
	check(false)
	m.LoopIntervalMS = nil
	check(true)
	d := Document{SchemaVersion: 2, Macros: x.Macros, Profiles: x.Profiles}
	if d.supportsMacroControls(nil) || !d.supportsMacroControls([]string{MacroControlsFeature}) {
		t.Fatal("bare modifier capability")
	}
	*tr = Trigger{Type: "button", Device: "keyboard", Code: "KeyQ"}
	if !d.supportsMacroControls(nil) {
		t.Fatal("legacy single run should remain available")
	}
	m.OnPress = []MacroStep{{Op: "systemKey", Key: new("HOME")}, {Op: "systemKey", Key: new("BACK")}}
	check(true)
	if d.supportsMacroControls(nil) {
		t.Fatal("sent navigation to an old window")
	}
	m.OnPress[0].Key = new("ESCAPE")
	check(false)
	m.OnPress[0].Key = new("HOME")
	m.OnPress[0].Slot = new(0)
	check(false)
	m.OnPress[0] = MacroStep{Op: "touchDown", Slot: new(0), Point: []float64{.3, .3}}
	m.OnRelease = []MacroStep{{Op: "systemKey", Key: new("BACK")}}
	m.Mode = "pressRelease"
	check(false)
	m.OnPress = m.OnPress[:1]
	check(true)
	*tr = Trigger{Type: "modifier", Key: "Alt", Mode: "isolatedTap"}
	check(false)
}
