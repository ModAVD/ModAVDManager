//go:build darwin || linux

package posix

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestAvailableBytesAt(t *testing.T) {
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
	if _, err := AvailableBytesAt(dir); !errors.Is(err, syscall.EBADF) {
		t.Fatalf("closed directory: %v", err)
	}
}

func TestAvailableBytesConversion(t *testing.T) {
	if bytes, err := availableBytes(0, 4096); err != nil || bytes != 0 {
		t.Fatal("full filesystem", bytes, err)
	}
	if bytes, err := availableBytes(7, 512); err != nil || bytes != 3584 {
		t.Fatal("byte count", bytes, err)
	}
	if _, err := availableBytes(0, 0); !errors.Is(err, syscall.EINVAL) {
		t.Fatal("zero block size", err)
	}
	if _, err := availableBytes(^uint64(0), 4096); !errors.Is(err, syscall.EOVERFLOW) {
		t.Fatal("overflow", err)
	}
}
