// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestMuMuRegistryDiscovery(t *testing.T) {
	const uninstall = "SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\"
	for _, tc := range []struct {
		key, dir, uninstallCommand string
		view                       uint32
	}{
		{"MuMuPlayer", "nx_main", "", syscall.KEY_WOW64_64KEY},
		{"YXArkNights-12.0", "shell", `"%s" /S`, syscall.KEY_WOW64_32KEY},
		{"MuMuPlayer-12.0", "shell", `"%s" /S`, syscall.KEY_WOW64_64KEY},
		{"MuMuPlayer-15.0", "nx_main", "", syscall.KEY_WOW64_32KEY},
		{"MuMuPlayerGlobal-12.0", "shell", "", syscall.KEY_WOW64_64KEY},
		{"MuMuPlayerGlobal-15.0", "nx_main", `%s /S`, syscall.KEY_WOW64_32KEY},
	} {
		t.Run(tc.key, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "MuMu install")
			want := filepath.Join(root, tc.dir, "MuMuManager.exe")
			if err := os.MkdirAll(filepath.Dir(want), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(want, nil, 0o600); err != nil {
				t.Fatal(err)
			}

			records := mumuRegistryRecords(func(key, value string, view uint32) string {
				if key != uninstall+tc.key || view != tc.view {
					return ""
				}
				switch value {
				case "DisplayName":
					return "Test " + tc.key
				case "InstallLocation":
					if tc.uninstallCommand == "" {
						return root
					}
					return filepath.Join(root, "missing")
				case "UninstallString":
					if tc.uninstallCommand != "" {
						return fmt.Sprintf(tc.uninstallCommand, filepath.Join(root, "uninstall.exe"))
					}
				}
				return ""
			})
			found := mumuInstallationsOf(records)
			resolved, err := filepath.EvalSymlinks(want)
			if err != nil {
				t.Fatal(err)
			}
			if len(found) != 1 || !strings.EqualFold(found[0].exe, resolved) || found[0].edition != "Test "+tc.key {
				t.Fatalf("found %+v, want %q", found, want)
			}
		})
	}
}
