package keymap

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestViewportTurned(t *testing.T) {
	for _, tc := range []struct{ width, height, wide, tall int }{
		{720, 1280, 90, 0}, {1280, 720, 0, 270}, {1280, 720, 180, 90}, {720, 1280, 270, 180},
	} {
		wide, tall := Viewport{0, tc.width, tc.height, tc.wide}, Viewport{0, tc.width, tc.height, tc.tall}
		for _, v := range []Viewport{wide, tall} {
			if got := v.turned(true); got != tall {
				t.Errorf("%v on a tall canvas: %v", v, got)
			}
			if got := v.turned(false); got != wide {
				t.Errorf("%v on a wide canvas: %v", v, got)
			}
		}
	}
	if v := (Viewport{0, 900, 900, 0}); v.turned(true) != v {
		t.Error("a square was turned")
	}
}

func TestTurnCanvas(t *testing.T) {
	r, ctx := keymapRoot(t), context.Background()
	if changed, err := TurnCanvas(ctx, r, 1, true); changed || err != nil {
		t.Fatal("nothing to turn:", changed, err)
	}
	// a macro needs an open window for any other change
	view := `"viewport":{"displayId":0,"width":720,"height":1280,"rotation":90}`
	doc := `{"schemaVersion":2,"revision":4,"activeProfileId":"p","enabled":true,"showHints":true,"hintOpacity":0.5,
"profiles":[{"id":"p","name":"p",` + view + `,"bindings":[{"id":"b","trigger":{"type":"button","device":"keyboard","code":"KeyX"},"action":{"type":"macroRef","macroId":"m"}}]}],
"macros":[{"id":"m","name":"m",` + view + `,"mode":"once","reentry":"ignore","onPress":[{"op":"touchDown","slot":0,"point":[0.25,0.75]},{"op":"wait","durationMs":50},{"op":"touchUp","slot":0}]}]}`
	if err := os.WriteFile(Path(r, 1), []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	lib, err := DecodeRecordings(strings.NewReader(recordingExample))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = SaveRecordings(ctx, r, 1, 0, lib); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if changed, err := TurnCanvas(ctx, r, 1, true); changed != want || err != nil {
			t.Fatalf("changed %t, %v, want %t", changed, err, want)
		}
	}
	got, err := Load(r, 1)
	if err != nil {
		t.Fatal(err)
	}
	p := got.Profiles[0]
	if got.Revision != 5 || !got.Enabled || got.ActiveProfileID != "p" || p.Viewport != (Viewport{0, 720, 1280, 0}) || got.Macros[0].Viewport != p.Viewport {
		t.Fatalf("%+v", got)
	}
	if rec, err := LoadRecordings(r, 1); err != nil || rec.Revision != 2 || rec.Recordings[0].Viewport.Rotation != 270 {
		t.Fatalf("%+v %v", rec, err)
	}
}
