//go:build darwin && arm64 && cgo

package components

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/root"
)

func TestWorkspaceFetchChecksLocalReceipt(t *testing.T) {
	c := root.SDKComponent{ID: "tools", Target: "platform-tools", Version: "1", KeyFiles: []string{"adb"},
		LicenseID: "test", LicenseSHA256: LicenseSHA256("terms")}
	old := darwinComponentCatalogue
	darwinComponentCatalogue = func() []root.SDKComponent { return []root.SDKComponent{c} }
	t.Cleanup(func() { darwinComponentCatalogue = old })

	dir := filepath.Join(t.TempDir(), "工作区 35")
	sdk := filepath.Join(dir, root.SDKDir)
	tools := c.Dir(sdk)
	if err := os.MkdirAll(tools, 0700); err != nil {
		t.Fatal(err)
	}
	r, err := root.OpenWorkspaceDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	core := t.TempDir()
	if err := os.WriteFile(filepath.Join(core, root.CurrentPlatform().Emulator), []byte("core"), 0700); err != nil {
		t.Fatal(err)
	}
	bound, err := r.WithProgram("work", strings.Repeat("a", 64), core)
	if err != nil {
		t.Fatal(err)
	}
	// JSON without acceptance stops before any network access if repair is necessary.
	options := Options{JSON: true}
	requireConsent := func() {
		t.Helper()
		if _, err := Fetch(t.Context(), bound, options); errs.CodeOf(err) != errs.Usage {
			t.Fatalf("expected license request, got %v", err)
		}
	}
	file := filepath.Join(tools, "adb")
	if err := os.WriteFile(file, []byte("one"), 0700); err != nil {
		t.Fatal(err)
	}
	requireConsent()
	if err := writeSDKReceipt(t.Context(), c, tools, sdkLicenseReceipt{ID: c.LicenseID, SHA256: c.LicenseSHA256, AcceptedAt: time.Unix(123, 0)}); err != nil {
		t.Fatal(err)
	}
	got, err := Fetch(t.Context(), bound, options)
	if err != nil || len(got.Components) != 1 || !got.Components[0].Skipped {
		t.Fatalf("existing receipt: %+v %v", got, err)
	}
	if err := os.WriteFile(file, []byte("two"), 0700); err != nil {
		t.Fatal(err)
	}
	requireConsent()
	if _, err := Fetch(t.Context(), r, options); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("portable path policy changed: %v", err)
	}
}
