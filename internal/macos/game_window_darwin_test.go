//go:build darwin && arm64 && cgo

package macos

import (
	"os"
	"testing"
)

func TestActivateGameWindowRejectsStaleIdentity(t *testing.T) {
	p, ok := FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("missing test process")
	}
	p.Created++
	if ActivateGameWindow(Process{}) || ActivateGameWindow(p) {
		t.Fatal("activated without a matching process")
	}
}
