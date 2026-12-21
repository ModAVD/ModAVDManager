package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"modavd/internal/buildinfo"
	"modavd/internal/root"
)

// legacyUIBackendCLI implements the real pre-delegation version contract:
// the same version/protocol, no UI backend flag (or ABI in the reply).
func legacyUIBackendCLI(t *testing.T, ignoresUnknownFlag bool) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	name := "modavd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(dir, name)
	data, err := json.Marshal(map[string]any{
		"ok":   true,
		"data": map[string]any{"version": buildinfo.Version, "protocol": buildinfo.Protocol, "go": runtime.Version()},
	})
	if err != nil {
		t.Fatal(err)
	}
	code := fmt.Sprintf(`package main
import ("fmt"; "os")
func main() {
	if len(os.Args) != 3 && !%t {
		os.Exit(2)
	}
	fmt.Println(%q)
}
`, ignoresUnknownFlag, data)
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", exe, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("could not build legacy CLI fixture: %v\n%s", err, out)
	}
	return exe
}

func TestUIBackendVersionCompatibility(t *testing.T) {
	// Compile the current real CLI, as shipped; no emulator or root required.
	compatible := buildRealModavdBinary(t)
	if got, err := realUIBackendVersion(compatible); err != nil || got != buildinfo.Version {
		t.Fatalf("compatible CLI probe = (%q, %v), want version %q", got, err, buildinfo.Version)
	}
	for _, tc := range []struct {
		name    string
		exe     string
		wantCLI bool
	}{
		{"compatible", compatible, true},
		{"legacy_same_release_version", legacyUIBackendCLI(t, false), false},
		{"same_release_but_no_marker", legacyUIBackendCLI(t, true), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The ordinary probe must accept all three. Release handoff still
			// uses it, independently of the UI delegation contract.
			if got, err := realCLIVersion(tc.exe); err != nil || got != buildinfo.Version {
				t.Fatalf("ordinary version probe = (%q, %v), want version %q", got, err, buildinfo.Version)
			}
			r, err := root.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			cliPath := filepath.Join(r.Dir, "modavd")
			if runtime.GOOS == "windows" {
				cliPath = filepath.Join(r.Dir, "tools", "modavd.exe")
			}
			copyExecutable(t, tc.exe, cliPath)
			b := newDefaultBackend(r, nil)
			if _, isCLI := b.(cliBackend); isCLI != tc.wantCLI {
				t.Fatalf("newDefaultBackend = %T, want CLI = %t", b, tc.wantCLI)
			}
		})
	}
}

func TestDecodeUIBackendVersion(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response string
		badABI   bool
	}{
		{"wrong ABI", fmt.Sprintf(`{"ok":true,"data":{"version":"0.55.0","ui_backend_abi":%d}}`, buildinfo.UIBackendABI+1), true},
		{"malformed JSON", `{"ok":true,`, false},
		{"missing release version", fmt.Sprintf(`{"ok":true,"data":{"ui_backend_abi":%d}}`, buildinfo.UIBackendABI), false},
		{"invalid ABI type", `{"ok":true,"data":{"version":"0.55.0","ui_backend_abi":"broken"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, err := decodeUIBackendVersion([]byte(tc.response))
			if err == nil {
				_, err = env.version()
			}
			if err == nil || errors.Is(err, errCLIBackendABI) != tc.badABI {
				t.Fatalf("error = %v, want error; definitive ABI error = %t", err, tc.badABI)
			}
		})
	}
}

func TestUIBackendProbeCacheRetriesTransientFailure(t *testing.T) {
	var c cliBackendProbeCache
	path := filepath.Join(t.TempDir(), "modavd")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	const version = "0.55.0"
	tick := time.Unix(100, 0)
	now := func() time.Time { return tick }
	calls := 0
	check := func() bool {
		return c.check(path, version, now, func(string) (string, error) {
			calls++
			switch calls {
			case 1:
				return "", context.DeadlineExceeded
			case 2:
				return version, nil
			case 3:
				return "", errCLIBackendABI
			default:
				t.Fatalf("unexpected repeated probe %d", calls)
				return "", nil
			}
		}, nil)
	}
	if check() || check() || calls != 1 {
		t.Fatalf("transient failure before cooldown: calls = %d, want 1 and fallback", calls)
	}
	tick = tick.Add(uiBackendProbeRetryDelay)
	if !check() || !check() || calls != 2 {
		t.Fatalf("transient failure was not retried or success not cached: calls = %d, want 2", calls)
	}
	if err := os.WriteFile(path, []byte("changed size"), 0o600); err != nil {
		t.Fatal(err)
	}
	if check() || calls != 3 {
		t.Fatalf("modified CLI didn't trigger probe: calls = %d, want 3 and fallback", calls)
	}
	tick = tick.Add(uiBackendProbeRetryDelay * 2)
	if check() || calls != 3 {
		t.Fatalf("definitive ABI mismatch should stay cached: calls = %d, want 3", calls)
	}
}

func replaceCLIKeepingMetadata(t *testing.T, path, code string, old cliBackendProbeStamp) {
	t.Helper()
	newPath := path + ".replacement"
	if err := os.WriteFile(newPath, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	mtime := old.file.ModTime()
	if err := os.Chtimes(newPath, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(newPath, path); err != nil {
		t.Fatal(err)
	}
	st, err := readCLIBackendProbeStamp(path, old.managerVersion)
	if err != nil {
		t.Fatal(err)
	}
	if old.file.Size() != st.file.Size() || !old.file.ModTime().Equal(st.file.ModTime()) || os.SameFile(old.file, st.file) {
		t.Fatalf("replacement didn't preserve metadata while changing file identity")
	}
}

func TestUIBackendProbeCacheChecksFileIdentity(t *testing.T) {
	var c cliBackendProbeCache
	path := filepath.Join(t.TempDir(), "modavd")
	if err := os.WriteFile(path, []byte("yes"), 0o600); err != nil {
		t.Fatal(err)
	}
	const version = "0.55.0"
	currentStamp := func() cliBackendProbeStamp {
		st, err := readCLIBackendProbeStamp(path, version)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	calls := 0
	check := func() bool {
		return c.check(path, version, time.Now, func(path string) (string, error) {
			calls++
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			switch string(data) {
			case "yes":
				return version, nil
			case "mid":
				replaceCLIKeepingMetadata(t, path, "bad", currentStamp())
				return version, nil
			default:
				return "", errCLIBackendABI
			}
		}, nil)
	}
	if !check() || !check() || calls != 1 {
		t.Fatalf("initial positive not cached: probes = %d", calls)
	}
	replaceCLIKeepingMetadata(t, path, "bad", currentStamp())
	if check() || check() || calls != 2 {
		t.Fatalf("same metadata replacement reused positive cache: probes = %d", calls)
	}
	replaceCLIKeepingMetadata(t, path, "yes", currentStamp())
	if !check() || calls != 3 {
		t.Fatalf("same metadata replacement reused negative cache: probes = %d", calls)
	}
	replaceCLIKeepingMetadata(t, path, "mid", currentStamp())
	if check() || calls != 4 {
		t.Fatalf("positive probe shouldn't survive replacement while running: probes = %d", calls)
	}
	if check() || check() || calls != 5 {
		t.Fatalf("replacement after mid-probe change was not checked independently: probes = %d", calls)
	}
}
