package keymap

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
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

func escapeDocument() Document {
	doc := emptyDocument()
	doc.Enabled, doc.ActiveProfileID, doc.Revision = true, "escape", 1
	doc.Profiles = []Profile{{
		ID: "escape", Name: "Escape", Viewport: Viewport{Width: 640, Height: 480},
		Bindings: []Binding{{
			ID: "pulse", Trigger: Trigger{Type: "button", Device: "keyboard", Code: "KeyF"},
			Action: Action{Type: "guestKey", Key: "ESCAPE", Mode: "pulse"},
		}},
	}}
	return doc
}

func TestGuestKeyDisableAfterDowngrade(t *testing.T) {
	r := keymapRoot(t)
	ctx := t.Context()
	path := Path(r, 1)
	before := escapeDocument()
	data, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	// The old file may spell out empty modifiers that the API omits on GET.
	data = bytes.Replace(data, []byte(`"code":"KeyF"`), []byte(`"code":"KeyF","modifiers":[]`), 1)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Document){
		func(d *Document) { d.Profiles[0].Bindings[0].Action.Mode = "hold" },
		func(d *Document) { d.Profiles[0].Bindings[0].Trigger.Code = "KeyG" },
		func(d *Document) {
			duplicate := d.Profiles[0]
			duplicate.ID, duplicate.Name = "duplicate", "Duplicate"
			d.Profiles = append(d.Profiles, duplicate)
		},
	} {
		draft := escapeDocument()
		draft.Enabled = false
		mutate(&draft)
		if _, err := Save(ctx, r, 1, before.Revision, draft); errs.CodeOf(err) != errs.NotReady {
			t.Fatalf("disabling with an unsupported change: %v", err)
		}
		if got, err := Load(r, 1); err != nil || !reflect.DeepEqual(got, before) {
			t.Fatalf("failed recovery changed document: %+v %v", got, err)
		}
	}
	draft := escapeDocument()
	draft.Enabled = false // The manager's Disabled option retains the selected ID.
	saved, err := Save(ctx, r, 1, before.Revision, draft)
	if err != nil || saved.Enabled || saved.ActiveProfileID != "" || saved.Revision != before.Revision+1 ||
		!reflect.DeepEqual(saved.Profiles, before.Profiles) {
		t.Fatalf("disable the only profile: %+v %v", saved, err)
	}
	if attach, err := CheckLaunch(r, 1, r.EmulatorExe()); err != nil || !attach {
		t.Fatalf("launch after disabling: attach=%t err=%v", attach, err)
	}
	saved.Enabled, saved.ActiveProfileID = true, before.ActiveProfileID
	if _, err := Save(ctx, r, 1, saved.Revision, saved); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("re-enabled unsupported guest key: %v", err)
	}
}

func TestGuestKeyReplaceAfterDowngrade(t *testing.T) {
	r := keymapRoot(t)
	ctx := t.Context()
	before := escapeDocument()
	if err := write(ctx, Path(r, 1), before); err != nil {
		t.Fatal(err)
	}
	_, base := fixture(t)
	saved, err := Replace(ctx, r, 1, before.Revision, before.ActiveProfileID, base)
	if err != nil || saved.Enabled || saved.ReplacementBackup == nil ||
		!reflect.DeepEqual(saved.ReplacementBackup.Profile, before.Profiles[0]) {
		t.Fatalf("compatible replacement must preserve the original: %+v %v", saved, err)
	}
	if _, err := UndoReplacement(ctx, r, 1, saved.Revision); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("restored an enabled unsupported profile: %v", err)
	}
	if got, err := Load(r, 1); err != nil || !reflect.DeepEqual(got, saved) {
		t.Fatalf("failed undo changed the replacement or its backup: %+v %v", got, err)
	}
}

func TestGuestKeyWriteNeedsBothCapabilitiesAndTarget(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*Capabilities)
	}{
		{"both", nil},
		{"no protocol", func(c *Capabilities) { c.Protocol = 0 }},
		{"no key", func(c *Capabilities) { c.GuestKeys = nil }},
		{"another key", func(c *Capabilities) { c.GuestKeys = []string{"HOME"} }},
		{"execute only", func(c *Capabilities) { c.Edit = []string{} }},
		{"edit only", func(c *Capabilities) { c.Execute = []string{} }},
		{"edit case", func(c *Capabilities) { c.Edit = []string{"guestKey.V1"} }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			caps := escapeCapabilities()
			if tt.mutate != nil {
				tt.mutate(&caps)
			}
			draft := escapeDocument()
			draft.Enabled = false
			err := caps.checkFeatureWrite(emptyDocument(), &draft, engine.Classic)
			if tt.mutate == nil {
				if err != nil || draft.ActiveProfileID != "escape" {
					t.Fatalf("supported write: %+v %v", draft, err)
				}
			} else if errs.CodeOf(err) != errs.NotReady {
				t.Fatalf("unsupported new profile: %v", err)
			}
		})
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
	advanced := escapeDocument().Profiles[0]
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
	if err != nil || !documentRequiresWindowFeature(backed) {
		t.Fatalf("backup lost Escape: %v", err)
	}
	// A baseline-only document can be saved for an actual Manager downgrade.
	saved.Profiles = slices.Clone(saved.Profiles[:1])
	saved, err = Save(ctx, r, 1, saved.Revision, saved)
	if err != nil || documentRequiresWindowFeature(saved) {
		t.Fatalf("legacy recovery failed: %v", err)
	}
}
