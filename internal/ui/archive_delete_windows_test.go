//go:build windows

package ui

import (
	"context"
	"modavd/internal/avd"
	"modavd/internal/emu"
	"modavd/internal/logx"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// Keep server-wide polling and unrelated capabilities fake. Only the explicit
// deletion request reaches a real Manager on an unregistered, temporary root.
type archiveDeleteBackend struct {
	backend
	manager *emu.Manager
}

func (b archiveDeleteBackend) Delete(ctx context.Context, i int) (*emu.DeleteResult, error) {
	return b.manager.Delete(ctx, i)
}

func TestDeleteUnregisteredArchiveStageRoute(t *testing.T) {
	var stage string
	h := newHarness(t, func(opt *Options) {
		r := opt.Root
		if err := os.WriteFile(filepath.Join(r.Dir, "mas-avd.json"), []byte(`{"portBase":46100,"adbServerPort":46391,"scriptAdbServerPort":46392}`), 0600); err != nil {
			t.Fatal(err)
		}
		stage = filepath.Join(r.AvdHome(), ".modavd-import-mas_8.avd")
		if err := os.MkdirAll(stage, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stage, ".modavd-import-owner-v1"), []byte("mas_8.avd"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stage, "merge.raw"), []byte("synthetic scratch"), 0600); err != nil {
			t.Fatal(err)
		}
		if rows, err := avd.List(r); err != nil || len(rows) != 0 {
			t.Fatalf("setup unexpectedly registered an instance: %v %v", rows, err)
		}
		previous := opt.newBackend
		opt.newBackend = func(l *logx.Logger) backend { return archiveDeleteBackend{previous(l), emu.New(r, l)} }
	})
	expect(t, h.do("DELETE", "/api/instances/8", nil), http.StatusBadRequest, nil)
	if _, err := os.Stat(filepath.Join(stage, "merge.raw")); err != nil {
		t.Fatalf("unconfirmed delete: %v", err)
	}
	var result emu.DeleteResult
	expect(t, h.do("DELETE", "/api/instances/8?confirm=1", nil), http.StatusOK, &result)
	if _, err := os.Stat(stage); !os.IsNotExist(err) || result.Index != 8 {
		t.Fatalf("wrong deletion result: %+v %v", result, err)
	}
	expect(t, h.do("DELETE", "/api/instances/8?confirm=1", nil), http.StatusNotFound, nil)
}
