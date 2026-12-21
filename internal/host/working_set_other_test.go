//go:build !windows

package host

import (
	"errors"
	"testing"
)

func TestTrimWorkingSetUnsupported(t *testing.T) {
	if err := TrimWorkingSet(Process{}); !errors.Is(err, errUnsupported) {
		t.Fatalf("trim on unsupported platform: %v", err)
	}
}
