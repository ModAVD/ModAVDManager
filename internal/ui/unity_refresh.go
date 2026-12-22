package ui

import (
	"context"
	"net/http"

	"modavd/internal/emu"
	"modavd/internal/errs"
)

type unityRefreshBackend interface {
	UnityRefreshStatus(context.Context, int, string) (emu.UnityRefreshInfo, error)
	SetUnityRefresh(context.Context, int, bool) (emu.UnityRefreshInfo, error)
	TestUnityRefresh(context.Context, int, string, bool) (emu.UnityRefreshInfo, error)
	PrepareUnityRefresh(context.Context, int, bool) (emu.UnityRefreshInfo, error)
}

func (s *server) handleUnityRefreshStatus(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	b, ok := s.mgr.(unityRefreshBackend)
	if !ok {
		writeJSON(w, http.StatusOK, emu.UnityRefreshInfo{Index: i, State: "unavailable"})
		return
	}
	res, err := b.UnityRefreshStatus(r.Context(), i, r.URL.Query().Get("package"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
func (s *server) handleUnityRefreshSetting(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if !ok || !decode(w, r, &body) {
		return
	}
	if body.Enabled == nil {
		writeError(w, errs.New(errs.InvalidArgument, "Enabled preference required"))
		return
	}
	b, ok := s.mgr.(unityRefreshBackend)
	if !ok {
		writeError(w, errs.New(errs.Unsupported, "Unity refresh unavailable"))
		return
	}
	release, err := s.beginInstanceAction(kindSettings, i)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()
	res, err := b.SetUnityRefresh(detached(r), i, *body.Enabled)
	if err != nil {
		writeError(w, err)
		return
	}
	s.hub.requestRefresh()
	writeJSON(w, http.StatusOK, res)
}
func (s *server) handleUnityRefreshTest(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	var body struct {
		Package   string `json:"package"`
		Confirmed bool   `json:"confirmed"`
	}
	if !ok || !decode(w, r, &body) {
		return
	}
	if !body.Confirmed || body.Package == "" {
		writeError(w, errs.New(errs.InvalidArgument, "Explicit application test confirmation required"))
		return
	}
	if _, ok := s.mgr.(unityRefreshBackend); !ok {
		writeError(w, errs.New(errs.Unsupported, "Unity refresh unavailable"))
		return
	}
	s.respondJob(w)(s.startJob(kindUnityRefresh, i, func(ctx context.Context, j *job, b backend) (any, error) {
		manager, ok := b.(unityRefreshBackend)
		if !ok {
			return nil, errs.New(errs.Unsupported, "Unity refresh unavailable")
		}
		return manager.TestUnityRefresh(ctx, i, body.Package, true)
	}))
}

func (s *server) handleUnityRefreshPrepare(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	var body struct{ Confirmed bool }
	if !ok || !decode(w, r, &body) {
		return
	}
	if !body.Confirmed {
		writeError(w, errs.New(errs.InvalidArgument, "Explicit component download confirmation required"))
		return
	}
	if _, ok := s.mgr.(unityRefreshBackend); !ok {
		writeError(w, errs.New(errs.Unsupported, "Unity refresh unavailable"))
		return
	}
	s.respondJob(w)(s.startRootJob(kindUnityRefreshPrepare, func(ctx context.Context, j *job, b backend) (any, error) {
		manager, ok := b.(unityRefreshBackend)
		if !ok {
			return nil, errs.New(errs.Unsupported, "Unity refresh unavailable")
		}
		return manager.PrepareUnityRefresh(ctx, i, true)
	}))
}
