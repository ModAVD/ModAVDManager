package engine

import "testing"

func TestDefaultForHost(t *testing.T) {
	t.Setenv(PreviewEnv, "")
	stock := Spec{Kind: Next}
	gated := Spec{Kind: Next, Features: Features{PreviewOnly: true}}
	for _, tc := range []struct {
		name string
		spec Spec
		host bool
		want Kind
	}{
		{"Windows offers Next", stock, true, Next},
		{"macOS or Linux cannot run Next", stock, false, Classic},
		{"an engine behind the preview switch is not offered", gated, true, Classic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := defaultForHost(tc.spec, tc.host); got != tc.want {
				t.Errorf("default = %s, want %s", got, tc.want)
			}
		})
	}
	t.Setenv(PreviewEnv, "1")
	if got := defaultForHost(gated, false); got != Classic {
		t.Errorf("preview switch on cannot enable an unsupported engine, got %s", got)
	}
	if got := defaultForHost(gated, true); got != Next {
		t.Errorf("supported and offered default = %s, want next", got)
	}
}
