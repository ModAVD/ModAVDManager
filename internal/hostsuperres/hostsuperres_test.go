package hostsuperres

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestVerifiedTargetAndWindowEnvironment(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "window.exe")
	data := []byte("test window")
	if err := os.WriteFile(exe, data, 0600); err != nil {
		t.Fatal(err)
	}
	m := marker{Schema: 1, Feature: "host-super-resolution", Backend: "fsr1", SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Targets: []string{"2160p", "1080p"}}
	write := func(m marker) {
		t.Helper()
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, MarkerName), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(m)
	if got := Targets(exe); !slices.Equal(got, []string{"1080p", "2160p"}) {
		t.Fatal(got)
	}
	base := []string{"modavd_host_super_resolution=1440p", "MODAVD_HOST_SUPER_RESOLUTION_MODE=bad", "OTHER=x"}
	for _, tc := range []struct {
		want string
		next bool
		env  []string
	}{
		{"2160p", true, []string{"OTHER=x", EnvKey + "=2160p"}},
		{"1440p", true, []string{"OTHER=x"}},
		{Off, true, []string{"OTHER=x"}},
		{"1080p", false, []string{"OTHER=x"}},
	} {
		if got := WindowEnvironment(base, tc.want, tc.next, exe); !slices.Equal(got, tc.env) {
			t.Fatalf("%+v: %v", tc, got)
		}
	}
	if got := WindowEnvironmentForBackend(base, "1080p", "dlss", true, exe); !slices.Equal(got, []string{"OTHER=x"}) {
		t.Fatalf("undeclared DLSS selection fell back: %v", got)
	}
	m.Backends = []string{"fsr1", "nvidia-vsr", "dlss"}
	write(m)
	if got := WindowEnvironmentForBackend(append(base, BackendEnvKey+"=fsr1"), "1080p", "dlss", true, exe); !slices.Equal(got, []string{"OTHER=x", EnvKey + "=1080p", BackendEnvKey + "=dlss"}) {
		t.Fatalf("stored DLSS selection lost: %v", got)
	}
	m.Targets = []string{"1080p", "1080p"}
	write(m)
	if got := Targets(exe); len(got) != 0 {
		t.Fatal(got)
	}
	m.Targets = []string{"1080p"}
	write(m)
	if err := os.WriteFile(exe, []byte("incompatible binary"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := Targets(exe); len(got) != 0 {
		t.Fatal(got)
	}
	if got := WindowEnvironment(base, "1080p", true, exe); !slices.Equal(got, []string{"OTHER=x"}) {
		t.Fatal(got)
	}
}
