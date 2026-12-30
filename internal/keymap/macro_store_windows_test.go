package keymap

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/errs"
)

func TestMacroMigrationAndRollback(t *testing.T) {
	r := keymapRoot(t)
	receipt, _, epoch := pairNext(t, r)
	ctx := t.Context()
	_, basic := fixture(t)
	one, err := Import(ctx, r, 1, 0, basic)
	if err != nil {
		t.Fatal(err)
	}
	original, err := Replace(ctx, r, 1, one.Revision, one.Profiles[0].ID, basic)
	if err != nil {
		t.Fatal(err)
	}
	x := macroFile(t)
	upgrade := WriteOptions{Upgrade: true}
	if _, err := Import(ctx, r, 1, 2, x); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("silent upgrade: %v", err)
	}
	publishNext(t, r, receipt, loading)
	if _, err := upgrade.Import(ctx, r, 1, 2, x); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("v1-only window: %v", err)
	}
	receipt["execute"] = []string{"keymap.v1", "keymap.v2", "macro.once.v2"}
	publishNext(t, r, receipt, loading)
	if _, err := upgrade.Import(ctx, r, 1, 2, x); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("execute-only window: %v", err)
	}
	receipt["edit"] = receipt["execute"]
	publishNext(t, r, receipt, loading)
	path := Path(r, 1)
	backup := migrationPath(path, 1, 2)
	if err := os.WriteFile(backup, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := upgrade.Import(ctx, r, 1, 2, x); err == nil {
		t.Fatal("overwrote backup")
	}
	if b, err := os.ReadFile(backup); err != nil || !bytes.Equal(b, []byte("previous")) {
		t.Fatal("existing backup changed")
	}
	if got, err := Load(r, 1); err != nil || !reflect.DeepEqual(got, original) {
		t.Fatalf("changed after error: %v", err)
	}
	if err := os.Remove(backup); err != nil {
		t.Fatal(err)
	}
	doc, err := upgrade.Import(ctx, r, 1, 2, x)
	if err != nil || doc.Revision != 3 || doc.Enabled || len(doc.Macros) != 1 || *doc.V1BackupRevision != 2 ||
		doc.Macros[0].ID == x.Macros[0].ID || !reflect.DeepEqual(doc.Profiles, original.Profiles) {
		t.Fatalf("upgrade: %+v %v", doc, err)
	}
	if legacy, err := CheckNextLaunch(r, 1); err != nil || legacy {
		t.Fatalf("v2 exposed to legacy: %v", err)
	}
	if _, err := RestoreV1(ctx, r, 1, 2); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("stale restore: %v", err)
	}
	x.Format, x.Profiles = ExchangeFormat, []Profile{macroProfile(x.Macros[0])}
	doc, err = Import(ctx, r, 1, 3, x)
	if err != nil || len(doc.Macros) != 2 || doc.Macros[1].Name == doc.Macros[0].Name {
		t.Fatalf("merge: %+v %v", doc, err)
	}
	copy := doc.Profiles[1]
	for _, b := range copy.Bindings {
		if b.Action.MacroID != doc.Macros[1].ID {
			t.Fatal("reference escaped copy")
		}
	}
	exported, err := Export(doc, copy.ID)
	if err != nil || len(exported.Macros) != 1 || exported.Macros[0].ID != doc.Macros[1].ID {
		t.Fatal("wrong dependency closure")
	}
	plain, err := Export(doc, doc.Profiles[0].ID)
	if err != nil || plain.SchemaVersion != 1 || plain.Macros != nil {
		t.Fatal("v1 export acquired macros")
	}
	doc.Enabled, doc.ActiveProfileID = true, copy.ID
	doc, err = Save(ctx, r, 1, 4, doc)
	if err != nil {
		t.Fatal(err)
	}
	(*epoch)++
	doc.Enabled = false
	doc, err = Save(ctx, r, 1, 5, doc)
	if err != nil || doc.Enabled {
		t.Fatalf("offline disable: %v", err)
	}
	doc.Enabled = true
	if _, err := Save(ctx, r, 1, 6, doc); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("stale activation: %v", err)
	}
	restore, err := RestoreV1(ctx, r, 1, 6)
	if err != nil || restore.Revision != 7 || restore.SchemaVersion != 1 || restore.Macros != nil || restore.ReplacementBackup == nil {
		t.Fatalf("restore: %+v %v", restore, err)
	}
	if saved, err := read(migrationPath(path, 2, 6)); err != nil || len(saved.Macros) != 2 || saved.Revision != 6 {
		t.Fatalf("no pre-restore copy: %v", err)
	}
	if _, err := UndoReplacement(ctx, r, 1, 7); err != nil {
		t.Fatalf("replacement history lost: %v", err)
	}
}

