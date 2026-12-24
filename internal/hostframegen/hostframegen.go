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
	"strconv"
	"strings"
	"sync"

	"modavd/internal/jsonord"
)

const MetaKey = "hostFrameGeneration"
const BackendMetaKey = "hostFrameGenerationBackend"
const MultiplierMetaKey = "hostFrameGenerationMultiplier"
const DefaultMultiplier = 2
const Off = "off"
const FSR = "fsr"
const XeSS = "xess"
const DLSS = "dlss"
const MaxMultiplier = 6
const MaxXeSSMultiplier = 4
const MarkerName = "host-frame-generation.json"

const envPrefix = "MODAVD_HOST_FRAME_GENERATION"

func Enabled(meta *jsonord.Obj) bool {
	if meta == nil {
		return false
	}
	on, _ := meta.Get(MetaKey).BoolVal()
	return on
}

// Requested is the per-instance preference; "auto" is only the legacy boolean-on state.
func Requested(meta *jsonord.Obj) string {
	if !Enabled(meta) {
		return Off
	}
	backend, _ := meta.Get(BackendMetaKey).Str()
	if backend == FSR || backend == XeSS || backend == DLSS {
		return backend
	}
	return "auto"
}

func RequestedMultiplier(meta *jsonord.Obj) int {
	if meta != nil {
		if n, ok := meta.Get(MultiplierMetaKey).Int(); ok && n >= DefaultMultiplier && n <= MaxMultiplier {
			return int(n)
		}
	}
	return DefaultMultiplier
}

func ValidBackend(backend string) bool {
	return backend == Off || backend == FSR || backend == XeSS || backend == DLSS
}
func ValidMultiplier(n int) bool { return n >= DefaultMultiplier && n <= MaxMultiplier }

// Resolve returns the legacy default or explicit preference. The launch gate separately
// verifies the chosen backend; a missing explicit backend is never silently substituted.
func Resolve(meta *jsonord.Obj, backends []string) string {
	backend := Requested(meta)
	if backend == "auto" {
		if len(backends) > 0 {
			return backends[0]
		}
		return Off
	}
	return backend
}

func Supports(backends []string, backend string) bool {
	for _, b := range backends {
		if b == backend {
			return true
		}
	}
	return false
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
	if !enabled {
		return Strip(env)
	}
	return WindowEnvironmentFor(env, "auto", windows, exe)
}

// WindowEnvironmentFor verifies the selected native window plus its own signed-runtime
// artifact digests immediately before launching the window. No fallback to another backend.
func WindowEnvironmentFor(env []string, backend string, windows bool, exe string) []string {
	return WindowEnvironmentForMultiplier(env, backend, DefaultMultiplier, windows, exe)
}

func WindowEnvironmentForMultiplier(env []string, backend string, multiplier int, windows bool, exe string) []string {
	out := Strip(env)
	if backend == Off || !windows || !ValidMultiplier(multiplier) {
		return out
	}
	m, ok := readMarker(exe)
	if !ok {
		return out
	}
	if backend == "auto" {
		if verifyBackend(exe, m, FSR) {
			backend = FSR
		} else {
			backend = XeSS
		}
	} else if backend == DLSS {
		c := probeDLSS(exe, m, true)
		if !c.Available || multiplier > c.MaxMultiplier {
			return out
		}
		return append(out, envPrefix+"=1", envPrefix+"_DLSS=1", envPrefix+"_MULTIPLIER="+strconv.Itoa(multiplier))
	} else if backend != XeSS && !verifyBackend(exe, m, backend) {
		return out
	}
	if backend == XeSS {
		c := probeXeSS(exe, m, true)
		if !c.Available || multiplier > c.MaxMultiplier {
			return out
		}
		return append(out, envPrefix+"=1", envPrefix+"_XESS=1", envPrefix+"_MULTIPLIER="+strconv.Itoa(multiplier))
	}
	if multiplier == DefaultMultiplier && backend == FSR {
		return append(out, envPrefix+"=1", envPrefix+"_FSR=1", envPrefix+"_MULTIPLIER=2")
	}
	return out
}

