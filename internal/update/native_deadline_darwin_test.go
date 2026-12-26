//go:build darwin && arm64 && cgo

package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/errs"
	"modavd/internal/root"
)

// Use data files so reaching the required Mach-O check proves the tree was
// verified and the signature scan ran, without invoking external programs.
func TestMacNativeVerificationDeadline(t *testing.T) {
	base := t.TempDir()
	p := root.CurrentPlatform()
	m := &nativeManifest{
		Schema: 1, Format: nativeFormat, Version: "v1.0.0", Build: root.EmuBuild{Major: 1},
		Platform: p.PackageSuffix,
		Units:    []string{"sdk/emulator", "ModAVD.app", "tools", manifestName},
		Files:    map[string]nativeFile{},
	}
	qemu := "sdk/emulator/qemu/" + p.QemuDir + "/"
	for name, content := range map[string]string{
		"sdk/emulator/" + p.Emulator:     "launcher",
		"sdk/emulator/source.properties": "Pkg.BuildId=1.0.0\n",
		qemu + p.QEMU:                    "windowed",
		qemu + p.QEMUHeadless:            "free-page-reporting",
		"ModAVD.app/Contents/Info.plist": "fixture",
		"tools/modavd":                   "fixture",
		manifestName:                     "fixture",
	} {
		path := filepath.Join(base, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0444); err != nil {
			t.Fatal(err)
		}
		m.Files[name] = nativeFile{Type: "file", Mode: 0444, Size: int64(len(content)), SHA256: digestBytes([]byte(content))}
	}
	v, _ := ParseVersion(m.Version)
	for _, tc := range []struct {
		name           string
		signatureDelay time.Duration
		want           string
	}{
		{"slow tree leaves signature time", 119 * time.Second, "必需文件不是真实 ARM64 Mach-O"},
		{"signature limit still applies", 121 * time.Second, "签名校验已取消或超时"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				delay := tc.signatureDelay
				err := verifyDarwinPackageAt(m, v, func(name string) string {
					if name == "tools" {
						time.Sleep(3 * time.Minute) // resolve a unit during the tree walk
					} else if m.unit(name) != name && delay != 0 {
						time.Sleep(delay) // first nested file in the signature scan
						delay = 0
					}
					return filepath.Join(base, filepath.FromSlash(name))
				})
				if delay != 0 {
					t.Fatalf("signature scan never reached a nested file: %v", err)
				}
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("expected %q after scanning the tree, got %v", tc.want, err)
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		err := verifyDarwinPackageAtContext(ctx, m, v, func(name string) string {
			time.Sleep(2 * time.Second)
			return filepath.Join(base, filepath.FromSlash(name))
		})
		if errs.CodeOf(err) != errs.Canceled || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("lost parent deadline during tree verification: %v", err)
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := verifyDarwinPackageContext(ctx, base, m, v); errs.CodeOf(err) != errs.Canceled || !errors.Is(err, context.Canceled) {
		t.Fatalf("lost parent cancellation: %v", err)
	}
}