func TestRestoreV1WithGuestKey(t *testing.T) {
	ctx := t.Context()
	r := keymapRoot(t)
	receipt, _, epoch := pairNext(t, r)
	receipt["execute"] = []string{"keymap.v1", guestKeyV1, "keymap.v2", "macro.once.v2"}
	receipt["edit"] = receipt["execute"]
	publishNext(t, r, receipt, loading)
	v1 := escapeDocument()
	path := Path(r, 1)
	if err := write(ctx, path, v1); err != nil {
		t.Fatal(err)
	}
	v2, err := (WriteOptions{Upgrade: true}).Import(ctx, r, 1, v1.Revision, macroFile(t))
	if err != nil {
		t.Fatal(err)
	}
	(*epoch)++
	if _, err := RestoreV1(ctx, r, 1, v2.Revision); errs.CodeOf(err) != errs.NotReady ||
		errs.DetailsOf(err)[errs.Reason] != "restore_requires_disable" {
		t.Fatalf("missing explicit recovery option: %v", err)
	}
	if _, err := RestoreV1Disabled(ctx, r, 1, v1.Revision); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("accepted an outdated revision: %v", err)
	}
	if got, err := Load(r, 1); err != nil || !reflect.DeepEqual(got, v2) {
		t.Fatalf("failed restore changed v2: %+v, %v", got, err)
	}
	restored, err := RestoreV1Disabled(ctx, r, 1, v2.Revision)
	if err != nil || restored.Revision != v2.Revision+1 || restored.Enabled || restored.ActiveProfileID != "" ||
		!reflect.DeepEqual(restored.Profiles, v1.Profiles) {
		t.Fatalf("offline restore of a previously active Escape profile: %+v, %v", restored, err)
	}
	for _, want := range []Document{v1, v2} {
		if got, err := read(migrationPath(path, want.SchemaVersion, want.Revision)); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("backup v%d: %+v, %v", want.SchemaVersion, got, err)
		}
	}
	restored.Enabled, restored.ActiveProfileID = true, v1.ActiveProfileID
	if _, err := Save(ctx, r, 1, restored.Revision, restored); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("re-enabled Escape without a live window: %v", err)
	}
	(*epoch)--
	restored, err = Save(ctx, r, 1, restored.Revision, restored)
	if err != nil {
		t.Fatal(err)
	}
	v2, err = (WriteOptions{Upgrade: true}).Import(ctx, r, 1, restored.Revision, macroFile(t))
	if err != nil {
		t.Fatal(err)
	}
	online, err := RestoreV1(ctx, r, 1, v2.Revision)
	restored.Revision = v2.Revision + 1
	if err != nil || !reflect.DeepEqual(online, restored) {
		t.Fatalf("online restore changed selection: %+v, %v", online, err)
	}
}

func TestDisabledRestoreKeepsReplacementUndoInactive(t *testing.T) {
	ctx := t.Context()
	r := keymapRoot(t)
	receipt, _, epoch := pairNext(t, r)
	receipt["execute"] = []string{"keymap.v1", guestKeyV1, "keymap.v2", "macro.once.v2"}
	receipt["edit"] = receipt["execute"]
	publishNext(t, r, receipt, loading)
	v1 := revisionWithClearedSelection(true)
	if err := write(ctx, Path(r, 1), v1); err != nil {
		t.Fatal(err)
	}
	draft := emptyDocument()
	draft.Revision, draft.SchemaVersion, draft.Macros = v1.Revision, MacroVersion, []Macro{}
	v2, err := (WriteOptions{Upgrade: true}).Save(ctx, r, 1, v1.Revision, draft)
	if err != nil {
		t.Fatal(err)
	}
	(*epoch)++
	doc, err := RestoreV1Disabled(ctx, r, 1, v2.Revision)
	if err != nil || !reflect.DeepEqual(doc.Profiles, v1.Profiles) {
		t.Fatalf("lost the replaced profile: %+v, %v", doc, err)
	}
	(*epoch)--
	undo, err := UndoReplacement(ctx, r, 1, doc.Revision)
	if err != nil || undo.Enabled || undo.ActiveProfileID != "" || len(undo.Profiles) != 1 || !reflect.DeepEqual(undo.Profiles[0], v1.ReplacementBackup.Profile) {
		t.Fatalf("undo after disabled restore: %+v, %v", undo, err)
	}
}

