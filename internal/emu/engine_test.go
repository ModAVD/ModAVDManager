package emu

import (
	"reflect"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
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
	if got, want := ops.LaunchArgs("mas_3", 20030, 4096, o), buildLaunchArgs("mas_3", 20030, 4096, o); !reflect.DeepEqual(got, want) {
		t.Errorf("LaunchArgs = %q, want buildLaunchArgs %q", got, want)
	}
}

func TestOpsForUnknown(t *testing.T) {
	for _, k := range []engine.Kind{"next", "bogus"} {
		if ops := opsFor(k); ops != nil {
			t.Errorf("opsFor(%q) = %T, want nil: unknown engines are refused before a launch", k, ops)
		}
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
