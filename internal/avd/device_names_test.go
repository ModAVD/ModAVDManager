package avd

import (
	"strings"
	"testing"

	"modavd/internal/instsettings"
)

func TestNamePresets(t *testing.T) {
	presets := DeviceNamePresets()
	if len(presets) != len(DeviceProfiles()) {
		t.Fatal("missing hardware presets")
	}
	for _, p := range DeviceProfiles() {
		names, ok := presets[p.ID]
		if !ok || names.Validate() != nil || strings.Count(names.BootArgs(), " modavd.") != 4 {
			t.Errorf("%q has incomplete defaults", p.ID)
		}
	}
	in := Instance{Config: NewIni()}
	if n := in.DeviceNames(instsettings.Defaults()); n.Changed() || n.HasValues() || n.BootArgs() != "" {
		t.Fatal("legacy instances must be unchanged")
	}
	in.Config.Set("modavd.gl_renderer", "Adreno (TM) 840")
	n := in.DeviceNames(instsettings.Defaults())
	if n.SoCModel != nil || n.GLVendor != nil || *n.GLRenderer != "Adreno (TM) 840" {
		t.Fatal("not independent")
	}
	blank := ""
	clear := DeviceNames{GLRenderer: &blank}
	if !clear.Changed() || clear.HasValues() || clear.BootArgs() != "" {
		t.Fatal("clear is distinct from omission")
	}
}

func TestNameValidation(t *testing.T) {
	for _, s := range []string{" leading", "trailing ", "One\nTwo", "x'", "x=y", "x;", "name\x00", strings.Repeat("a", 64)} {
		n := DeviceNames{SoCModel: &s}
		if n.Validate() == nil || n.BootArgs() != "" {
			t.Errorf("accepted %q", s)
		}
	}
	for _, s := range []string{"", "GPU (TM) 1.2+", "ABC/a_b-7", strings.Repeat("A", 63)} {
		if err := (DeviceNames{GLRenderer: &s}).Validate(); err != nil {
			t.Errorf("rejected %q: %v", s, err)
		}
	}
}
