package avd

import (
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/root"
)

// TestNewInstanceSpec: on Windows new instances are Android 17 only, and
// classic is refused with the shared message; Linux accepts only Next. ""
// means the host's default engine.
func TestNewInstanceSpec(t *testing.T) {
	if root.CurrentPlatform().Windows() {
		_, err := NewInstanceSpec(engine.Classic)
		if errs.CodeOf(err) != errs.Usage || !strings.Contains(err.Error(), ClassicCreationRetired) {
			t.Fatalf("classic: %v (%s)", err, errs.CodeOf(err))
		}
		// A previously created instance uses EngineSpec, not the creation policy.
		if spec, err := EngineSpec(engine.Classic); err != nil || spec.Kind != engine.Classic || filepath.Clean(spec.ImageSysdir) != filepath.Clean(root.SystemImageDir) {
			t.Fatalf("existing Windows Classic instance: %+v %v", spec, err)
		}
	} else if root.CurrentPlatform().SDKEngine() == root.NextEngineName {
		if _, err := NewInstanceSpec(engine.Classic); errs.CodeOf(err) != errs.Unsupported {
			t.Fatal(err)
		}
	} else if spec, err := NewInstanceSpec(engine.Classic); err != nil || spec.Kind != engine.Classic {
		t.Fatalf("classic off Windows: %+v %v", spec, err)
	}
	for _, k := range []engine.Kind{"", engine.Next} {
		spec, err := NewInstanceSpec(k)
		if _, hostOK := engine.For(engine.Next); hostOK {
			if err != nil || spec.Kind != engine.Next {
				t.Errorf("%q: %+v %v", k, spec, err)
			}
		} else if k == engine.Next && errs.CodeOf(err) != errs.Unsupported {
			t.Errorf("%q on a host without the new engine: %v", k, err)
		} else if k == "" && (err != nil || spec.Kind != engine.Classic) {
			t.Errorf("%q without the new engine: %+v %v", k, spec, err)
		}
	}
}
