//go:build darwin && arm64 && cgo

// Run outside the test binary to reserve the original process thread and
// exercise the production Go and Objective-C boundaries on a real worker.
package main

// #include <pthread.h>
import "C"

import (
	"bufio"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"

	"modavd/internal/macos"
)

func init() { runtime.LockOSThread() }

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	window := exec.Command(os.Args[1])
	window.Stderr = os.Stderr
	pipe, err := window.StdoutPipe()
	if err != nil {
		return err
	}
	if err := window.Start(); err != nil {
		return err
	}
	defer func() {
		if window.ProcessState == nil {
			_ = window.Process.Kill()
			_ = window.Wait()
		}
	}()
	ready, err := bufio.NewReader(pipe).ReadString('\n')
	if err != nil || ready != "hidden\n" {
		return fmt.Errorf("window did not hide: %q %v", ready, err)
	}
	p, ok := macos.FindProcess(uint32(window.Process.Pid))
	if !ok {
		return errors.New("missing window process")
	}
	done := make(chan error, 1)
	go func() { done <- activate(p) }()
	if err := <-done; err != nil {
		return err
	}
	return window.Wait()
}

func activate(p macos.Process) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if C.pthread_main_np() != 0 {
		return errors.New("expected a worker thread")
	}
	stale := p
	stale.Created++
	if macos.ActivateGameWindow(stale) {
		return errors.New("accepted stale identity")
	}
	// The system can decline a focus request. The target must still
	// confirm its hidden window actually became visible.
	log.Printf("activation accepted=%t", macos.ActivateGameWindow(p))
	return nil
}