func TestReplaceWithMacrosOnlyUndoesNewDefinitions(t *testing.T) {
	r := keymapRoot(t)
	receipt, _, _ := pairNext(t, r)
	receipt["execute"] = []string{"keymap.v1", "keymap.v2", "macro.once.v2"}
	receipt["edit"] = receipt["execute"]
	publishNext(t, r, receipt, loading)
	x := macroFile(t)
	x.Format, x.Profiles = ExchangeFormat, []Profile{macroProfile(x.Macros[0])}
	before, err := (WriteOptions{Upgrade: true}).Import(t.Context(), r, 1, 0, x)
	if err != nil {
		t.Fatal(err)
	}
	after, err := Replace(t.Context(), r, 1, 1, before.Profiles[0].ID, x)
	if err != nil || len(after.Macros) != 2 || after.Profiles[0].Bindings[0].Action.MacroID == before.Macros[0].ID {
		t.Fatalf("replace: %+v %v", after, err)
	}
	undo, err := UndoReplacement(t.Context(), r, 1, 2)
	if err != nil || !reflect.DeepEqual(undo.Macros, before.Macros) || !reflect.DeepEqual(undo.Profiles, before.Profiles) {
		t.Fatalf("undo: %+v %v", undo, err)
	}
}

func TestPressReleaseRequiresPairedEditorAndExecutor(t *testing.T) {
	r := keymapRoot(t)
	receipt, _, _ := pairNext(t, r)
	base := []string{"keymap.v1", "keymap.v2", "macro.once.v2"}
	full := append(base, PressReleaseFeature)
	x := readMacroFile(t, "press-release")
	upgrade := WriteOptions{Upgrade: true}
	for _, features := range [][2][]string{{base, base}, {full, base}, {base, full}} {
		receipt["execute"], receipt["edit"] = features[0], features[1]
		publishNext(t, r, receipt, loading)
		if _, err := upgrade.Import(t.Context(), r, 1, 0, x); errs.CodeOf(err) != errs.NotReady {
			t.Fatalf("accepted incomplete feature declaration: %v", err)
		}
	}
	receipt["execute"], receipt["edit"] = full, full
	publishNext(t, r, receipt, loading)
	doc, err := upgrade.Import(t.Context(), r, 1, 0, x)
	if err != nil || doc.Revision != 1 || doc.Enabled {
		t.Fatalf("upgrade: %v", err)
	}
	receipt["edit"] = base
	load := func() (Document, error) {
		publishNext(t, r, receipt, loading)
		return WindowSnapshot(t.Context(), r, 1, strings.NewReader(`{"session":"launch","guestEpoch":2}`))
	}
	if got, err := load(); err != nil || !reflect.DeepEqual(got, doc) {
		t.Fatalf("execution-only window: %v", err)
	}
	receipt["execute"] = base
	if _, err := load(); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("snapshot sent to incompatible window: %v", err)
	}
}

func TestSnapshotChecksOnlySelectedMacroControls(t *testing.T) {
	r := keymapRoot(t)
	receipt, _, _ := pairNext(t, r)
	base := []string{"keymap.v1", "keymap.v2", "macro.once.v2"}
	full := append(base, MacroControlsFeature)
	receipt["execute"], receipt["edit"] = full, full
	publishNext(t, r, receipt, loading)
	x := macroFile(t)
	macro := x.Macros[0]
	profile := macroProfile(macro)
	profile.Bindings[0].Trigger = Trigger{Type: "modifier", Key: "Shift", Mode: "isolatedTap"}
	plain := Profile{ID: "plain", Name: "Plain", Viewport: profile.Viewport, Bindings: []Binding{}}
	loop := macro
	loop.ID, loop.Name, loop.Mode, loop.LoopIntervalMS = "loop", "Loop", "toggleLoop", new(100)
	doc := Document{SchemaVersion: 2, Profiles: []Profile{plain, profile}, Macros: []Macro{macro, loop}, ActiveProfileID: plain.ID, Enabled: true}
	got, err := (WriteOptions{Upgrade: true}).Save(t.Context(), r, 1, 0, doc)
	if err != nil {
		t.Fatal(err)
	}
	receipt["execute"], receipt["edit"] = base, base
	publishNext(t, r, receipt, loading)
	loaded, err := WindowSnapshot(t.Context(), r, 1, strings.NewReader(`{"session":"launch","guestEpoch":2}`))
	if err != nil || !reflect.DeepEqual(loaded, got) {
		t.Fatal(err, loaded)
	}
	got.ActiveProfileID = profile.ID
	if _, err = Save(t.Context(), r, 1, got.Revision, got); errs.CodeOf(err) != errs.NotReady {
		t.Fatal("old window enabled modifier", err)
	}
	if got.supportsSelectedControls(profile) {
		t.Fatal("modifier accepted")
	}
	profile.Bindings[0].Trigger = Trigger{Type: "button", Device: "keyboard", Code: "KeyH"}
	if !got.supportsSelectedControls(profile) {
		t.Fatal("ordinary macro blocked")
	}
	profile.Bindings[0].Action.MacroID = loop.ID
	if got.supportsSelectedControls(profile) {
		t.Fatal("loop accepted")
	}
}
