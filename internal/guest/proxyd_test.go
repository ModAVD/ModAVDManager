package guest

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"testing"

	"modavd/internal/testutil"
)

// TestProxyDaemon checks both published payload names and exercises the normal runtime reader.
func TestProxyDaemon(t *testing.T) {
	entries, err := fs.ReadDir(proxyd, "proxyd")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if n := e.Name(); n != "README.md" && n != "modavd-proxyd" && n != "modavd-proxyd-arm64" {
			t.Errorf("unexpected embedded guest proxy file: %s", n)
		}
	}
	for _, tc := range []struct{ abi, file string }{
		{"x86_64", "modavd-proxyd"},
		{"arm64-v8a", "modavd-proxyd-arm64"},
	} {
		t.Run(tc.abi, func(t *testing.T) {
			want, readErr := proxyd.ReadFile("proxyd/" + tc.file)
			got, err := ProxyDaemonForABI(tc.abi)
			if errors.Is(readErr, fs.ErrNotExist) {
				if err == nil || (tc.abi == "x86_64" && !errors.Is(err, ErrNoProxyDaemon)) {
					t.Fatalf("missing %s returned %v", tc.abi, err)
				}
				return
			}
			if readErr != nil || err != nil || !bytes.Equal(got, want) {
				t.Fatalf("cannot read %s: %v, %v", tc.file, readErr, err)
			}
			p, err := LocalProxyDaemonForABI(testutil.TempDir(t), tc.abi)
			if err != nil {
				t.Fatal(err)
			}
			if copied, err := os.ReadFile(p); err != nil || !bytes.Equal(copied, want) {
				t.Fatalf("host copy differs: %v", err)
			}
		})
	}
}
