// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
)

func (s *server) handleGameList(w http.ResponseWriter, r *http.Request) {
	rows, err := gamesource.List(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// Keep the source index optional on the wire: zero is a real instance.
type sourceInput struct {
	Player  string `json:"player"`
	Index   *int   `json:"source"`
	Install string `json:"installation,omitempty"`
}

func (in sourceInput) selection() (gamesource.Source, bool) {
	if in.Index == nil {
		return gamesource.Source{}, false
	}
	source := gamesource.Source{Kind: in.Player, Index: *in.Index, Install: in.Install}
	return source, source.Valid()
}

func (s *server) handleGameBrowse(w http.ResponseWriter, r *http.Request) {
	var b struct {
		sourceInput
		RunningOnly bool   `json:"running_only"`
		Package     string `json:"package"`
		Path        string `json:"path"`
	}
	if !decode(w, r, &b) {
		return
	}
	source, valid := b.selection()
	if !valid {
		writeError(w, errs.New(errs.InvalidArgument, "请选择源模拟器和实例"))
		return
	}
	source.RunningOnly = b.RunningOnly
	var rows any
	var err error
	if b.Package == "" {
		rows, err = s.mgr.SourcePackages(r.Context(), source)
	} else {
		rows, err = s.mgr.SourceFiles(r.Context(), source, b.Package, b.Path)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *server) handleGameImport(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	var b struct {
		sourceInput
		Games []emu.ImportGame `json:"games"`
	}
	if !decode(w, r, &b) {
		return
	}
	source, valid := b.selection()
	if !valid || len(b.Games) == 0 {
		writeError(w, errs.New(errs.InvalidArgument, "请选择源实例和游戏"))
		return
	}
	view, err := s.startJob(kindGameImport, i, func(ctx context.Context, j *job, m backend) (any, error) {
		return m.ImportGames(ctx, i, source, b.Games, s.progressFn(j))
	})
	if err == nil {
		if e := s.saveGameSelection(i, b.sourceInput, b.Games); e != nil {
			s.log.Warnf("保存游戏导入选择失败: %s", e)
		}
	}
	s.respondJob(w)(view, err)
}

// Deliberately exclude overwrite permission from the on-disk and GET schemas.
type selectedGame struct {
	Package string   `json:"package"`
	Data    []string `json:"data,omitempty"`
}
type gameSelection struct {
	sourceInput
	Games []selectedGame `json:"games"`
}

func (s *server) gameSelectionPath(i int) string {
	base := host.UserSettingsDir()
	if base == "" {
		return ""
	}
	return filepath.Join(base, "game-import", host.ManagerRootKey(s.root.Dir), strconv.Itoa(i)+".json")
}

func (s *server) saveGameSelection(i int, source sourceInput, games []emu.ImportGame) error {
	path := s.gameSelectionPath(i)
	if path == "" {
		return os.ErrNotExist
	}
	selection := gameSelection{sourceInput: source}
	for _, g := range games {
		selection.Games = append(selection.Games, selectedGame{Package: g.Package, Data: g.Data})
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "selection-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(selection)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func (s *server) handleGameSelection(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	var saved gameSelection
	if data, err := os.ReadFile(s.gameSelectionPath(i)); err == nil && json.Unmarshal(data, &saved) == nil {
		if _, valid := saved.selection(); valid && len(saved.Games) > 0 {
			writeJSON(w, http.StatusOK, saved)
			return
		}
	}
	writeJSON(w, http.StatusOK, nil)
}
