package keymap

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/errs"
)

func TestCursorSwipeWindowAndRecovery(t *testing.T) {
	r, ctx := keymapRoot(t), t.Context()
	receipt, _, epoch := pairNext(t, r)
	base := []string{"keymap.v1"}
	full := []string{"keymap.v1", "swipeToCursor.v1"}
	x, err := DecodeExchange(strings.NewReader(sequenceExchangeJSON(cursorSwipeTrigger, cursorSwipe)))
	if err != nil {
		t.Fatal(err)
	}
	for _, features := range [][2][]string{{base, base}, {full, base}, {base, full}} {
		receipt["execute"], receipt["edit"] = features[0], features[1]
		publishNext(t, r, receipt, loading)
		if _, err := Import(ctx, r, 1, 0, x); errs.CodeOf(err) != errs.NotReady {
			t.Fatalf("import with incomplete capabilities: %v", err)
		}
	}
	receipt["execute"], receipt["edit"] = full, full
	publishNext(t, r, receipt, loading)
	doc, err := Import(ctx, r, 1, 0, x)
	if err != nil || doc.Enabled || doc.Revision != 1 {
		t.Fatalf("import: %+v, %v", doc, err)
	}
	id := doc.Profiles[0].ID
	doc.ActiveProfileID, doc.Enabled = id, true
	doc, err = Save(ctx, r, 1, doc.Revision, doc)
	if err != nil {
		t.Fatal(err)
	}
	if attach, err := CheckLaunch(r, 1, r.EmulatorExe()); attach || errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("passed a cursor swipe to Classic: %t, %v", attach, err)
	}
	load := func() (Document, error) {
		publishNext(t, r, receipt, loading)
		return WindowSnapshot(ctx, r, 1, strings.NewReader(`{"session":"launch","guestEpoch":2}`))
	}
	receipt["edit"] = base
	if got, err := load(); err != nil || !reflect.DeepEqual(got, doc) {
		t.Fatalf("execution-only snapshot: %+v, %v", got, err)
	}
	receipt["execute"] = base
	if _, err := load(); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("sent selection to an older window: %v", err)
	}
	doc.Enabled = false
	off, err := Save(ctx, r, 1, doc.Revision, doc)
	if err != nil || off.ActiveProfileID != "" || !reflect.DeepEqual(off.Profiles, doc.Profiles) {
		t.Fatalf("disable after downgrade: %+v, %v", off, err)
	}
	if got, err := load(); err != nil || !reflect.DeepEqual(got, off) {
		t.Fatalf("inactive swipe blocked reopening: %+v, %v", got, err)
	}
	exported, err := Export(off, id)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(exported)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeExchange(bytes.NewReader(data))
	if err != nil || !reflect.DeepEqual(got.Profiles[0].Bindings[0].Action, x.Profiles[0].Bindings[0].Action) {
		t.Fatalf("export changed the action: %+v, %v", got, err)
	}
	receipt["execute"], receipt["edit"] = full, full
	publishNext(t, r, receipt, loading)
	*epoch++
	off.Enabled, off.ActiveProfileID = true, id
	if _, err := Save(ctx, r, 1, off.Revision, off); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("re-enabled with a stale report: %v", err)
	}
}

func TestCursorSwipeReplacementAndMacroUpgrade(t *testing.T) {
	r, ctx := keymapRoot(t), t.Context()
	receipt, _, epoch := pairNext(t, r)
	full := []string{"keymap.v1", SwipeToCursorFeature, "keymap.v2", "macro.once.v2"}
	receipt["execute"], receipt["edit"] = full, full
	publishNext(t, r, receipt, loading)
	_, plain := fixture(t)
	before, err := Import(ctx, r, 1, 0, plain)
	if err != nil {
		t.Fatal(err)
	}
	id := before.Profiles[0].ID
	before.Enabled, before.ActiveProfileID = true, id
	before, err = Save(ctx, r, 1, before.Revision, before)
	if err != nil {
		t.Fatal(err)
	}
	x, err := DecodeExchange(strings.NewReader(sequenceExchangeJSON(cursorSwipeTrigger, cursorSwipe)))
	if err != nil {
		t.Fatal(err)
	}
	v1, err := Replace(ctx, r, 1, before.Revision, id, x)
	if err != nil || v1.Enabled || v1.ActiveProfileID != "" || v1.ReplacementBackup == nil || v1.ReplacementBackup.ActiveProfileID != id {
		t.Fatalf("replace: %+v, %v", v1, err)
	}
	v2, err := (WriteOptions{Upgrade: true}).Import(ctx, r, 1, v1.Revision, macroFile(t))
	if err != nil || v2.SchemaVersion != 2 || !reflect.DeepEqual(v2.Profiles, v1.Profiles) {
		t.Fatalf("upgrade lost the cursor swipe: %+v, %v", v2, err)
	}
	restored, err := RestoreV1(ctx, r, 1, v2.Revision)
	if err != nil || restored.ReplacementBackup == nil || restored.ReplacementBackup.ActiveProfileID != id {
		t.Fatalf("restored the wrong replacement: %+v, %v", restored, err)
	}
	*epoch++
	undo, err := UndoReplacement(ctx, r, 1, restored.Revision)
	if err != nil || !undo.Enabled || undo.ActiveProfileID != id || !reflect.DeepEqual(undo.Profiles, before.Profiles) {
		t.Fatalf("could not revert to an ordinary selection offline: %+v, %v", undo, err)
	}
}
