// SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"modavd/internal/gamesource"
)

type browseEndFixture struct {
	backend
	end func(context.Context, gamesource.Source)
}

func (b browseEndFixture) EndSourceBrowse(ctx context.Context, source gamesource.Source) {
	b.end(ctx, source)
}

func TestBrowseEndCleanupOutlivesRequestCancellation(t *testing.T) {
	type call struct {
		ctx    context.Context
		source gamesource.Source
	}
	entered := make(chan call, 1)
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	observed := make(chan error, 1)
	s := &server{
		port: 34567, token: "test-browse-end",
		mux: http.NewServeMux(),
		mgr: browseEndFixture{end: func(ctx context.Context, source gamesource.Source) {
			entered <- call{ctx, source}
			<-release // the accepted release is still in progress when the page goes away
			observed <- ctx.Err()
		}},
	}
	s.mux.HandleFunc("POST /api/game-sources/browse/end", s.handleGameBrowseEnd)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "POST", "http://127.0.0.1:34567/api/game-sources/browse/end",
		strings.NewReader(`{"player":"modavd","source":3}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://127.0.0.1:34567")
	req.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.token})
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.ServeHTTP(w, req)
	}()

	var accepted call
	select {
	case accepted = <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("authenticated browse-end did not reach cleanup")
	}
	cancel()
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("browse-end did not return")
	}

	if accepted.source != (gamesource.Source{Kind: "modavd", Index: 3}) {
		t.Fatalf("unexpected cleanup source: %+v", accepted.source)
	}
	if ctx.Err() != context.Canceled || w.Code != http.StatusOK {
		t.Fatalf("request cancellation=%v HTTP=%d", ctx.Err(), w.Code)
	}
	if err := <-observed; err != nil {
		t.Fatalf("accepted source cleanup was canceled with the HTTP request: %v", err)
	}
	if deadline, ok := accepted.ctx.Deadline(); !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 10*time.Minute {
		t.Fatalf("cleanup must have its own finite deadline: %v, %v", deadline, ok)
	}
}
