package main

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"modavd/internal/logx"
	"modavd/internal/report"
)

// crashFile is where the Go runtime writes when it ends the process: a panic outside the main goroutine, "concurrent map
// writes", an access violation in a DLL. None of them can be recovered, and a GUI process has no stderr that would show
// them. It stays open, and empty, as long as nothing happens.
var crashFile *os.File

// keepCrashes opens the crash file in dir and says in the log what became of the manager that ran before. unclean: that
// one never got to its own way out. The caller holds the root's manager lock.
func keepCrashes(dir string, unclean bool, log *logx.Logger) {
	path := filepath.Join(dir, report.CrashLogName)
	tellLastCrash(path, unclean, log)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err == nil {
		if err = sendCrashesTo(f); err != nil {
			f.Close()
		}
	}
	if err != nil {
		log.Warnf("管理器崩溃时不会留下记录: %v", err)
		return
	}
	crashFile = f
	debug.SetTraceback("all") // for a data race the other goroutine is the interesting one
}

// tellLastCrash moves the record of a crash to .1.
func tellLastCrash(path string, unclean bool, log *logx.Logger) {
	st, err := os.Stat(path)
	if err != nil || st.Size() == 0 {
		if unclean {
			log.Infof("上次运行的管理器没有正常退出，也没有崩溃记录：可能是电脑关机，或被其他程序结束")
		}
		return
	}
	log.Warnf("上次运行的管理器在 %s 崩溃，记录在 %s", st.ModTime().Format(time.DateTime), path+".1")
	if err := os.Rename(path, path+".1"); err != nil {
		log.Warnf("崩溃记录没有改名，新的会接在后面: %v", err)
	}
}
