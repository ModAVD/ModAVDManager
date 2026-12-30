package main

import (
	"context"
	"os"
	"sync/atomic"
	"syscall"

	"modavd/internal/cli"
)

// commandUsage ends --help.
const commandUsage = "也能直接运行 modavd 的命令，比如 ModAVD.exe list。ModAVD.exe help 查看全部命令"

// cliMain is a variable for the tests.
var cliMain = cli.ManagerMain

// runCommand runs a command of tools\modavd.exe in this process (`ModAVD.exe list`). ok is false when args are the
// manager's own options. Nothing is ever shown in a box: a caller without a console gets the exit code.
func runCommand(args []string) (code int, ok bool) {
	if !cli.IsCommandLine(args) {
		return 0, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Also with every stream redirected: modavd.exe shares its caller's console and sees its Ctrl+C.
	console := attachParentConsole()
	if console {
		cancelOnInterrupt(cancel)
	}
	stdin, _ := commandStream(os.Stdin, "CONIN$", console)
	stdout, onConsole := commandStream(os.Stdout, "CONOUT$", console)
	stderr, _ := commandStream(os.Stderr, "CONOUT$", console)
	if onConsole {
		// after the prompt, as in writeText
		_, _ = stdout.WriteString("\r\n")
	}
	return cliMain(ctx, args, stdin, stdout, stderr), true
}

// commandStream is f when it was redirected, else the parent's console, else NUL (a shortcut, a caller without a
// console).
func commandStream(f *os.File, name string, console bool) (stream *os.File, onConsole bool) {
	fileType, isConsole := streamType(f)
	switch routeText(fileType, isConsole, console) {
	case routeStream:
		return f, false
	case routeConsole:
		if con, err := openConsole(name); err == nil {
			return con, true
		}
	}
	if null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0); err == nil {
		return null, false
	}
	return f, false
}

var procSetConsoleCtrlHandler = syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")

// cancelOnInterrupt cancels at the first Ctrl+C and lets the second end the process, as in modavd.exe. Attaching a
// console drops the handler of the Go runtime, so without this the first would end the process at once.
func cancelOnInterrupt(cancel context.CancelFunc) {
	handler := interruptHandler(cancel)
	_, _, _ = procSetConsoleCtrlHandler.Call(syscall.NewCallback(func(event uint32) uintptr {
		if !handler(event) {
			return 0
		}
		return 1
	}), 1)
}

const (
	ctrlCEvent     = 0
	ctrlBreakEvent = 1
)

// interruptHandler answers whether the event was handled. Windows ends the process as soon as the handler of a closed
// console, a logoff or a shutdown returns, so for those it does not: the canceled command ends the process itself,
// or Windows does after its time limit.
func interruptHandler(cancel context.CancelFunc) func(event uint32) bool {
	var seen atomic.Bool
	return func(event uint32) bool {
		again := seen.Swap(true)
		cancel()
		if event != ctrlCEvent && event != ctrlBreakEvent {
			select {}
		}
		return !again
	}
}
