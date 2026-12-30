package keymap

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

const recordingExample = `{"format":"modavd-record","schemaVersion":1,"revision":0,"recordings":[{
"id":"first","name":"test","viewport":{"displayId":0,"width":1280,"height":720,"rotation":0},
"playback":{"speed":2,"loopMode":"count","loopCount":3,"loopIntervalMs":500},
"events":[{"atMs":0,"op":"touchDown","slot":0,"point":[0,1]},
{"atMs":1,"op":"touchMove","slot":0,"point":[0.5,0.4]},
{"atMs":80,"op":"touchUp","slot":0,"point":[1,1]},
{"atMs":80,"op":"systemKey","key":"BACK"}]}]}`

func TestRecordingLibrary(t *testing.T) {
	r := keymapRoot(t)
	doc, err := DecodeRecordings(strings.NewReader(recordingExample))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err = SaveRecordings(ctx, r, 1, 0, doc); err != nil {
		t.Fatal(err)
	}
	if _, err = SaveRecordings(ctx, r, 1, 0, doc); err == nil {
		t.Fatal("stale save")
	}
	got, err := LoadRecordings(r, 1)
	if err != nil || got.Revision != 1 || len(got.Recordings) != 1 || len(got.Recordings[0].Events) != 4 {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(Path(r, 1)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("touched profile", err)
	}
	empty, err := LoadRecordings(r, 2)
	if err != nil || len(empty.Recordings) != 0 {
		t.Fatal("instance leak", err)
	}
	got.Recordings[0].Events[0].Op = "touchUp"
	if _, err := SaveRecordings(ctx, r, 1, 1, got); err == nil {
		t.Fatal("invalid save")
	}
	if data, err := LoadRecordings(r, 1); err != nil || data.Revision != 1 {
		t.Fatal(data, err)
	}
}

func TestRejectInvalidRecording(t *testing.T) {
	for _, tc := range [][2]string{
		{"touchDown", "touchMove"}, {"touchMove", "touchDown"}, {"touchUp", "touchMove"},
		{"BACK", "ESCAPE"}, {`"key":"BACK"`, `"key":"BACK","text":"x"`},
		{`"slot":0`, `"slot":8`}, {`"atMs":0,`, ""}, {`"atMs":80`, `"atMs":0`},
		{"[0,1]", "[0,1.1]"}, {`"speed":2`, `"speed":0`}, {`"loopCount":3`, `"loopCount":3,"loopDurationMs":1`},
	} {
		if _, err := DecodeRecordings(strings.NewReader(strings.Replace(recordingExample, tc[0], tc[1], 1))); err == nil {
			t.Error(tc)
		}
	}
}

func TestRecordingRevisionAndFrameOrder(t *testing.T) {
	if _, err := DecodeRecordings(strings.NewReader(strings.Replace(recordingExample, `"revision":0,`, "", 1))); err == nil {
		t.Fatal("missing revision treated as zero")
	}
	lib, err := DecodeRecordings(strings.NewReader(recordingExample))
	if err != nil {
		t.Fatal(err)
	}
	touch := func(op string, slot, at int) RecordedEvent {
		return RecordedEvent{Op: op, Slot: &slot, At: &at, Point: []float64{0.2, 0.4}}
	}
	events := []RecordedEvent{touch("touchDown", 0, 0), touch("touchDown", 1, 20), touch("touchUp", 0, 20), touch("touchUp", 1, 40)}
	lib.Recordings[0].Events = events
	if err = lib.validate(); err != nil {
		t.Fatal(err)
	}
	if _, err = RecordingMacro(lib); err == nil {
		t.Fatal("second press would be reordered after first lift")
	}
	events[1], events[2] = events[2], events[1]
	if _, err = RecordingMacro(lib); err != nil {
		t.Fatal(err)
	}
}
