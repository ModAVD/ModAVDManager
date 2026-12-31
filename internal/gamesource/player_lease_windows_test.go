// SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"modavd/internal/errs"
)

func TestPlayerLeaseBetweenProcesses(t *testing.T) {
	s := Source{Kind: "mumu", Index: 0, BrowseID: "dialog"}
	if len(os.Args) >= 3 && os.Args[len(os.Args)-2] == "--fixture" {
		alias := installation{kind: s.Kind, exe: filepath.Join(os.Args[len(os.Args)-1], "nx_main", "MuMuManager.exe")}
		key := playerKey(alias, s)
		if release, err := lockPlayer(key); errs.CodeOf(err) != errs.Busy || release != nil {
			t.Fatalf("second process did not see busy lease: %v", err)
		}
		key.Index++
		release, err := lockPlayer(key)
		if err != nil {
			t.Fatal(err)
		}
		release()
		return
	}
	root := t.TempDir()
	i := installation{kind: s.Kind, exe: filepath.Join(root, "shell", "MuMuManager.exe"),
		run: func(context.Context, ...string) ([]byte, error) { return []byte(mumuReadyDict), nil }}
	_, release, err := i.acquire(t.Context(), s, false)
	if err != nil {
		t.Fatal(err)
	}
	key := playerKey(i, s)
	browse(key, s.BrowseID, true)
	release()
	defer browse(key, s.BrowseID, false)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestPlayerLeaseBetweenProcesses$", "--", "--fixture", root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("probe failed: %v: %s", err, out)
	}
	browse(key, s.BrowseID, false)
	unlock, err := lockPlayer(key)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}
