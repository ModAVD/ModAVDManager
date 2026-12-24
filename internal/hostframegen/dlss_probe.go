package hostframegen

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modavd/internal/emu/windowprobe"
	"modavd/internal/host"
	"modavd/internal/hostsuperres"
)

type backendCapability struct {
	Available        bool   `json:"available"`
	MaxMultiplier    int    `json:"max_multiplier"`
	AdapterLUID      string `json:"adapter_luid"`
	AdapterName      string `json:"adapter_name"`
	DynamicSupported bool   `json:"dynamic_supported"`
}
type probeResponse struct {
	Schema int                `json:"schema"`
	DLSS   backendCapability  `json:"dlss"`
	XeSS   *backendCapability `json:"xess,omitempty"`
}

// UI may serve a last-known verified result for the identical native
// fingerprint while the long-lived manager refreshes it asynchronously.
// Actual window launch always rechecks hardware and hashes.
const probeTTL = 24 * time.Hour
const refreshProbeAfter = time.Hour
const failedProbeTTL = time.Minute

// Signed SDK initialization on a busy GPU can take several dozen seconds.
// Never use this budget on a UI read; only background measurement or launch.
const probeTimeout = 45 * time.Second
const probeCacheDir = "host-fg-probe-v5"
const warmRequestInterval = 5 * time.Second

// WarmProbeArg is the bounded internal helper used by short-lived CLI reads.
const WarmProbeArg = "__host-fg-probe"

var probeMu sync.Mutex

func checkedCapability(c backendCapability, max int) backendCapability {
	if !c.Available || !ValidMultiplier(c.MaxMultiplier) || c.MaxMultiplier > max || len(c.AdapterLUID) != 17 || c.AdapterLUID[8] != ':' || strings.TrimSpace(c.AdapterName) == "" {
		return backendCapability{}
	}
	for i, b := range c.AdapterLUID {
		if i == 8 {
			continue
		}
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
			return backendCapability{}
		}
	}
	return c
}

type limitedOutput struct{ buffer bytes.Buffer }

func (b *limitedOutput) Write(p []byte) (int, error) {
	if b.buffer.Len()+len(p) > 8192 {
		return 0, fmt.Errorf("capability response too large")
	}
	return b.buffer.Write(p)
}

func queryCapabilities(parent context.Context, exe string) probeResponse {
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()
	// The query must not inherit any live window/game overrides.
	env := hostsuperres.Strip(Strip(os.Environ()))
	var output limitedOutput
	if err := windowprobe.RunWindowCapabilityProbe(ctx, exe, env, &output); err != nil {
		return probeResponse{}
	}
	var response probeResponse
	// Native SDK can emit its signed-plugin status lines before the final JSON.
	last := bytes.TrimSpace(output.buffer.Bytes())
	if i := bytes.LastIndexByte(last, '\n'); i >= 0 {
		last = bytes.TrimSpace(last[i+1:])
	}
	if json.Unmarshal(last, &response) != nil {
		return probeResponse{}
	}
	return response
}

type probeReceipt struct {
	Checked     time.Time       `json:"checked"`
	Response    probeResponse   `json:"response"`
	Fingerprint string          `json:"fingerprint"`
	Verified    map[string]bool `json:"verified"`
	ProbeFailed bool            `json:"probe_failed,omitempty"`
}

// The combined native query can load both vendors even if only one is
// selected. Include all known provider DLLs, even an undeclared stray DLL,
// and refuse to query if a present provider binary is not hash-verified.
func dynamicProbeArtifacts(exe string, m marker) []artifact {
	dir := filepath.Dir(exe)
	expected := map[string]string{}
	for _, b := range []string{XeSS, DLSS} {
		for _, f := range artifacts(exe, m, b) {
			expected[f.path] = f.sha
		}
	}
	paths := []string{filepath.Join(dir, xessFG), filepath.Join(dir, xessLL)}
	for _, name := range []string{"sl.interposer.dll", "sl.common.dll", "sl.dlss_g.dll", "sl.reflex.dll", "sl.pcl.dll", "nvngx_dlssg.dll", "NvLowLatencyVk.dll"} {
		paths = append(paths, filepath.Join(dir, "dlss", name))
	}
	out := make([]artifact, 0, len(paths))
	for _, path := range paths {
		out = append(out, artifact{path, expected[path]})
	}
	return out
}

