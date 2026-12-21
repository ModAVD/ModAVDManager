// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/logx"
	"modavd/internal/testutil"
)

// TestAppNamesWithoutLabelSh runs appNames' guest script in a POSIX sh with a fake dumpsys: the last package
// having no nonLocalizedLabel is ordinary data (grep exits 1), while a dumpsys that fails is an error.
func TestAppNamesWithoutLabelSh(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := testutil.TempDir(t)
	if strings.ContainsAny(dir, " \t") {
		t.Skip("the temporary directory has a space in its path (the guest's never do)")
	}
	dumpsys := "#!/bin/sh\ncase \"$2\" in\ncom.a) echo 'nonLocalizedLabel=Alpha' ;;\ncom.b) exit 0 ;;\ncom.fail) exit 2 ;;\nesac\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "dumpsys"), []byte(dumpsys), 0o755); err != nil {
		t.Fatal(err)
	}
	d := importDevice{m: &Service{Log: logx.Nop()}, exec: func(ctx context.Context, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, sh, "-c", args[len(args)-1])
		cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.Output()
		return string(out), err
	}}
	names, err := appNames(context.Background(), d, []string{"com.a", "com.b"})
	if err != nil {
		t.Fatal(err)
	}
	if names["com.a"] != "Alpha" || names["com.b"] != "com.b" {
		t.Fatalf("names=%v", names)
	}
	if _, err := appNames(context.Background(), d, []string{"com.a", "com.fail"}); err == nil {
		t.Fatal("a failing dumpsys was not reported")
	}
}
