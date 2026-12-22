//go:build darwin && arm64 && cgo

package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/root"
)

func TestMacComponentsOnlyHTTP(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := newServer(Options{Root: r})
	if err != nil {
		t.Fatal(err)
	}
	defer s.cancel()
	defer s.jobCancel()
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/instances", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	s.handleCreate(w, req)
	var accepted jobView
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &accepted) != nil {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	j, err := s.jobByID(accepted.ID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-j.done:
	case <-time.After(5 * time.Second):
		t.Fatal("create did not finish")
	}
	if v := s.jobView(j); v.State != stateFailed || v.Error == nil || v.Error.Code != errs.Unsupported {
		t.Fatalf("create job: %+v", v)
	}
	for _, tc := range []struct {
		method, body string
		handle       http.HandlerFunc
	}{
		{"GET", "", s.handleGet},
		{"PATCH", "{\"title\":\"test\"}", s.handleUpdate},
		{"DELETE", "", s.handleDelete},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, "/api/instances/1?confirm=1", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("i", "1")
		tc.handle(w, req)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), errs.Unsupported) {
			t.Errorf("%s: %d %s", tc.method, w.Code, w.Body)
		}
	}
}
