// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/i18n"
)

// One manager session owns these installations. Keep paths off the wire, and
// never hold the session lock across a native dialog or a vendor command.
type gameFolders struct {
	picker sync.Mutex
	pick   func(string) (string, error)
	apk    func(string) (string, error) // install.go; the picker lock is for both, one dialog at a time
	mu     sync.Mutex
	items  []*gamesource.ManualInstall
}

func (f *gameFolders) snapshot() []*gamesource.ManualInstall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.items)
}

func (f *gameFolders) remember(m *gamesource.ManualInstall) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for j, item := range f.items {
		if item.ID() == m.ID() {
			f.items[j] = m
			return
		}
	}
	f.items = append(f.items, m)
}

func (s *server) handleGamePick(w http.ResponseWriter, r *http.Request) {
	if !decode(w, r, &struct{}{}) {
		return
	}
	if !s.folders.picker.TryLock() {
		writeError(w, errs.New(errs.Busy, "正在选择模拟器安装目录"))
		return
	}
	defer s.folders.picker.Unlock()
	pick := s.folders.pick
	if pick == nil {
		pick = pickGameFolder
	}
	dir, err := pick(i18n.T("请选择可信的 MuMu 或雷电安装目录，将运行其中的控制程序"))
	if err != nil {
		writeError(w, err)
		return
	}
	if dir == "" || r.Context().Err() != nil {
		writeJSON(w, http.StatusOK, []gamesource.Player{})
		return
	}
	m, err := gamesource.FromFolder(dir, func() (string, error) {
		return pick(i18n.T("未找到 vms，请选择雷电的实例数据目录，取消可跳过"))
	})
	if err != nil {
		writeError(w, err)
		return
	}
	rows, err := m.List(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	if len(rows) == 0 {
		writeError(w, errs.New(errs.NotFound, "所选安装目录中没有找到模拟器实例"))
		return
	}
	if rows[0].Index < 0 {
		writeError(w, errs.New(errs.NotReady, "无法读取所选模拟器的实例列表").WithAdvice("确认所选目录是源模拟器的安装目录").WithOutput(strings.TrimSpace(rows[0].Message+"\n"+rows[0].Output)))
		return
	}
	if r.Context().Err() == nil {
		s.folders.remember(m)
	}
	writeJSON(w, http.StatusOK, rows)
}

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
	for _, m := range s.folders.snapshot() {
		id := m.ID()
		if slices.ContainsFunc(rows, func(p gamesource.Player) bool { return p.Install == id }) {
			continue
		}
		extra, err := m.List(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		rows = append(rows, extra...)
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *server) handleADBSource(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Port int `json:"port"`
	}
	if !decode(w, r, &b) {
		return
	}
	player, err := s.mgr.ADBSource(r.Context(), b.Port)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, player)
}

// Keep the source index optional on the wire: zero is a real instance.
type sourceInput struct {
	BrowseID string `json:"browse_id,omitempty"`
	Player   string `json:"player"`
	Index    *int   `json:"source"`
	Install  string `json:"installation,omitempty"`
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

func (s *server) selection(in sourceInput) (gamesource.Source, bool) {
	if in.Index == nil {
		return gamesource.Source{}, false
	}
	source := gamesource.Source{Kind: in.Player, Index: *in.Index, Install: in.Install}
	if source.Kind == "mumu" || source.Kind == "ldplayer" {
		if len(in.BrowseID) > 64 {
			return gamesource.Source{}, false
		}
		source.BrowseID = in.BrowseID
		if source.BrowseID == "" {
			source.BrowseID = "legacy"
		}
	}
	if source.Install != "" && source.Kind != "modavd" && source.Kind != "adb" {
		for _, m := range s.folders.snapshot() {
			if source.Install == m.ID() {
				if !m.Discovered() {
					source.Manual = m
				}
				break
			}
		}
	}
	return source, source.Valid() || source.DirectADB()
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
	source, valid := s.selection(b.sourceInput)
	if !valid {
		writeError(w, errs.New(errs.InvalidArgument, "请选择源模拟器和实例"))
		return
	}
	var rows any
	var err error
	if b.Package == "" && b.Names {
		rows, err = s.mgr.BrowseSourceApps(r.Context(), source, b.index())
	} else if b.Package == "" && source.Kind == "modavd" {
		rows, err = s.mgr.SourceApps(r.Context(), source, b.index())
	} else if b.Package == "" {
		rows, err = s.mgr.SourcePackages(r.Context(), source)
	} else {
		rows, err = s.mgr.SourceFiles(r.Context(), source, b.Package, b.Path, b.index())
	}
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
	source, valid := s.selection(b.sourceInput)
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
	if source, valid := s.selection(b); valid {
		// The page may close while this release is in progress. Once accepted,
		// finish the owned boot cleanup within the same bound as an import's
		// cleanup, rather than canceling it when the page disconnects.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Minute)
		defer cancel()
		s.mgr.EndSourceBrowse(cleanup, source)
	}
	writeJSON(w, http.StatusOK, struct{}{})
}

// importTarget names an import: from where, which games and which of their folders. Another choice is another import.
func importTarget(source gamesource.Source, games []emu.ImportGame) string {
	names := make([]string, len(games))
	for k, g := range games {
		names[k] = strings.Join(append([]string{g.Package}, slices.Sorted(slices.Values(g.Data))...), "+")
	}
	slices.Sort(names)
	from := fmt.Sprintf("%s-%d", source.Kind, source.Index)
	if source.Install != "" {
		from += "@" + source.Install // the same index in another installation is another instance
	}
	return from + " " + strings.Join(names, " ")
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
	source, valid := s.selection(b.sourceInput)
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
	s.respondJob(w)(s.startJobFor(kindGameImport, i, importTarget(source, b.Games), func(ctx context.Context, j *job, m backend) (any, error) {
		res, err := m.ImportGames(ctx, i, source, b.Games, s.progressFn(j))
		if err == nil || len(res) > 0 { // a partial import added apps too
			s.refreshApps(i)
		}
		return res, err
	}))
}
