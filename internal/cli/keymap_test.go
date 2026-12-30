package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/keymap"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestKeymapCLI(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(avd.Dir(r, 3), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{avd.IniPath(r, 3), avd.ConfigPath(r, 3)} {
		if err := os.WriteFile(name, []byte("avd.ini.encoding=UTF-8\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	call := func(in string, wantCode int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		code := run(context.Background(), append([]string{"--root", r.Dir, "keymap"}, args...), strings.NewReader(in), &out, &stderr, defaultDeps())
		if code != wantCode {
			t.Fatalf("%v exited %d, want %d. stdout %s, stderr %s", args, code, wantCode, out.String(), stderr.String())
		}
		return out.String()
	}
	empty := call("", 0, "recordings", "3")
	if !strings.Contains(empty, "modavd-record") {
		t.Fatal(empty)
	}
	const recordings = `{"format":"modavd-record","schemaVersion":1,"revision":0,"recordings":[
		{"id":"a","name":"test","viewport":{"displayId":0,"width":1280,"height":720,"rotation":0},
		 "playback":{"speed":1,"loopMode":"count","loopCount":1,"loopIntervalMs":500},
		 "events":[{"atMs":0,"op":"systemKey","key":"HOME"}]}]}`
	for _, reply := range []string{call(recordings, 0, "save-recordings", "3", "--expect-revision", "0", "--json"),
		call("", 0, "recordings", "3", "--json")} {
		var lib struct {
			OK   bool                    `json:"ok"`
			Data keymap.RecordingLibrary `json:"data"`
		}
		if err := json.Unmarshal([]byte(reply), &lib); err != nil || !lib.OK || lib.Data.Revision != 1 ||
			len(lib.Data.Recordings) != 1 || lib.Data.Recordings[0].Events[0].Key != "HOME" {
			t.Fatal(reply, err)
		}
	}
	if conflict := call(recordings, 5, "save-recordings", "3", "--expect-revision", "0", "--json"); !strings.Contains(conflict, "revision_conflict") {
		t.Fatal(conflict)
	}
	var pasted keymap.VendorPreview
	text := call("key-down g\nonup\nkey-up g", 0, "preview-ldplayer-macro")
	if err := json.Unmarshal([]byte(text), &pasted); err != nil || len(pasted.Rows) != 1 ||
		len(pasted.Rows[0].Diagnostics) == 0 || pasted.Candidate != nil || pasted.DraftHash != "" {
		t.Fatalf("expected a read-only macro preview: %s", text)
	}
	call("key f", 2, "preview-ldplayer-macro", "3")
	var caps keymap.Capabilities
	result := call("", 0, "capabilities", "3")
	if err := json.Unmarshal([]byte(result), &caps); err != nil || caps.Source == "" || caps.Protocol != 1 ||
		caps.Execute == nil || caps.Edit == nil || caps.GuestKeys == nil || len(caps.Execute)+len(caps.Edit)+len(caps.GuestKeys) != 0 {
		t.Fatalf("expected protocol 1 with empty arrays: %s (%v)", result, err)
	}
	vendorFile, err := os.ReadFile("../keymap/testdata/ldplayer-ordinary-click.kmp")
	if err != nil {
		t.Fatal(err)
	}
	vendorArgs := []string{"--vendor", "ldplayer", "--rotation", "0", "--keyboard-layout", "us-qwerty"}
	for _, tc := range []struct {
		args     []string
		targeted bool
	}{
		{[]string{"preview-import"}, false},
		{[]string{"preview-import", "3"}, true},
	} {
		var preview keymap.VendorPreview
		result := call(string(vendorFile), 0, append(tc.args, vendorArgs...)...)
		if err := json.Unmarshal([]byte(result), &preview); err != nil || preview.Candidate == nil ||
			(len(preview.CandidateHash) == 64) != tc.targeted {
			t.Fatalf("unexpected preview for %v: %s (%v)", tc.args, result, err)
		}
	}
	importArgs := []string{"import", "3", "--expect-revision", "0", "--allow-partial", "--candidate-hash", "changed"}
	call(string(vendorFile), 5, append(importArgs, vendorArgs...)...)
	want := call("", 0, "get", "mas_3")
	if _, err := keymap.DecodeDocument(strings.NewReader(want)); err != nil {
		t.Fatalf("get: %v (%s)", err, want)
	}
	got := call(want, 0, "save", "3", "--expect-revision", "0")
	doc, err := keymap.DecodeDocument(strings.NewReader(got))
	if err != nil || doc.Revision != 1 {
		t.Fatalf("invalid save result: %s (%v)", got, err)
	}
	conflict := call(want, 5, "save", "3", "--expect-revision", "0", "--json")
	var resp struct {
		Error ErrorInfo `json:"error"`
	}
	if err := json.Unmarshal([]byte(conflict), &resp); err != nil || resp.Error.Details["reason"] != "revision_conflict" ||
		resp.Error.Details["current_revision"] != "1" {
		t.Fatalf("stale write did not report conflict: %s (%v)", conflict, err)
	}
	if after := call("", 0, "get", "3"); got != after {
		t.Fatalf("conflict changed current file: %s", after)
	}

	fixture, err := os.ReadFile("../keymap/testdata/example.modavd-keymap.json")
	if err != nil {
		t.Fatal(err)
	}
	imported := call(string(fixture), 0, "import", "3", "--expect-revision", "1")
	doc, err = keymap.DecodeDocument(strings.NewReader(imported))
	if err != nil || doc.Revision != 2 || len(doc.Profiles) != 1 {
		t.Fatalf("invalid import result: %s (%v)", imported, err)
	}
	doc.Enabled, doc.ActiveProfileID = true, doc.Profiles[0].ID
	draft, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	call(string(draft), 0, "save", "3", "--expect-revision", "2")
	id := doc.Profiles[0].ID
	exchanged := strings.Replace(string(fixture), doc.Profiles[0].Name, "Alternate controls", 1)
	replaced := call(exchanged, 0, "replace", "3", "--profile", id, "--expect-revision", "3")
	doc, err = keymap.DecodeDocument(strings.NewReader(replaced))
	if err != nil || doc.Revision != 4 || doc.ReplacementBackup == nil || doc.Enabled ||
		doc.ActiveProfileID != id || doc.Profiles[0].Name != "Alternate controls" ||
		doc.ReplacementBackup.Profile.Name != "练习方案" {
		t.Fatalf("invalid replacement: %s (%v)", replaced, err)
	}
	exported := call("", 0, "export", "3", "--profile", id)
	if _, err := keymap.DecodeExchange(strings.NewReader(exported)); err != nil ||
		strings.Contains(exported, "replacementBackup") || strings.Contains(exported, "revision") {
		t.Fatalf("invalid export: %s (%v)", exported, err)
	}
	reverted := call("", 0, "undo-replace", "3", "--expect-revision", "4")
	doc, err = keymap.DecodeDocument(strings.NewReader(reverted))
	if err != nil || doc.Revision != 5 || doc.ReplacementBackup != nil || !doc.Enabled || doc.ActiveProfileID != id || doc.Profiles[0].Name != "练习方案" {
		t.Fatalf("invalid undo: %s (%v)", reverted, err)
	}
	doc.ReplacementBackup = &keymap.ReplacementBackup{Profile: doc.Profiles[0], ReplacedRevision: 3}
	doc.ReplacementBackup.Profile.ID = "bogus"
	draft, err = json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keymap.DecodeDocument(bytes.NewReader(draft)); err == nil {
		t.Fatal("stored documents must reject stale backup metadata")
	}
	saved := call(string(draft), 0, "save", "3", "--expect-revision", "5")
	doc, err = keymap.DecodeDocument(strings.NewReader(saved))
	if err != nil || doc.Revision != 6 || doc.ReplacementBackup != nil {
		t.Fatalf("draft can persist a forged backup: %s (%v)", saved, err)
	}
	call("", 3, "undo-replace", "3", "--expect-revision", "6")

	var version struct{ SchemaVersion, MaxSchemaVersion, MaxBytes int }
	if err := json.Unmarshal([]byte(call("", 0, "version")), &version); err != nil ||
		version.SchemaVersion != 1 || version.MaxSchemaVersion != 2 || version.MaxBytes != keymap.MaxBytes {
		t.Fatalf("schema negotiation: %+v %v", version, err)
	}
	macro, err := os.ReadFile("../keymap/testdata/two-fingers.modavd-macro.json")
	if err != nil {
		t.Fatal(err)
	}
	checked := call(string(macro), 0, "validate", "--exchange")
	x, err := keymap.DecodeExchange(strings.NewReader(checked))
	if err != nil || x.Format != keymap.MacroFormat || len(x.Macros) != 1 || len(x.Macros[0].OnPress) != 7 {
		t.Fatalf("invalid independent macro: %s (%v)", checked, err)
	}
	call(string(macro), 2, "import", "3", "--expect-revision", "6")
	call(string(macro), 4, "import", "3", "--expect-revision", "6", "--upgrade-v2")
	call("", 4, "restore-v1", "3", "--expect-revision", "6")
	call("", 4, "restore-v1", "3", "--expect-revision", "6", "--disable-mapping")
	call("", 2, "undo-replace", "3", "--expect-revision", "6", "--disable-mapping")
	call("", 2, "restore-v1", "3", "--expect-revision", "6", "--upgrade-v2")
	call("", 2, "export", "3", "--macro", "one", "--macros")
	call("", 2, "export", "3", "--macros", "--profile", id)
	call("", 2, "export", "3", "--backup-revision", "7")
	call("", 2, "get", "3", "--backup-revision", "7")
	call("", 2, "export", "3", "--backup-revision", "../7", "--macros")
	call("", 4, "export", "3", "--backup-revision", "7", "--macros")
	call("", 3, "export", "3", "--macros")
	if after := call("", 0, "get", "3"); after != saved {
		t.Fatal("an unverified macro operation modified the v1 document")
	}

	// Use the enabled v1 snapshot above, with a different v2 selection.
	path := keymap.Path(r, 3)
	if err := os.WriteFile(path+".v1-r6.json", []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	v2, err := json.Marshal(keymap.Document{SchemaVersion: 2, Revision: 7, Profiles: []keymap.Profile{},
		Macros: x.Macros, V1BackupRevision: &doc.Revision})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		flag string
		want string
	}{{"", id}, {"--disable-mapping=false", id}, {"--disable-mapping", ""}, {"--disable-mapping=true", ""}} {
		if err := os.WriteFile(path, v2, 0600); err != nil {
			t.Fatal(err)
		}
		args := []string{"restore-v1", "3", "--expect-revision", "7"}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		restored, err := keymap.DecodeDocument(strings.NewReader(call("", 0, args...)))
		if err != nil || restored.ActiveProfileID != tc.want || restored.Enabled != (tc.want != "") {
			t.Fatalf("restore with %q: enabled %v, selected %q, error %v", tc.flag, restored.Enabled, restored.ActiveProfileID, err)
		}
	}
	if got := strings.TrimSpace(call("", 0, "macro-backups", "3")); got != "[7]" {
		t.Fatalf("backups after rollback: %s", got)
	}
	for _, scope := range [][]string{{"--macros"}, {"--macro", x.Macros[0].ID}} {
		args := append([]string{"export", "3", "--backup-revision", "7"}, scope...)
		got := call("", 0, args...)
		if got != checked {
			t.Fatalf("unexpected macro backup export: %s", got)
		}
	}
}
