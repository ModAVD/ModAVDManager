package keymap

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func revisionWithClearedSelection(enabled bool) Document {
	before := escapeDocument()
	replaced := before
	replaced.Revision, replaced.ActiveProfileID, replaced.Enabled = 12, "", false
	old := before.Profiles[0]
	replaced.Profiles = append([]Profile(nil), before.Profiles...)
	replaced.Profiles[0].Name = "Replacement"
	replaced.ReplacementBackup = &ReplacementBackup{
		Profile: old, ReplacedRevision: replaced.Revision, Enabled: &enabled, ActiveProfileID: old.ID,
	}
	return replaced
}

func TestReplacementSelectionDowngrade(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
	}{{"originally enabled", true}, {"originally disabled", false}} {
		t.Run(tc.name, func(t *testing.T) {
			doc := revisionWithClearedSelection(tc.enabled)
			path := filepath.Join(t.TempDir(), FileName)
			if err := write(t.Context(), path, doc); err != nil {
				t.Fatal(err)
			}
			got, err := read(path)
			if err != nil || !reflect.DeepEqual(got, doc) {
				t.Fatalf("new reader did not preserve undo metadata: %+v, %v", got, err)
			}
			blob, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// Reproduce the pre-#481 strict nested schema. An extra field here
			// fails the same parser older releases use.
			type legacyBackup struct {
				Profile          Profile `json:"profile"`
				ReplacedRevision int64   `json:"replacedRevision"`
				Enabled          *bool   `json:"enabled,omitempty"`
			}
			wire := struct {
				*Document
				Backup *legacyBackup `json:"replacementBackup"`
			}{Document: &Document{}}
			if err := decode(bytes.NewReader(blob), &wire); err != nil {
				t.Fatalf("old strict reader would reject the file: %v", err)
			}
			b := wire.Backup
			if b == nil || b.Enabled == nil || *b.Enabled || !reflect.DeepEqual(b.Profile, doc.ReplacementBackup.Profile) {
				t.Fatalf("old reader cannot safely restore the old profile while staying disabled: %+v", b)
			}
			wire.Document.ReplacementBackup = &ReplacementBackup{Profile: b.Profile, ReplacedRevision: b.ReplacedRevision, Enabled: b.Enabled}
			if err := wire.Document.validate(); err != nil {
				t.Fatalf("old document state would be invalid: %v", err)
			}
			wire.Document.Profiles[0] = b.Profile
			wire.Document.Enabled, wire.Document.ReplacementBackup = *b.Enabled, nil
			if err := wire.Document.validate(); err != nil || wire.Document.ActiveProfileID != "" {
				t.Fatalf("downgrade undo is not readable and disabled: %v", err)
			}
		})
	}
}

func TestReplacementSelectionStaleOrInvalid(t *testing.T) {
	for _, scenario := range []string{"older writer changed profile at same revision", "malformed extension", "missing extension"} {
		t.Run(scenario, func(t *testing.T) {
			doc := revisionWithClearedSelection(true)
			path := filepath.Join(t.TempDir(), FileName)
			if err := write(t.Context(), path, doc); err != nil {
				t.Fatal(err)
			}
			ext := replacementSelectionPath(path, doc.Revision)
			switch scenario {
			case "older writer changed profile at same revision":
				wire, _ := compatibleReplacement(doc)
				wire.Profiles[0].Name = "Different replacement"
				blob, err := json.Marshal(wire)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, blob, 0600); err != nil {
					t.Fatal(err)
				}
			case "malformed extension":
				if err := os.WriteFile(ext, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			case "missing extension":
				if err := os.Remove(ext); err != nil {
					t.Fatal(err)
				}
			}
			got, err := read(path)
			if err != nil || got.ReplacementBackup == nil || got.ReplacementBackup.ActiveProfileID != "" ||
				got.ReplacementBackup.Enabled == nil || *got.ReplacementBackup.Enabled {
				t.Fatalf("bad extension blocked load or restored an unsafe selection: %+v, %v", got, err)
			}
		})
	}
}

func TestReplacementSelectionInterruptedWriteKeepsPriorMetadata(t *testing.T) {
	doc := revisionWithClearedSelection(true)
	path := filepath.Join(t.TempDir(), FileName)
	if err := write(t.Context(), path, doc); err != nil {
		t.Fatal(err)
	}
	// Simulate the next extension being written before its document is committed.
	next := revisionWithClearedSelection(false)
	next.Revision++
	next.ReplacementBackup.ReplacedRevision = next.Revision
	wire, enabled := compatibleReplacement(next)
	blob, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := json.Marshal(replacementSelection{DocumentSHA256: documentSHA256(blob), Enabled: enabled})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replacementSelectionPath(path, next.Revision), meta, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := read(path)
	if err != nil || !reflect.DeepEqual(got, doc) {
		t.Fatalf("pending write invalidated the last valid backup: %+v, %v", got, err)
	}
}

func TestReplacementSelectionCanonicalDocumentRoundTrip(t *testing.T) {
	doc := revisionWithClearedSelection(true)
	doc.HintOpacity = 0.1
	doc.Profiles[0].Name = "Replacement <>& 漢字\u2028line"
	doc.ReplacementBackup.Profile.Name = "Original <>& Å\u2028line"
	path := filepath.Join(t.TempDir(), FileName)
	if err := write(t.Context(), path, doc); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	original = bytes.TrimSuffix(original, []byte{'\n'})
	for _, needle := range []string{`\u003c\u003e\u0026`, "漢字", "Å", `\u2028`, `"hintOpacity":0.1`} {
		if !bytes.Contains(original, []byte(needle)) {
			t.Fatalf("test document does not exercise %q: %s", needle, original)
		}
	}
	wire, err := DecodeDocument(bytes.NewReader(original))
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := os.ReadFile(replacementSelectionPath(path, doc.Revision))
	if err != nil {
		t.Fatal(err)
	}
	var ext replacementSelection
	if err := json.Unmarshal(meta, &ext); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original, canonical) || ext.DocumentSHA256 != documentSHA256(original) ||
		ext.DocumentSHA256 != documentSHA256(canonical) {
		t.Fatal("canonical document or extension digest changed after a round trip")
	}
	restored, err := read(path)
	if err != nil || !reflect.DeepEqual(restored, doc) {
		t.Fatalf("keymap startup lost replacement metadata after decoding: %+v, %v", restored, err)
	}
}
