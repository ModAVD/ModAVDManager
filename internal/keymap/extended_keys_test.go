package keymap

import (
	"strings"
	"testing"
)

func TestExtendedKeys(t *testing.T) {
	for _, code := range strings.Fields("F1 F10 F12 F13 F24 Insert Delete Home End PageUp PageDown Numpad0 Numpad9 NumpadAdd NumpadSubtract NumpadDecimal NumpadDivide NumpadMultiply NumpadEnter Minus Equal BracketLeft BracketRight Semicolon Quote Backquote Backslash IntlBackslash Comma Period Slash MouseMiddle") {
		device := "keyboard"
		if code == "MouseMiddle" {
			device = "mouse"
		}
		trigger := Trigger{Type: "button", Device: device, Code: code}
		if _, err := trigger.matches("trigger", "hold"); err != nil {
			t.Errorf("%s: %v", code, err)
		}
		if !(Profile{Bindings: []Binding{{Trigger: trigger}}}).usesExtendedKeys() {
			t.Errorf("%s missing capability check", code)
		}
	}
	for _, tc := range []struct {
		code, mods string
		valid      bool
	}{
		{"F11", "", false}, {"F11", "Shift", true}, {"F4", "Alt", false}, {"F4", "Control", true},
		{"Delete", "Alt Control", false}, {"Delete", "Control", true}, {"NumpadEnter", "Shift", true},
		{"F01", "", false}, {"F25", "", false}, {"Numpad10", "", false}, {"MouseMiddle", "", false},
	} {
		tr := Trigger{Type: "button", Device: "keyboard", Code: tc.code, Modifiers: strings.Fields(tc.mods)}
		if _, err := tr.matches("trigger", "tap"); (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	tr := Trigger{Type: "directional", Up: "Numpad8", Down: "Numpad2", Left: "KeyA", Right: "KeyD"}
	if _, err := tr.matches("trigger", "joystick"); err != nil || !(Profile{Bindings: []Binding{{Trigger: tr}}}).usesExtendedKeys() {
		t.Fatalf("directions: %v", err)
	}
	tr.Left = "F11"
	if _, err := tr.matches("trigger", "joystick"); err == nil || !strings.Contains(err.Error(), "F11") {
		t.Fatal("allowed bare F11")
	}
}
