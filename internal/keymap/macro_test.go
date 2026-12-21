package keymap

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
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

func TestMacroExchange(t *testing.T) {
	x := macroFile(t)
	b, _ := json.Marshal(x)
	got, err := DecodeExchange(bytes.NewReader(b))
	if err != nil || !reflect.DeepEqual(x, got) || x.Profiles != nil || len(x.Macros) != 1 {
		t.Fatalf("round trip %s: %v", b, err)
	}
	for _, tc := range []struct{ from, to string }{
		{`"schemaVersion":2`, `"schemaVersion":1`},
		{`"once"`, `"toggle"`}, {`"ignore"`, `"restart"`},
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
		{`"type":"button","device":"keyboard","code":"KeyG"`, `"type":"modifier","key":"Control","mode":"isolatedTap"`},
	} {
		if _, err := DecodeExchange(strings.NewReader(strings.Replace(encode(), item.from, item.to, 1))); err == nil {
			t.Errorf("accepted %s", item.to)
		}
	}
}
