//go:build darwin && arm64 && cgo

package macos

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestHypervisorEntitled(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "test.c")
	if err := os.WriteFile(source, []byte("int main(void) { return 0; }"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(exe string, args ...string) {
		t.Helper()
		if data, err := exec.CommandContext(t.Context(), exe, args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(data))
		}
	}
	for _, value := range []string{"", "<false/>", "<integer>1</integer>", "<string>true</string>", "<true/>"} {
		name := filepath.Join(t.TempDir(), "qemu")
		run("/usr/bin/cc", "-arch", "arm64", source, "-o", name)
		args := []string{"--force", "--sign", "-"}
		if value != "" {
			plist := name + ".plist"
			body := `<plist version="1.0"><dict><key>com.apple.security.hypervisor</key>` + value + `</dict></plist>`
			if err := os.WriteFile(plist, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			args = append(args, "--entitlements", plist)
		}
		run("/usr/bin/codesign", append(args, name)...)
		run("/usr/bin/codesign", "--verify", "--strict", name)
		if got, err := HypervisorEntitledAt(name, 0); err != nil || got != (value == "<true/>") {
			t.Errorf("entitlement %q: got %t, %v", value, got, err)
		}
	}
	if _, err := HypervisorEntitledAt(filepath.Join(dir, "missing"), 0); err == nil {
		t.Fatal("cannot classify a read failure as a missing entitlement")
	}
}