const dualBackend = "dual"
const xessBackend = "xess3"
const xessFG = "libxess_fg.dll"
const xessLL = "libxell.dll"
const fsrBackend = "fsr3.1.6"
const fsrLoader = "amd_fidelityfx_loader_dx12.dll"
const fsrFrameGeneration = "amd_fidelityfx_framegeneration_dx12.dll"

type marker struct {
	Schema                   int    `json:"schema"`
	Feature                  string `json:"feature"`
	SHA256                   string `json:"sha256"`
	Backend                  string `json:"backend,omitempty"`
	XeSSCapabilitiesQuery    bool   `json:"xess_capabilities_query,omitempty"`
	XeSSFGSHA256             string `json:"xess_fg_sha256,omitempty"`
	XeSSLLSHA256             string `json:"xess_ll_sha256,omitempty"`
	FSRLoaderSHA256          string `json:"fsr_loader_sha256,omitempty"`
	FSRFrameGenerationSHA256 string `json:"fsr_framegeneration_sha256,omitempty"`
	DLSSSupported            bool   `json:"dlss_supported,omitempty"`
	DLSSInterposerSHA256     string `json:"dlss_interposer_sha256,omitempty"`
	DLSSCommonSHA256         string `json:"dlss_common_sha256,omitempty"`
	DLSSFGSHA256             string `json:"dlss_fg_sha256,omitempty"`
	DLSSReflexSHA256         string `json:"dlss_reflex_sha256,omitempty"`
	DLSSPCLSHA256            string `json:"dlss_pcl_sha256,omitempty"`
	DLSSNVNGXSHA256          string `json:"dlss_nvngx_fg_sha256,omitempty"`
	DLSSLowLatencyVKSHA256   string `json:"dlss_low_latency_vk_sha256,omitempty"`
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
	if m.Backend != fsrBackend && m.Backend != xessBackend && m.Backend != dualBackend {
		return marker{}, false
	}
	if m.Backend == fsrBackend || m.Backend == dualBackend {
		m.FSRLoaderSHA256, ok = normalizeDigest(m.FSRLoaderSHA256)
		if !ok {
			return marker{}, false
		}
		m.FSRFrameGenerationSHA256, ok = normalizeDigest(m.FSRFrameGenerationSHA256)
		if !ok {
			return marker{}, false
		}
	}
	if m.Backend == xessBackend || m.Backend == dualBackend {
		m.XeSSFGSHA256, ok = normalizeDigest(m.XeSSFGSHA256)
		if !ok {
			return marker{}, false
		}
		m.XeSSLLSHA256, ok = normalizeDigest(m.XeSSLLSHA256)
		if !ok {
			return marker{}, false
		}
	}
	if m.DLSSSupported {
		for _, d := range []*string{&m.DLSSInterposerSHA256, &m.DLSSCommonSHA256, &m.DLSSFGSHA256, &m.DLSSReflexSHA256, &m.DLSSPCLSHA256, &m.DLSSNVNGXSHA256, &m.DLSSLowLatencyVKSHA256} {
			normalized, valid := normalizeDigest(*d)
			if !valid {
				m.DLSSSupported = false
				break
			}
			*d = normalized
		}
	}
	return m, true
}

type artifact struct{ path, sha string }

