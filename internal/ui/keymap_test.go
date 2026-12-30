//go:build windows

package ui

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/keymap"
)

func keymapHarness(t *testing.T, next bool) *harness {
	t.Helper()
	h := newHarness(t, nil)
	if err := os.MkdirAll(avd.Dir(h.s.root, 1), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{avd.ConfigPath(h.s.root, 1), avd.IniPath(h.s.root, 1)} {
		if err := os.WriteFile(path, []byte("avd.ini.encoding=UTF-8\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if next {
		if err := os.WriteFile(h.s.root.MetadataPath(), []byte(`{"instances":{"1":{"engine":"next"}}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func TestKeymapBackupMacros(t *testing.T) {
	h := keymapHarness(t, true)
	const base = "/api/instances/1/keymap"
	const backups = base + "/macro-backups"
	var revisions []int64
	expect(t, h.do("GET", backups, nil), 200, &revisions)
	if revisions == nil || len(revisions) != 0 {
		t.Fatalf("empty list: %v", revisions)
	}
	data, err := os.ReadFile("../keymap/testdata/two-fingers.modavd-macro.json")
	if err != nil {
		t.Fatal(err)
	}
	var source keymap.Exchange
	expect(t, h.do("POST", "/api/keymap/native-preview", data), 200, &source)
	path := keymap.Path(h.s.root, 1)
	v1 := keymap.Document{SchemaVersion: 1, Profiles: []keymap.Profile{}, Revision: 3}
	v2 := keymap.Document{SchemaVersion: 2, Profiles: []keymap.Profile{}, Revision: 5, Macros: source.Macros, V1BackupRevision: &v1.Revision}
	for name, value := range map[string]keymap.Document{path: v2, path + ".v1-r3.json": v1} {
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var restored, after keymap.Document
	expect(t, h.do("POST", base+"/restore-v1?revision=5", nil), 200, &restored)
	expect(t, h.do("GET", backups, nil), 200, &revisions)
	if !slices.Equal(revisions, []int64{5}) {
		t.Fatalf("wrong backup: %v", revisions)
	}
	var got keymap.Exchange
	expect(t, h.do("GET", backups+"/5", nil), 200, &got)
	if !reflect.DeepEqual(got, source) {
		t.Fatalf("wrong library: %+v", got)
	}
	expectError(t, h.do("GET", backups+"/05", nil), 400, errs.InvalidArgument)
	expectError(t, h.do("GET", backups+"/6", nil), 422, errs.NotReady)
	expect(t, h.do("GET", base, nil), 200, &after)
	if !reflect.DeepEqual(restored, after) || after.SchemaVersion != 1 {
		t.Fatalf("reading backups modified the current document: %+v", after)
	}
}

func TestKeymapProfileRoundTrip(t *testing.T) {
	h := keymapHarness(t, false)
	const route = "/api/instances/1/keymap"
	data, err := os.ReadFile("../keymap/testdata/example.modavd-keymap.json")
	if err != nil {
		t.Fatal(err)
	}
	var preview keymap.Exchange
	expect(t, h.do("POST", "/api/keymap/native-preview", data), 200, &preview)
	if len(preview.Profiles) != 1 || len(preview.Profiles[0].Bindings) != 7 {
		t.Fatalf("missing native preview: %+v", preview)
	}
	expectError(t, h.do("POST", "/api/keymap/native-preview", []byte(`{"format":"modavd-keymap","schemaVersion":2}`)), 400, errs.InvalidArgument)
	var macro keymap.VendorPreview
	expect(t, h.do("POST", "/api/keymap/ldplayer-macro-preview", "key-down f\nonup\nkey-up f"), 200, &macro)
	if len(macro.Rows) != 1 || len(macro.Rows[0].MacroTimeline) != 2 || macro.Candidate != nil || macro.DraftHash != "" {
		t.Fatalf("unexpected pasted macro: %+v", macro)
	}
	expectError(t, h.do("POST", "/api/keymap/ldplayer-macro-preview", ""), 400, errs.InvalidArgument)
	if _, err := os.Stat(keymap.Path(h.s.root, 1)); !os.IsNotExist(err) {
		t.Fatalf("preview wrote an instance: %v", err)
	}
	var doc keymap.Document
	expect(t, h.do("POST", route+"/import?revision=0", data), 200, &doc)
	if doc.Revision != 1 || len(doc.Profiles) != 1 || doc.Enabled {
		t.Fatalf("import: %+v", doc)
	}
	expectError(t, h.do("POST", route+"/import?revision=0", data), 409, errs.Busy)
	doc.Enabled, doc.ActiveProfileID = true, doc.Profiles[0].ID
	expect(t, h.do("PUT", route+"?revision=1", doc), 200, nil)
	expect(t, h.do("GET", route, nil), 200, &doc)
	if !doc.Enabled || doc.Revision != 2 || doc.ActiveProfileID != doc.Profiles[0].ID {
		t.Fatalf("saved: %+v", doc)
	}
	var e keymap.Exchange
	expect(t, h.do("GET", route+"/export?profile="+doc.ActiveProfileID, nil), 200, &e)
	if len(e.Profiles) != 1 || e.Profiles[0].Name != doc.Profiles[0].Name || e.Format != keymap.ExchangeFormat {
		t.Fatalf("export: %+v", e)
	}
	// The offline editor sends a complete draft through the existing write endpoint.
	original := doc.Profiles[0]
	duplicate := original
	duplicate.ID, duplicate.Name = "cabinet-copy", "Custom cabinet"
	duplicate.Bindings = slices.Clone(original.Bindings)
	for i := range duplicate.Bindings {
		duplicate.Bindings[i].ID = "copy-" + duplicate.Bindings[i].ID
	}
	draft := doc
	draft.Profiles = []keymap.Profile{
		duplicate,
		{
			ID: "portrait", Name: "Portrait draft",
			Viewport: keymap.Viewport{DisplayID: 0, Width: 720, Height: 1280, Rotation: 270},
			Bindings: []keymap.Binding{},
		},
	}
	draft.ActiveProfileID, draft.Enabled = duplicate.ID, false
	var committed keymap.Document
	expect(t, h.do("PUT", route+"?revision=2", draft), 200, &committed)
	if committed.Revision != 3 || committed.Enabled || committed.ActiveProfileID != duplicate.ID ||
		len(committed.Profiles) != 2 || committed.Profiles[0].Name != "Custom cabinet" ||
		committed.Profiles[1].Viewport.Rotation != 270 {
		t.Fatalf("saved offline draft: %+v", committed)
	}
	draft.Profiles[0].Name = "Stale named draft"
	expectError(t, h.do("PUT", route+"?revision=2", draft), 409, errs.Busy)
	var backup keymap.Exchange
	expect(t, h.do("POST", "/api/keymap/draft-export", draft), 200, &backup)
	if len(backup.Profiles) != 2 || backup.Profiles[0].Name != "Stale named draft" {
		t.Fatalf("exported offline draft: %+v", backup)
	}
	var current keymap.Document
	expect(t, h.do("GET", route, nil), 200, &current)
	if !reflect.DeepEqual(current, committed) {
		t.Fatalf("stale draft changed the saved document: %+v", current)
	}
}

func TestKeymapCapabilityInInfoAndInstances(t *testing.T) {
	h := newHarness(t, nil)
	h.s.mgr = managerBackend{emu.New(h.s.root, h.s.log)}
	var info struct {
		Root emu.RootInfo `json:"root"`
	}
	var list emu.ListResult
	expect(t, h.do("GET", "/api/info", nil), 200, &info)
	expect(t, h.do("GET", "/api/instances", nil), 200, &list)
	if !info.Root.KeymapSupported || !list.KeymapSupported {
		t.Fatalf("keymap_supported: info=%v instances=%v", info.Root.KeymapSupported, list.KeymapSupported)
	}
}

func TestVendorKeymapPreviewAndImport(t *testing.T) {
	h := keymapHarness(t, false)
	data, err := os.ReadFile("../keymap/testdata/ldplayer-ordinary-click.kmp")
	if err != nil {
		t.Fatal(err)
	}
	const query = "vendor=ldplayer&rotation=0&keyboardLayout=us-qwerty"
	var preview keymap.VendorPreview
	expect(t, h.do("POST", "/api/keymap/vendor-preview?"+query, data), 200, &preview)
	if preview.Candidate == nil || !preview.Partial || !preview.Rows[0].Supported ||
		preview.Viewport == nil || preview.Viewport.Width != 1280 || preview.Viewport.Height != 720 {
		t.Fatalf("missing preview or conversion report: %+v", preview)
	}
	expectError(t, h.do("POST", "/api/instances/8/keymap/vendor-preview?"+query, data), 404, errs.NotFound)
	mumu, err := os.ReadFile("../keymap/testdata/mumu-click-and-macro.json")
	if err != nil {
		t.Fatal(err)
	}
	expectError(t, h.do("POST", "/api/instances/8/keymap/vendor-preview?vendor=mumu&rotation=0&width=1280&height=720", mumu), 404, errs.NotFound)
	const route = "/api/instances/1/keymap"
	if _, err := os.Stat(keymap.Path(h.s.root, 1)); !os.IsNotExist(err) {
		t.Fatalf("preview wrote instance file: %v", err)
	}
	var caps keymap.Capabilities
	expect(t, h.do("GET", route+"/capabilities", nil), 200, &caps)
	if caps.Source == "" || caps.Protocol != 1 || caps.Execute == nil || caps.Edit == nil || caps.GuestKeys == nil || len(caps.GuestKeys) != 0 {
		t.Fatalf("unexpected fixture capability: %+v", caps)
	}
	var targeted keymap.VendorPreview
	expect(t, h.do("POST", route+"/vendor-preview?"+query, data), 200, &targeted)
	if len(targeted.CandidateHash) != 64 || preview.CandidateHash != "" {
		t.Fatalf("missing or unexpected candidate hash: %+v", targeted)
	}
	importPath := route + "/import?revision=0&" + query
	draftPath := route + "/vendor-draft?" + query + "&rewrite=1&draftHash=stale"
	for _, extra := range []string{"&draftHash=other", "&allowPartial=1&allowPartial=0", "&rewrite=%zz", "&rewrite=5;rewrite=6"} {
		expectError(t, h.do("POST", draftPath+extra, data), 400, errs.InvalidArgument)
	}
	expectError(t, h.do("POST", draftPath, data), 409, errs.Busy)
	for _, extra := range []string{
		"rewrite=1", "draftHash=stale", "rewrite=%zz", "draftHash=x;rewrite=4",
		"candidateHash=%zz", "allowPartial=0", "candidateHash=x&candidateHash=y",
	} {
		expectError(t, h.do("POST", importPath+"&allowPartial=1&"+extra, data), 400, errs.InvalidArgument)
	}
	expectError(t, h.do("POST", importPath+"&allowPartial=1&candidateHash=changed", data), 409, errs.Busy)
	expectError(t, h.do("POST", importPath, data), 400, errs.InvalidArgument)
	if _, err := os.Stat(keymap.Path(h.s.root, 1)); !os.IsNotExist(err) {
		t.Fatalf("unconfirmed import wrote instance file: %v", err)
	}
	var doc keymap.Document
	expect(t, h.do("POST", importPath+"&allowPartial=1&candidateHash="+targeted.CandidateHash, data), 200, &doc)
	if doc.Revision != 1 || doc.Enabled || doc.ActiveProfileID != "" || len(doc.Profiles) != 1 ||
		doc.Profiles[0].VendorOrigin == nil || doc.Profiles[0].Bindings[0].Action.Type != "hold" {
		t.Fatalf("unexpected import state: %+v", doc)
	}
	expectError(t, h.do("POST", importPath+"&allowPartial=1", data), 409, errs.Busy)
	var saved keymap.Document
	expect(t, h.do("GET", route, nil), 200, &saved)
	if !reflect.DeepEqual(saved, doc) {
		t.Fatalf("revision conflict changed the imported profile: %+v", saved)
	}
}

func TestNextKeymapOfflineImport(t *testing.T) {
	h := keymapHarness(t, true)
	const base = "/api/instances/1/keymap"
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile("../keymap/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var original keymap.Document
	expect(t, h.do("POST", base+"/import?revision=0", read("example.modavd-keymap.json")), 200, &original)
	original.ActiveProfileID, original.Enabled = original.Profiles[0].ID, true
	expect(t, h.do("PUT", base+"?revision=1", original), 200, nil)
	data := read("ldplayer-point-and-macros.kmp")
	const query = "vendor=ldplayer&rotation=0&keyboardLayout=us-qwerty"
	var preview keymap.VendorPreview
	expect(t, h.do("POST", base+"/vendor-preview?"+query, data), 200, &preview)
	if preview.Candidate == nil || len(preview.Candidate.Profiles[0].Bindings) != 3 || !preview.Partial || preview.DraftHash != "" {
		t.Fatalf("unexpected offline Next preview: %+v", preview)
	}
	path := base + "/import?revision=2&" + query + "&candidateHash=" + preview.CandidateHash
	expectError(t, h.do("POST", path, data), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", path+"&allowPartial=1", append(slices.Clone(data), '\n')), 409, errs.Busy)
	var imported keymap.Document
	expect(t, h.do("POST", path+"&allowPartial=1", data), 200, &imported)
	if imported.Revision != 3 || !imported.Enabled || imported.ActiveProfileID != original.ActiveProfileID ||
		len(imported.Profiles) != 2 || !reflect.DeepEqual(imported.Profiles[0], original.Profiles[0]) ||
		imported.Profiles[1].VendorOrigin == nil || len(imported.Profiles[1].VendorOrigin.Omitted) != 6 {
		t.Fatalf("original selection or omissions changed: %+v", imported)
	}
	source := base + "/export?profile=" + imported.Profiles[1].ID
	expectError(t, h.do("GET", source+"&revision=2", nil), 409, errs.Busy)
	var copy keymap.Exchange
	expect(t, h.do("GET", source+"&revision=3", nil), 200, &copy)
	target := base + "/replace?revision=3&profile=" + original.ActiveProfileID
	expectError(t, h.do("POST", target+"&"+query, data), 400, errs.InvalidArgument)
	var replaced keymap.Document
	expect(t, h.do("POST", target, copy), 200, &replaced)
	if replaced.Enabled || replaced.Revision != 4 || replaced.ReplacementBackup == nil {
		t.Fatalf("replaced: %+v", replaced)
	}
	var undo keymap.Document
	expect(t, h.do("POST", base+"/undo-replace?revision=4", nil), 200, &undo)
	if undo.Revision != 5 || !undo.Enabled || !reflect.DeepEqual(undo.Profiles, imported.Profiles) {
		t.Fatalf("undo: %+v", undo)
	}
}

func TestNextKeymapMacroDraftAndOfflineWrite(t *testing.T) {
	h := keymapHarness(t, true)
	const base = "/api/instances/1/keymap"
	src, err := os.ReadFile("../keymap/testdata/two-fingers.modavd-macro.json")
	if err != nil {
		t.Fatal(err)
	}
	var x keymap.Exchange
	expect(t, h.do("POST", "/api/keymap/native-preview", src), 200, &x)
	if x.Format != keymap.MacroFormat || x.SchemaVersion != 2 || len(x.Macros) != 1 || x.Profiles != nil {
		t.Fatalf("macro preview: %+v", x)
	}
	draft := keymap.Document{SchemaVersion: 2, Revision: 7, Profiles: []keymap.Profile{}, Macros: x.Macros}
	var all keymap.Exchange
	expect(t, h.do("POST", "/api/keymap/draft-export", draft), 200, &all)
	if !reflect.DeepEqual(all, x) {
		t.Fatal("a macros-only draft lost definitions")
	}
	m := x.Macros[0]
	draft.Profiles = []keymap.Profile{{ID: "p", Name: "Profile", Viewport: m.Viewport, Bindings: []keymap.Binding{{
		ID: "binding", Trigger: keymap.Trigger{Type: "button", Device: "keyboard", Code: "KeyG"},
		Action: keymap.Action{Type: "macroRef", MacroID: m.ID},
	}}}}
	draft.ActiveProfileID, draft.Enabled = "p", true
	expect(t, h.do("POST", "/api/keymap/draft-export", draft), 200, &all)
	if all.Format != keymap.ExchangeFormat || !reflect.DeepEqual(all.Profiles, draft.Profiles) || !reflect.DeepEqual(all.Macros, x.Macros) {
		t.Fatalf("incomplete draft: %+v", all)
	}
	expectError(t, h.do("POST", base+"/import?revision=0", all), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", base+"/import?revision=0&upgrade=2", all), 422, errs.NotReady)
	for _, bad := range []string{"upgrade=1", "upgrade=2&upgrade=2", "upgrade=2&vendor=ldplayer", "revision=0", "macros=1"} {
		expectError(t, h.do("POST", base+"/import?revision=0&"+bad, src), 400, errs.InvalidArgument)
	}
	for _, bad := range []string{"profile=p&macro=m", "profile=p&profile=p", "macro=&macro=m", "revision=0&revision=0"} {
		expectError(t, h.do("GET", base+"/export?"+bad, nil), 400, errs.InvalidArgument)
	}
	expectError(t, h.do("POST", base+"/restore-v1?revision=0", src), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", base+"/restore-v1?revision=0", nil), 422, errs.NotReady)
	expectError(t, h.do("POST", base+"/restore-v1?revision=0&disabled=1", nil), 422, errs.NotReady)
	for _, bad := range []string{"disabled=0", "disabled=1&disabled=1", "disabled=1&upgrade=2"} {
		expectError(t, h.do("POST", base+"/restore-v1?revision=0&"+bad, nil), 400, errs.InvalidArgument)
	}
	expectError(t, h.do("POST", base+"/undo-replace?revision=0&disabled=1", nil), 400, errs.InvalidArgument)
	expectError(t, h.do("PUT", base+"?revision=0&disabled=1", draft), 400, errs.InvalidArgument)
	if _, err := os.Stat(keymap.Path(h.s.root, 1)); !os.IsNotExist(err) {
		t.Fatalf("an offline draft or rejected request changed the instance: %v", err)
	}
}

func TestRecordingLibraryHTTP(t *testing.T) {
	h := keymapHarness(t, true)
	const path = "/api/instances/1/keymap/recordings"
	var lib keymap.RecordingLibrary
	expect(t, h.do("GET", path, nil), 200, &lib)
	if lib.Revision != 0 || len(lib.Recordings) != 0 {
		t.Fatal(lib)
	}
	raw := []byte(`{"format":"modavd-record","schemaVersion":1,"revision":0,"recordings":[{"id":"r","name":"Home","viewport":{"width":1280,"height":720,"rotation":0,"displayId":0},"events":[{"op":"systemKey","atMs":40,"key":"HOME"}],"playback":{"speed":1,"loopMode":"count","loopCount":1,"loopIntervalMs":50}}]}`)
	expect(t, h.do("POST", "/api/keymap/recordings/preview", raw), 200, &lib)
	var x keymap.Exchange
	expect(t, h.do("POST", "/api/keymap/recordings/macro", raw), 200, &x)
	if len(x.Macros) != 1 || len(x.Macros[0].OnPress) != 2 {
		t.Fatal(x)
	}
	expect(t, h.do("PUT", path+"?revision=0", raw), 200, &lib)
	if lib.Revision != 1 {
		t.Fatal(lib)
	}
	expectError(t, h.do("PUT", path+"?revision=0", raw), 409, errs.Busy)
	expectError(t, h.do("PUT", path, raw), 400, errs.InvalidArgument)
}
