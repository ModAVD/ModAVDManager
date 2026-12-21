//go:build darwin || linux

package posix

import (
	"errors"
	"os"
	"testing"
)

func TestAvailableBytesAt(t *testing.T) {
	if _, err := AvailableBytesAt(nil); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("nil directory: %v", err)
	}
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = AvailableBytesAt(dir)
	if closeErr := dir.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AvailableBytesAt(dir); err == nil {
		t.Fatal("closed directory accepted")
	}
}
