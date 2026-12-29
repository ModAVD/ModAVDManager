package ui

import (
	"context"
	"net/http"

	"modavd/internal/components"
	"modavd/internal/errs"
)

// The runtimes of the frame generation test: download one, and what the graphics cards can do with those that are here.

func (s *server) handleFetchFrameGen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID            string `json:"id"`
		AcceptLicense bool   `json:"accept_license"`
		LicenseSHA256 string `json:"license_sha256"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !req.AcceptLicense || !isSHA256Hex(req.LicenseSHA256) {
		writeError(w, errs.New(errs.Usage, "下载补帧组件必须明确同意许可协议").
			WithAdvice("先用 GET /api/components/framegen-license 取许可协议，再发送 accept_license: true 和它的 license_sha256"))
		return
	}
	if err := s.checkFree(kindFrameGenFetch, rootJobIndex); err != nil {
		writeError(w, err)
		return
	}
	s.respondJob(w)(s.startJobFor(kindFrameGenFetch, rootJobIndex, req.ID, func(ctx context.Context, j *job, _ backend) (any, error) {
		return s.jobDiag(j).FetchFrameGen(ctx, req.ID, req.LicenseSHA256, func(p DiagProgress) { s.setDiagProgress(j, p) })
	}))
}

func (s *server) handleFrameGenLicense(w http.ResponseWriter, r *http.Request) {
	text, err := s.diag.FrameGenLicense(r.Context(), r.URL.Query().Get("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"license": text, "license_sha256": components.LicenseSHA256(text)})
}

func (s *server) handleRemoveFrameGen(w http.ResponseWriter, r *http.Request) {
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
	if err := s.diag.RemoveFrameGen(req.ID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}

func (s *server) handleFrameGenCapabilities(w http.ResponseWriter, r *http.Request) {
	caps, err := s.diag.FrameGenCapabilities(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"capabilities": caps})
}
