// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"modavd/internal/errs"
)

func TestManualInstall(t *testing.T) {
	t.Setenv("ProgramFiles", "")
	t.Setenv("SystemDrive", "")
	saved := mumuRecords
	t.Cleanup(func() { mumuRecords = saved })
	mumuRecords = func() []mumuRecord { t.Fatal("manual lookup read the registry"); return nil }
	unexpected := func() (string, error) { t.Fatal("unexpected data picker"); return "", nil }
	for _, sub := range []string{"nx_main", "shell"} {
		dir := filepath.Join(t.TempDir(), "自定义 MuMu")
		exe := filepath.Join(dir, sub, "MuMuManager.exe")
		if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, nil, 0600); err != nil {
			t.Fatal(err)
		}
		m, err := FromFolder(dir, unexpected)
		if err != nil {
			t.Fatal(err)
		}
		same, err := FromFolder(filepath.Dir(exe), unexpected)
		if err != nil {
			t.Fatal(err)
		}
		found := mumuInstallations([]mumuRecord{{dir, "registered"}})
		if len(found) != 1 {
			t.Fatalf("registered installations: %d", len(found))
		}
		if same.ID() != m.ID() || m.ID() != found[0].id() {
			t.Fatalf("installation IDs: root=%q subdir=%q registered=%q", m.ID(), same.ID(), found[0].id())
		}
		m.install.run = func(_ context.Context, args ...string) ([]byte, error) {
			if strings.Join(args, " ") != "info -v all" {
				t.Fatalf("unexpected vendor command %v", args)
			}
			return []byte(mumuReadyDict), nil
		}
		s := Source{Kind: "mumu", Install: m.ID(), Manual: m}
		for _, fn := range []func(context.Context, Source) (Player, error){Ready, Connect} {
			if p, err := fn(t.Context(), s); err != nil || p.Install != m.ID() || p.Port != 16384 {
				t.Fatalf("manual source: %+v, %v", p, err)
			}
		}
		s.Install = "another"
		if _, err := locate(s); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("wrong ID accepted: %v", err)
		}
		if err := os.WriteFile(exe, []byte("changed"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := same.install.list(t.Context()); errs.CodeOf(err) != errs.NotFound {
			t.Fatalf("changed program: %v", err)
		}
	}
}

func TestManualLDPlayerData(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "LDPlayer14")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ldconsole.exe"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	m, err := FromFolder(dir, func() (string, error) { return data, nil })
	if err != nil || m.install.data != data || m.install.edition != ldPlayer14Edition {
		t.Fatalf("separate data: %+v, %v", m, err)
	}
	m.install.run = func(_ context.Context, args ...string) ([]byte, error) {
		if strings.Join(args, " ") != "list2" {
			t.Fatalf("unexpected vendor command %v", args)
		}
		return []byte("0,Source,0,0,0,-1,-1"), nil
	}
	rows, err := m.List(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Install != m.ID() || rows[0].Kind != "ldplayer" {
		t.Fatalf("manual LDPlayer: %+v, %v", rows, err)
	}
	// An empty vms folder is what LDPlayer may leave behind when its data is elsewhere.
	defaultData := filepath.Join(dir, "vms")
	if err := os.MkdirAll(filepath.Join(defaultData, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	if again, err := FromFolder(dir, func() (string, error) { return data, nil }); err != nil || again.ID() != m.ID() {
		t.Fatalf("empty vms: %+v, %v", again, err)
	}
	if err := os.Mkdir(filepath.Join(defaultData, "leidian0"), 0700); err != nil {
		t.Fatal(err)
	}
	local, err := FromFolder(dir, func() (string, error) { t.Fatal("unexpected picker"); return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	// Windows CI can return an 8.3 path from t.TempDir.
	want, err := filepath.EvalSymlinks(defaultData)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(local.install.data, want) || local.ID() == m.ID() {
		t.Fatalf("local data=%q want=%q, local ID=%q separate ID=%q", local.install.data, want, local.ID(), m.ID())
	}
	if _, err := FromFolder(filepath.Dir(dir), nil); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("unexpected recursive discovery: %v", err)
	}
}

func TestManualShortPaths(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := func(name string) (string, string) {
		t.Helper()
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		p, err := syscall.UTF16PtrFromString(dir)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]uint16, 32768)
		n, err := syscall.GetShortPathName(p, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 || int(n) >= len(buf) {
			t.Fatalf("GetShortPathName: %d, %v", n, err)
		}
		short := syscall.UTF16ToString(buf[:n])
		if strings.EqualFold(short, dir) {
			t.Skip("test volume does not create 8.3 names")
		}
		return dir, short
	}
	dir, short := alias("Custom MuMu Player")
	if err := os.Mkdir(filepath.Join(dir, "nx_main"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nx_main", "MuMuManager.exe"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	// vms need not exist yet. Keep old import and keymap IDs usable.
	saved := mumuRecords
	t.Cleanup(func() { mumuRecords = saved })
	mumuRecords = func() []mumuRecord { return []mumuRecord{{short, "registered"}} }
	t.Setenv("ProgramFiles", "")
	m, err := FromFolder(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	auto := installed("mumu")
	if len(auto) != 1 || auto[0].id() != m.ID() || !m.Discovered() {
		t.Fatalf("automatic and manual MuMu IDs differ: %+v, %s", auto, m.ID())
	}
	mumuRecords = func() []mumuRecord { return nil }
	if m.Discovered() {
		t.Fatal("only the choice knows this installation")
	}
	mumuRecords = func() []mumuRecord { return []mumuRecord{{short, "registered"}} }
	old := keymapID("mumu\x00" + strings.ToLower(filepath.Join(short, "nx_main", "MuMuManager.exe")) + "\x00" + strings.ToLower(filepath.Join(short, "vms")))
	if old == m.ID() {
		t.Fatal("expected a distinct legacy ID for the 8.3 path")
	}
	for _, id := range []string{old, m.ID()} {
		if i, err := locate(Source{Kind: "mumu", Install: id}); err != nil || i.id() != id {
			t.Fatalf("import lookup %q: %+v, %v", id, i, err)
		}
		if i, err := keymapLookup("mumu", id); err != nil || i.id() != id {
			t.Fatalf("keymap lookup %q: %+v, %v", id, i, err)
		}
	}

	ld, shortLD := alias("Custom LDPlayer")
	data, shortData := alias("Separate LDPlayer data")
	if err := os.WriteFile(filepath.Join(ld, "ldconsole.exe"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	picked, err := FromFolder(ld, func() (string, error) { return shortData, nil })
	if err != nil {
		t.Fatal(err)
	}
	found := ldInstallationsOf([]ldRecord{{"14", shortLD, data}, {"9", ld, shortData}}, "")
	if len(found) != 2 || found[0].id() != picked.ID() || found[1].id() != picked.ID() {
		t.Fatalf("automatic and manual LDPlayer IDs differ: %+v, %s", found, picked.ID())
	}
	all := append(found, picked.install)
	calls := 0
	for j := range all {
		all[j].run = func(context.Context, ...string) ([]byte, error) {
			calls++
			return []byte("0,Source,0,0,0,-1,-1"), nil
		}
	}
	rows, err := listAll(t.Context(), all)
	if err != nil || calls != 1 || len(rows) != 1 || rows[0].Install != picked.ID() {
		t.Fatalf("list calls=%d rows=%+v err=%v", calls, rows, err)
	}
}
