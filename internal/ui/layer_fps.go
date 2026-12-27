package ui

import (
	"net/http"

	"modavd/internal/emu"
	"modavd/internal/errs"
)

// The normal API host and session checks run before this handler. A GET is
// one sample. Do not trigger a measurement for HEAD, which also matches GET.
func (s *server) handleLayerFPS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) > 0 {
		writeError(w, errs.New(errs.InvalidArgument, "测量前台图层帧率只接受实例编号"))
		return
	}
	result, err := emu.MeasureLayerFPS(r.Context(), i, s.mgr.Shell)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
