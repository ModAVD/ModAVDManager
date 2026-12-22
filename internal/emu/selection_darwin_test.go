//go:build darwin && arm64 && cgo

package emu

import (
	"testing"

	"modavd/internal/errs"
)

// Component selection must never start a Mac engine through the Windows adapter.
func TestDarwinComponentsOnly(t *testing.T) {
	m := bootTestManager(t)
	if _, err := m.Start(t.Context(), 0, StartOptions{}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("start: %v", err)
	}
	if _, err := m.Stop(t.Context(), 0, StopOptions{}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("stop: %v", err)
	}
}
