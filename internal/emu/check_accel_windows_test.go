//go:build windows

package emu

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/root"
)

const accelFakeEnv = "MODAVD_TEST_ACCEL_FAKE"

type accelFakeResult struct {
	Code   int    `json:"code"`
	Output string `json:"output"`
}

type accelFakeConfig struct {
	Calls   string                     `json:"calls"`
	Results map[string]accelFakeResult `json:"results"`
}

// init runs in a copy of this test binary placed as emulator.exe (the classic
// engine's probe) or emulator-check.exe (the new engine's): it records the call
// and answers as configured. The real launcher is never run.
func init() {
	path := os.Getenv(accelFakeEnv)
	if path == "" {
		return
	}
	switch strings.ToLower(filepath.Base(os.Args[0])) {
	case "emulator.exe", "emulator-check.exe":
	default:
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		os.Exit(90)
	}
	var cfg accelFakeConfig
	if json.Unmarshal(b, &cfg) != nil {
		os.Exit(91)
	}
	key := strings.ToLower(filepath.Clean(os.Args[0]))
	res, ok := cfg.Results[key]
	if !ok {
		os.Exit(92)
	}
	if f, err := os.OpenFile(cfg.Calls, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		f.WriteString(key + "\n")
		f.Close()
	}
	os.Stdout.WriteString(res.Output)
	os.Exit(res.Code)
}

// TestCheckAccelerationProbesEachEngine: Check probes each engine with its own
// program (the classic launcher's -accel-check, the new engine's
// emulator-check.exe accel) and caches the results apart (the same probe and
// cache as the boot precheck); the preview variable no longer changes that.
func TestCheckAccelerationProbesEachEngine(t *testing.T) {
	m, _ := opsTestManager(t)
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	classicExe := m.Root.EmulatorExe()
	nextExe := m.accelCheckExe(spec)
	copyTestExe(t, classicExe)
	copyTestExe(t, nextExe)
	classicKey := strings.ToLower(filepath.Clean(classicExe))
	nextKey := strings.ToLower(filepath.Clean(nextExe))

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "accel.json")
	calls := filepath.Join(dir, "calls")
	writeCfg := func(classic, next accelFakeResult) {
		t.Helper()
		b, err := json.Marshal(accelFakeConfig{Calls: calls, Results: map[string]accelFakeResult{
			classicKey: classic,
			nextKey:    next,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	readCalls := func() []string {
		t.Helper()
		b, err := os.ReadFile(calls)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(b))
	}
	resetCalls := func() {
		t.Helper()
		if err := os.Remove(calls); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	cached := func() (classic, next accelCacheEntry, classicOK, nextOK bool) {
		accelCache.Lock()
		defer accelCache.Unlock()
		classic, classicOK = accelCache.m[strings.ToLower(m.Root.Dir)]
		next, nextOK = accelCache.m[strings.ToLower(m.Root.Dir)+"|"+root.NextEngineName]
		return
	}

	// The Vulkan probe is not what this test checks; keep it to a quick stand-in.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	saved := vulkanProbeArgv
	t.Cleanup(func() { vulkanProbeArgv = saved })
	vulkanProbeArgv = func() ([]string, error) { return []string{exe, "-test.run=^TestVulkanProbeHelperProcess$"}, nil }

	t.Setenv("MODAVD_TEST_VKPROBE_CHILD", "1")
	t.Setenv(accelFakeEnv, cfgPath)
	t.Setenv(engine.PreviewEnv, "1")
	ctx := context.Background()
	fail := accelFakeResult{Code: 1, Output: "accel:\r\n-1\r\nWHPX is not installed\r\naccel\r\n"}
	pass := accelFakeResult{Code: 0, Output: "accel:\r\n0\r\nWHPX(10.0.26200) is installed and usable.\r\naccel\r\n"}

	// Classic fails, the new engine passes: the check's own item is the new
	// engine's (new instances are Android 17), and each result sits in its own
	// cache entry.
	writeCfg(fail, pass)
	res, err := m.Check(ctx, CheckOptions{Refresh: true})
	if err != nil {
		t.Fatal(err)
	}
	var accel CheckItem
	for _, it := range res.Items {
		if it.ID == "acceleration" {
			accel = it
		}
	}
	if accel.OK == nil || !*accel.OK {
		t.Fatalf("the check's acceleration item is not the new engine's success: %+v", accel)
	}
	if got := readCalls(); len(got) != 2 || got[0] == got[1] {
		t.Fatalf("calls = %v, want both probes once", got)
	}
	classic, next, classicOK, nextOK := cached()
	if !classicOK || classic.res.OK {
		t.Fatalf("classic cache = %+v (%v), want the failure", classic.res, classicOK)
	}
	if !nextOK || !next.res.OK {
		t.Fatalf("next cache = %+v (%v), want the success", next.res, nextOK)
	}

	// The other way round: only the new engine's result changes.
	resetCalls()
	writeCfg(pass, fail)
	if _, err := m.Check(ctx, CheckOptions{Refresh: true}); err != nil {
		t.Fatal(err)
	}
	classic, next, _, _ = cached()
	if !classic.res.OK || next.res.OK {
		t.Fatalf("classic = %+v, next = %+v; want success and failure", classic.res, next.res)
	}

	// Preview variable off: the new engine is still probed; the variable changes nothing.
	resetCalls()
	t.Setenv(engine.PreviewEnv, "0")
	if _, err := m.Check(ctx, CheckOptions{Refresh: true}); err != nil {
		t.Fatal(err)
	}
	if got := readCalls(); len(got) != 2 || got[0] == got[1] {
		t.Fatalf("preview variable off calls = %v, want both probes once", got)
	}
}
