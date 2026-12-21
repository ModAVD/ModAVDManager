//go:build darwin && arm64 && cgo

// Run outside the test binary to reserve the original process thread and
// exercise the production Go and Objective-C boundaries on a real worker.
package main

// #include <pthread.h>
import "C"

import (
	"bufio"
	"log"
	"os"
	"os/exec"
	"runtime"

	"modavd/internal/macos"
)

func init() { runtime.LockOSThread() }

func main() {
	window := exec.Command(os.Args[1])
	window.Stderr = os.Stderr
	pipe, err := window.StdoutPipe()
	if err != nil {
		log.Fatal(err)
	}
	if err := window.Start(); err != nil {
		log.Fatal(err)
	}
	ready, err := bufio.NewReader(pipe).ReadString('\n')
	if err != nil || ready != "hidden\n" {
		log.Fatalf("window did not hide: %q %v", ready, err)
	}
	p, ok := macos.FindProcess(uint32(window.Process.Pid))
	if !ok {
		log.Fatal("missing window process")
	}
	accepted := make(chan bool, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if C.pthread_main_np() != 0 {
			log.Fatal("expected a worker thread")
		}
		stale := p
		stale.Created++
		if macos.ActivateGameWindow(stale) {
			log.Fatal("accepted stale identity")
		}
		accepted <- macos.ActivateGameWindow(p)
	}()
	// The system can decline a focus request. Always require the target to
	// confirm that its hidden window actually became visible.
	log.Printf("activation accepted=%t", <-accepted)
	if err := window.Wait(); err != nil {
		log.Fatal(err)
	}
}
