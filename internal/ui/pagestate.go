package ui

import (
	"net/http"

	"modavd/internal/errs"
	"modavd/internal/pagestate"
)

// What the page remembers between runs (ModAVD/ModAVD#827): the layout of the instance cards and the reminders already
// seen, kept by internal/pagestate for the Windows user and this installation.

// handlePageState is GET /api/page-state.
func (s *server) handlePageState(w http.ResponseWriter, r *http.Request) {
	state, err := pagestate.Load(s.root.Dir)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

// handleSetPageState is PUT /api/page-state {"layout":{…}, "see":[…], "unsee":[…]}, at least one of them: the layout
// replaces the saved one as a whole, the keys are put into what was seen and taken out of it.
func (s *server) handleSetPageState(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Layout *pagestate.Layout `json:"layout"`
		See    []string          `json:"see"`
		Unsee  []string          `json:"unsee"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Layout == nil && req.See == nil && req.Unsee == nil {
		writeError(w, errs.New(errs.Usage, "缺少 layout、see 或 unsee"))
		return
	}
	state, err := pagestate.Save(s.root.Dir, pagestate.Change{Layout: req.Layout, See: req.See, Unsee: req.Unsee})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}
