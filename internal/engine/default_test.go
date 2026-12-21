package engine

import (
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"testing"
)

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
		{"macOS cannot run Next", stock, false, Classic},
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

func TestHostRuntimeMatrix(t *testing.T) {
	sdk := Runtime{LaunchSDK, WindowEmulator, SetupClassic}
	packaged := Runtime{LaunchPackage, WindowManager, SetupModules}
	stock := Runtime{LaunchPackage, WindowManager, SetupStock}
	for _, tc := range []struct {
		os      string
		kind    Kind
		want    Runtime
		enabled bool
	}{
		{"linux", Next, stock, true},
		{"linux", Classic, Runtime{}, false},
		{"linux", "", Runtime{}, false},
		{"linux", Unknown, Runtime{}, false},
		{"win", Next, packaged, true},
		{"win", Classic, sdk, true},
		{"win", "", sdk, true},
		{"macos", Classic, sdk, true},
		{"macos", Next, packaged, false},
	} {
		t.Run(tc.os+"/"+string(tc.kind), func(t *testing.T) {
			p := root.Platform{MirrorOS: tc.os, Emulator: "emulator"}
			spec, ok := specFor(p, tc.kind)
			if ok != tc.enabled || spec.Runtime != tc.want {
				t.Fatalf("runtime %+v, enabled %t", spec.Runtime, ok)
			}
			if !ok {
				return
			}
			if (spec.RunLockDir != "") != (spec.Launch == LaunchSDK) || (spec.LocalAppDataRel != "") != (spec.Setup == SetupModules) {
				t.Errorf("process ownership does not match launcher: %+v", spec)
			}
			if spec.Features.Keymap != (spec.Setup == SetupClassic) || spec.Features.ModuleBridge != (spec.Setup == SetupModules) {
				t.Errorf("unexpected features: %+v", spec.Features)
			}
		})
	}
}

func TestInstanceLauncher(t *testing.T) {
	meta := jsonord.NewObject().Obj()
	for _, k := range []Kind{Classic, Next, "future"} {
		meta.Set(root.InstanceEngineKey, jsonord.NewString(string(k)))
		spec, ok := For(k)
		want := NoLauncher
		if ok {
			want = spec.Launch
		}
		if got := InstanceLauncher(meta); got != want {
			t.Fatalf("%s: got %v, want %v", k, got, want)
		}
	}
}
