package emu

import (
	"reflect"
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

// TestEngineCaps: what the page offers comes from the engine's capabilities.
// Classic can be copied; the new engine's first version cannot; an engine this
// version does not know offers nothing.
func TestEngineCaps(t *testing.T) {
	for _, c := range []struct {
		kind     engine.Kind
		known    bool
		canClone bool
	}{
		{engine.Classic, true, true},
		{engine.Next, true, false},
		{engine.Unknown, false, false},
		{engine.Kind("bogus"), false, false},
	} {
		if got := engineCaps(c.kind); got.Known != c.known || got.Clone != c.canClone {
			t.Errorf("engineCaps(%q) = %+v, want known=%v clone=%v", c.kind, got, c.known, c.canClone)
		}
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