func artifacts(exe string, m marker, backend string) []artifact {
	files := []artifact{{exe, m.SHA256}}
	dir := filepath.Dir(exe)
	switch backend {
	case FSR:
		if m.Backend != fsrBackend && m.Backend != dualBackend {
			return nil
		}
		files = append(files, artifact{filepath.Join(dir, fsrLoader), m.FSRLoaderSHA256}, artifact{filepath.Join(dir, fsrFrameGeneration), m.FSRFrameGenerationSHA256})
	case XeSS:
		if m.Backend != xessBackend && m.Backend != dualBackend {
			return nil
		}
		files = append(files, artifact{filepath.Join(dir, xessFG), m.XeSSFGSHA256}, artifact{filepath.Join(dir, xessLL), m.XeSSLLSHA256})
	case DLSS:
		if !m.DLSSSupported {
			return nil
		}
		for _, pair := range []artifact{{"sl.interposer.dll", m.DLSSInterposerSHA256}, {"sl.common.dll", m.DLSSCommonSHA256}, {"sl.dlss_g.dll", m.DLSSFGSHA256}, {"sl.reflex.dll", m.DLSSReflexSHA256}, {"sl.pcl.dll", m.DLSSPCLSHA256}, {"nvngx_dlssg.dll", m.DLSSNVNGXSHA256}, {"NvLowLatencyVk.dll", m.DLSSLowLatencyVKSHA256}} {
			files = append(files, artifact{filepath.Join(dir, "dlss", pair.path), pair.sha})
		}
	default:
		return nil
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
func verifyBackend(exe string, m marker, backend string) bool {
	files := artifacts(exe, m, backend)
	if len(files) == 0 {
		return false
	}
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
	return ok && (verifyBackend(exe, m, FSR) || verifyBackend(exe, m, XeSS))
}

type cachedAvailability struct {
	exe    string
	marker marker
	infos  []os.FileInfo
	ok     bool
}

var availability struct {
	sync.Mutex
	byBackend map[string]cachedAvailability
}

func cachedBackend(exe string, m marker, backend string) bool {
	files := artifacts(exe, m, backend)
	if len(files) == 0 {
		return false
	}
	infos, ok := inspectArtifacts(files)
	if !ok {
		return false
	}
	availability.Lock()
	defer availability.Unlock()
	c := availability.byBackend[backend]
	same := c.exe == exe && c.marker == m && len(c.infos) == len(infos)
	if same {
		for i, v := range infos {
			if !sameFile(c.infos[i], v) {
				same = false
				break
			}
		}
	}
	if same {
		return c.ok
	}
	if availability.byBackend == nil {
		availability.byBackend = map[string]cachedAvailability{}
	}
	c = cachedAvailability{exe: exe, marker: m, infos: infos, ok: verifyArtifacts(files, infos)}
	availability.byBackend[backend] = c
	return c.ok
}

// Options obtains one shared snapshot, then reports all available backend
// multipliers. Callers listing many instances reuse one receipt and never
// perform a separate native SDK invocation for each backend or instance.
func Options(exe string) ([]string, map[string][]int) {
	m, ok := readMarker(exe)
	if !ok {
		return []string{}, map[string][]int{}
	}
	return snapshotOptions(m, capabilitySnapshot(exe, m))
}

// OptionsCached is the latency-sensitive list/config API. Pending means the
// dynamic capabilities are unknown; do not substitute an FSR-only list or
// modify the stored provider until a completed probe is available.
func OptionsCached(exe string) ([]string, map[string][]int, bool) {
	m, ok := readMarker(exe)
	if !ok {
		return []string{}, map[string][]int{}, false
	}
	r, pending := cachedCapabilitySnapshot(exe, m)
	if pending {
		return []string{}, map[string][]int{}, true
	}
	backends, options := snapshotOptions(m, r)
	return backends, options, false
}

func snapshotOptions(m marker, r probeReceipt) ([]string, map[string][]int) {
	backends := []string{}
	options := map[string][]int{}
	add := func(backend string, max int) {
		backends = append(backends, backend)
		values := make([]int, 0, max-DefaultMultiplier+1)
		for n := DefaultMultiplier; n <= max; n++ {
			values = append(values, n)
		}
		options[backend] = values
	}
	if r.Verified[FSR] {
		add(FSR, DefaultMultiplier)
	}
	if r.Verified[XeSS] {
		if !m.XeSSCapabilitiesQuery {
			add(XeSS, DefaultMultiplier)
		} else if r.Response.Schema == 1 && r.Response.XeSS != nil {
			if c := checkedCapability(*r.Response.XeSS, MaxXeSSMultiplier); c.Available {
				add(XeSS, c.MaxMultiplier)
			}
		}
	}
	if r.Verified[DLSS] && r.Response.Schema == 1 {
		if c := checkedCapability(r.Response.DLSS, MaxMultiplier); c.Available {
			add(DLSS, c.MaxMultiplier)
		}
	}
	return backends, options
}

// Backends reports exact artifact availability in stable preference order.
func Backends(exe string) []string {
	backends, _ := Options(exe)
	return backends
}

// Multipliers reports only values confirmed for an available backend.
func Multipliers(exe, backend string) []int {
	_, options := Options(exe)
	if values := options[backend]; values != nil {
		return values
	}
	return []int{}
}

func Available(exe string) bool { return len(Backends(exe)) > 0 }
