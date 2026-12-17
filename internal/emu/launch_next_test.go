//go:build windows

package emu

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// The new engine's argument lists, recorded at the commit this test was added.
// They are the verified boot command: only its own switches, never a classic
// one (no -qemu, no snapshot switch). -share-vid is the new engine's own: its console cannot start the screenshot shared memory on demand.
var (
	nextGoldenDefault = []string{"-avd", "mas_3", "-no-snapshot", "-gpu", "host", "-ports", "20030,20031",
		"-grpc", "20032", "-grpc-use-token",
		"-memory", "6144", "-no-boot-anim", "-no-metrics", "-no-netsim", "-no-window", "-show-kernel", "-share-vid",
		"-feature", "-QuickbootFileBacked", "-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream", "-feature", "-BluetoothEmulation", "-feature", "-Uwb",
		"-renderer-features", nextRendererFeatures}
	nextGoldenLowRAMNoSound = []string{"-avd", "mas_0", "-no-snapshot", "-gpu", "host", "-ports", "20000,20001",
		"-grpc", "20002", "-grpc-use-token",
		"-no-audio", "-memory", "3072", "-lowram", "-no-boot-anim", "-no-metrics", "-no-netsim", "-no-window", "-show-kernel", "-share-vid",
		"-feature", "-QuickbootFileBacked", "-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream", "-feature", "-BluetoothEmulation", "-feature", "-Uwb",
		"-renderer-features", nextRendererFeatures}
)

