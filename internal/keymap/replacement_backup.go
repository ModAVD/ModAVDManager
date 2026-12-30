package keymap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strconv"

	"modavd/internal/root"
)

// Managers before #481 decoded the whole document strictly, including the
// replacement backup. Keep the main file in that schema: an older manager can
// restore the profile content, but must leave it disabled without a selection.
func compatibleReplacement(doc Document) (Document, *bool) {
	if b := doc.ReplacementBackup; b != nil && b.ActiveProfileID != "" && b.Enabled != nil {
		compatible := *b
		compatible.ActiveProfileID = ""
		compatible.Enabled = new(false)
		doc.ReplacementBackup = &compatible
		return doc, b.Enabled
	}
	return doc, nil
}

type replacementSelection struct {
	DocumentSHA256 string `json:"documentSha256"`
	Enabled        *bool  `json:"enabled"`
}

func replacementSelectionPath(path string, revision int64) string {
	// Two bounded slots preserve the current document's extension if its next
	// write is interrupted. A successful edit (including one by an old writer)
	// needn't remove a stale extension: it will no longer match the document.
	return path + ".replacement-selection-" + strconv.FormatInt(revision%2, 10) + ".json"
}

func documentSHA256(blob []byte) string {
	sum := sha256.Sum256(blob)
	return hex.EncodeToString(sum[:])
}

func restoreReplacementSelection(path string, doc *Document) {
	b := doc.ReplacementBackup
	if b == nil || b.ActiveProfileID != "" || doc.Enabled || doc.ActiveProfileID != "" ||
		b.Enabled == nil || *b.Enabled {
		return
	}
	i := findProfile(doc.Profiles, b.Profile.ID)
	if i < 0 || !requiresWindowFeature(doc.Profiles[i]) {
		return
	}
	info, err := root.OpenShared(replacementSelectionPath(path, doc.Revision))
	if err != nil {
		return // Older or missing extension: the full document remains readable.
	}
	defer info.Close()
	const maxSelectionBytes = 1024
	meta, err := io.ReadAll(io.LimitReader(info, maxSelectionBytes+1))
	if err != nil || len(meta) > maxSelectionBytes {
		return
	}
	var extension replacementSelection
	if err := decodeJSON(meta, &extension, false); err != nil || extension.Enabled == nil {
		return
	}
	blob, err := json.Marshal(doc)
	if err != nil || extension.DocumentSHA256 != documentSHA256(blob) {
		return
	}
	// Validation already established that the backup profile exists in this
	// exact revision. Undo still goes through the normal live-capability check.
	b.ActiveProfileID, b.Enabled = b.Profile.ID, extension.Enabled
}
