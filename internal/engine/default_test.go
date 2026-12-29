package engine

import (
	"testing"

	"modavd/internal/jsonord"
	"modavd/internal/root"
)

func TestHostRuntimeMatrix(t *testing.T) {
	sdk := Runtime{LaunchSDK, WindowEmulator, SetupClassic, SDKProcess}
	packaged := Runtime{LaunchPackage, WindowManager, SetupModules, WindowsNextProcess}
	stock := Runtime{LaunchPackage, WindowManager, SetupStock, LinuxNextProcess}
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
		{"macos", Classic, Runtime{}, false},
		{"macos", Next, Runtime{LaunchPackage, WindowNone, SetupStock, DarwinNextProcess}, true},
	} {
		t.Run(tc.os+"/"+string(tc.kind), func(t *testing.T) {
			p := root.Platform{MirrorOS: tc.os, Emulator: "emulator"}
			if tc.os == "macos" {
				p = root.DarwinPlatform()
			}
			spec, ok := ForPlatform(p, tc.kind)
			if spec.Features.StorageDir != (tc.os == "win" && tc.kind == Next) {
				t.Errorf("unexpected external storage capability: %+v", spec.Features)
			}
			if ok != tc.enabled || spec.Runtime != tc.want {
				t.Fatalf("runtime %+v, enabled %t", spec.Runtime, ok)
			}
			if !ok {
				return
			}
			if (spec.RunLockDir != "") != (spec.Launch == LaunchSDK || spec.Window == WindowNone) || (spec.LocalAppDataRel != "") != (spec.Setup == SetupModules) {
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
