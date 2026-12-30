package engine

import (
	"testing"

	"modavd/internal/jsonord"
	"modavd/internal/root"
)

func TestSelectionPolicy(t *testing.T) {
	for _, tc := range []struct {
		host                            string
		wantDefault                     Kind
		classic, next                   Refusal
		classicSupported, nextSupported bool
	}{
		{"win", Next, CreationRetired, Allowed, true, true},
		{"linux", Next, UnsupportedHost, Allowed, false, true},
		{"macos", Next, UnsupportedHost, Allowed, false, true},
	} {
		for _, preview := range []bool{false, true} {
			name := tc.host
			if preview {
				name += "/preview"
			}
			t.Run(name, func(t *testing.T) {
				host := root.Platform{MirrorOS: tc.host, Emulator: "emulator"}
				if tc.host == "macos" {
					host = root.DarwinPlatform()
				}
				p := PolicyFor(host, preview)
				if got := p.Default(); got != tc.wantDefault {
					t.Errorf("default = %q, want %q", got, tc.wantDefault)
				}
				for _, op := range []struct {
					request Kind
					want    Kind
					reason  Refusal
				}{
					{"", tc.wantDefault, Allowed},
					{" \t ", tc.wantDefault, Allowed},
					{Classic, Classic, tc.classic},
					{Next, Next, tc.next},
					{" NEXT ", Next, tc.next},
					{"future", "", UnknownEngine},
					{Unknown, "", UnknownEngine},
				} {
					spec, why := p.Select(op.request)
					if why != op.reason || why == Allowed && spec.Kind != op.want {
						t.Errorf("select(%q) = %q, %v, want %q, %v", op.request, spec.Kind, why, op.want, op.reason)
					}
				}
				for k, want := range map[Kind]bool{Classic: tc.classicSupported, Next: tc.nextSupported, "future": false} {
					if _, got := ForPlatform(host, k); got != want {
						t.Errorf("support(%q) = %v, want %v", k, got, want)
					}
					if _, why := p.Check(k); (why == Allowed) != want {
						t.Errorf("existing %q: refusal %v, want supported %v", k, why, want)
					}
				}
			})
		}
	}
}

func TestPreviewSelectionRequiresExplicitRequest(t *testing.T) {
	for _, tc := range []struct {
		name               string
		supported, preview bool
		want               Refusal
	}{
		{"closed", true, false, PreviewDisabled},
		{"explicit only", true, true, Allowed},
		{"unsupported even when enabled", false, true, UnsupportedHost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Synthetic preview policy. No shipping host requires this switch.
			p := Policy{preview: tc.preview}
			p.classic = option{spec: Spec{Kind: Classic}, supported: true}
			p.next = option{spec: Spec{Kind: Next, Features: Features{PreviewOnly: true},
				Runtime: Runtime{LaunchPackage, WindowManager, SetupStock, LinuxNextProcess}}, supported: tc.supported}
			if spec, why := p.Select(""); why != Allowed || spec.Kind != Classic || p.Default() != Classic {
				t.Fatalf("omitted = %q, %v, want classic", spec.Kind, why)
			}
			if spec, why := p.Select(Next); spec.Kind != Next || why != tc.want {
				t.Errorf("explicit = %q, %v, want next, %v", spec.Kind, why, tc.want)
			}
		})
	}
}

func TestStoredEngineIsNotACreationRequest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value *jsonord.Value
		kind  Kind
		known bool
	}{
		{"missing", nil, Classic, true},
		{"empty", jsonord.NewString(""), Classic, true},
		{"classic", jsonord.NewString("classic"), Classic, true},
		{"next", jsonord.NewString("next"), Next, true},
		{"unknown", jsonord.NewString("future"), "future", false},
		{"not a request", jsonord.NewString(" NEXT "), " NEXT ", false},
		{"malformed", jsonord.NewInt(1), Unknown, false},
		{"null", jsonord.NewNull(), Unknown, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta := jsonord.NewObject().Obj()
			if tc.value != nil {
				meta.Set(root.InstanceEngineKey, tc.value)
			}
			k, ok := Of(meta)
			if k != tc.kind || ok != tc.known {
				t.Errorf("stored = %q, %v, want %q, %v", k, ok, tc.kind, tc.known)
			}
		})
	}
}
