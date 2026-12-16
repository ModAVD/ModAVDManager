package emu

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
)

func nextBridgeTestSettings(t *testing.T, guest string, env map[string]string) *instsettings.Settings {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(instsettings.Path(dir), []byte("[guest]\n"+guest), 0600); err != nil {
		t.Fatal(err)
	}
	settings, warnings := instsettings.Load(dir, func(key string) string { return env[key] })
	if len(warnings) != 0 {
		t.Fatal(warnings)
	}
	return &settings
}

func TestNextBridgeLaunchArgs(t *testing.T) {
	longName := "org." + strings.Repeat("x", 100)
	s := nextBridgeTestSettings(t, "bridge_games = [\"com.first\", \"com.first\", \"com.second\"]\n"+
		"ndk_fast_sigsegv = [\"com.ignored\"]\nndk_direct_chain = [\"org.chain\"]\n",
		map[string]string{instsettings.NDKFastSigsegvEnv: longName})
	play := &avd.Instance{Engine: engine.Next, Name: "mas_3", Config: avd.NewIni()}
	play.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64/")
	base, err := launchArgsFor(engine.Next, play, 20030, 6144, launchOptions{gpuMode: "host", nextRamdisk: "rd.img"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"-append-userspace-opt", "androidboot.modavd.bridge.games=com.first,com.second",
		"-append-userspace-opt", "androidboot.modavd.bridge.nosigsegv=" + longName,
		"-append-userspace-opt", "androidboot.modavd.bridge.chain=org.chain",
	}
	for _, tail := range [][]string{nil, {"-qemu", "-device", "balloon"}} {
		p := launchPlan{engine: engine.Next, args: append(slices.Clone(base), tail...)}
		err := p.addNextBridgeBootArgs(play, true, s)
		expected := append(append(slices.Clone(base), want...), tail...)
		if err != nil || !slices.Equal(p.args, expected) {
			t.Fatalf("args = %q, want %q, %v", p.args, expected, err)
		}
	}
}

func TestNextBridgeSkipped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   engine.Kind
		tag    string
		wanted bool
		ksu    string
		args   []string
	}{
		{"disabled", engine.Next, "google_apis_playstore", false, "on", []string{"-ramdisk", "rd.img"}},
		{"stock", engine.Next, "google_apis_playstore", true, "off", []string{"-ramdisk", "rd.img"}},
		{"no ramdisk", engine.Next, "google_apis_playstore", true, "on", []string{"-no-window"}},
		{"QEMU-only ramdisk", engine.Next, "google_apis_playstore", true, "on", []string{"-qemu", "-ramdisk", "rd.img"}},
		{"legacy", engine.Next, "google_apis", true, "on", []string{"-ramdisk", "rd.img"}},
		{"classic", engine.Classic, "google_apis_playstore", true, "on", []string{"-ramdisk", "rd.img"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := &avd.Instance{Engine: tc.kind, Config: avd.NewIni()}
			inst.Config.Set("image.sysdir.1", "system-images/android-37.0/"+tc.tag+"/x86_64/")
			s := instsettings.Defaults()
			s.NextKernelSU = tc.ksu
			p := launchPlan{engine: tc.kind, args: slices.Clone(tc.args)}
			if err := p.addNextBridgeBootArgs(inst, tc.wanted, &s); err != nil || !slices.Equal(p.args, tc.args) {
				t.Fatalf("args = %q, want unchanged %q, %v", p.args, tc.args, err)
			}
		})
	}
}

func TestNextBridgeEmptyAndAuto(t *testing.T) {
	defaults := instsettings.Defaults()
	explicit := nextBridgeTestSettings(t, "bridge_games = []\nndk_fast_sigsegv = \"auto\"\nndk_direct_chain = [\"org.ignored\"]\n",
		map[string]string{instsettings.NDKDirectChainEnv: "0"})
	for _, s := range []*instsettings.Settings{&defaults, explicit} {
		got, err := nextBridgeBootArgs(s)
		want := []string{
			"-append-userspace-opt", "androidboot.modavd.bridge.games=0",
			"-append-userspace-opt", "androidboot.modavd.bridge.nosigsegv=0",
			"-append-userspace-opt", "androidboot.modavd.bridge.chain=0",
		}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("empty or auto: %q, want %q, %v", got, want, err)
		}
	}
}

func TestNextBridgeBootListLimits(t *testing.T) {
	var names []string
	for i := 0; i < 9; i++ {
		names = append(names, fmt.Sprintf("a%02d.", i)+strings.Repeat("x", 108))
	}
	names[8] += "abcdefgh"
	csv := strings.Join(names, ",")
	if len(csv) != nextBridgeListBytes {
		t.Fatalf("test list has %d bytes", len(csv))
	}
	s := nextBridgeTestSettings(t, "", map[string]string{instsettings.NDKDirectChainEnv: csv})
	args, err := nextBridgeBootArgs(s)
	if err != nil || len(args) != 6 || args[5] != "androidboot.modavd.bridge.chain="+csv {
		t.Fatalf("limit: %q, %v", args, err)
	}
	// A malformed or oversized last list must not leak its value or yield a partial boot.
	for _, bad := range []string{s.NDKDirectChain[8] + "x", "org.a,org.b", "org.a\nkey=1", "org.bad\"", "org.a b", "org.坏", "org.a=0"} {
		s.NDKDirectChain[8] = bad
		got, err := nextBridgeBootArgs(s)
		if got != nil || errs.CodeOf(err) != errs.InvalidArgument || strings.Contains(err.Error(), bad) || !strings.Contains(err.Error(), instsettings.KeyNDKDirectChain) {
			t.Fatalf("invalid list: %q, %v", got, err)
		}
	}
}
