// Package hostframegen defines the per-instance host display-frame generation
// preference. Capability belongs to the selected window executable, not Android
// or an engine version.
package hostframegen

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"modavd/internal/jsonord"
)

const MetaKey = "hostFrameGeneration"
const MarkerName = "host-frame-generation.json"

const envPrefix = "MODAVD_HOST_FRAME_GENERATION"

func Enabled(meta *jsonord.Obj) bool {
	if meta == nil {
		return false
	}
	on, _ := meta.Get(MetaKey).BoolVal()
	return on
}

// Strip removes every window-only override including case-folded duplicates.
// It never mutates the caller's environment.
func Strip(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		upper := strings.ToUpper(key)
		remove := ok && (upper == envPrefix || strings.HasPrefix(upper, envPrefix+"_"))
		if !remove {
			out = append(out, entry)
		}
	}
	return out
}

// WindowEnvironment re-verifies the actual window and runtime dependencies.
// The marker declares the backend; explicit FSR never silently selects custom OF.
func WindowEnvironment(env []string, enabled, windows bool, exe string) []string {
	out := Strip(env)
	if !enabled || !windows {
		return out
	}
	m, ok := readMarker(exe)
	if !ok || !verifyMarker(exe, m) {
		return out
	}
	return append(out, envPrefix+"=1", envPrefix+"_FSR=1")
}

const fsrBackend = "fsr3.1.6"
const fsrLoader = "amd_fidelityfx_loader_dx12.dll"
const fsrFrameGeneration = "amd_fidelityfx_framegeneration_dx12.dll"

type marker struct {
	Schema                   int    `json:"schema"`
	Feature                  string `json:"feature"`
	SHA256                   string `json:"sha256"`
	Backend                  string `json:"backend,omitempty"`
	FSRLoaderSHA256          string `json:"fsr_loader_sha256,omitempty"`
	FSRFrameGenerationSHA256 string `json:"fsr_framegeneration_sha256,omitempty"`
}

func normalizeDigest(s string) (string, bool) {
	raw, err := hex.DecodeString(s)
	return strings.ToLower(s), err == nil && len(raw) == sha256.Size
}
func readMarker(exe string) (marker, bool) {
	f, err := os.Open(filepath.Join(filepath.Dir(exe), MarkerName))
	if err != nil {
		return marker{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return marker{}, false
	}
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(b) > 4096 {
		return marker{}, false
	}
	var m marker
	if json.Unmarshal(b, &m) != nil || m.Schema != 1 || m.Feature != "host-frame-generation" {
		return marker{}, false
	}
	var ok bool
	m.SHA256, ok = normalizeDigest(m.SHA256)
	if !ok {
		return marker{}, false
	}
	switch m.Backend {
	case fsrBackend:
		m.FSRLoaderSHA256, ok = normalizeDigest(m.FSRLoaderSHA256)
		if !ok {
			return marker{}, false
		}
		m.FSRFrameGenerationSHA256, ok = normalizeDigest(m.FSRFrameGenerationSHA256)
		if !ok {
			return marker{}, false
		}
	default:
		return marker{}, false
	}
	return m, true
}

type artifact struct{ path, sha string }

func artifacts(exe string, m marker) []artifact {
	files := []artifact{{exe, m.SHA256}}
	if m.Backend == fsrBackend {
		dir := filepath.Dir(exe)
		files = append(files, artifact{filepath.Join(dir, fsrLoader), m.FSRLoaderSHA256}, artifact{filepath.Join(dir, fsrFrameGeneration), m.FSRFrameGenerationSHA256})
	}
	return files
}
func inspectArtifacts(files []artifact) ([]os.FileInfo, bool) {
	infos := make([]os.FileInfo, len(files))
	for i, f := range files {
		info, err := os.Stat(f.path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, false
		}
		infos[i] = info
	}
	return infos, true
}
func verifyArtifacts(files []artifact, infos []os.FileInfo) bool {
	for i, f := range files {
		if !hashMatch(f.path, f.sha, infos[i]) {
			return false
		}
	}
	return true
}
func verifyMarker(exe string, m marker) bool {
	files := artifacts(exe, m)
	infos, ok := inspectArtifacts(files)
	return ok && verifyArtifacts(files, infos)
}

func sameFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func hashMatch(exe, want string, expected os.FileInfo) bool {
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
	return err == nil && sameFile(after, current) && hex.EncodeToString(h.Sum(nil)) == want
}

// Verify is the uncached launch gate; all runtime files must match the marker.
func Verify(exe string) bool {
	m, ok := readMarker(exe)
	return ok && verifyMarker(exe, m)
}

var availability struct {
	sync.Mutex
	exe    string
	marker marker
	infos  []os.FileInfo
	ok     bool
}

func Available(exe string) bool {
	m, ok := readMarker(exe)
	if !ok {
		return false
	}
	files := artifacts(exe, m)
	infos, ok := inspectArtifacts(files)
	if !ok {
		return false
	}
	availability.Lock()
	defer availability.Unlock()
	same := availability.exe == exe && availability.marker == m && len(availability.infos) == len(infos)
	if same {
		for i, info := range infos {
			if !sameFile(availability.infos[i], info) {
				same = false
				break
			}
		}
	}
	if same {
		return availability.ok
	}
	availability.exe, availability.marker, availability.infos = exe, m, infos
	availability.ok = verifyArtifacts(files, infos)
	return availability.ok
}
