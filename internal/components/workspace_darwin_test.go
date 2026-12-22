//go:build darwin && arm64 && cgo

package components

import (
	"context"
	"crypto/sha256"
	"fmt"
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
	if err := os.Mkdir(filepath.Join(core, "emulator"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(core, "emulator", root.CurrentPlatform().Emulator), []byte("core"), 0700); err != nil {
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
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Fetch(ctx, bound, options); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("cancellation became a license error: %v", err)
	}
	if err := writeSDKReceipt(t.Context(), c, tools, sdkLicenseReceipt{ID: c.LicenseID, SHA256: c.LicenseSHA256, AcceptedAt: time.Unix(123, 0)}); err != nil {
		t.Fatal(err)
	}
	got, err := Fetch(t.Context(), bound, options)
	if err != nil || len(got.Components) != 1 || !got.Components[0].Skipped {
		t.Fatalf("existing receipt: %+v %v", got, err)
	}
	t.Run("PlayStore", func(t *testing.T) {
		// finishPlayStore publishes pinned APKs and source.properties,
		// without the SDK archive receipt used for the regular components.
		store := root.PlayStoreComponent()
		store.KeyFiles = []string{"test.apk"}
		store.KeyHashes = map[string]string{"test.apk": fmt.Sprintf("%x", sha256.Sum256([]byte("apk")))}
		original := playStoreCatalogue
		playStoreCatalogue = func() root.SDKComponent { return store }
		t.Cleanup(func() { playStoreCatalogue = original })
		dir := store.Dir(sdk)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		apk := filepath.Join(dir, "test.apk")
		props := filepath.Join(dir, "source.properties")
		write := func(path, value string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(value), 0600); err != nil {
				t.Fatal(err)
			}
		}
		write(apk, "apk")
		write(props, store.Properties)
		opts := Options{JSON: true, PlayStore: true}
		if _, err := Fetch(t.Context(), bound, opts); errs.CodeOf(err) != errs.Usage {
			t.Fatal("P37 already contains the store")
		}
		if !workspaceStoreComplete(t.Context(), store, dir) {
			t.Fatal("unexpected inventory mismatch")
		}
		extra := filepath.Join(dir, "extra.apk")
		write(extra, "extra")
		if workspaceStoreComplete(t.Context(), store, dir) {
			t.Fatalf("accepted an unlisted APK: %v", err)
		}
		if err := os.Remove(extra); err != nil {
			t.Fatal(err)
		}
		for path, original := range map[string]string{apk: "apk", props: store.Properties} {
			write(path, "bad")
			if workspaceStoreComplete(t.Context(), store, dir) {
				t.Fatalf("accepted altered %s: %v", filepath.Base(path), err)
			}
			write(path, original)
			target := filepath.Join(t.TempDir(), "outside")
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			if workspaceStoreComplete(t.Context(), store, dir) {
				t.Fatalf("accepted linked %s: %v", filepath.Base(path), err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(target, path); err != nil {
				t.Fatal(err)
			}
		}
	})
	if err := os.WriteFile(file, []byte("two"), 0700); err != nil {
		t.Fatal(err)
	}
	requireConsent()
	if _, err := Fetch(t.Context(), r, options); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("portable path policy changed: %v", err)
	}
}

func TestWorkspaceIdleChecksBothSDKVariables(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	link := filepath.Join(t.TempDir(), "sdk")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	sdk, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	platform := root.CurrentPlatform()
	for _, tc := range []struct {
		name, sdkRoot, home string
		live, busy          bool
	}{
		{"netsimd", "", link, true, true},
		{platform.QEMUHeadless, other, dir, true, true},
		{platform.Emulator, link, other, true, true},
		{platform.QEMU, other, "", true, false},
		{platform.QEMU, dir, dir, false, false},
		{"irrelevant", dir, dir, true, false},
	} {
		env := func() (map[string]string, error) {
			return map[string]string{"ANDROID_SDK_ROOT": tc.sdkRoot, "ANDROID_HOME": tc.home}, nil
		}
		err := checkWorkspaceOwner(tc.name, sdk, env, func() bool { return tc.live })
		if (err != nil) != tc.busy || err != nil && errs.CodeOf(err) != errs.Busy {
			t.Errorf("%+v: got %v", tc, err)
		}
	}
}
