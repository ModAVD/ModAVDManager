// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"context"
	"net/http"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
)

// handleGameList lists the sources an import into instance ?target= can use: this root's classic instances only
// for a new-engine target (none without a target), so the dialog never offers a source the import would refuse.
func (s *server) handleGameList(w http.ResponseWriter, r *http.Request) {
	target := -1
	if q := r.URL.Query().Get("target"); q != "" {
		i, err := parseIndex(q)
		if err != nil {
			writeError(w, err)
			return
		}
		target = i
	}
	rows, err := s.mgr.SourcePlayers(r.Context(), target)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// Keep the source index optional on the wire: zero is a real instance.
type sourceInput struct {
	Player   string `json:"player"`
	Index    *int   `json:"source"`
	Install  string `json:"installation,omitempty"`
	BrowseID string `json:"browse_id,omitempty"`
}

// browseTarget is the instance a browse is for: a local ModAVD source is only started for a target the import can
// go into. Optional on the wire (0 is a real instance); -1 = none.
type browseTarget struct {
	Target *int `json:"target"`
}

func (b browseTarget) index() int {
	if b.Target == nil {
		return -1
	}
	return *b.Target
}

func (in sourceInput) selection() (gamesource.Source, bool) {
	if in.Index == nil {
		return gamesource.Source{}, false
	}
	source := gamesource.Source{Kind: in.Player, Index: *in.Index, Install: in.Install}
	return source, source.Valid() && sourceBrowseID.MatchString(in.BrowseID)
}

func (s *server) handleGameBrowse(w http.ResponseWriter, r *http.Request) {
	var b struct {
		sourceInput
		browseTarget
		Package string `json:"package"`
		Path    string `json:"path"`
		Names   bool   `json:"names"`
	}
	if !decode(w, r, &b) {
		return
	}
	source, valid := b.selection()
	if !valid {
		writeError(w, errs.New(errs.InvalidArgument, "请选择源模拟器和实例"))
		return
	}
	finish, err := s.openSourceBrowse(source, b.BrowseID)
	if err != nil {
		writeError(w, err)
		return
	}
	ctx := r.Context()
	if source.Kind == "modavd" {
		ctx = emu.WithManagedSourceBrowse(ctx)
	}
	finished := false
	defer func() {
		if !finished {
			_ = finish(false)
		}
	}()
	var rows any
	if b.Package == "" && b.Names {
		rows, err = s.mgr.BrowseSourceApps(ctx, source, b.index())
	} else if b.Package == "" && source.Kind == "modavd" {
		rows, err = s.mgr.SourceApps(ctx, source, b.index())
	} else if b.Package == "" {
		rows, err = s.mgr.SourcePackages(ctx, source)
	} else {
		rows, err = s.mgr.SourceFiles(ctx, source, b.Package, b.Path, b.index())
	}
	cleanup := finish(err == nil && ctx.Err() == nil)
	finished = true
	err = combineBrowseErrors(err, cleanup)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// handleGameEstimate is the time of importing the chosen apps of a local ModAVD instance into the instance of the
// dialog, worked out from the sizes the listing gave: nothing is scanned and nothing started.
func (s *server) handleGameEstimate(w http.ResponseWriter, r *http.Request) {
	var b struct {
		sourceInput
		browseTarget
		Games []emu.ImportEstimateGame `json:"games"`
	}
	if !decode(w, r, &b) {
		return
	}
	source, valid := b.selection()
	// Only a local ModAVD source needs the instance to import into (its start depends on it); a vendor emulator does not.
	if !valid || len(b.Games) == 0 || source.Kind == "modavd" && b.index() < 0 {
		writeError(w, errs.New(errs.InvalidArgument, "请选择源实例、目标实例和游戏"))
		return
	}
	est, err := s.mgr.EstimateImportGames(r.Context(), b.index(), source, b.Games)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, est)
}

// handleGameBrowseEnd says the page is done browsing a source (dialog closed, another source picked): a
// source instance this process started just for that is shut down again.
func (s *server) handleGameBrowseEnd(w http.ResponseWriter, r *http.Request) {
	var b sourceInput
	if !decode(w, r, &b) {
		return
	}
	source, valid := b.selection()
	if !valid {
		writeError(w, errs.New(errs.InvalidArgument, "游戏源或浏览会话编号无效"))
		return
	}
	if err := s.endSourceBrowse(source, b.BrowseID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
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
	// A local instance source moves whole resource directories; refuse a subdirectory list before the job (and so
	// before any source boot or write) rather than letting it look honored.
	if err := emu.CheckLocalImportData(source, b.Games); err != nil {
		writeError(w, err)
		return
	}
	release, err := s.holdImportSource(source)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := s.startJob(kindGameImport, i, func(ctx context.Context, j *job, m backend) (result any, jobErr error) {
		defer func() { jobErr = combineBrowseErrors(jobErr, release()) }()
		if source.Kind == "modavd" {
			ctx = emu.WithManagedSourceBrowse(ctx)
			// The admitted job, not delivery of its HTTP 202, consumes the
			// submitting dialog's ticket. Other dialogs are untouched.
			s.consumeImportBrowse(source, b.BrowseID)
		}
		return m.ImportGames(ctx, i, source, b.Games, s.progressFn(j))
	})
	if err != nil {
		err = combineBrowseErrors(err, release())
	}
	s.respondJob(w)(view, err)
}
