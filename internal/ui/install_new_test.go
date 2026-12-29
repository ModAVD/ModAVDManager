package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/root"
)

type firstInstallProbe struct {
	backend
	calls, index int
	pkg, path    string
}

func (b *firstInstallProbe) InstallNewAPK(_ context.Context, i int, path, pkg string) (*emu.InstallResult, error) {
	b.calls++
	b.index, b.path, b.pkg = i, path, pkg
	return nil, errs.WithDetail(errs.New(errs.InvalidArgument, "already installed"), errs.Reason, "package_already_installed")
}

func TestFirstInstallHTTP(t *testing.T) {
	const pkg = "com.example.game"
	for _, tc := range []struct {
		name   string
		status int
	}{
		{pkg, http.StatusAccepted},
		{"not-a-package", http.StatusBadRequest},
		{"com.example.game%2F.Main", http.StatusBadRequest},
		{"", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &firstInstallProbe{}
			s := &server{root: &root.Root{Dir: t.TempDir()}, mgr: b, hub: newHub(),
				log: logx.Nop(), jobCtx: t.Context(), newBackend: func(*logx.Logger) backend { return b }}
			s.routes()
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			part, err := form.CreateFormFile("apk", "game.apk")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = part.Write([]byte("fake")); err != nil {
				t.Fatal(err)
			}
			if err = form.Close(); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, "/api/instances/3/install-new/"+tc.name, &body)
			r.Header.Set("Content-Type", form.FormDataContentType())
			w := httptest.NewRecorder()
			s.mux.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("got %d: %s", w.Code, w.Body)
			}
			if tc.status != http.StatusAccepted {
				if tc.status == http.StatusBadRequest {
					var reply struct{ Error errorBody }
					if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil ||
						reply.Error.Code != errs.InvalidArgument || reply.Error.Advice != "" {
						t.Fatalf("expected a package-only error: %s", w.Body)
					}
				}
				if len(s.jobs.list) != 0 {
					t.Fatal("invalid request started installation")
				}
				return
			}
			j := s.jobs.list[0]
			<-j.done
			view := j.snapshot()
			if b.calls != 1 || b.index != 3 || b.pkg != pkg || view.Error == nil ||
				view.Error.Details[errs.Reason] != "package_already_installed" {
				t.Fatalf("wrong first-install result: %+v %+v", b, view.Error)
			}
			if _, err := os.Stat(b.path); !os.IsNotExist(err) {
				t.Fatalf("uploaded file remains: %v", err)
			}
		})
	}
}
