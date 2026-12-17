package ui

import (
	"context"
	"net/http"

	"modavd/internal/errs"
)

// This reports only the existing app-root status; it cannot start an instance
// or modify any of its settings.
func (s *server) handleAppRootStatus(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.AppRoot(r.Context(), i, "status")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) handleAppRoot(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if !ok || !decode(w, r, &body) {
		return
	}
	if body.Enabled == nil {
		writeError(w, errs.New(errs.InvalidArgument, "请指定 enabled 为 true 或 false"))
		return
	}
	action := "off"
	if *body.Enabled {
		action = "on"
	}
	s.respondJob(w)(s.startJob(kindAppRoot, i, func(ctx context.Context, j *job, b backend) (any, error) {
		s.setProgress(j, jobProgress{Step: kindAppRoot, Message: "正在修改应用 root 设置", Total: progressTotal})
		return b.AppRoot(ctx, i, action)
	}))
}
