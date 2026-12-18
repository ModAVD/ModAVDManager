//go:build windows

package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/buildinfo"
	"modavd/internal/components"
	"modavd/internal/emu"
	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// components status and fetch on roots with each system image (ModAVD/ModAVD#576). The new engine is on the root, so
// either image may meet the image item.

// imageRoot is componentsRoot with the new engine (and a marker that matches) and the images the flags say.
func imageRoot(t *testing.T, classicImg, nextImg, nextEngine bool) *root.Root {
	t.Helper()
	r := componentsRoot(t)
	if nextEngine {
		dir := r.EngineEmulatorDir()
		layout := testutil.WriteNextEngine(t, dir, root.NextEngineLauncher, root.NextEngineQemuRel)
		marker, err := json.Marshal(root.EngineMarker{Version: "0.50.1", BaseCommit: "0123456789abcdef",
			SHA256: map[string]string{root.NextEngineLauncher: layout.LauncherHash, root.NextEngineQemuRel: layout.QemuHash}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, root.EngineMarkerFile), marker, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put := func(c root.SDKComponent) {
		t.Helper()
		for _, f := range c.StatusFiles {
			p := filepath.Join(c.Dir(r.RuntimeSDK()), f)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if classicImg {
		for _, c := range root.SDKComponents() {
			if c.ID == "system-image" {
				put(c)
			}
		}
	}
	if nextImg {
		put(root.NextSystemImageComponent())
	}
	return r
}

func statusData(t *testing.T, r *root.Root) (map[string]any, string) {
	t.Helper()
	h := newHarness()
	h.useRoot(r)
	res := h.run(t, nil, "--json", "components", "status")
	if res.code != 0 {
		t.Fatalf("exit %d: %s %s", res.code, res.stdout, res.stderr)
	}
	human := h.run(t, nil, "components", "status")
	if human.code != 0 {
		t.Fatalf("human exit %d: %s %s", human.code, human.stdout, human.stderr)
	}
	return envelope(t, res.stdout)["data"].(map[string]any), human.stdout
}

// TestComponentsStatusImageChoice: where Android 14 is not installed and the new engine is usable, status lists both
// images and which is there; the component list itself is the classic one.
func TestComponentsStatusImageChoice(t *testing.T) {
	t.Run("neither", func(t *testing.T) {
		r := imageRoot(t, false, false, true)
		data, human := statusData(t, r)
		si, ok := data["system_image"].(map[string]any)
		if !ok || si["choice"] != true || len(si["satisfied_by"].([]any)) != 0 {
			t.Fatalf("system_image = %v", data["system_image"])
		}
		imgs := si["images"].([]any)
		if len(imgs) != 2 || imgs[0].(map[string]any)["kind"] != "classic" || imgs[0].(map[string]any)["installed"] != false ||
			imgs[1].(map[string]any)["kind"] != "next" || imgs[1].(map[string]any)["installed"] != false {
			t.Fatalf("images = %v", imgs)
		}
		if len(data["components"].([]any)) != 6 {
			t.Errorf("components = %v", data["components"])
		}
		for _, want := range []string{"系统镜像：", "  ✗ " + root.SystemImageName + " 未安装", "  ✗ " + root.NextSystemImageName + " 未安装"} {
			if !strings.Contains(human, want) {
				t.Errorf("human output has no %q: %q", want, human)
			}
		}
	})
	t.Run("Android 17 only", func(t *testing.T) {
		data, human := statusData(t, imageRoot(t, false, true, true))
		si := data["system_image"].(map[string]any)
		by := si["satisfied_by"].([]any)
		if len(by) != 1 || by[0] != "next" {
			t.Fatalf("satisfied_by = %v", by)
		}
		if !strings.Contains(human, "  ✓ "+root.NextSystemImageName+"\n") || !strings.Contains(human, "  ✗ "+root.SystemImageName+" 未安装") {
			t.Errorf("human: %q", human)
		}
	})
}

// TestComponentsStatusUnchangedForAndroid14: a root that has Android 14 (with or without Android 17) prints exactly the
// classic status: no new field, the same six components, the same lines. So does a root without the new engine,
// whatever image it has.
func TestComponentsStatusUnchangedForAndroid14(t *testing.T) {
	for _, c := range []struct {
		name                          string
		classicImg, nextImg, engineOn bool
	}{
		{"Android 14 only", true, false, true},
		{"both images", true, true, true},
		{"no new engine, nothing", false, false, false},
		{"no new engine, Android 14", true, false, false},
		{"no new engine, Android 17 on disk", false, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := imageRoot(t, c.classicImg, c.nextImg, c.engineOn)
			data, human := statusData(t, r)
			want := []string{"components", "play_store", "kernelsu", "root"}
			var keys []string
			for k := range data {
				keys = append(keys, k)
			}
			if len(keys) != len(want) {
				t.Errorf("keys = %v, want %v", keys, want)
			}
			if _, ok := data["system_image"]; ok {
				t.Errorf("system_image on a root that did not have it: %v", data)
			}
			if !reflect.DeepEqual(data["components"], componentsAsJSON(t, emu.ComponentStatuses(r.Components()))) {
				t.Errorf("components differ from the classic list: %v", data["components"])
			}
			if strings.Contains(human, "系统镜像：") {
				t.Errorf("human output: %q", human)
			}
		})
	}
}

func TestWindowsCreateHelpAndLegacyAlias(t *testing.T) {
	h := newHarness()
	res := h.run(t, nil, "help", "create")
	help := res.stdout + res.stderr
	if res.code != 0 || !strings.Contains(help, "新建只支持 Android 17") || !strings.Contains(help, "新建 Android 17 实例时没有作用") ||
		strings.Contains(help, "经典引擎还会装") || strings.Contains(help, "经典引擎的内存和核数只能") || strings.Contains(help, "[--no-bridge]") {
		t.Fatalf("misleading Windows create help: %d, %s", res.code, help)
	}
	var got []emu.CreateRequest
	h.fake.create = func(req emu.CreateRequest) (*emu.InstanceInfo, error) {
		got = append(got, req)
		i := sampleInstance(1)
		return &i, nil
	}
	if res = h.run(t, nil, "create", "--engine", "classic", "--no-bridge"); res.code != 2 ||
		!strings.Contains(res.stderr, avd.ClassicCreationRetired) || len(got) != 0 {
		t.Fatalf("Classic must be refused explicitly before creating: %+v, %v", res, got)
	}
	if res = h.run(t, nil, "create", "--no-bridge"); res.code != 0 || len(got) != 1 ||
		got[0].Engine != engine.Next || !got[0].NoBridge {
		t.Fatalf("Next default / legacy alias changed: %+v, %v", res, got)
	}
}

func componentsAsJSON(t *testing.T, comps []emu.ComponentStatus) []any {
	t.Helper()
	b, err := json.Marshal(comps)
	if err != nil {
		t.Fatal(err)
	}
	var out []any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestComponentsFetchIsNextOnly: components fetch without --engine requests the Next set on every Windows root;
// --engine classic is refused whatever image is installed.
func TestComponentsFetchIsNextOnly(t *testing.T) {
	for _, c := range []struct {
		name                string
		classicImg, nextImg bool
	}{{"neither", false, false}, {"Android 17 only", false, true}, {"Android 14 only", true, false}, {"both", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness()
			h.useRoot(imageRoot(t, c.classicImg, c.nextImg, true))
			calls := 0
			var got components.Options
			h.fetch = func(_ context.Context, _ *root.Root, o components.Options) (*components.Result, error) {
				calls++
				got = o
				return &components.Result{}, nil
			}
			if res := h.run(t, nil, "--quiet", "components", "fetch", "--accept-license"); res.code != 0 || !got.EngineNext {
				t.Fatalf("default fetch: exit %d, %+v, %q", res.code, got, res.stderr)
			}
			res := h.run(t, nil, "--quiet", "components", "fetch", "--engine", "classic", "--accept-license")
			if res.code != 2 || calls != 1 || !strings.Contains(res.stderr, avd.ClassicCreationRetired) {
				t.Fatalf("--engine classic: exit %d, %d fetches, %q", res.code, calls, res.stderr)
			}
		})
	}
}

// On a declared Next-only layout the CLI computes a Next fetch and Next create
// request; intercept them before a download or a boot. "version" remains the
// manager binary/version-protocol response, not the SDK package version.
func TestNextOnlyCLIPlanning(t *testing.T) {
	r := imageRoot(t, false, true, true)
	dir := filepath.Join(r.RuntimeSDK(), "emulator")
	if err := os.Remove(filepath.Join(dir, "emulator.exe")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range (root.WindowLayout{Standalone: true}).RequiredFiles() {
		name := filepath.Join(dir, root.StandaloneWindowDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("window fixture"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	manifest := []byte(`{"schema":1,"version":"1.0.0","window":{"file":"window/fishtank.exe"},"engine_next":{"version":"0.50.1","base_commit":"0123456789abcdef"},"files":{"sdk/emulator/engine-next/emulator.exe":{}}}`)
	if err := os.WriteFile(r.ManifestPath(), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if !r.NextOnlyPackage() || r.EmulatorPresent() {
		t.Fatal("fixture must be Next-only, without a classic emulator")
	}
	h := newHarness()
	h.useRoot(r)
	h.fetch = func(_ context.Context, actual *root.Root, o components.Options) (*components.Result, error) {
		if actual != r || !o.EngineNext {
			t.Fatalf("fetch plan: root %v, Next=%t", actual == r, o.EngineNext)
		}
		return &components.Result{}, nil
	}
	if res := h.run(t, nil, "components", "fetch", "--accept-license"); res.code != 0 {
		t.Fatalf("fetch plan: %s", res.stderr)
	}
	h.fake.create = func(req emu.CreateRequest) (*emu.InstanceInfo, error) {
		spec, err := avd.EngineSpec(req.Engine)
		if err != nil || spec.Kind != engine.Next {
			t.Fatalf("create plan: %q, %v", req.Engine, err)
		}
		if _, _, _, err := avd.ValidateOptionsFor(spec.Kind, req.MemoryMB, req.CPU, req.DataPartitionGB); err != nil {
			t.Fatalf("create preflight options: %v", err)
		}
		in := sampleInstance(1)
		return &in, nil
	}
	if res := h.run(t, nil, "create", "--json"); res.code != 0 {
		t.Fatalf("create plan: %s", res.stderr)
	}
	res := h.run(t, nil, "version", "--json")
	var envelope struct{ Data VersionResult }
	if err := json.Unmarshal([]byte(res.stdout), &envelope); res.code != 0 || err != nil ||
		envelope.Data.Version != buildinfo.Version || envelope.Data.Protocol != buildinfo.Protocol {
		t.Fatalf("binary version: exit %d, %s, %v", res.code, res.stdout, err)
	}
}
