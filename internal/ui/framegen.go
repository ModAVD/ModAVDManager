package ui

import (
	"context"
	"net/http"
)

// The runtimes of the frame generation test: download one, and what the graphics cards can do with those that are here.

func (s *server) handleFetchFrameGen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := s.checkFree(kindFrameGenFetch, rootJobIndex); err != nil {
		writeError(w, err)
		return
	}
	s.respondJob(w)(s.startRootJob(kindFrameGenFetch, func(ctx context.Context, j *job, _ backend) (any, error) {
		return s.jobDiag(j).FetchFrameGen(ctx, req.ID, func(p DiagProgress) { s.setDiagProgress(j, p) })
	}))
}

func (s *server) handleFrameGenCapabilities(w http.ResponseWriter, r *http.Request) {
	caps, err := s.diag.FrameGenCapabilities(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"capabilities": caps})
}
