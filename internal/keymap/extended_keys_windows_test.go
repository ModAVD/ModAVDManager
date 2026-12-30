package keymap

import (
	"strings"
	"testing"

	"modavd/internal/errs"
)

func TestExtendedKeysWindow(t *testing.T) {
	r, ctx := keymapRoot(t), t.Context()
	receipt, _, _ := pairNext(t, r)
	base := []string{"keymap.v1"}
	full := []string{"keymap.v1", ExtendedKeysFeature}
	raw := sequenceExchangeJSON(strings.Replace(cursorSwipeTrigger, "KeyQ", "NumpadEnter", 1), `{"type":"hold","point":[0.3,0.5]}`)
	x, err := DecodeExchange(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, features := range [][2][]string{{base, full}, {full, base}} {
		receipt["execute"], receipt["edit"] = features[0], features[1]
		publishNext(t, r, receipt, loading)
		if _, err := Import(ctx, r, 1, 0, x); errs.CodeOf(err) != errs.NotReady {
			t.Fatalf("incomplete capabilities: %v", err)
		}
	}
	receipt["execute"], receipt["edit"] = full, full
	publishNext(t, r, receipt, loading)
	doc, err := Import(ctx, r, 1, 0, x)
	if err != nil {
		t.Fatal(err)
	}
	doc.ActiveProfileID, doc.Enabled = doc.Profiles[0].ID, true
	doc, err = Save(ctx, r, 1, doc.Revision, doc)
	if err != nil {
		t.Fatal(err)
	}
	receipt["execute"] = base
	publishNext(t, r, receipt, loading)
	if _, err := WindowSnapshot(ctx, r, 1, strings.NewReader(`{"session":"launch","guestEpoch":2}`)); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("legacy window: %v", err)
	}
	doc.Enabled = false
	off, err := Save(ctx, r, 1, doc.Revision, doc)
	if err != nil || off.ActiveProfileID != "" || off.Profiles[0].Bindings[0].Trigger.Code != "NumpadEnter" {
		t.Fatalf("downgrade: %+v %v", off, err)
	}
}
