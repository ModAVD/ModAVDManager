// SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflinePathsOnlyStoppedUnambiguousDisks(t *testing.T) {
	for _, test := range []struct {
		kind, subdir, ext, reply string
		ok                       bool
	}{
		{"mumu", "MuMuPlayer-12.0-0", ".vdi", mumuOffDict, true},
		{"mumu", "MuMuPlayer-12.0-0", ".vdi", mumuReadyDict, false},
		{"mumu", "MuMuPlayer-12.0-0", ".vdi", `{"index":0,"name":"unknown"}`, false},
		{"mumu", "MuMuPlayer-12.0-0", ".vdi", `{"index":0,"name":"error","is_process_started":false,"error_code":4}`, false},
		{"ldplayer", "leidian0", ".vmdk", "0,LD,0,0,0,-1,-1", true},
		{"ldplayer", "leidian0", ".vdi", "0,LD,0,0,0,-1,-1", true},
		{"ldplayer", "leidian0", ".vdi", "0,LD,0,0,0,451,-1", false},
	} {
		t.Run(test.subdir+test.ext, func(t *testing.T) {
			root := keymapFixtureRoot(t)
			i := installation{kind: test.kind, exe: filepath.Join(root, "nx_main", "MuMuManager.exe"), data: filepath.Join(root, "vms")}
			i.run = func(_ context.Context, args ...string) ([]byte, error) {
				if cmd := strings.Join(args, " "); cmd != "info -v all" && cmd != "list2" {
					t.Fatalf("unexpected command %s", cmd)
				}
				return []byte(test.reply), nil
			}
			dir := filepath.Join(i.data, test.subdir)
			data := filepath.Join(dir, "data"+test.ext)
			putKeymapFixture(t, data, "test")
			s := Source{Kind: test.kind}
			var card string
			if test.kind == "ldplayer" {
				if _, _, err := i.offlinePaths(t.Context(), s); err == nil {
					t.Fatal("missing card accepted")
				}
				card = filepath.Join(dir, "sdcard"+test.ext)
				putKeymapFixture(t, card, "test")
			}
			gotData, gotCard, err := i.offlinePaths(t.Context(), s)
			if !test.ok {
				if err == nil || gotData != "" || gotCard != "" {
					t.Fatal("read unknown or running instance")
				}
				return
			}
			if err != nil || data != gotData || card != gotCard {
				t.Fatalf("paths %s %s %v", gotData, gotCard, err)
			}
			if test.kind == "mumu" {
				putKeymapFixture(t, filepath.Join(i.data, "MuMuPlayer-15.0-0", "data.vdi"), "test")
			} else {
				putKeymapFixture(t, filepath.Join(dir, "data.vdi"), "test")
				putKeymapFixture(t, filepath.Join(dir, "data.vmdk"), "test")
			}
			if _, _, err := i.offlinePaths(t.Context(), s); err == nil {
				t.Fatal("ambiguous disks accepted")
			}
		})
	}
}
