package keymap

import (
	"strings"
	"testing"
)

func TestWheelAim(t *testing.T) {
	const aim = `{"type":"aim","center":[0.5,0.5],"radius":0.2}`
	const wheel = `{"type":"button","device":"mouse","code":"MouseWheelUp","modifiers":["Control"]}`
	for _, tc := range []struct {
		trigger, action string
		valid           bool
	}{
		{cursorSwipeTrigger, aim, true},
		{cursorSwipeTrigger, strings.Replace(aim, "0.2", "0.51", 1), false},
		{cursorSwipeTrigger, strings.Replace(aim, "0.5", "0", 1), false},
		{wheel, aim, false},
		{wheel, `{"type":"hold","point":[0,1]}`, false},
		{wheel, cursorSwipe, true},
		{strings.Replace(wheel, "WheelUp", "WheelDown", 1), `{"type":"tap","point":[0,1],"durationMs":50}`, true},
		{strings.Replace(wheel, "mouse", "keyboard", 1), cursorSwipe, false},
	} {
		x, err := DecodeExchange(strings.NewReader(sequenceExchangeJSON(tc.trigger, tc.action)))
		if (err == nil) != tc.valid || err == nil && !x.Profiles[0].usesWheelAim() {
			t.Fatalf("%s %s: %v", tc.trigger, tc.action, err)
		}
	}
}

func TestRecordingMacro(t *testing.T) {
	lib, err := DecodeRecordings(strings.NewReader(recordingExample))
	if err != nil {
		t.Fatal(err)
	}
	x, err := RecordingMacro(lib)
	if err != nil {
		t.Fatal(err)
	}
	steps := x.Macros[0].OnPress
	if len(steps) != 7 || *steps[1].DurationMS != 1 || *steps[3].DurationMS != 79 || steps[4].Op != "touchMove" || steps[4].Point[0] != 1 || steps[5].Point != nil || *steps[6].Key != "BACK" {
		t.Fatal(steps)
	}
	events := lib.Recordings[0].Events
	*events[2].At = 20001
	*events[3].At = 20001
	if x, err = RecordingMacro(lib); err != nil || len(x.Macros[0].OnPress) != 8 {
		t.Fatal(x, err)
	}
	*events[3].At = 60001
	if _, err = RecordingMacro(lib); err == nil {
		t.Fatal("long recording was truncated")
	}
	*events[3].At = 20001
	*events[1].At = 0
	if _, err = RecordingMacro(lib); err == nil {
		t.Fatal("move at down time")
	}
}
