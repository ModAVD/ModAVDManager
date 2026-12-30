package keymap

import (
	"strings"
	"testing"

	"modavd/internal/errs"
)

const (
	cursorSwipeTrigger = `{"type":"button","device":"keyboard","code":"KeyQ"}`
	cursorSwipe        = `{"type":"swipeToCursor","from":[0,1],"durationMs":10000}`
)

func TestCursorSwipeValidation(t *testing.T) {
	for _, tc := range []struct {
		trigger, action string
		ok              bool
	}{
		{cursorSwipeTrigger, cursorSwipe, true},
		{`{"type":"button","device":"keyboard","code":"KeyQ","modifiers":["Shift"]}`, cursorSwipe, true},
		{`{"type":"button","device":"mouse","code":"MouseRight","modifiers":["Alt"]}`, cursorSwipe, true},
		{`{"type":"button","device":"mouse","code":"MouseBack"}`, cursorSwipe, true},
		{`{"type":"modifier","key":"Shift","mode":"isolatedTap"}`, cursorSwipe, false},
		{`{"type":"directional","up":"KeyW","down":"KeyS","left":"KeyA","right":"KeyD"}`, cursorSwipe, false},
		{cursorSwipeTrigger, `{"type":"swipeToCursor","durationMs":60}`, false},
		{cursorSwipeTrigger, `{"type":"swipeToCursor","from":[0,0]}`, false},
		{cursorSwipeTrigger, strings.Replace(cursorSwipe, "[0,1]", "[0,1.01]", 1), false},
		{cursorSwipeTrigger, strings.Replace(cursorSwipe, "10000", "10001", 1), false},
		{cursorSwipeTrigger, strings.Replace(cursorSwipe, "10000", "0", 1), false},
		{cursorSwipeTrigger, strings.Replace(cursorSwipe, `"from"`, `"to":[1,0],"from"`, 1), false},
		{cursorSwipeTrigger, strings.Replace(cursorSwipe, `"from"`, `"to":[],"from"`, 1), false},
		{cursorSwipeTrigger, strings.Replace(cursorSwipe, "swipeToCursor", "swipe", 1), false},
		{cursorSwipeTrigger, `{"type":"swipe","from":[0,0],"to":[1,1],"durationMs":1}`, true},
	} {
		_, err := DecodeExchange(strings.NewReader(sequenceExchangeJSON(tc.trigger, tc.action)))
		if tc.ok && err != nil || !tc.ok && errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("trigger=%s action=%s err=%v", tc.trigger, tc.action, err)
		}
	}
}
