package report

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/root"
)

// accelHost is the fake computer with the emulator's acceleration probe, recording the programs run.
type accelHost struct {
	*fakeHost
	ran []string
}

func (h *accelHost) Run(_ context.Context, exe string, _ []string, _ time.Duration) (RunResult, error) {
	h.ran = append(h.ran, exe)
	return RunResult{Stdout: []byte("accel:\r\n0\r\nWHPX(10.0.26200) is installed and usable.\r\naccel\r\n")}, nil
}

// configHost is the fake computer with the queries buildConfig makes answered.
func configHost(t *testing.T) *accelHost {
	t.Helper()
	var sc scenario
	const js = `{
		"OS": {"Caption": "Microsoft Windows 11 专业版", "Version": "10.0.26100", "BuildNumber": "26100",
			"OSArchitecture": "64 位", "TotalVisibleMemorySize": 16777216, "FreePhysicalMemory": 8388608},
		"CurrentVersion": {"DisplayVersion": "24H2", "ReleaseId": "2009", "CurrentBuild": "26100", "UBR": "1"},
		"CPUs": [{"Name": "Fake CPU", "NumberOfCores": 8, "NumberOfLogicalProcessors": 16}],
		"GPUs": [{"Name": "Fake GPU", "DriverVersion": "1.0", "PNPDeviceID": "PCI\\VEN_0000"}],
		"Drive": {"AvailableFreeSpace": 100000000000, "TotalSize": 500000000000, "DriveFormat": "NTFS"},
		"Disk": {"BusType": "NVMe", "MediaType": "SSD"}
	}`
	if err := json.Unmarshal([]byte(js), &sc); err != nil {
		t.Fatal(err)
	}
	return &accelHost{fakeHost: &fakeHost{sc: &sc}}
}

