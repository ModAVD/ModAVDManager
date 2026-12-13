package emu

import (
	"reflect"
	"testing"

	"modavd/internal/engine"
)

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
