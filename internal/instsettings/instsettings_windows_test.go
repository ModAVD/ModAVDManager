//go:build windows

package instsettings

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/engine"
)

// A file that cannot be replaced (read-only on Windows) is an error and leaves the file as it was: the caller warns
// and the start goes on.
func TestCompleteWriteFailure(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[guest]\n")
	path := Path(dir)
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o644) })
	if _, err := Complete(dir, engine.Classic); err == nil {
		t.Fatal("want an error for a read-only file")
	}
	if got := readFile(t, dir); got != "[guest]\n" {
		t.Fatalf("file changed:\n%s", got)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Fatalf("temporary file left behind: %q", left)
	}
}