func writeConfigFile(t *testing.T, dir, rel, text string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The 模拟器 and 硬件加速 lines for every combination of the two engines: classic only is exactly as before,
// next only shows the new engine's version, both keep the classic lines and add the new engine, neither stays
// 读不到.
func TestReportConfigEngineSummary(t *testing.T) {
	const (
		classicProps = "sdk/emulator/source.properties"
		classicCheck = "sdk/emulator/emulator-check.exe"
		nextProps    = "sdk/emulator/engine-next/source.properties"
		nextCheck    = "sdk/emulator/engine-next/emulator-check.exe"
	)
	base := t.TempDir()
	run := func(t *testing.T, name string, files map[string]string) (*ConfigResult, *accelHost) {
		t.Helper()
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for rel, text := range files {
			writeConfigFile(t, dir, rel, text)
		}
		h := configHost(t)
		return buildConfig(context.Background(), dir, h), h
	}
	jsonOf := func(t *testing.T, res *ConfigResult) string {
		t.Helper()
		b, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	classic, classicHost := run(t, "classic", map[string]string{
		classicProps: "Pkg.BuildId=mas-36\n", classicCheck: "MZ",
	})
	if classic.EmulatorBuild != "mas-36" || classic.NextEngineBuild != "" || classic.Acceleration != "WHPX(10.0.26200) 可用" {
		t.Fatalf("classic: build %q, next %q, acceleration %q", classic.EmulatorBuild, classic.NextEngineBuild, classic.Acceleration)
	}
	if !strings.HasPrefix(classic.Emulator, "mas-36") || strings.Contains(classic.Emulator, "新引擎") ||
		!slices.Contains(classic.Lines, "模拟器："+classic.Emulator) {
		t.Errorf("classic emulator %q", classic.Emulator)
	}
	if j := jsonOf(t, classic); !strings.Contains(j, `"emulator_build":"mas-36"`) || strings.Contains(j, "next_engine_build") {
		t.Errorf("classic JSON %s", j)
	}
	if len(classicHost.ran) != 1 || !samePath(classicHost.ran[0], filepath.Join(base, "classic", "sdk", "emulator", "emulator-check.exe")) {
		t.Errorf("classic ran %q", classicHost.ran)
	}

	next, nextHost := run(t, "next", map[string]string{nextProps: "Pkg.BuildId=0.53.0\n"})
	disk := strings.TrimPrefix(classic.Emulator, "mas-36")
	if next.EmulatorBuild != "读不到" || next.NextEngineBuild != "0.53.0" || next.Acceleration != "读不到" {
		t.Fatalf("next: build %q, next %q, acceleration %q", next.EmulatorBuild, next.NextEngineBuild, next.Acceleration)
	}
	if next.Emulator != "0.53.0（新引擎）"+disk {
		t.Errorf("next emulator %q, want %q", next.Emulator, "0.53.0（新引擎）"+disk)
	}
	if len(nextHost.ran) != 0 {
		t.Errorf("next ran %q without a check tool", nextHost.ran)
	}
	if j := jsonOf(t, next); !strings.Contains(j, `"next_engine_build":"0.53.0"`) || !strings.Contains(j, `"emulator_build":"读不到"`) {
		t.Errorf("next JSON %s", j)
	}

	nextAccel, nextAccelHost := run(t, "next-check", map[string]string{nextProps: "Pkg.BuildId=0.53.0\n", nextCheck: "MZ"})
	if nextAccel.Acceleration != "WHPX(10.0.26200) 可用" || len(nextAccelHost.ran) != 1 ||
		!samePath(nextAccelHost.ran[0], filepath.Join(base, "next-check", "sdk", "emulator", "engine-next", "emulator-check.exe")) {
		t.Errorf("next check: acceleration %q, ran %q", nextAccel.Acceleration, nextAccelHost.ran)
	}

	both, bothHost := run(t, "both", map[string]string{
		classicProps: "Pkg.BuildId=mas-36\n", classicCheck: "MZ",
		nextProps: "Pkg.BuildId=0.53.0\n", nextCheck: "MZ",
	})
	if both.Emulator != classic.Emulator || both.Acceleration != classic.Acceleration {
		t.Errorf("both changed the classic lines: emulator %q (classic %q), acceleration %q (classic %q)",
			both.Emulator, classic.Emulator, both.Acceleration, classic.Acceleration)
	}
	if both.EmulatorBuild != "mas-36" || both.NextEngineBuild != "0.53.0" || !slices.Contains(both.Lines, "新引擎：0.53.0") {
		t.Errorf("both: build %q, next %q, lines %q", both.EmulatorBuild, both.NextEngineBuild, both.Lines)
	}
	if len(bothHost.ran) != 1 || !samePath(bothHost.ran[0], filepath.Join(base, "both", "sdk", "emulator", "emulator-check.exe")) {
		t.Errorf("both ran %q", bothHost.ran)
	}

	none, noneHost := run(t, "none", nil)
	if none.EmulatorBuild != "读不到" || none.NextEngineBuild != "" || none.Acceleration != "读不到" ||
		strings.Contains(none.Emulator, "新引擎") {
		t.Errorf("none: emulator %q, build %q, next %q, acceleration %q", none.Emulator, none.EmulatorBuild, none.NextEngineBuild, none.Acceleration)
	}
	if len(noneHost.ran) != 0 {
		t.Errorf("none ran %q", noneHost.ran)
	}
}

// The new engine's version comes from its marker when the marker is OK, as root.VersionTextFor reads it;
// source.properties is only the fallback.
func TestReportConfigNextEngineMarker(t *testing.T) {
	dir := t.TempDir()
	launcher, qemu := "MZ launcher", "MZ qemu"
	for rel, text := range map[string]string{
		"sdk/emulator/engine-next/emulator.exe":               launcher,
		"sdk/emulator/engine-next/bin/qemu-system-x86_64.exe": qemu,
		"sdk/emulator/engine-next/source.properties":          "Pkg.BuildId=0.53.0\n",
	} {
		writeConfigFile(t, dir, rel, text)
	}
	sum := func(s string) string { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }
	writeConfigFile(t, dir, "sdk/emulator/engine-next/"+root.EngineMarkerFile, fmt.Sprintf(
		`{"version":"0.54.0","base_commit":"deadbeef","sha256":{"emulator.exe":%q,"bin/qemu-system-x86_64.exe":%q}}`,
		sum(launcher), sum(qemu)))
	res := buildConfig(context.Background(), dir, configHost(t))
	if res.NextEngineBuild != "0.54.0" {
		t.Errorf("next engine build %q, the marker says 0.54.0", res.NextEngineBuild)
	}
}

// samePath compares two paths of files that exist, through EvalSymlinks: on the Windows CI runner t.TempDir() can be
// an 8.3 short path (RUNNER~1) while the code under test reports the long one.
func samePath(a, b string) bool {
	if ea, err := filepath.EvalSymlinks(a); err == nil {
		a = ea
	}
	if eb, err := filepath.EvalSymlinks(b); err == nil {
		b = eb
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}
