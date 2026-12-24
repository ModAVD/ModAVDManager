package hostframegen

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == WarmProbeArg {
		os.Exit(RunWarmProbe(os.Args[2:]))
	}
	if len(os.Args) == 3 && os.Args[1] == "--host-fg-cached-fixture" {
		backends, opts, pending := OptionsCached(os.Args[2])
		if !pending || len(backends) != 0 || len(opts) != 0 {
			os.Exit(5)
		}
		os.Exit(0)
	}
	if len(os.Args) == 3 && os.Args[1] == "--host-fg-options-fixture" {
		_, opts := Options(os.Args[2])
		_ = json.NewEncoder(os.Stdout).Encode(opts)
		os.Exit(0)
	}
	if len(os.Args) == 2 && os.Args[1] == "--host-fg-capabilities-json" {
		for _, v := range os.Environ() {
			if strings.HasPrefix(strings.ToUpper(v), envPrefix) {
				os.Exit(2)
			}
		}
		if file := os.Getenv("MODAVD_TEST_PROBE_COUNT_FILE"); file != "" {
			f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
			if err != nil {
				os.Exit(3)
			}
			_, _ = f.WriteString("probe\n")
			_ = f.Close()
		}
		if os.Getenv("MODAVD_TEST_SLOW_PROBE") == "1" {
			time.Sleep(11 * time.Second)
		}
		fmt.Println("verified signed SDK plugin")
		switch os.Getenv("MODAVD_TEST_XESS_RESULT") {
		case "3":
			fmt.Println(`{"schema":1,"xess":{"available":true,"max_multiplier":3,"adapter_luid":"00000000:0000d77a","adapter_name":"fixture"}}`)
			os.Exit(0)
		case "unavailable":
			fmt.Println(`{"schema":1,"xess":{"available":false}}`)
			os.Exit(0)
		case "bad":
			fmt.Println(`{"schema":1,"xess":{"available":true,"max_multiplier":5,"adapter_luid":"00000000:0000d77a","adapter_name":"fixture"}}`)
			os.Exit(0)
		case "legacy":
			fmt.Println(`{"schema":1}`)
			os.Exit(0)
		case "failed":
			os.Exit(1)
		}
		fmt.Println(`{"schema":1,"dlss":{"available":true,"max_multiplier":6,"adapter_luid":"00000000:0000d77a","adapter_name":"synthetic verified GPU","dynamic_supported":false},"xess":{"available":true,"max_multiplier":4,"adapter_luid":"00000000:0000d77a","adapter_name":"synthetic verified GPU"}}`)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestDLSSVerifiedProbeAndMultiplier(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows capability probe")
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv(envPrefix+"_DLSS", "garbage")
	current, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "fishtank.exe")
	if err := os.Mkdir(filepath.Join(dir, "dlss"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, binary, 0700); err != nil {
		t.Fatal(err)
	}
	m := marker{Schema: 1, Feature: "host-frame-generation", Backend: dualBackend, SHA256: fmt.Sprintf("%x", sha256.Sum256(binary)), DLSSSupported: true, XeSSCapabilitiesQuery: true}
	payload := []byte("runtime fixture")
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	m.FSRLoaderSHA256 = digest
	m.FSRFrameGenerationSHA256 = digest
	m.XeSSFGSHA256 = digest
	m.XeSSLLSHA256 = digest
	m.DLSSInterposerSHA256 = digest
	m.DLSSCommonSHA256 = digest
	m.DLSSFGSHA256 = digest
	m.DLSSReflexSHA256 = digest
	m.DLSSPCLSHA256 = digest
	m.DLSSNVNGXSHA256 = digest
	m.DLSSLowLatencyVKSHA256 = digest
	for _, backend := range []string{FSR, XeSS, DLSS} {
		for _, a := range artifacts(exe, m, backend)[1:] {
			if err := os.WriteFile(a.path, payload, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, MarkerName), b, 0600); err != nil {
		t.Fatal(err)
	}
	// Independent CLI processes and a cold detached worker must share exactly
	// one native probe; repeated Backends/Multipliers use the same receipt.
	countFile := filepath.Join(t.TempDir(), "queries")
	t.Setenv("MODAVD_TEST_PROBE_COUNT_FILE", countFile)
	t.Setenv("MODAVD_TEST_SLOW_PROBE", "1")
	start := time.Now()
	if err := exec.Command(current, "--host-fg-cached-fixture", exe).Run(); err != nil || time.Since(start) > 2*time.Second {
		t.Fatalf("cold CLI request blocked or invented capabilities: %v", err)
	}
	// This short-lived CLI has already exited. Before introducing any blocking
	// callers, prove the detached helper actually starts and completes alone.
	deadline := time.Now().Add(probeTimeout)
	for {
		got, opts, pending := OptionsCached(exe)
		if !pending {
			if !slices.Equal(got, []string{FSR, XeSS, DLSS}) || !slices.Equal(opts[DLSS], []int{2, 3, 4, 5, 6}) {
				t.Fatalf("background result incorrect: %v %v", got, opts)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("detached helper did not complete after initiating CLI exited")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if b, err := os.ReadFile(countFile); err != nil || strings.Count(string(b), "probe") != 1 {
		t.Fatalf("detached worker did not share exactly one probe: %q %v", b, err)
	}
	// A different cache root then preserves the independent, simultaneous cold
	// blocking CLI regression without another intentionally slow query.
	t.Setenv("LOCALAPPDATA", t.TempDir())
	countFile = filepath.Join(t.TempDir(), "queries")
	t.Setenv("MODAVD_TEST_PROBE_COUNT_FILE", countFile)
	t.Setenv("MODAVD_TEST_SLOW_PROBE", "")
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Go(func() {
			out, err := exec.Command(current, "--host-fg-options-fixture", exe).CombinedOutput()
			if err == nil {
				var opts map[string][]int
				if e := json.Unmarshal(out, &opts); e != nil {
					err = e
				} else if !slices.Equal(opts[XeSS], []int{2, 3, 4}) || !slices.Equal(opts[DLSS], []int{2, 3, 4, 5, 6}) {
					err = fmt.Errorf("unexpected options %s", out)
				}
			}
			errs <- err
		})
	}
	wg.Wait()
	t.Setenv("MODAVD_TEST_SLOW_PROBE", "")
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(countFile); err != nil || strings.Count(string(b), "probe") != 1 {
		t.Fatalf("cold concurrent calls did not share a probe: %q %v", b, err)
	}
	if got, opts, pending := OptionsCached(exe); pending || !slices.Equal(got, []string{FSR, XeSS, DLSS}) || !slices.Equal(opts[DLSS], []int{2, 3, 4, 5, 6}) {
		t.Fatalf("background result not visible: %v %v %v", got, opts, pending)
	}
	if got := Backends(exe); !slices.Equal(got, []string{FSR, XeSS, DLSS}) {
		t.Fatal(got)
	}
	if got := Multipliers(exe, DLSS); !slices.Equal(got, []int{2, 3, 4, 5, 6}) {
		t.Fatal(got)
	}
	if got := Multipliers(exe, XeSS); !slices.Equal(got, []int{2, 3, 4}) {
		t.Fatal(got)
	}
	if got := Multipliers(exe, FSR); !slices.Equal(got, []int{2}) {
		t.Fatal(got)
	}
	if b, err := os.ReadFile(countFile); err != nil || strings.Count(string(b), "probe") != 1 {
		t.Fatalf("warm calls repeated native probe: %q %v", b, err)
	}
	// Expired refresh age does not expire a verified UI receipt:
	// readers keep options; only the asynchronous manager refresh probes.
	key := snapshotFingerprint(exe, m)
	cachePath := filepath.Join(os.Getenv("LOCALAPPDATA"), "ModAVD", probeCacheDir, key+".json")
	old, ok := recentReceipt(cachePath, key)
	if !ok {
		t.Fatal("missing shared capability receipt")
	}
	old.Checked = time.Now().Add(-refreshProbeAfter - time.Minute)
	saveReceipt(cachePath, old)
	if got := Multipliers(exe, XeSS); !slices.Equal(got, []int{2, 3, 4}) {
		t.Fatal(got)
	}
	if b, err := os.ReadFile(countFile); err != nil || strings.Count(string(b), "probe") != 1 {
		t.Fatalf("stale UI blocked on refresh: %q %v", b, err)
	}
	t.Setenv("MODAVD_TEST_XESS_RESULT", "failed")
	Warm(context.Background(), exe)
	if got, ok := recentReceipt(cachePath, key); !ok || !got.Checked.Equal(old.Checked) || !got.Response.XeSS.Available {
		t.Fatalf("failed refresh discarded valid matching capability: %+v %v", got, ok)
	}
	t.Setenv("MODAVD_TEST_XESS_RESULT", "")
	Warm(context.Background(), exe)
	if got, ok := recentReceipt(cachePath, key); !ok || !got.Checked.After(old.Checked) || !got.Response.XeSS.Available {
		t.Fatalf("successful refresh not published: %+v %v", got, ok)
	}
	base := []string{"KEEP=1", envPrefix + "_XESS=1", envPrefix + "_MULTIPLIER=3"}
	want := []string{"KEEP=1", envPrefix + "=1", envPrefix + "_DLSS=1", envPrefix + "_MULTIPLIER=6"}
	if got := WindowEnvironmentForMultiplier(base, DLSS, 6, true, exe); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	wantXeSS := []string{"KEEP=1", envPrefix + "=1", envPrefix + "_XESS=1", envPrefix + "_MULTIPLIER=4"}
	if got := WindowEnvironmentForMultiplier(base, XeSS, 4, true, exe); !slices.Equal(got, wantXeSS) {
		t.Fatal(got)
	}
	if got := WindowEnvironmentForMultiplier(base, XeSS, 5, true, exe); !slices.Equal(got, []string{"KEEP=1"}) {
		t.Fatal(got)
	}
	if got := WindowEnvironmentForMultiplier(base, FSR, 6, true, exe); !slices.Equal(got, []string{"KEEP=1"}) {
		t.Fatal(got)
	}
	if got := WindowEnvironmentForMultiplier(base, DLSS, 7, true, exe); !slices.Equal(got, []string{"KEEP=1"}) {
		t.Fatal(got)
	}
	// Fresh launch never reuses a cached GPU capability.
	t.Setenv("MODAVD_TEST_XESS_RESULT", "3")
	if got := WindowEnvironmentForMultiplier(base, XeSS, 4, true, exe); !slices.Equal(got, []string{"KEEP=1"}) {
		t.Fatal(got)
	}
	if got := WindowEnvironmentForMultiplier(base, XeSS, 3, true, exe); !slices.Contains(got, envPrefix+"_MULTIPLIER=3") {
		t.Fatal(got)
	}
	for _, mode := range []string{"unavailable", "bad", "legacy", "failed"} {
		t.Setenv("MODAVD_TEST_XESS_RESULT", mode)
		if got := WindowEnvironmentForMultiplier(base, XeSS, 2, true, exe); !slices.Equal(got, []string{"KEEP=1"}) {
			t.Fatalf("strict current marker accepted %s: %v", mode, got)
		}
	}
	t.Setenv("MODAVD_TEST_XESS_RESULT", "")
	beforeTamper, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dlss", "sl.common.dll"), []byte("mismatch"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := Backends(exe); !slices.Equal(got, []string{FSR}) {
		t.Fatal(got)
	}
	if got, _, pending := OptionsCached(exe); pending || !slices.Equal(got, []string{FSR}) {
		t.Fatalf("verified artifact refusal should not masquerade as an in-progress query: %v %v", got, pending)
	}

	if got := WindowEnvironmentForMultiplier(base, XeSS, 4, true, exe); !slices.Equal(got, []string{"KEEP=1"}) {
		t.Fatal(got)
	}
	if got := WindowEnvironmentForMultiplier(base, DLSS, 6, true, exe); !slices.Equal(got, []string{"KEEP=1"}) {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(dir, xessFG), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := Multipliers(exe, XeSS); len(got) != 0 {
		t.Fatal(got)
	}
	if got := WindowEnvironmentForMultiplier(base, XeSS, 4, true, exe); !slices.Equal(got, []string{"KEEP=1"}) {
		t.Fatal(got)
	}
	if after, err := os.ReadFile(countFile); err != nil || string(after) != string(beforeTamper) {
		t.Fatalf("executed combined native query with mismatched vendor DLL: %q %v", after, err)
	}
}

func TestCapabilityReceiptValidation(t *testing.T) {
	c := backendCapability{Available: true, MaxMultiplier: 6, AdapterLUID: "00000000:0000d77a", AdapterName: "fixture GPU"}
	if !checkedCapability(c, MaxMultiplier).Available {
		t.Fatal("valid capability rejected")
	}
	for _, cap := range []backendCapability{{Available: true, MaxMultiplier: 6, AdapterLUID: "invalid", AdapterName: "fixture"}, {Available: true, MaxMultiplier: 9, AdapterLUID: c.AdapterLUID, AdapterName: c.AdapterName}} {
		if checkedCapability(cap, MaxMultiplier).Available {
			t.Fatal("invalid capability accepted")
		}
	}
	p := filepath.Join(t.TempDir(), "receipt.json")
	saveReceipt(p, probeReceipt{Checked: time.Now(), Response: probeResponse{Schema: 1, DLSS: c}, Fingerprint: "key", Verified: map[string]bool{DLSS: true}})
	if got, ok := recentReceipt(p, "key"); !ok || got.Response.DLSS != c {
		t.Fatalf("receipt: %+v %v", got, ok)
	}
	b, _ := json.Marshal(probeReceipt{Checked: time.Now().Add(-probeTTL - time.Second), Response: probeResponse{Schema: 1, DLSS: c}, Fingerprint: "key", Verified: map[string]bool{DLSS: true}})
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := recentReceipt(p, "key"); ok {
		t.Fatal("expired receipt accepted")
	}
}
