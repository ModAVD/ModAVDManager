package emu

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/root"
)

// TestStrictEngine: the one engine check of the entry points refuses anything
// this version does not know - an unknown value and a key that was there but
// not a string (Unknown) alike - while no key stays classic.
func TestStrictEngine(t *testing.T) {
	for _, c := range []struct {
		name string
		kind engine.Kind
		want string
	}{
		{"absent", "", ""},
		{"classic", engine.Classic, ""},
		{"unclear", engine.Unknown, "引擎不明"},
		{"unknown", engine.Kind("bogus"), `未知引擎 "bogus"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			spec, err := strictEngine(&avd.Instance{Index: 3, Engine: c.kind})
			if c.want == "" {
				if err != nil || spec.Kind != engine.Classic {
					t.Fatalf("strictEngine(%q) = %+v, %v", c.kind, spec, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("strictEngine(%q) error = %v, want %q", c.kind, err, c.want)
			}
		})
	}
}

// TestOpsForClassic: the dispatcher's classic row is the existing functions.
func TestOpsForClassic(t *testing.T) {
	ops := opsFor(engine.Classic)
	if ops == nil {
		t.Fatal("opsFor(Classic) = nil")
	}
	if _, ok := ops.(classicOps); !ok {
		t.Errorf("opsFor(Classic) = %T, want classicOps", ops)
	}
	if s := ops.Spec(); s.Kind != engine.Classic {
		t.Errorf("Spec().Kind = %q, want %q", s.Kind, engine.Classic)
	}
	o := launchOptions{headless: true}
	got, err := ops.LaunchArgs("mas_3", 20030, 4096, o)
	if err != nil {
		t.Fatal(err)
	}
	if want := buildLaunchArgs("mas_3", 20030, 4096, o); !reflect.DeepEqual(got, want) {
		t.Errorf("LaunchArgs = %q, want buildLaunchArgs %q", got, want)
	}
}

// TestOpsForNext: the new engine has its own ops; its launch list is built in
// launch_next.go (its own golden test).
func TestOpsForNext(t *testing.T) {
	ops := opsFor(engine.Next)
	if ops == nil {
		t.Fatal("opsFor(Next) = nil")
	}
	if _, ok := ops.(nextOps); !ok {
		t.Errorf("opsFor(Next) = %T, want nextOps", ops)
	}
	if s := ops.Spec(); s.Kind != engine.Next {
		t.Errorf("Spec().Kind = %q, want %q", s.Kind, engine.Next)
	}
}

func TestOpsForUnknown(t *testing.T) {
	for _, k := range []engine.Kind{"bogus", "classic "} {
		if ops := opsFor(k); ops != nil {
			t.Errorf("opsFor(%q) = %T, want nil: unknown engines are refused before a launch", k, ops)
		}
	}
}

// TestLauncherExe: the start target of an engine; classic is exactly
// Root.EmulatorExe, the new engine runs from its own directory.
func TestLauncherExe(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := launcherExe(r, engine.Classic), r.EmulatorExe(); got != want {
		t.Errorf("classic launcher = %q, want %q", got, want)
	}
	next := launcherExe(r, engine.Next)
	if !strings.Contains(next, "engine-next") || !strings.HasSuffix(next, "emulator.exe") {
		t.Errorf("next launcher = %q", next)
	}
}

// TestClassicSpecDataDisk: the spec names the data disk files the disk code uses.
func TestClassicSpecDataDisk(t *testing.T) {
	s, ok := engine.For(engine.Classic)
	if !ok {
		t.Fatal("For(Classic) not ok")
	}
	if want := []string{userdataBacking, userdataOverlay}; !reflect.DeepEqual(s.DataDisk, want) {
		t.Errorf("DataDisk = %v, want %v", s.DataDisk, want)
	}
}

// TestEngineCaps: the page's capabilities are engine.Spec's, for every kind:
// unknown engines have none. Next supports cloning, Play Store, disk info,
// offline compaction, trim, the download disk and growth.
func TestEngineCaps(t *testing.T) {
	classic := engineCaps(engine.Classic)
	if root.CurrentPlatform().Linux() {
		if !classic.Known || !classic.Boot || !classic.Resume || classic.Clone || classic.Bridge || classic.PlayStore ||
			classic.KernelSU || classic.GuestLibPatches || classic.AppProxy || classic.AppKeepalive ||
			classic.Diagnostics || classic.GLES32 || classic.Keymap || classic.Disk != (EngineDiskCaps{}) {
			t.Errorf("stock Linux capabilities = %+v", classic)
		}
	} else {
		if !classic.Known || !classic.Clone || !classic.Boot || !classic.Resume || !classic.Bridge || !classic.PlayStore ||
			!classic.KernelSU || !classic.GuestLibPatches || !classic.AppProxy || !classic.AppKeepalive || !classic.Diagnostics ||
			!classic.GLES32 || !classic.Keymap {
			t.Errorf("classic caps = %+v, want every feature", classic)
		}
		if !classic.Disk.Info || !classic.Disk.Compact || !classic.Disk.Trim || !classic.Disk.DownloadDisk || !classic.Disk.Grow {
			t.Errorf("classic disk caps = %+v, want every tool", classic.Disk)
		}
	}
	if !slices.Contains(classic.MemoryChoices, 8192) || classic.DefaultMemoryMB != 6144 {
		t.Errorf("classic memory = %v, default %d", classic.MemoryChoices, classic.DefaultMemoryMB)
	}

	next := engineCaps(engine.Next)
	if !next.Known {
		t.Fatal("next caps are not known")
	}
	if !next.Clone {
		t.Errorf("next caps = %+v, want clone (the key disk keeps its backing)", next)
	}
	if next.Bridge || !next.PlayStore || next.KernelSU || next.GuestLibPatches || !next.AppProxy || !next.ProxyNextBoot ||
		!next.AppKeepalive || !next.Diagnostics || next.GLES32 || next.Keymap ||
		!next.Disk.Info || !next.Disk.Compact || !next.Disk.Trim || !next.Disk.DownloadDisk || !next.Disk.Grow {
		t.Errorf("next caps = %+v, want clone, Play Store, next services and disk info, compact, trim, download and growth", next)
	}
	if classic.MinCPU != 0 || classic.MinMemoryMB != 0 || classic.MinFPS != 0 || classic.CPUChoices != nil || classic.FPSChoices != nil {
		t.Errorf("Classic must not advertise custom resource ranges: %+v", classic)
	}
	if next.MinCPU != 1 || next.MaxCPU != 6 || next.DefaultCPU != 6 || !slices.Equal(next.CPUChoices, []int{1, 2, 4, 6}) ||
		next.MinMemoryMB != 1024 || next.MaxMemoryMB != 6144 || next.MinFPS != 15 || next.MaxFPS != 500 || !slices.Equal(next.FPSChoices, engine.NextFPSChoices) || next.DefaultFPS != 60 {
		t.Errorf("Next resource capabilities: %+v", next)
	}
	if want := []int{1024, 1536, 2048, 3072, 4096, 6144}; !slices.Equal(next.MemoryChoices, want) || next.DefaultMemoryMB != 6144 {
		t.Errorf("next memory = %v, default %d, want %v / 6144", next.MemoryChoices, next.DefaultMemoryMB, want)
	}

	for _, k := range []engine.Kind{engine.Unknown, "bogus"} {
		c := engineCaps(k)
		if c.Known || c.Clone || c.Boot || c.Resume || c.Bridge || c.PlayStore || c.KernelSU || c.GuestLibPatches ||
			c.AppProxy || c.AppKeepalive || c.Diagnostics || c.GLES32 || c.Keymap ||
			c.Disk.Info || c.Disk.Compact || c.Disk.Trim || c.Disk.DownloadDisk || c.Disk.Grow || c.MemoryChoices != nil {
			t.Errorf("engineCaps(%q) = %+v, want nothing", k, c)
		}
	}

	// Boot is the back end's own judgment: exactly when the boot entry point
	// accepts the instance does the page offer 开机 (never by engine name).
	for _, k := range []engine.Kind{engine.Classic, engine.Next, engine.Unknown, "bogus"} {
		bootable := requireBootableEngine(&avd.Instance{Index: 3, Engine: k}) == nil
		if got := engineCaps(k).Boot; got != bootable {
			t.Errorf("engineCaps(%q).Boot = %v, but requireBootableEngine accepts = %v", k, got, bootable)
		}
	}

	// The JSON contract: a classic instance has neither field; a non-classic one
	// has both.
	b, err := json.Marshal(InstanceInfo{Index: 3})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "engine") {
		t.Errorf("classic InstanceInfo JSON has an engine field: %s", b)
	}
	b, err = json.Marshal(InstanceInfo{Index: 3, Engine: "next", EngineCaps: &next})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"engine":"next"`, `"engine_caps":{`, `"known":true`, `"clone":`, `"boot":`, `"resume":`, `"app_proxy":`, `"app_keepalive":`, `"diagnostics":`, `"gles32":`, `"memory_choices":[1024,1536,2048,3072,4096,6144]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("next InstanceInfo JSON %s lacks %s", b, want)
		}
	}
}
