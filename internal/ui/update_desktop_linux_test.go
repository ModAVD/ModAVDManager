//go:build linux && amd64

package ui

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/root"
	"modavd/internal/update"
)

func desktopHarness(t *testing.T, helper string) *server {
	t.Helper()
	o := Options{Root: &root.Root{Dir: t.TempDir()}}
	if helper != "" {
		dir := o.Root.Dir
		o.Reopen = &Reopen{Exe: filepath.Join(dir, "modavd-gui"), Args: []string{"--root", dir}}
		data := fmt.Sprintf(`{"platform":"linux-x64","format":"modavd-linux-desktop-v1","version":"1.2.3","files":{"update.py":{"sha256":"%x"}}}`, sha256.Sum256([]byte(helper)))
		if err := os.WriteFile(o.Root.ManifestPath(), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "update.py"), []byte(helper), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return &server{root: o.Root, reopen: o.Reopen, upd: &updatePanel{}}
}

func TestLinuxDesktopInstallEligibility(t *testing.T) {
	h := desktopHarness(t, "")
	v := h.updateView()
	if !v.LinuxDesktop || v.CanInstall || v.InstallByCLI || v.Updatable || v.Source != update.SourceGitHub {
		t.Fatalf("standalone: %+v", v)
	}
	h = desktopHarness(t, "pass")
	v = h.updateView()
	if v.CurrentVersion != "v1.2.3" || v.CanInstall != (update.LinuxPythonReady() && os.Geteuid() != 0) || v.Updatable != v.CanInstall {
		t.Fatalf("bundle: %+v %+v", v, v.Status)
	}
	helper := filepath.Join(h.root.Dir, "update.py")
	if err := os.WriteFile(helper, []byte("changed"), 0600); err != nil || h.updateView().CanInstall {
		t.Fatalf("changed helper: %v", err)
	}
	if err := os.Remove(helper); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(other, []byte("pass"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, helper); err != nil || h.updateView().CanInstall {
		t.Fatalf("symlink: %v", err)
	}
}

func TestLinuxDesktopApplyRequiresCheckedVersionAndConfirmation(t *testing.T) {
	h := desktopHarness(t, "pass")
	reject := func(body string) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/update/apply", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		h.handleUpdateApply(w, req)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("got %d: %s", w.Code, w.Body.String())
		}
	}
	reject(`{"confirmed":[],"version":"v1.2.4"}`)
	h.upd.mu.Lock()
	h.upd.checked = &update.Status{Checked: true, LatestVersion: "v1.2.4", Updatable: true, UpdateAvailable: true}
	h.upd.mu.Unlock()
	reject(`{"version":"v1.2.4"}`)
	reject(`{"confirmed":[]}`)
	reject(`{"confirmed":[],"version":"v1.2.5"}`)
}