// TestNextLaunchArgsGolden: the new engine's complete argument lists for
// typical inputs. A requested window changes nothing (the engine is always
// -no-window; the manager's window program is B6), and the engine has
// no -qemu passthrough without the Win32 balloon patch.
func TestNextLaunchArgsGolden(t *testing.T) {
	for _, c := range []struct {
		name    string
		avdName string
		console int
		memory  int
		o       launchOptions
		extra   []string
		want    []string
	}{
		{"default (sound on, 6144)", "mas_3", 20030, 6144, launchOptions{gpuMode: "host", sound: true}, nil, nextGoldenDefault},
		{"3072 without sound", "mas_0", 20000, 3072, launchOptions{gpuMode: "host"}, nil, nextGoldenLowRAMNoSound},
		{"window requested", "mas_3", 20030, 6144, launchOptions{gpuMode: "host", sound: true}, nil, nextGoldenDefault},
		{"arbitrary qemu extra ignored", "mas_3", 20030, 6144,
			launchOptions{gpuMode: "host", sound: true}, []string{"-global", "virtio-blk-pci.ioeventfd=off"}, nextGoldenDefault},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := nextLaunchArgs(c.avdName, c.console, c.memory, c.o, c.extra...)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("changed:\n got %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestNextBalloonLaunchArgs(t *testing.T) {
	for _, c := range []struct {
		name                     string
		patched, play, ksu, want bool
		value                    string
	}{
		{"old QEMU auto", false, true, true, false, "auto"},
		{"old QEMU on", false, true, true, false, "on"},
		{"old QEMU off", false, true, true, false, "off"},
		{"patched auto", true, true, true, true, "auto"},
		{"patched on", true, true, true, true, "on"},
		{"patched off", true, true, true, false, "off"},
		{"KernelSU off", true, true, false, false, "on"},
		{"not Play", true, false, true, false, "on"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := New(managerTestRoot(t), nil)
			spec, _ := engine.For(engine.Next)
			writeNextEngine(t, m.Root, spec)
			if c.patched {
				markNextBalloonSupported(t, m)
			}
			dir := t.TempDir()
			writeTestFile(t, instsettings.Path(dir), "[guest]\nnext_balloon = \""+c.value+"\"\n")
			settings, warnings := instsettings.Load(dir, func(string) string { return "" })
			if len(warnings) != 0 {
				t.Fatal(warnings)
			}
			o := launchOptions{gpuMode: "host", nextPlay: c.play}
			if c.ksu {
				o.nextRamdisk = "rd.img"
			}
			o.nextBalloon = m.nextBalloonEnabled(settings, o.nextRamdisk)
			got, err := nextLaunchArgs("mas_3", 20030, 6144, o, "-global", "unrelated")
			if err != nil {
				t.Fatal(err)
			}
			got = insertLauncherArgs(got, "-timezone", "Asia/Shanghai")
			tail := []string{"-timezone", "Asia/Shanghai"}
			if c.want {
				tail = append(tail, "-qemu", "-device virtio-balloon-pci,free-page-reporting=on,ioeventfd=off")
			}
			if len(got) < len(tail) || !slices.Equal(got[len(got)-len(tail):], tail) || !slices.Contains(got, "-QuickbootFileBacked") {
				t.Fatalf("unexpected launcher arguments: %q", got)
			}
			for _, a := range []string{"-qemu", "-device", balloonDevice, "-device " + balloonDevice + ",ioeventfd=off", "-global", "unrelated"} {
				if slices.Contains(got[:len(got)-len(tail)], a) {
					t.Fatalf("unexpected %q before tail: %q", a, got)
				}
			}
		})
	}
}

// TestNextLaunchArgsRules: the individual rules behind the golden lists.
func TestNextLaunchArgsRules(t *testing.T) {
	args := func(memory int, o launchOptions) []string {
		t.Helper()
		got, err := nextLaunchArgs("mas_3", 20030, memory, o)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// -no-window always, also when the caller asks for a window.
	if got := args(6144, launchOptions{gpuMode: "host", headless: false}); !slices.Contains(got, "-no-window") {
		t.Errorf("window requested but no -no-window: %q", got)
	}
	// -share-vid always: the new engine's console has no command to start the
	// screenshot shared memory later.
	if got := args(6144, launchOptions{gpuMode: "host"}); !slices.Contains(got, "-share-vid") {
		t.Errorf("no -share-vid: %q", got)
	}
	// 4096 is not below the threshold; 3072 is.
	if got := args(4096, launchOptions{gpuMode: "host"}); slices.Contains(got, "-lowram") {
		t.Errorf("4096 got -lowram: %q", got)
	}
	if got := args(3072, launchOptions{gpuMode: "host"}); !slices.Contains(got, "-lowram") {
		t.Errorf("3072 without -lowram: %q", got)
	}
	// sound on adds no sound argument at all; off adds -no-audio (never -audio none).
	if got := args(6144, launchOptions{gpuMode: "host", sound: true}); slices.Contains(got, "-no-audio") ||
		slices.Contains(got, "-audio") || slices.Contains(got, "none") {
		t.Errorf("sound on has a sound argument: %q", got)
	}
	if got := args(6144, launchOptions{gpuMode: "host"}); !slices.Contains(got, "-no-audio") || slices.Contains(got, "-audio") {
		t.Errorf("sound off: %q", got)
	}
	// the renderer features are one argument, with ';' inside.
	got := args(6144, launchOptions{gpuMode: "host"})
	k := slices.Index(got, "-renderer-features")
	if k < 0 || k+1 >= len(got) || got[k+1] != nextRendererFeatures ||
		strings.Count(got[k+1], ";") != 2 || !strings.Contains(got[k+1], "VulkanAstcEmulation:enabled") {
		t.Errorf("renderer features: %q", got)
	}
	// every -feature is its own pair.
	for j := 0; j+1 < len(got); j++ {
		if got[j] == "-feature" && strings.HasPrefix(got[j+1], "-feature") {
			t.Errorf("two features in one argument at %d: %q", j, got)
		}
	}
	// software rendering reaches the launcher as exactly one -gpu software.
	got = args(6144, launchOptions{gpuMode: "software"})
	var gpuAt []int
	for j, a := range got {
		if a == "-gpu" {
			gpuAt = append(gpuAt, j)
		}
	}
	if len(gpuAt) != 1 || gpuAt[0]+1 >= len(got) || got[gpuAt[0]+1] != "software" {
		t.Errorf("software rendering: %q", got)
	}
}

// TestNextGPU: hardware rendering is host, software rendering is software;
// auto and everything else is refused, not guessed.
func TestNextGPU(t *testing.T) {
	for _, c := range []struct {
		mode string
		want string // "" is a refusal
	}{
		{"host", "host"},
		{"HOST", "host"},
		{" host ", "host"},
		{"software", "software"},
		{"Software", "software"},
		{"", ""},
		{"swiftshader", ""},
		{"swiftshader_indirect", ""},
		{" SWIFTSHADER_INDIRECT ", ""},
		{"auto", ""},
		{"angle_indirect", ""},
		{"guest", ""},
		{"off", ""},
		{"vulkan", ""},
	} {
		got, err := nextGPU(c.mode)
		if c.want != "" {
			if err != nil || got != c.want {
				t.Errorf("nextGPU(%q) = %q, %v; want %q", c.mode, got, err, c.want)
			}
			continue
		}
		if err == nil || got != "" {
			t.Errorf("nextGPU(%q) = %q, %v; want a clear refusal", c.mode, got, err)
			continue
		}
		if !strings.Contains(err.Error(), "只支持硬件渲染") || !strings.Contains(err.Error(), "软件渲染") {
			t.Errorf("nextGPU(%q): %v", c.mode, err)
		}
	}
}

// TestNextEmulatorEnv: the new engine gets the per-root LOCALAPPDATA and
// ANDROID_TMP (created on demand), and the classic engine's environment is not
// changed at all.
func TestNextEmulatorEnv(t *testing.T) {
	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Root: r, Log: logx.Nop(), ADB: adb.New(r, logx.Nop())}
	userLocal := testutil.TempDir(t)
	userTemp := testutil.TempDir(t)
	t.Setenv("LOCALAPPDATA", userLocal)
	t.Setenv("TEMP", userTemp)
	t.Setenv("TMP", userTemp)
	if err := os.Unsetenv("ANDROID_TMP"); err != nil {
		t.Fatal(err)
	}
	cache := r.ShaderCacheDir()
	spec, _ := engine.For(engine.Next)
	local := filepath.Join(dir, spec.LocalAppDataRel)
	tmp := filepath.Join(dir, spec.AndroidTmpRel)

	classic := mustEmulatorEnv(t, m, engine.Classic, 3, cache)
	if got, _ := lastEnv(classic, "LOCALAPPDATA"); got != userLocal {
		t.Errorf("classic LOCALAPPDATA = %q, want the user's %q", got, userLocal)
	}
	if _, ok := lastEnv(classic, "ANDROID_TMP"); ok {
		t.Error("classic got an ANDROID_TMP")
	}
	if _, ok := lastEnv(classic, "ANDROID_EMU_ENABLE_CRASH_REPORTING"); ok {
		t.Error("classic got the new engine's crash reporting switch")
	}
	if got, _ := lastEnv(classic, "TEMP"); got != userTemp {
		t.Errorf("classic TEMP = %q, want %q", got, userTemp)
	}
	for _, p := range []string{local, tmp} {
		if fileOrDirExists(p) {
			t.Errorf("a classic env made %s", p)
		}
	}

	next := mustEmulatorEnv(t, m, engine.Next, 3, cache)
	for key, want := range map[string]string{"LOCALAPPDATA": local, "ANDROID_TMP": tmp, "TEMP": userTemp, "TMP": userTemp,
		"ANDROID_EMU_ENABLE_CRASH_REPORTING": "0"} {
		if got, ok := lastEnv(next, key); !ok || got != want {
			t.Errorf("next %s = %q (%v), want %q", key, got, ok, want)
		}
	}
	for _, p := range []string{local, tmp} {
		fi, err := os.Stat(p)
		if err != nil || !fi.IsDir() {
			t.Errorf("next env directory %s: %v", p, err)
		}
	}
	// the same root's instances share the pair.
	again := mustEmulatorEnv(t, m, engine.Next, 4, cache)
	for key, want := range map[string]string{"LOCALAPPDATA": local, "ANDROID_TMP": tmp} {
		if got, _ := lastEnv(again, key); got != want {
			t.Errorf("instance 4 %s = %q, want %q", key, got, want)
		}
	}
}

func TestNextPlayLaunchArgs(t *testing.T) {
	inst := &avd.Instance{Engine: engine.Next, Name: "mas_3", Config: avd.NewIni(), Dir: t.TempDir()}
	o := launchOptions{gpuMode: "host", sound: true}
	inst.Config.Set("tag.id", "google_apis")
	inst.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64/")
	for _, path := range []string{"", `C:\test folder\rd.img`} {
		o.nextRamdisk = path
		got, err := launchArgsFor(engine.Next, inst, 20030, 6144, o)
		want := slices.Insert(slices.Clone(nextGoldenDefault), 10, "-append", "sysctl.vm.dirty_expire_centisecs=200 sysctl.vm.dirty_writeback_centisecs=100")
		if path != "" {
			want = slices.Insert(want, 12, "-ramdisk", path)
		}
		if err != nil || !inst.NextPlay() || !slices.Equal(got, want) {
			t.Fatalf("Play: %q, want %q, %v", got, want, err)
		}
	}
	inst.Engine = engine.Classic
	if inst.NextPlay() {
		t.Fatal("classic took Play path")
	}
}
