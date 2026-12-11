package keymap

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestGuestKeyExchange(t *testing.T) {
	triggers := `{"type":"button","device":"keyboard","code":"KeyF"}`
	const pulse = `{"type":"guestKey","key":"ESCAPE","mode":"pulse"}`
	for _, tc := range []struct {
		trigger, action string
		valid           bool
	}{
		{triggers, pulse, true},
		{triggers, strings.Replace(pulse, "pulse", "hold", 1), true},
		{triggers, strings.Replace(pulse, "ESCAPE", "BACK", 1), false},
		{triggers, strings.Replace(pulse, "pulse", "repeat", 1), false},
		{triggers, `{"type":"guestKey","key":"ESCAPE"}`, false},
		{triggers, `{"type":"guestKey","key":"ESCAPE","mode":"hold","point":[0,0]}`, false},
		{strings.Replace(triggers, `"KeyF"`, `"Escape"`, 1), pulse, false},
		{strings.Replace(triggers, `"KeyF"`, `"KeyF","modifiers":["Control"]`, 1), pulse, false},
		{`{"type":"button","device":"mouse","code":"MouseBack"}`, pulse, false},
		{triggers, `{"type":"systemKey","key":"ESCAPE"}`, false},
	} {
		_, err := DecodeExchange(strings.NewReader(sequenceExchangeJSON(tc.trigger, tc.action)))
		if (err == nil) != tc.valid {
			t.Fatalf("trigger=%s action=%s err=%v", tc.trigger, tc.action, err)
		}
	}
}

func TestGuestKeyStoreRejectsUnsupportedWritesAndAllowsRecovery(t *testing.T) {
	r := keymapRoot(t)
	ctx := t.Context()
	_, base := fixture(t)
	doc, err := Import(ctx, r, 1, 0, base)
	if err != nil {
		t.Fatal(err)
	}
	doc.ActiveProfileID = doc.Profiles[0].ID
	doc.Enabled = true
	doc, err = Save(ctx, r, 1, doc.Revision, doc)
	if err != nil {
		t.Fatal(err)
	}
	advanced := base.Profiles[0]
	advanced.ID = "escape"
	advanced.Name = "Escape"
	advanced.Bindings = []Binding{{ID: "pulse", Trigger: Trigger{Type: "button", Device: "keyboard", Code: "KeyF"}, Action: Action{Type: "guestKey", Key: "ESCAPE", Mode: "pulse"}}}
	ex := Exchange{Format: ExchangeFormat, SchemaVersion: SchemaVersion, Profiles: []Profile{advanced}}
	expectUnchanged := func(f func() (Document, error)) {
		t.Helper()
		path := Path(r, 1)
		before, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = f(); e == nil {
			t.Fatal("unsupported write succeeded")
		}
		after, e := os.ReadFile(path)
		if e != nil || !bytes.Equal(before, after) {
			t.Fatalf("failed write changed the active document: %v", e)
		}
	}
	expectUnchanged(func() (Document, error) { return Import(ctx, r, 1, doc.Revision, ex) })
	expectUnchanged(func() (Document, error) { return Replace(ctx, r, 1, doc.Revision, doc.ActiveProfileID, ex) })

	// Model a document saved by a capable installation before the SDK changes.
	doc.Profiles = append(doc.Profiles, advanced)
	doc.ActiveProfileID = advanced.ID
	if err = write(ctx, Path(r, 1), doc); err != nil {
		t.Fatal(err)
	}
	expectUnchanged(func() (Document, error) { return Save(ctx, r, 1, doc.Revision, doc) })
	doc.ActiveProfileID = doc.Profiles[0].ID
	saved, err := Save(ctx, r, 1, doc.Revision, doc)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Enabled || len(saved.Profiles) != 2 || saved.ActiveProfileID != doc.ActiveProfileID {
		t.Fatalf("recovery damaged a profile: %+v", saved)
	}
	whole, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	backed, err := DecodeDocument(bytes.NewReader(whole))
	if err != nil || !documentRequiresGuestKey(backed) {
		t.Fatalf("backup lost Escape: %v", err)
	}
	// A baseline-only document can be saved for an actual Manager downgrade.
	saved.Profiles = slices.Clone(saved.Profiles[:1])
	saved, err = Save(ctx, r, 1, saved.Revision, saved)
	if err != nil || documentRequiresGuestKey(saved) {
		t.Fatalf("legacy recovery failed: %v", err)
	}
}