// A single cold snapshot verifies each unique artifact at most once. In
// particular, the large native window is shared by every vendor.
func verifyOnce(f artifact, memo map[artifact]bool) bool {
	if valid, ok := memo[f]; ok {
		return valid
	}
	_, declared := normalizeDigest(f.sha)
	info, err := os.Stat(f.path)
	valid := declared && err == nil && info.Mode().IsRegular() && hashMatch(f.path, f.sha, info)
	memo[f] = valid
	return valid
}

func verifyBackendOnce(exe string, m marker, backend string, memo map[artifact]bool) bool {
	files := artifacts(exe, m, backend)
	if len(files) == 0 {
		return false
	}
	for _, f := range files {
		if !verifyOnce(f, memo) {
			return false
		}
	}
	return true
}

func safeCombinedProbe(exe string, m marker, memo map[artifact]bool) bool {
	for _, f := range dynamicProbeArtifacts(exe, m) {
		_, err := os.Stat(f.path)
		if os.IsNotExist(err) {
			continue // absent provider simply cannot be available
		}
		if err != nil || !verifyOnce(f, memo) {
			return false
		}
	}
	return true
}

// One fingerprint covers the complete declared runtime, including missing
// files. A changed or missing vendor DLL invalidates the shared receipt;
// each vendor is still verified independently, so one bad vendor cannot hide
// another valid backend. Launch bypasses this cache.
func snapshotFingerprint(exe string, m marker) string {
	h := sha256.New()
	declared, _ := json.Marshal(m)
	fmt.Fprintf(h, "%s\x00%s\x00", exe, declared)
	seen := map[string]bool{}
	groups := [][]artifact{artifacts(exe, m, FSR), artifacts(exe, m, XeSS), artifacts(exe, m, DLSS), dynamicProbeArtifacts(exe, m)}
	for _, files := range groups {
		for _, f := range files {
			if seen[f.path] {
				continue
			}
			seen[f.path] = true
			info, err := os.Stat(f.path)
			if err != nil || !info.Mode().IsRegular() {
				fmt.Fprintf(h, "%s\x00%s\x00missing\x00", f.path, f.sha)
				continue
			}
			fmt.Fprintf(h, "%s\x00%s\x00%d\x00%d\x00", f.path, f.sha, info.Size(), info.ModTime().UnixNano())
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func recentReceipt(path, key string) (probeReceipt, bool) {
	f, err := os.Open(path)
	if err != nil {
		return probeReceipt{}, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 8193))
	if err != nil || len(b) > 8192 {
		return probeReceipt{}, false
	}
	var r probeReceipt
	if json.Unmarshal(b, &r) != nil || r.Fingerprint != key || r.Verified == nil {
		return probeReceipt{}, false
	}
	age := time.Since(r.Checked)
	ttl := probeTTL
	if r.Response.Schema != 1 {
		ttl = failedProbeTTL
	}
	if age < 0 || age > ttl {
		return probeReceipt{}, false
	}
	return r, true
}
func saveReceipt(path string, r probeReceipt) {
	d, _ := json.Marshal(r)
	f, err := os.CreateTemp(filepath.Dir(path), "probe-*.tmp")
	if err != nil {
		return
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, err = f.Write(d)
	closeErr := f.Close()
	if err == nil && closeErr == nil {
		_ = os.Rename(tmp, path)
	}
}

func measureSnapshot(ctx context.Context, exe string, m marker, key string) (probeReceipt, bool) {
	r := probeReceipt{Fingerprint: key, Verified: map[string]bool{}, Response: probeResponse{Schema: 1}}
	memo := map[artifact]bool{}
	dynamic := m.DLSSSupported || m.XeSSCapabilitiesQuery
	for _, b := range []string{FSR, XeSS, DLSS} {
		if ctx.Err() != nil {
			return probeReceipt{}, false
		}
		if dynamic {
			r.Verified[b] = verifyBackendOnce(exe, m, b, memo)
		} else {
			r.Verified[b] = cachedBackend(exe, m, b)
		}
	}
	// One invocation returns capabilities for BOTH SDKs. Do not spawn an
	// unsupported query on old windows or when no signed dynamic runtime exists.
	attempted := false
	if ctx.Err() != nil {
		return probeReceipt{}, false
	}
	if NativeSupported && (r.Verified[DLSS] || (m.XeSSCapabilitiesQuery && r.Verified[XeSS])) {
		if safeCombinedProbe(exe, m, memo) && ctx.Err() == nil {
			attempted = true
			r.Response = queryCapabilities(ctx, exe)
			r.ProbeFailed = r.Response.Schema != 1
		} else {
			// An unverified DLL must never be loaded by the combined query.
			// FSR (fixed 2x) and verified legacy XeSS remain independent.
			r.Response = probeResponse{}
		}
	}
	r.Checked = time.Now()
	if ctx.Err() != nil || snapshotFingerprint(exe, m) != key {
		// Never publish a receipt for files replaced during verification.
		return probeReceipt{}, false
	}
	return r, attempted
}

// Both GUI and short-lived CLI processes share one on-disk receipt.
func capabilityCacheDir() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "ModAVD", probeCacheDir)
	return dir, os.MkdirAll(dir, 0700)
}

// cachedCapabilitySnapshot never waits for native SDK initialization. An
// absent or unsuccessful dynamic receipt is unknown, rather than a claim that
// the GPU supports only FSR. A detached bounded helper survives CLI exit.
func cachedCapabilitySnapshot(exe string, m marker) (probeReceipt, bool) {
	if !NativeSupported || (!m.DLSSSupported && !m.XeSSCapabilitiesQuery) {
		r, _ := measureSnapshot(context.Background(), exe, m, snapshotFingerprint(exe, m))
		return r, false
	}
	key := snapshotFingerprint(exe, m)
	dir, err := capabilityCacheDir()
	if err != nil {
		return probeReceipt{}, true
	}
	receipt := filepath.Join(dir, key+".json")
	if r, ok := recentReceipt(receipt, key); ok {
		return r, r.ProbeFailed
	}
	requestBackgroundProbe(exe, dir, key)
	return probeReceipt{}, true
}

// A second lock protects the short process-start handoff; the actual probe
// owns the existing fingerprint lock. No callers wait for either lock here.
func requestBackgroundProbe(exe, dir, key string) {
	lock, ok, err := host.TryLock(filepath.Join(dir, key+".start.lock"))
	if err != nil || !ok {
		return
	}
	defer lock.Unlock()
	if _, ok := recentReceipt(filepath.Join(dir, key+".json"), key); ok {
		return
	}
	if held, err := host.ExclusiveLockHeld(filepath.Join(dir, key+".lock")); err == nil && held {
		return
	}
	stamp := filepath.Join(dir, key+".requested")
	if info, err := os.Stat(stamp); err == nil && time.Since(info.ModTime()) < warmRequestInterval {
		return
	}
	if err := os.WriteFile(stamp, nil, 0600); err != nil {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	// The helper runs only the same marker-verified, time-bounded native
	// query as Warm, with the same fingerprint lock and provider digest gate.
	_, _ = host.StartDetached(self, []string{WarmProbeArg, exe}, host.StartOptions{
		Dir: filepath.Dir(self), NoErrorDialogs: true,
	})
}

// RunWarmProbe handles only the native window capability query, not an
// arbitrary command. Re-read the marker, verify all SDK files and deduplicate
// with any GUI background worker before running the probe.
func RunWarmProbe(args []string) int {
	if len(args) != 1 || !NativeSupported || !filepath.IsAbs(args[0]) ||
		!strings.EqualFold(filepath.Base(args[0]), "fishtank.exe") {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout+15*time.Second)
	defer cancel()
	Warm(ctx, args[0])
	return 0
}

func capabilitySnapshot(exe string, m marker) probeReceipt {
	return capabilitySnapshotMode(context.Background(), exe, m, false)
}

// Warm refreshes a known fingerprint opportunistically, without blocking any
// caller of Options. A background worker never queues behind a CLI probe.
func Warm(ctx context.Context, exe string) {
	m, ok := readMarker(exe)
	if ok && NativeSupported && (m.DLSSSupported || m.XeSSCapabilitiesQuery) {
		_ = capabilitySnapshotMode(ctx, exe, m, true)
	}
}

func capabilitySnapshotMode(ctx context.Context, exe string, m marker, refresh bool) probeReceipt {
	if ctx.Err() != nil {
		return probeReceipt{}
	}
	key := snapshotFingerprint(exe, m)
	if !NativeSupported || (!m.DLSSSupported && !m.XeSSCapabilitiesQuery) {
		// Fixed-multiplier legacy windows need no SDK startup or disk receipt.
		r, _ := measureSnapshot(ctx, exe, m, key)
		return r
	}
	dir, err := capabilityCacheDir()
	if err != nil {
		return probeReceipt{}
	}
	receipt := filepath.Join(dir, key+".json")
	// Readers can use a verified same-fingerprint receipt while the GUI
	// refreshes it. The warm path does not acquire any process/OS lock.
	old, oldOK := recentReceipt(receipt, key)
	needsRefresh := func(r probeReceipt) bool {
		return refresh && time.Since(r.Checked) >= refreshProbeAfter
	}
	if oldOK && !needsRefresh(old) {
		return old
	}
	var lock *host.FileLock
	var acquired bool
	lockPath := filepath.Join(dir, key+".lock")
	if refresh {
		lock, acquired, err = host.TryLock(lockPath)
	} else {
		// Cold artifact hashing can be slower than the native query alone.
		lock, acquired, err = host.Lock(lockPath, probeTimeout+15*time.Second)
	}
	if err != nil || !acquired {
		return old
	}
	defer lock.Unlock()
	if r, ok := recentReceipt(receipt, key); ok {
		old, oldOK = r, true
		if !needsRefresh(old) {
			return old
		}
	}
	r, attempted := measureSnapshot(ctx, exe, m, key)
	if r.Verified == nil {
		return old
	}
	if attempted && r.Response.Schema != 1 && oldOK && old.Response.Schema == 1 && maps.Equal(r.Verified, old.Verified) {
		// Transient SDK error: retain the last successful matching snapshot
		// without extending its expiry. An artifact refusal does not enter
		// this branch and is published as unavailable instead.
		return old
	}
	saveReceipt(receipt, r)
	return r
}

func probeBackend(exe string, m marker, backend string, fresh bool) (probeResponse, bool) {
	if !fresh {
		r := capabilitySnapshot(exe, m)
		return r.Response, r.Verified[backend]
	}
	// Fresh launch retains independent exact artifact verification and does
	// not consume the UI receipt, even while another process refreshes it.
	memo := map[artifact]bool{}
	if !NativeSupported || !verifyBackendOnce(exe, m, backend, memo) || !safeCombinedProbe(exe, m, memo) {
		return probeResponse{}, false
	}
	probeMu.Lock()
	defer probeMu.Unlock()
	return queryCapabilities(context.Background(), exe), true
}

func probeDLSS(exe string, m marker, fresh bool) backendCapability {
	r, verified := probeBackend(exe, m, DLSS, fresh)
	if !verified || r.Schema != 1 {
		return backendCapability{}
	}
	return checkedCapability(r.DLSS, MaxMultiplier)
}

func probeXeSS(exe string, m marker, fresh bool) backendCapability {
	if !m.XeSSCapabilitiesQuery {
		// Verified older windows have the fixed 2x contract. Do not try an
		// unsupported command on an older GUI binary.
		var verified bool
		if fresh {
			verified = verifyBackend(exe, m, XeSS)
		} else {
			verified = cachedBackend(exe, m, XeSS)
		}
		if verified {
			return backendCapability{Available: true, MaxMultiplier: DefaultMultiplier}
		}
		return backendCapability{}
	}
	r, verified := probeBackend(exe, m, XeSS, fresh)
	if !verified || r.Schema != 1 || r.XeSS == nil {
		return backendCapability{}
	}
	// For current windows, errors and explicit refusals fail closed.
	return checkedCapability(*r.XeSS, MaxXeSSMultiplier)
}
