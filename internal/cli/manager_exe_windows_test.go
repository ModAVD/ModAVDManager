package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/mcp"
	"modavd/internal/root"
)

func TestIsCommandLine(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{[]string{"list"}, true},
		{[]string{"start", "3", "--window"}, true},
		{[]string{"help"}, true},
		{[]string{"help", "start"}, true},
		{[]string{"start", "--help"}, true},
		{[]string{"--help", "start"}, true},
		{[]string{"restart", "3"}, true}, // says what to run instead
		{[]string{"--root", `D:\r`, "keymap", "show", "0"}, true},
		{[]string{`--root=D:\r`, "list"}, true},
		{[]string{"--json", "status", "3"}, true},
		{[]string{"--quiet", "--root", `D:\r`, "stop", "3"}, true},
		{[]string{"--json", "no-such-command"}, true},
		{[]string{"update", "install"}, true},
		{[]string{"mcp"}, true},

		{nil, false},
		{[]string{"--help"}, false},
		{[]string{"-h"}, false},
		{[]string{"--root", `D:\r`}, false},
		{[]string{"--root", "list"}, false}, // a folder of that name
		{[]string{"--root"}, false},
		{[]string{"--start", "3"}, false},
		{[]string{"--root", `D:\r`, "--start", "3", "--launch", "list"}, false},
		{[]string{"--port", "0", "--no-window"}, false},
		{[]string{"--no-window", "list"}, false},
		{[]string{"no-such-command"}, false},
		{[]string{`D:\dropped.apk`}, false},
		{[]string{"--", "list"}, false},
	} {
		if got := IsCommandLine(c.args); got != c.want {
			t.Errorf("IsCommandLine(%q) = %v, want %v", c.args, got, c.want)
		}
	}
}

// runAs runs args with every way out of the command line closed; reached tells whether the command got to one.
func runAs(managerExe bool, args ...string) (r result, reached bool) {
	d := defaultDeps()
	d.managerExe = managerExe
	d.resolveRoot = func(string) (*root.Root, error) {
		reached = true
		return nil, errs.New(errs.NotFound, "没有根目录")
	}
	d.serveMCP = func(context.Context, io.Reader, io.Writer, mcp.Options) error {
		reached = true
		return nil
	}
	var out, errb bytes.Buffer
	code := run(context.Background(), args, strings.NewReader(""), &out, &errb, d)
	return result{code, out.String(), errb.String()}, reached
}

func TestManagerExeRefusals(t *testing.T) {
	for _, c := range []struct {
		args []string
		name string
	}{
		{[]string{"mcp"}, "mcp"},
		{[]string{"--root", `D:\r`, "mcp"}, "mcp"},
		{[]string{"update", "install"}, "update install"},
		{[]string{"update", "INSTALL", "--source", "github"}, "update install"},
		{[]string{"--quiet", "update", "recover"}, "update recover"},
	} {
		r, reached := runAs(true, c.args...)
		if reached || r.code != 4 || r.stdout != "" {
			t.Errorf("%q: reached %v, exit %d, stdout %q; want a refusal with exit code 4", c.args, reached, r.code, r.stdout)
		}
		for _, want := range []string{"ModAVD.exe 不能运行 " + c.name, `tools\modavd.exe ` + c.name} {
			if !strings.Contains(r.stderr, want) {
				t.Errorf("%q: stderr %q lacks %q", c.args, r.stderr, want)
			}
		}
		if _, reached := runAs(false, c.args...); !reached {
			t.Errorf("%q: modavd.exe refused it too", c.args)
		}
	}

	r, _ := runAs(true, "--json", "update", "install")
	e, _ := envelope(t, r.stdout)["error"].(map[string]any)
	if r.code != 4 || e["code"] != errs.Unsupported {
		t.Errorf("--json: exit %d, error %v", r.code, e)
	}
}

func TestManagerExeRunsTheRest(t *testing.T) {
	for _, args := range [][]string{{"update"}, {"update", "status"}, {"update", "check"}, {"update", "prepare"}, {"usage"}} {
		if r, reached := runAs(true, args...); !reached {
			t.Errorf("%q did not run: exit %d, stderr %q", args, r.code, r.stderr)
		}
	}
	for _, args := range [][]string{{"help", "mcp"}, {"mcp", "--help"}, {"update", "install", "--help"}, {"version"}} {
		if r, _ := runAs(true, args...); r.code != 0 || r.stdout == "" {
			t.Errorf("%q: exit %d, stdout %q", args, r.code, r.stdout)
		}
	}
}
