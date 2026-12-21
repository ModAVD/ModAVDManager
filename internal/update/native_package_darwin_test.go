//go:build darwin && arm64 && cgo

package update

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
)

// Both slices can pass strict signature validation yet disagree on permissions.
// Build each in its own file so codesign cannot silently sign both at once.
func TestQEMUSlicePermissions(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	run := func(t *testing.T, exe string, args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), "/usr/bin/"+exe, args...).CombinedOutput(); err != nil {
			t.Fatal(exe, err, string(out))
		}
	}
	src := write("test.c", "int main(void) { return 0; }")
	plist := write("hv.plist", `<plist version="1.0"><dict><key>com.apple.security.hypervisor</key><true/></dict></plist>`)
	sign := func(arch string, hv bool) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), arch)
		run(t, "cc", "-arch", arch, src, "-o", path)
		args := []string{"--force", "--sign", "-"}
		if hv {
			args = append(args, "--entitlements", plist)
		}
		run(t, "codesign", append(args, path)...)
		return path
	}
	arm, armE := sign("arm64", true), sign("arm64e", true)
	noHV, noHVE := sign("arm64", false), sign("arm64e", false)
	platform := root.CurrentPlatform()
	for _, tc := range []struct{ name, guest, first, second, want string }{
		{"thin", platform.QEMU, arm, "", ""},
		{"missing-windowed", platform.QEMU, noHV, "", "的 arm64 签名缺少虚拟化权限"},
		{"missing-headless", platform.QEMUHeadless, noHV, "", "的 arm64 签名缺少虚拟化权限"},
		{"arm64e-only", platform.QEMU, armE, "", "缺少必需的 arm64 切片"},
		{"both", platform.QEMUHeadless, arm, armE, ""},
		{"missing-arm64", platform.QEMU, noHV, armE, "的 arm64 签名缺少虚拟化权限"},
		{"missing-arm64e", platform.QEMUHeadless, arm, noHVE, "的 arm64e 签名缺少虚拟化权限"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.guest)
			if tc.second == "" {
				if err := os.Link(tc.first, path); err != nil {
					t.Fatal(err)
				}
			} else {
				run(t, "lipo", "-create", tc.first, tc.second, "-output", path)
			}
			run(t, "codesign", "--verify", "--strict", "--all-architectures", path)
			slices, err := arm64Slices(path)
			if err != nil {
				t.Fatal(err)
			}
			err = checkQEMU(path, slices)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || errs.CodeOf(err) != errs.UpdateRejected || !strings.Contains(err.Error(), tc.guest+" "+tc.want) {
				t.Fatalf("want %s %s, got %v", tc.guest, tc.want, err)
			}
		})
	}
}
