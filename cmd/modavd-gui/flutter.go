package main

// FlutterUI in a Linux package: ui/flutter/modavd_fluent. It is a program of its own that finds the manager of a root by
// the state file (internal/ui/API.md 第三方界面怎么连接) and starts one with --no-window when there is none. Where the package
// has it, it is the window that the package's own manager opens; the browser takes its place when it does not start.

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/ui"
	"modavd/internal/update"
)

const (
	// flutterGrace is how long Open waits for a FlutterUI that cannot even start: a missing library ends it at once. The
	// second launch, which waits for Open, gives up after 3 seconds (postManager).
	flutterGrace = 1500 * time.Millisecond
	// flutterStartup: a failure this early means that it never showed a window.
	flutterStartup = 15 * time.Second
	// flutterPoll is how often a FlutterUI that is no child of this process is looked for.
	flutterPoll = 3 * time.Second
)

// flutterUI is the root's FlutterUI, "" when it has none that can be run.
func flutterUI(r *root.Root) string {
	if !browserFile {
		return ""
	}
	p := filepath.Join(r.Dir, "ui", "flutter", "modavd_fluent")
	if st, err := os.Lstat(p); err != nil || !st.Mode().IsRegular() || st.Mode()&0o111 == 0 {
		return ""
	}
	return p
}

// flutterDesktop opens FlutterUI, and the browser when that fails.
type flutterDesktop struct {
	start    func() (exited <-chan error, err error)
	running  func() bool // a FlutterUI of this root is open, whoever started it
	fallback func()      // the browser
	again    func()      // asks this manager for a window once more
	log      *logx.Logger
	grace    time.Duration
	poll     time.Duration

	mu     sync.Mutex
	broken bool // it does not work here; the next launch of the manager tries it again
	kept   bool // window is no child of this process: that it was closed is seen at the next poll only

	window atomic.Pointer[ui.Window] // the FlutterUI that was opened or kept last, nil once the browser has taken its place
}

// startFlutter runs exe for the root. The session's token is neither among its arguments nor in its environment. What it
// or the loader prints goes where this manager's own messages go. Never a pipe: FlutterUI outlives the manager.
func startFlutter(exe, rootDir string) (<-chan error, error) {
	cmd := exec.Command(exe, "--root", rootDir)
	cmd.Dir = rootDir
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	return exited, nil
}

// Window is the FlutterUI that counts as this manager's window until it exits: it ends its event stream while it is
// minimized.
func (d *flutterDesktop) Window() *ui.Window { return d.window.Load() }

func (d *flutterDesktop) Open(string) (*ui.Window, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.isOpen() {
		d.log.Infof("FlutterUI 已经开着，不再打开新窗口")
		return nil, nil
	}
	if !d.broken {
		exited, err := d.start()
		if err == nil {
			select {
			case err = <-exited:
				if err == nil {
					return nil, nil // closed already
				}
			case <-time.After(d.grace):
				d.log.Infof("已打开 FlutterUI")
				done := make(chan struct{})
				d.window.Store(&ui.Window{Started: time.Now(), Done: done})
				d.kept = false
				go d.watch(exited, done)
				return nil, nil
			}
		}
		d.fail(err)
	}
	d.window.Store(nil)
	d.fallback()
	return nil, nil
}

// isOpen: there is a FlutterUI already. One that the user has started becomes the window of this manager. The caller
// holds mu.
func (d *flutterDesktop) isOpen() bool {
	if w := d.window.Load(); w != nil && !d.kept {
		select {
		case <-w.Done:
		default:
			return true
		}
	}
	return d.takeOver()
}

// watch replaces a FlutterUI that ends with an error before it can have been of use.
func (d *flutterDesktop) watch(exited <-chan error, done chan<- struct{}) {
	started := time.Now()
	err := <-exited
	close(done)
	if err != nil && time.Since(started) < flutterStartup {
		d.mu.Lock()
		d.fail(err)
		d.mu.Unlock()
		d.again()
	}
}

func (d *flutterDesktop) fail(err error) {
	d.broken = true
	d.log.Warnf("FlutterUI 没有启动，改用浏览器: %v", err)
}

// keep takes over a FlutterUI that stayed open through an update; it finds the new manager by itself.
func (d *flutterDesktop) keep() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.takeOver()
}

// takeOver makes a FlutterUI that runs, but was not started by this process, the window. false: there is none.
func (d *flutterDesktop) takeOver() bool {
	if !d.running() {
		return false
	}
	done := make(chan struct{})
	w := &ui.Window{Started: time.Now(), Done: done}
	d.window.Store(w)
	d.kept = true
	go func() {
		defer close(done)
		for d.window.Load() == w && d.running() {
			time.Sleep(d.poll)
		}
	}()
	return true
}

// openDesktop is what this manager opens as its window, nil for the browser. own: it is the root's own manager. FlutterUI
// connects to no other one.
func openDesktop(r *root.Root, inst *instance, own bool, pkg *update.LinuxUpdate, log *logx.Logger) *flutterDesktop {
	exe := flutterUI(r)
	if exe == "" || !own {
		return nil
	}
	return &flutterDesktop{
		start:    func() (<-chan error, error) { return startFlutter(exe, r.Dir) },
		running:  pkg.FlutterRuns,
		fallback: func() { showBrowserFile(loginPath(inst.path), false) },
		again: func() {
			st, err := readState(r)
			if err == nil {
				var status int
				if status, _, err = postManager(st, "api/window", struct{}{}); err == nil && status == http.StatusNoContent {
					return
				}
			}
			log.Warnf("没能改用浏览器: %v", err)
		},
		log: log, grace: flutterGrace, poll: flutterPoll,
	}
}
