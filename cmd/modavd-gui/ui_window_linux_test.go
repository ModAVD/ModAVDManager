// Copyright 2026 3265204

//go:build linux && amd64 && gtk3 && cgo

package main

import (
	"bytes"
	"testing"

	"modavd/internal/ui"
)

type testWindowPipe struct {
	bytes.Buffer
	closed bool
}

func (p *testWindowPipe) Close() error {
	p.closed = true
	return nil
}

func TestDesktopReusesWindowAndClosesPipe(t *testing.T) {
	if newDesktop == nil {
		t.Fatal("GTK build has no desktop host")
	}
	pipe := &testWindowPipe{}
	window := &ui.Window{Wails: true, PID: 42}
	d := &linuxDesktop{input: pipe, window: window}
	got, err := d.Open("http://127.0.0.1:12345/?t=private")
	if err != nil || got != window || pipe.String() != "focus\n" {
		t.Fatalf("second launch should only request focus: %v", err)
	}
	if err := d.Close(); err != nil || !pipe.closed || d.input != nil {
		t.Fatalf("close did not disconnect the window: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if runUIWindow([]string{"unexpected"}) != 2 {
		t.Fatal("window accepted an argument on the command line")
	}
}
