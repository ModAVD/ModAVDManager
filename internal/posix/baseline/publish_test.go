//go:build (darwin && arm64 && cgo) || (linux && amd64)

package baseline

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Publishing must refuse an existing path even when it is a dangling link.
func TestNoReplacePreservesBothEntries(t *testing.T) {
	for _, viaFD := range []bool{false, true} {
		dir := t.TempDir()
		from, to := filepath.Join(dir, "tmp"), filepath.Join(dir, "disk")
		must(t, os.WriteFile(from, []byte("unchanged"), 0600))
		must(t, os.Symlink("absent", to))
		fd, err := os.Open(dir)
		must(t, err)
		var result error
		if viaFD {
			result = renameNoReplaceAt(int(fd.Fd()), "tmp", "disk")
		} else {
			result = renameNoReplace(from, to)
		}
		must(t, fd.Close())
		if !errors.Is(result, os.ErrExist) {
			t.Fatalf("via fd %v: %v", viaFD, result)
		}
		if b, err := os.ReadFile(from); err != nil || string(b) != "unchanged" {
			t.Fatal("lost source", err)
		}
		if dest, err := os.Readlink(to); err != nil || dest != "absent" {
			t.Fatal("replaced destination", err)
		}
	}
}
