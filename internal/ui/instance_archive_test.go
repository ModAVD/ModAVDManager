// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/root"
)

type archiveCall struct {
	index       int
	path, title string
}

type archiveHTTPProbe struct {
	backend
	calls chan archiveCall
}

func (p archiveHTTPProbe) ExportInstance(ctx context.Context, i int, path string, progress func(emu.Progress)) (*emu.InstanceArchiveResult, error) {
	p.calls <- archiveCall{i, path, ""}
	progress(emu.Progress{Step: "copy", Done: 300, Total: 1000, Message: "copying"})
	<-ctx.Done()
	return nil, errs.Wrap(errs.Canceled, ctx.Err(), "fixture canceled")
}

func (p archiveHTTPProbe) ImportInstance(_ context.Context, path, title string, progress func(emu.Progress)) (*emu.InstanceArchiveResult, error) {
	p.calls <- archiveCall{rootJobIndex, path, title}
	progress(emu.Progress{Step: "done", Done: 1000, Total: 1000, Message: "done"})
	return &emu.InstanceArchiveResult{Path: path, Instance: emu.InstanceInfo{Index: 7, Title: title, Status: emu.StatusOffline}}, nil
}

func TestInstanceArchiveJobs(t *testing.T) {
	dir := t.TempDir()
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	probe := archiveHTTPProbe{calls: make(chan archiveCall, 4)}
	const token = "archive-fixture"
	s, err := newServer(Options{Root: r, token: token, newBackend: func(*logx.Logger) backend { return probe }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.cancel()
		s.jobCancel()
		s.jobs.waitIdle(3 * time.Second)
	})
	s.port = 18759
	const origin = "http://127.0.0.1:18759"
	do := func(method, endpoint, body string, status int, auth bool, from string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, origin+endpoint, strings.NewReader(body))
		if auth {
			req.AddCookie(&http.Cookie{Name: s.cookieName(), Value: token})
		}
		req.Header.Set("Origin", from)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: %d, want %d: %s", method, endpoint, w.Code, status, w.Body)
		}
		return w
	}
	job := func(w *httptest.ResponseRecorder) jobView {
		t.Helper()
		var j jobView
		if err := json.Unmarshal(w.Body.Bytes(), &j); err != nil || j.ID == "" {
			t.Fatalf("job: %v (%s)", err, w.Body)
		}
		return j
	}
	waitJob := func(id string, pred func(jobView) bool) jobView {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			j := job(do("GET", "/api/jobs/"+id, "", http.StatusOK, true, ""))
			if pred(j) {
				return j
			}
		}
		t.Fatalf("job %s never reached expected state", id)
		return jobView{}
	}
	export, restore := "/api/instances/2/export", "/api/instances/import"
	file := filepath.Join(dir, "new fixture.modavd")
	exportBody, _ := json.Marshal(map[string]string{"path": file})
	importBody, _ := json.Marshal(map[string]string{"path": file, "title": "副本"})
	do("POST", export, string(exportBody), http.StatusUnauthorized, false, origin)
	do("POST", restore, string(importBody), http.StatusForbidden, true, "http://other.example")
	do("POST", restore, "{}", http.StatusBadRequest, true, origin)
	do("POST", export, `{"path":"relative.modavd"}`, http.StatusBadRequest, true, origin)
	if len(probe.calls) != 0 {
		t.Fatal("refused request reached the backend")
	}

	ex := job(do("POST", export, string(exportBody), http.StatusAccepted, true, origin))
	if ex.Kind != kindInstanceExport || ex.Index != 2 {
		t.Fatalf("export job %+v", ex)
	}
	waitJob(ex.ID, func(j jobView) bool { return j.Progress != nil && j.Progress.Done == 300 })
	if got := <-probe.calls; got != (archiveCall{2, file, ""}) {
		t.Fatalf("export passed %+v", got)
	}
	do("POST", export, string(exportBody), http.StatusConflict, true, origin)
	do("POST", "/api/jobs/"+ex.ID+"/cancel", "{}", http.StatusOK, true, origin)
	waitJob(ex.ID, func(j jobView) bool { return j.State == stateCanceled })

	im := job(do("POST", restore, string(importBody), http.StatusAccepted, true, origin))
	if im.Kind != kindInstanceImport || im.Index != rootJobIndex {
		t.Fatalf("import job %+v", im)
	}
	done := waitJob(im.ID, func(j jobView) bool { return j.State == stateDone })
	if got := <-probe.calls; got != (archiveCall{rootJobIndex, file, "副本"}) {
		t.Fatalf("import passed %+v", got)
	}
	b, _ := json.Marshal(done.Result)
	var res emu.InstanceArchiveResult
	if err := json.Unmarshal(b, &res); err != nil || res.Path != file || res.Instance.Index != 7 || res.Instance.Status != emu.StatusOffline {
		t.Fatalf("import result %s: %v", b, err)
	}
}
