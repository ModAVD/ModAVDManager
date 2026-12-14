package root

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

// TestNextSelfBuiltMarkerRewriteWithinTimestampTick: the marker's state is
// cached by file identity, and Windows file times tick at about 15.6 ms, so a
// marker rewritten right after another can carry the same mtime and the same
// size. The matching marker must still be hashed and counted, not answered
// from the cache with the earlier mismatch (the failure windows-2025 CI saw).
func TestNextSelfBuiltMarkerRewriteWithinTimestampTick(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the failure was the coarse Windows file-time tick (~15.6 ms) and the new engine is Windows-only; this test forces that tick with os.Chtimes")
	}
	dir := testutil.TempDir(t)
	layout := testutil.WriteNextEngine(t, dir, NextEngineLauncher, NextEngineQemuRel)
	marker := filepath.Join(dir, EngineMarkerFile)
	writeMarker := func(launcher string) {
		t.Helper()
		b, err := json.Marshal(EngineMarker{Version: "0.50.1", BaseCommit: "0123456789abcdef", SHA256: map[string]string{
			NextEngineLauncher: launcher,
			NextEngineQemuRel:  layout.QemuHash,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(marker, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeMarker(strings.Repeat("0", 64))
	if _, state := ReadEngineMarker(dir); state != EngineMarkerMismatch {
		t.Fatalf("mismatched marker: %s", state)
	}
	before, err := os.Stat(marker)
	if err != nil {
		t.Fatal(err)
	}
	writeMarker(layout.LauncherHash)
	// What the coarse tick does by itself: same size, same mtime.
	if err := os.Chtimes(marker, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(marker)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() {
		t.Fatalf("the rewrite is no longer the same size (%d -> %d); the test no longer covers the tick", before.Size(), after.Size())
	}
	if _, state := ReadEngineMarker(dir); state != EngineMarkerOK {
		t.Fatalf("matching marker with the earlier marker's mtime: %s", state)
	}
}
