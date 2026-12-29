package main

// FlutterUI in a Linux package: ui/flutter/modavd_fluent. It is a program of its own that finds the manager of a root by
// the state file (internal/ui/API.md 第三方界面怎么连接) and starts one with --no-window when there is none. Where the package
// has it, it is the window that this manager opens; the official window or the browser takes its place when it does not
// start.

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/ui"
)

const (
	// flutterGrace is how long Open waits for a FlutterUI that cannot even start: a missing library ends it at once. The
	// second launch, which waits for Open, gives up after 3 seconds (postManager).
	flutterGrace = 1500 * time.Millisecond
	// flutterStartup: a failure this early means that it never showed a window.
	flutterStartup = 15 * time.Second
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

// flutterDesktop opens FlutterUI, and what comes next when that fails.
type flutterDesktop struct {
	start    func() (exited <-chan error, err error)
	stayed   func() bool // after an update: FlutterUI is still open and finds the new manager
	next     ui.Desktop  // the official window; nil: this build has none
	fallback func()      // the browser
	again    func()      // asks this manager for a window once more
	log      *logx.Logger
	grace    time.Duration

	mu     sync.Mutex
	broken bool // it does not work here; the next launch of the manager tries it again
}

// startFlutter runs exe for the root. The session's token is neither among its arguments nor in its environment.
func startFlutter(exe, rootDir string) (<-chan error, error) {
	cmd := exec.Command(exe, "--root", rootDir)
	cmd.Dir = rootDir
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	return exited, nil
}

func (d *flutterDesktop) Open(pageURL string) (*ui.Window, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if stayed := d.stayed; stayed != nil {
		d.stayed = nil // only for the window that comes with the start
		if stayed() {
			d.log.Infof("FlutterUI 一直开着，不再打开新窗口")
			return nil, nil
		}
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
				go d.watch(exited)
				return nil, nil
			}
		}
		d.fail(err)
	}
	if d.next != nil {
		return d.next.Open(pageURL)
	}
	d.fallback()
	return nil, nil
}

// watch replaces a FlutterUI that ends with an error before it can have been of use.
func (d *flutterDesktop) watch(exited <-chan error) {
	started := time.Now()
	if err := <-exited; err != nil && time.Since(started) < flutterStartup {
		d.mu.Lock()
		d.fail(err)
		d.mu.Unlock()
		d.again()
	}
}

func (d *flutterDesktop) fail(err error) {
	d.broken = true
	d.log.Warnf("FlutterUI 没有启动，改用管理器自己的窗口: %v", err)
}

// Close leaves FlutterUI open: during an update it waits for the new manager.
func (d *flutterDesktop) Close() error {
	if d.next == nil {
		return nil
	}
	return d.next.Close()
}

// openDesktop is what this manager opens as its window, nil for the usual browser window. afterUpdate: it was started by
// an update, during which FlutterUI stays open.
func openDesktop(r *root.Root, inst *instance, afterUpdate func() bool, log *logx.Logger) ui.Desktop {
	fallback := func() { showBrowserFile(loginPath(inst.path), false) }
	var official ui.Desktop
	if newDesktop != nil {
		official = newDesktop(fallback)
	}
	exe := flutterUI(r)
	if exe == "" {
		return official
	}
	return &flutterDesktop{
		start: func() (<-chan error, error) { return startFlutter(exe, r.Dir) }, stayed: afterUpdate, next: official, fallback: fallback,
		again: func() {
			st, err := readState(r)
			if err == nil {
				var status int
				if status, _, err = postManager(st, "api/window", struct{}{}); err == nil && status == http.StatusNoContent {
					return
				}
			}
			log.Warnf("没能改用管理器自己的窗口: %v", err)
		},
		log: log, grace: flutterGrace,
	}
}
