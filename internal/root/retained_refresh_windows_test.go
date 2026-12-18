//go:build windows

package root

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestRetainedClassicReceiptInterruptedRefresh(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, RetainedClassicFile)
	original := []byte("{\"identity\":\"old\"}")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	fault := errors.New("injected partial write")
	err := replaceRetainedReceipt(path, func(w io.Writer) error {
		if _, err := io.WriteString(w, "{\"identity\":"); err != nil {
			return err
		}
		return fault
	})
	if !errors.Is(err, fault) {
		t.Fatalf("expected partial-write failure, got %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(original) {
		t.Fatalf("previous receipt was not preserved: %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("temporary receipt was not cleaned: %v", err)
	}
}
