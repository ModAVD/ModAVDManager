package ui

import (
	"net/http"

	"modavd/internal/bootcount"
	"modavd/internal/errs"
)

type bootCountView struct {
	Enabled bool `json:"enabled"`
}

// handleBootCount is GET /api/boot-count: whether this user's boots are counted (internal/bootcount).
func (s *server) handleBootCount(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, bootCountView{bootcount.Enabled()})
}

// handleSetBootCount is PUT /api/boot-count {"enabled":bool}. It also covers boots started by the CLI.
func (s *server) handleSetBootCount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		writeError(w, errs.New(errs.Usage, "缺少 enabled"))
		return
	}
	if err := bootcount.SetEnabled(*req.Enabled); err != nil {
		writeError(w, errs.Wrap(errs.Internal, err, "无法保存使用统计设置").WithOutput(err.Error()))
		return
	}
	s.log.Infof("使用统计: %t", *req.Enabled)
	writeJSON(w, http.StatusOK, bootCountView{bootcount.Enabled()})
}
