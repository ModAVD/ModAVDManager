// Package hostsuperres defines an independent spatial-upscaling preference
// for the native host window, never for Android or its screenshot stream.
package hostsuperres

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"modavd/internal/jsonord"
)

const MetaKey = "hostSuperResolution"
const BackendMetaKey = "hostSuperResolutionBackend"
const BackendEnvKey = "MODAVD_HOST_SUPER_RESOLUTION_BACKEND"
const MarkerName = "host-super-resolution.json"
const Off = "off"
const EnvKey = "MODAVD_HOST_SUPER_RESOLUTION"

var targets = []string{"1080p", "1440p", "2160p"}

func Valid(value string) bool { return value == Off || slices.Contains(targets, value) }

func Requested(meta *jsonord.Obj) string {
	if meta != nil {
		if value, _ := meta.Get(MetaKey).Str(); Valid(value) {
			return value
		}
	}
	return Off
}

// RequestedBackend preserves an explicit stored provider; absence uses the
// legacy window default. Unsupported values must not silently select FSR1.
func RequestedBackend(meta *jsonord.Obj) string {
	if meta != nil {
		if value, ok := meta.Get(BackendMetaKey).Str(); ok {
			return value
		}
	}
	return ""
}

// Strip removes inherited window-only values (including case variants and
// reserved suffixed overrides) without modifying the caller's slice.
func Strip(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if ok && (key == EnvKey || strings.HasPrefix(key, EnvKey+"_")) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

type marker struct {
	Schema   int      `json:"schema"`
	Feature  string   `json:"feature"`
	Backend  string   `json:"backend"`
	Backends []string `json:"backends,omitempty"`
	SHA256   string   `json:"sha256"`
	Targets  []string `json:"targets"`
}

func readMarker(exe string) (marker, bool) {
	var m marker
	f, err := os.Open(filepath.Join(filepath.Dir(exe), MarkerName))
	if err != nil {
		return m, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return m, false
	}
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(b) > 4096 || json.Unmarshal(b, &m) != nil ||
		m.Schema != 1 || m.Feature != "host-super-resolution" || m.Backend != "fsr1" {
		return m, false
	}
	digest, err := hex.DecodeString(m.SHA256)
	if err != nil || len(digest) != sha256.Size || len(m.Targets) == 0 || len(m.Targets) > len(targets) {
		return m, false
	}
	m.SHA256 = strings.ToLower(m.SHA256)
	seen := map[string]bool{}
	for _, target := range m.Targets {
		if !slices.Contains(targets, target) || seen[target] {
			return m, false
		}
		seen[target] = true
	}
	// A fixed order simplifies UI and allows subsets in future components.
	m.Targets = []string{}
	for _, target := range targets {
		if seen[target] {
			m.Targets = append(m.Targets, target)
		}
	}
	return m, true
}

func sameFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func verify(exe, digest string, expected os.FileInfo) bool {
	f, err := os.Open(exe)
	if err != nil {
		return false
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() || !sameFile(before, expected) {
		return false
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	after, err := f.Stat()
	if err != nil || !sameFile(before, after) {
		return false
	}
	current, err := os.Stat(exe)
	return err == nil && sameFile(after, current) && hex.EncodeToString(h.Sum(nil)) == digest
}

var cached struct {
	sync.Mutex
	exe    string
	digest string
	info   os.FileInfo
	ok     bool
}

// Targets reports the capability of the exact on-disk window component.
// Hashes are cached only for list/info. The launch gate always rehashes.
func Targets(exe string) []string {
	m, ok := readMarker(exe)
	if !ok {
		return []string{}
	}
	info, err := os.Stat(exe)
	if err != nil || !info.Mode().IsRegular() {
		return []string{}
	}
	cached.Lock()
	defer cached.Unlock()
	if cached.exe != exe || cached.digest != m.SHA256 || !sameFile(cached.info, info) {
		cached.exe, cached.digest, cached.info = exe, m.SHA256, info
		cached.ok = verify(exe, m.SHA256, info)
	}
	if !cached.ok {
		return []string{}
	}
	return m.Targets
}

// WindowEnvironment applies an explicit verified preference only to the
// chosen native Windows Next window. Never auto-enable or substitute a target.
func WindowEnvironment(env []string, target string, windowsNext bool, exe string) []string {
	return WindowEnvironmentForBackend(env, target, "", windowsNext, exe)
}

// WindowEnvironmentForBackend passes the verified stored selection to the
// native window, whose signed SDK checks still decide runtime availability.
func WindowEnvironmentForBackend(env []string, target, backend string, windowsNext bool, exe string) []string {
	out := Strip(env)
	if !windowsNext || target == Off || !Valid(target) {
		return out
	}
	m, ok := readMarker(exe)
	if !ok || !slices.Contains(m.Targets, target) {
		return out
	}
	info, err := os.Stat(exe)
	if err != nil || !verify(exe, m.SHA256, info) {
		return out
	}
	switch backend {
	case "":
		// Legacy configuration did not select a provider.
		return append(out, EnvKey+"="+target)
	case "fsr1":
		if m.Backend != backend {
			return out
		}
	case "dlss":
		if !slices.Contains(m.Backends, backend) {
			return out
		}
	default:
		return out
	}
	return append(out, EnvKey+"="+target, BackendEnvKey+"="+backend)
}
