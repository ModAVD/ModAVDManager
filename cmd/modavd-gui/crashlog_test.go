package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/logx"
	"modavd/internal/report"
	"modavd/internal/testutil"
)

const crashEnv = "MODAVD_TEST_CRASH" // which one, and the folder for its record

// crashes are the ways to die that no recover sees. The test runs itself again to die in one of them.
var crashes = map[string]func(){
	"goroutine": func() {
		go func() { panic("crash of the test") }()
		select {}
	},
}

func TestCrashLeavesRecord(t *testing.T) {
	if name, dir, ok := strings.Cut(os.Getenv(crashEnv), "|"); ok {
		keepCrashes(dir, false, logx.Nop())
		crashes[name]()
		return
	}
	want := map[string][]string{
		"goroutine": {"panic: crash of the test", "crashlog_test.go"},
		"dll":       {"Exception 0xc0000005", "crashlog_windows_test.go"},
	}
	for name := range crashes {
		t.Run(name, func(t *testing.T) {
			dir := testutil.TempDir(t)
			cmd := exec.Command(os.Args[0], "-test.run=^TestCrashLeavesRecord$")
			cmd.Env = append(os.Environ(), crashEnv+"="+name+"|"+dir)
			var exit *exec.ExitError
			if err := cmd.Run(); !errors.As(err, &exit) {
				t.Fatalf("the child did not crash: %v", err)
			}
			got, err := os.ReadFile(filepath.Join(dir, report.CrashLogName))
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range want[name] {
				if !strings.Contains(string(got), s) {
					t.Errorf("no %q in the record:\n%s", s, got)
				}
			}
		})
	}
}

func TestKeepCrashesTellsOfTheLastOne(t *testing.T) {
	path := filepath.Join(testutil.TempDir(t), report.CrashLogName)
	start := func(unclean bool) string {
		var said []string
		// what keepCrashes does before it takes the crashes over: this process goes on
		tellLastCrash(path, unclean, logx.New(func(_ logx.Level, msg string) { said = append(said, msg) }))
		return strings.Join(said, "\n")
	}
	if got := start(false); got != "" {
		t.Errorf("a first start says %q", got)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := start(false); got != "" {
		t.Errorf("after a normal exit it says %q", got)
	}
	if got := start(true); !strings.Contains(got, "没有正常退出，也没有崩溃记录") {
		t.Errorf("after being ended from outside it says %q", got)
	}
	for _, text := range []string{"one", "two"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := start(true); !strings.Contains(got, "崩溃，记录在 "+path+".1") || strings.Contains(got, "\n") {
			t.Errorf("after a crash it says %q", got)
		}
		if old, err := os.ReadFile(path + ".1"); err != nil || string(old) != text {
			t.Errorf(".1 is %q (%v), want %q", old, err, text)
		}
	}
	if got := start(false); got != "" {
		t.Errorf("a crash is told twice: %q", got)
	}
}
