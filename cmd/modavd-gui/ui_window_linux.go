// Copyright 2026 3265204

//go:build linux && amd64 && gtk3 && cgo

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"

	"modavd/internal/ui"
	"modavd/internal/uiwindow"
)

func init() {
	newDesktop = func(fallback func()) ui.Desktop { return &linuxDesktop{fallback: fallback} }
}

func runUIWindow(args []string) int {
	if len(args) != 0 {
		return 2
	}
	return uiwindow.Run(os.Stdin)
}

// The manager and CLI never run a GTK event loop. Only the window child
// owns the webview. Keep its input pipe private to this manager.
type linuxDesktop struct {
	mu       sync.Mutex
	input    io.WriteCloser
	window   *ui.Window
	fallback func()
}

func (d *linuxDesktop) Open(pageURL string) (*ui.Window, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.input != nil {
		if _, err := io.WriteString(d.input, "focus\n"); err == nil {
			return d.window, nil
		}
		d.input.Close()
		d.input = nil
	}
	w, err := d.start(pageURL)
	if err != nil {
		d.fallback()
		return nil, nil
	}
	return w, nil
}

func (d *linuxDesktop) start(pageURL string) (*ui.Window, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "__ui-window")
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		input.Close()
		return nil, err
	}
	if _, err = fmt.Fprintln(input, pageURL); err != nil {
		input.Close()
		cmd.Wait()
		return nil, err
	}
	done := make(chan struct{})
	d.input = input
	d.window = &ui.Window{Wails: true, PID: uint32(cmd.Process.Pid), Done: done}
	go func() {
		err := cmd.Wait()
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.input == input {
			d.input = nil
			d.window = nil
			if err != nil {
				d.fallback()
			}
		}
		close(done)
	}()
	return d.window, nil
}

func (d *linuxDesktop) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.input == nil {
		return nil
	}
	err := d.input.Close()
	d.input = nil
	return err
}
