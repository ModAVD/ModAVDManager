package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// stubCLI replaces cliMain for one test and returns the command lines it was given.
func stubCLI(t *testing.T, code int) *[][]string {
	t.Helper()
	var calls [][]string
	old := cliMain
	cliMain = func(_ context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
		calls = append(calls, args)
		in, _ := io.ReadAll(stdin)
		fmt.Fprintf(stdout, "out %s\n", in)
		fmt.Fprintln(stderr, "err")
		return code
	}
	t.Cleanup(func() { cliMain = old })
	return &calls
}

// Redirected streams go to the command as they are, and its exit code comes back.
func TestRunCommandUsesRedirectedStreams(t *testing.T) {
	stdout, stderr := redirect(t)
	name := filepath.Join(t.TempDir(), "stdin.txt")
	if err := os.WriteFile(name, []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	old := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = old }()

	calls := stubCLI(t, 5)
	args := []string{"--root", `E:\r`, "status", "3"}
	if code, ok := runCommand(args); !ok || code != 5 {
		t.Fatalf("exit code %d, ok %v; want 5, true", code, ok)
	}
	if !reflect.DeepEqual(*calls, [][]string{args}) {
		t.Fatalf("commands %q, want %q", *calls, args)
	}
	if stdout() != "out input\n" || stderr() != "err\n" {
		t.Fatalf("stdout %q, stderr %q", stdout(), stderr())
	}
}

func TestRunCommandLeavesManagerOptions(t *testing.T) {
	calls := stubCLI(t, 0)
	for _, args := range [][]string{nil, {"--help"}, {"--start", "3"}, {"--root", `E:\r`, "--no-window"}, {"--port", "0"}} {
		if code, ok := runCommand(args); ok || code != 0 {
			t.Errorf("runCommand(%q) = %d, %v; want the manager to start", args, code, ok)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("commands ran: %q", *calls)
	}
}

// Without a redirection and without a console (a shortcut), a command reads nothing and its output is dropped.
func TestCommandStreamWithoutConsole(t *testing.T) {
	f, onConsole := commandStream(nil, "CONOUT$", false)
	defer f.Close()
	if onConsole {
		t.Fatal("on a console")
	}
	if _, err := f.WriteString("x"); err != nil {
		t.Errorf("write: %v", err)
	}
	if b, err := io.ReadAll(f); err != nil || len(b) != 0 {
		t.Errorf("read %q, %v; want the end at once", b, err)
	}
}

func TestInterruptHandler(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := interruptHandler(cancel)
	if !h(ctrlCEvent) || ctx.Err() == nil {
		t.Fatal("the first Ctrl+C must cancel the command and leave the process running")
	}
	if h(ctrlCEvent) {
		t.Fatal("the second Ctrl+C must be left to Windows, which ends the process")
	}

	const closeEvent = 2
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	returned := make(chan bool, 1)
	h = interruptHandler(cancel)
	go func() { returned <- h(closeEvent) }()
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("closing the console did not cancel the command")
	}
	select {
	case <-returned:
		t.Fatal("the handler of a closed console returned: Windows would end the process before its cleanup")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestHelpMentionsCommands(t *testing.T) {
	var r reported
	parseArgs([]string{"--help"}, r.report)
	if len(r.msgs) != 1 || !strings.HasSuffix(r.msgs[0], commandUsage) {
		t.Fatalf("help %q", r.msgs)
	}
}
