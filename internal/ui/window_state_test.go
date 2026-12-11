package ui

import (
	"testing"
	"time"
)

func TestRememberWindowKeepsTheCurrentChild(t *testing.T) {
	s := &server{}
	a := make(chan struct{})
	s.rememberWindow(&Window{Wails: true, PID: 11, Done: a})
	if got := s.managerWindowDone(); got != (<-chan struct{})(a) {
		t.Fatal("the child behind the window was not recorded")
	}
	b := make(chan struct{})
	s.rememberWindow(&Window{Wails: true, PID: 22, Done: b})
	close(a) // the child of a window that was closed before it was reopened from the tray
	time.Sleep(50 * time.Millisecond)
	s.windowMu.Lock()
	pid, done := s.windowPID, s.windowDone
	s.windowMu.Unlock()
	if pid != 22 || done != (<-chan struct{})(b) {
		t.Fatalf("the exited old child cleared the current one: pid %d", pid)
	}
	close(b)
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.windowMu.Lock()
		pid = s.windowPID
		s.windowMu.Unlock()
		if pid == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the exited child was not forgotten")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// An Edge window leaves nothing to wait for.
	s.rememberWindow(&Window{Edge: true})
	if s.managerWindowDone() != nil {
		t.Fatal("an Edge window was recorded as a Wails child")
	}
}
