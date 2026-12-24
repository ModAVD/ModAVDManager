// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"modavd/internal/errs"
)

var ldInstanceDir = regexp.MustCompile(`(?i)^leidian\d+$`)

// ldHasInstances looks for the folder of any instance (leidian0) in vms.
func ldHasInstances(vms string) bool {
	entries, err := os.ReadDir(vms)
	return err == nil && slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.IsDir() && ldInstanceDir.MatchString(e.Name()) })
}

// ManualInstall is a session-local choice, never a path supplied by the web page.
type ManualInstall struct {
	install installation
}

func (m *ManualInstall) ID() string { return m.install.id() }

// Discovered tells whether the installation is found without the choice, too.
// Then it needs no pinned control program, which an update of the emulator
// replaces.
func (m *ManualInstall) Discovered() bool {
	return slices.ContainsFunc(installed(m.install.kind), func(i installation) bool {
		_, ok := i.forID(m.ID())
		return ok
	})
}

func (m *ManualInstall) List(ctx context.Context) ([]Player, error) {
	return listAll(ctx, []installation{m.install})
}

// FromFolder checks only the vendor layouts under the chosen installation.
// A separate LDPlayer data directory can be selected if vms is missing or has
// no instance: LDPlayer can keep them elsewhere.
func FromFolder(dir string, pickData func() (string, error)) (*ManualInstall, error) {
	missing := errs.New(errs.NotFound, "请选择包含 nx_main、shell 或 ldconsole.exe 的模拟器安装目录")
	if !filepath.IsAbs(dir) || strings.HasPrefix(dir, `\\`) {
		return nil, missing
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil || strings.HasPrefix(root, `\\`) {
		return nil, missing
	}
	var i installation
	// A user who picked shell explicitly should never run a sibling nx_main.
	base := filepath.Base(root)
	if exe := filepath.Join(root, "MuMuManager.exe"); (strings.EqualFold(base, "nx_main") || strings.EqualFold(base, "shell")) && isFile(exe) {
		i = installation{kind: "mumu", exe: exe, data: filepath.Join(filepath.Dir(root), "vms"), edition: "MuMu"}
	} else if found := mumuInstallations([]mumuRecord{{root, "MuMu"}}); len(found) != 0 {
		i = found[0]
	} else if exe := filepath.Join(root, "ldconsole.exe"); isFile(exe) {
		i = installation{kind: "ldplayer", exe: exe, data: filepath.Join(root, "vms"), edition: "LDPlayer"}
	} else {
		return nil, missing
	}
	// Do not follow a redirected control program outside the selected folder.
	info, err := os.Lstat(i.exe)
	if err != nil || !info.Mode().IsRegular() || keymapIsLink(info) {
		return nil, missing
	}
	if parent, err := os.Lstat(filepath.Dir(i.exe)); err != nil || keymapIsLink(parent) {
		return nil, missing
	}
	f, err := os.Open(i.exe)
	if err != nil {
		return nil, missing
	}
	pinned, err := f.Stat()
	plain := err == nil && keymapPlainFile(f, pinned)
	f.Close()
	if !plain {
		return nil, missing
	}
	if i.kind == "ldplayer" {
		i.edition = ldFolderEdition(i.exe)
		if pickData != nil && !ldHasInstances(i.data) {
			data, err := pickData()
			if err != nil {
				return nil, err
			}
			if data != "" {
				if st, err := os.Stat(data); !filepath.IsAbs(data) || err != nil || !st.IsDir() {
					return nil, errs.New(errs.InvalidArgument, "请选择雷电的实例数据目录")
				}
				i.data = filepath.Clean(data)
				i = i.withLongID()
			}
		}
	}
	i.pinned = pinned
	return &ManualInstall{install: i}, nil
}
